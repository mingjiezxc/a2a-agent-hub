// Package attachments stores inbound Lark attachments in an S3-compatible
// object store (RustFS) and serves them back through an authenticated console
// endpoint. The database keeps metadata only; the bytes live in the bucket.
package attachments

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// ErrTooLarge reports an attachment exceeding the configured byte limit.
var ErrTooLarge = errors.New("attachments: file too large")

// ErrNotFound hides whether an attachment exists for another user.
var ErrNotFound = apperr.NotFound("附件不存在")

const (
	// maxNameBytes bounds the stored/display file name.
	maxNameBytes = 120
	// maxMimeLen bounds the stored media type.
	maxMimeLen = 128
)

// Service saves, looks up and streams inbound attachments.
type Service struct {
	cfg   *config.Config
	repo  *db.AttachmentRepo
	store Store
	log   *slog.Logger
	now   func() time.Time
}

// Deps wires the attachment service.
type Deps struct {
	DB     *sql.DB
	Config *config.Config
	// Store overrides the S3 store (tests). When nil and the config is
	// enabled, an S3Store is built.
	Store  Store
	Audit  audit.Recorder
	Logger *slog.Logger
}

// New builds the attachment service. It never touches the network.
func New(d Deps) (*Service, error) {
	if d.Config == nil {
		return nil, fmt.Errorf("attachments: config is required")
	}
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	store := d.Store
	if store == nil && d.Config.AttachmentsConfigured() {
		s3, err := NewS3Store(S3Options{
			Endpoint:  d.Config.AttachmentsS3Endpoint,
			Region:    d.Config.AttachmentsS3Region,
			AccessKey: d.Config.AttachmentsS3AccessKey,
			SecretKey: d.Config.AttachmentsS3SecretKey,
		})
		if err != nil {
			return nil, err
		}
		store = s3
	}
	var repo *db.AttachmentRepo
	if d.DB != nil {
		repo = db.NewAttachmentRepo(d.DB)
	}
	return &Service{
		cfg:   d.Config,
		repo:  repo,
		store: store,
		log:   log,
		now:   domain.Now,
	}, nil
}

// Configured reports whether attachment storage is enabled and usable.
func (s *Service) Configured() bool {
	return s != nil && s.cfg != nil && s.cfg.AttachmentsConfigured() && s.store != nil && s.repo != nil
}

// SaveInput describes one inbound attachment. Body is consumed until EOF and
// must yield at most MaxBytes bytes.
type SaveInput struct {
	UserID        string
	Source        string
	LarkAppID     string // hub lark_apps.id
	LarkAppRef    string // Lark cli_* app id (object key segment)
	LarkChatID    string
	LarkThreadID  string
	LarkMessageID string
	LarkFileKey   string
	ResourceType  string // image | file
	Kind          string // image | file | audio | video | video_cover
	Name          string
	MIME          string
	Body          io.Reader
	MaxBytes      int64
}

// Save streams Body into the object store and records the metadata row. The
// operation is idempotent per (lark app, message id, file key): a retried
// event returns the existing attachment instead of storing a second object.
func (s *Service) Save(ctx context.Context, in SaveInput) (domain.Attachment, error) {
	if !s.Configured() {
		return domain.Attachment{}, fmt.Errorf("attachments: storage is not configured")
	}
	if strings.TrimSpace(in.UserID) == "" {
		return domain.Attachment{}, apperr.Invalid("缺少附件所属用户")
	}
	if strings.TrimSpace(in.LarkFileKey) == "" {
		return domain.Attachment{}, apperr.Invalid("缺少飞书资源标识")
	}
	maxBytes := in.MaxBytes
	if maxBytes <= 0 || maxBytes > s.cfg.AttachmentsMaxBytes {
		maxBytes = s.cfg.AttachmentsMaxBytes
	}
	if existing, err := s.repo.GetAttachmentByLarkKey(ctx, in.LarkAppID, in.LarkMessageID, in.LarkFileKey); err == nil {
		if existing.UserID != in.UserID {
			return domain.Attachment{}, apperr.Conflict("该飞书资源已被其他用户保存")
		}
		return existing, nil
	} else if !errors.Is(err, db.ErrAttachmentNotFound) {
		return domain.Attachment{}, apperr.Internal(err)
	}

	// Spool the bounded body to a temp file so the exact length and SHA-256
	// are known before the signed PUT (SigV4 needs the payload hash up front)
	// without holding a full attachment in memory.
	name := sanitizeName(in.Name, in.Kind)
	ctype := normalizeMIME(in.MIME, name)
	tmp, err := os.CreateTemp("", "a2a-attachment-*")
	if err != nil {
		return domain.Attachment{}, apperr.Internal(fmt.Errorf("create temp file: %w", err))
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()
	hasher := sha256.New()
	written, err := copyBounded(tmp, io.TeeReader(in.Body, hasher), maxBytes)
	if err != nil {
		if errors.Is(err, ErrTooLarge) {
			return domain.Attachment{}, apperr.Invalid(fmt.Sprintf("附件超过大小限制（%d MB）", maxBytes>>20))
		}
		return domain.Attachment{}, apperr.Internal(fmt.Errorf("spool attachment: %w", err))
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return domain.Attachment{}, apperr.Internal(fmt.Errorf("rewind attachment: %w", err))
	}
	sum := hex.EncodeToString(hasher.Sum(nil))

	now := s.now()
	id := domain.NewID("att")
	key := s.objectKey(in, id, name, now)
	bucket := s.cfg.AttachmentsS3Bucket

	if err := s.store.Put(ctx, bucket, key, tmp, written, sum, ctype); err != nil {
		s.deleteBestEffort(ctx, bucket, key)
		return domain.Attachment{}, apperr.Wrap(apperr.CodeUpstream, 502, "附件存储失败，请稍后重试", err)
	}

	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = domain.SourceLark
	}
	att := domain.Attachment{
		ID:            id,
		UserID:        in.UserID,
		Source:        source,
		LarkAppID:     in.LarkAppID,
		LarkChatID:    in.LarkChatID,
		LarkThreadID:  in.LarkThreadID,
		LarkMessageID: in.LarkMessageID,
		LarkFileKey:   in.LarkFileKey,
		ResourceType:  normalizeResourceType(in.ResourceType),
		Kind:          normalizeKind(in.Kind),
		Name:          name,
		MIME:          ctype,
		SizeBytes:     written,
		SHA256:        sum,
		Bucket:        bucket,
		ObjectKey:     key,
		CreatedAt:     now,
	}
	if err := s.repo.InsertAttachment(ctx, att); err != nil {
		s.deleteBestEffort(ctx, bucket, key)
		if db.IsUniqueViolation(err) {
			// A concurrent delivery stored the same Lark resource first.
			if existing, gerr := s.repo.GetAttachmentByLarkKey(ctx, in.LarkAppID, in.LarkMessageID, in.LarkFileKey); gerr == nil && existing.UserID == in.UserID {
				return existing, nil
			}
		}
		return domain.Attachment{}, apperr.Internal(err)
	}
	return att, nil
}

// deleteBestEffort removes an object after a failed save with a short,
// independent timeout so an unreachable store cannot stall the handler.
func (s *Service) deleteBestEffort(ctx context.Context, bucket, key string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_ = s.store.Delete(cleanupCtx, bucket, key)
}

// copyBounded copies at most maxBytes from src to dst, failing with ErrTooLarge
// when src produces one more byte.
func copyBounded(dst io.Writer, src io.Reader, maxBytes int64) (int64, error) {
	limit := io.LimitReader(src, maxBytes+1)
	n, err := io.Copy(dst, limit)
	if err != nil {
		return n, err
	}
	if n > maxBytes {
		return n, ErrTooLarge
	}
	return n, nil
}

// Get loads one attachment row owned by userID (or any row for an admin).
func (s *Service) Get(ctx context.Context, userID string, isAdmin bool, id string) (domain.Attachment, error) {
	if !s.Configured() {
		return domain.Attachment{}, apperr.Conflict("附件存储未启用")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return domain.Attachment{}, ErrNotFound
	}
	att, err := s.repo.GetAttachment(ctx, id)
	if errors.Is(err, db.ErrAttachmentNotFound) {
		return domain.Attachment{}, ErrNotFound
	}
	if err != nil {
		return domain.Attachment{}, apperr.Internal(err)
	}
	if !isAdmin && att.UserID != userID {
		return domain.Attachment{}, ErrNotFound
	}
	return att, nil
}

// Open streams the stored bytes of one attachment.
func (s *Service) Open(ctx context.Context, att domain.Attachment) (io.ReadCloser, error) {
	if !s.Configured() {
		return nil, apperr.Conflict("附件存储未启用")
	}
	body, err := s.store.Open(ctx, att.Bucket, att.ObjectKey)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeUpstream, 502, "读取附件失败，请稍后重试", err)
	}
	return body, nil
}

// Read loads at most maxBytes of one attachment owned by userID into memory.
// A larger attachment (or a read failure) returns ErrTooLarge / an error so
// callers can fall back to metadata-only delivery. Ownership is re-checked
// here so a forged attachment descriptor can never read another user's file.
func (s *Service) Read(ctx context.Context, userID string, att domain.Attachment, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = s.cfg.AttachmentsInlineMaxBytes
	}
	if att.SizeBytes > maxBytes {
		return nil, ErrTooLarge
	}
	row, err := s.Get(ctx, userID, false, att.ID)
	if err != nil {
		return nil, err
	}
	att = row
	body, err := s.Open(ctx, att)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	buf, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(buf)) > maxBytes {
		return nil, ErrTooLarge
	}
	return buf, nil
}

// AttachToMessage links saved attachments owned by userID to a conversation
// and message.
func (s *Service) AttachToMessage(ctx context.Context, userID string, ids []string, conversationID, messageID string) error {
	if s == nil || s.repo == nil || len(ids) == 0 {
		return nil
	}
	if err := s.repo.AttachToMessage(ctx, userID, ids, conversationID, messageID); err != nil {
		return apperr.Internal(err)
	}
	return nil
}

// objectKey builds `<prefix>/<app-ref>/<YYYY>/<MM>/<id>/<name>`. Every segment
// is sanitized so a hostile file name cannot escape the bucket prefix.
func (s *Service) objectKey(in SaveInput, id, name string, now time.Time) string {
	parts := make([]string, 0, 6)
	if p := strings.Trim(s.cfg.AttachmentsS3Prefix, "/"); p != "" {
		for _, seg := range strings.Split(p, "/") {
			if seg = sanitizeSegment(seg); seg != "" {
				parts = append(parts, seg)
			}
		}
	}
	app := sanitizeSegment(in.LarkAppRef)
	if app == "" {
		app = sanitizeSegment(in.LarkAppID)
	}
	if app == "" {
		app = "app"
	}
	parts = append(parts, app, now.UTC().Format("2006"), now.UTC().Format("01"), id, name)
	return strings.Join(parts, "/")
}

func sanitizeSegment(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := []rune(strings.Trim(b.String(), "._"))
	if len(out) > 64 {
		out = out[:64]
	}
	return string(out)
}

// sanitizeName turns a caller-supplied file name into a safe base name. The
// extension is preserved; control characters and path separators are removed.
func sanitizeName(raw, kind string) string {
	name := strings.TrimSpace(raw)
	if name != "" {
		// Some clients send a full Windows path; keep only the last element.
		name = strings.ReplaceAll(name, "\\", "/")
		name = path.Base(name)
	}
	if name == "" || name == "." || name == "/" || name == ".." {
		switch normalizeKind(kind) {
		case "image", "video_cover":
			return "image"
		case "audio":
			return "audio"
		case "video":
			return "video"
		default:
			return "file"
		}
	}
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || strings.Trim(cleaned, ".") == "" {
		return "file"
	}
	// Bound the byte length while keeping the extension when possible.
	if len(cleaned) > maxNameBytes {
		ext := filepath.Ext(cleaned)
		if len(ext) > 16 {
			ext = ""
		}
		cut := maxNameBytes - len(ext)
		if cut < 1 {
			cut = 1
		}
		for cut > 0 && !isRuneStart(cleaned, cut) {
			cut--
		}
		if cut == 0 {
			cleaned = cleaned[:1]
		} else {
			cleaned = cleaned[:cut] + ext
		}
	}
	return cleaned
}

func isRuneStart(s string, i int) bool {
	return i >= len(s) || s[i]&0xC0 != 0x80
}

// normalizeMIME strips parameters and lowercases the media type, falling back
// to an extension guess and finally application/octet-stream.
func normalizeMIME(raw, name string) string {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if i := strings.IndexByte(raw, ';'); i >= 0 {
		raw = strings.TrimSpace(raw[:i])
	}
	if raw == "" || raw == "application/octet-stream" {
		if guess := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); guess != "" {
			if i := strings.IndexByte(guess, ';'); i >= 0 {
				guess = guess[:i]
			}
			raw = strings.ToLower(strings.TrimSpace(guess))
		}
	}
	if raw == "" || len(raw) > maxMimeLen {
		return "application/octet-stream"
	}
	return raw
}

func normalizeResourceType(v string) string {
	if strings.EqualFold(strings.TrimSpace(v), "image") {
		return "image"
	}
	return "file"
}

func normalizeKind(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "image", "file", "audio", "video", "video_cover":
		return strings.ToLower(strings.TrimSpace(v))
	default:
		return "file"
	}
}
