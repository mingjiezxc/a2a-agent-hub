package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// ErrAttachmentNotFound reports a missing attachment row.
var ErrAttachmentNotFound = errors.New("db: attachment not found")

const attachmentColumns = `id, user_id, COALESCE(conversation_id, ''), COALESCE(message_id, ''),
	source, COALESCE(lark_app_id, ''), lark_chat_id, lark_thread_id, lark_message_id,
	lark_file_key, resource_type, kind, name, mime, size_bytes, sha256, bucket,
	object_key, created_at`

// AttachmentRepo persists inbound attachment metadata.
type AttachmentRepo struct {
	db *sql.DB
}

// NewAttachmentRepo builds the attachment repository.
func NewAttachmentRepo(sqlDB *sql.DB) *AttachmentRepo { return &AttachmentRepo{db: sqlDB} }

func scanAttachment(sc interface{ Scan(...any) error }) (domain.Attachment, error) {
	var (
		a         domain.Attachment
		createdAt int64
	)
	if err := sc.Scan(
		&a.ID, &a.UserID, &a.ConversationID, &a.MessageID,
		&a.Source, &a.LarkAppID, &a.LarkChatID, &a.LarkThreadID, &a.LarkMessageID,
		&a.LarkFileKey, &a.ResourceType, &a.Kind, &a.Name, &a.MIME,
		&a.SizeBytes, &a.SHA256, &a.Bucket, &a.ObjectKey, &createdAt,
	); err != nil {
		return domain.Attachment{}, err
	}
	a.CreatedAt = domain.Time(createdAt)
	return a, nil
}

// InsertAttachment stores one attachment row.
func (r *AttachmentRepo) InsertAttachment(ctx context.Context, a domain.Attachment) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO attachments
		(id, user_id, conversation_id, message_id, source, lark_app_id, lark_chat_id,
		 lark_thread_id, lark_message_id, lark_file_key, resource_type, kind, name,
		 mime, size_bytes, sha256, bucket, object_key, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.UserID, nullableString(a.ConversationID), nullableString(a.MessageID),
		a.Source, nullableString(a.LarkAppID), a.LarkChatID, a.LarkThreadID,
		a.LarkMessageID, a.LarkFileKey, a.ResourceType, a.Kind, a.Name, a.MIME,
		a.SizeBytes, a.SHA256, a.Bucket, a.ObjectKey, domain.MS(a.CreatedAt),
	)
	if err != nil {
		return fmt.Errorf("insert attachment: %w", err)
	}
	return nil
}

// GetAttachment loads one attachment by id.
func (r *AttachmentRepo) GetAttachment(ctx context.Context, id string) (domain.Attachment, error) {
	out, err := scanAttachment(r.db.QueryRowContext(ctx,
		`SELECT `+attachmentColumns+` FROM attachments WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Attachment{}, ErrAttachmentNotFound
	}
	if err != nil {
		return domain.Attachment{}, fmt.Errorf("get attachment: %w", err)
	}
	return out, nil
}

// GetAttachmentByLarkKey loads an attachment previously saved for one Lark
// message resource, or ErrAttachmentNotFound.
func (r *AttachmentRepo) GetAttachmentByLarkKey(ctx context.Context, larkAppID, larkMessageID, larkFileKey string) (domain.Attachment, error) {
	// COALESCE keeps the lookup working when lark_app_id is NULL (the FK's
	// ON DELETE SET NULL) instead of comparing NULL with = and never matching.
	out, err := scanAttachment(r.db.QueryRowContext(ctx, `SELECT `+attachmentColumns+`
		FROM attachments
		WHERE COALESCE(lark_app_id, '') = ? AND lark_message_id = ? AND lark_file_key = ?`,
		strings.TrimSpace(larkAppID), larkMessageID, larkFileKey))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Attachment{}, ErrAttachmentNotFound
	}
	if err != nil {
		return domain.Attachment{}, fmt.Errorf("get attachment by lark key: %w", err)
	}
	return out, nil
}

// AttachToMessage links attachments owned by userID to a conversation and
// user message. IDs owned by another user are silently ignored (0 rows
// affected) so a caller can never re-parent someone else's attachment.
func (r *AttachmentRepo) AttachToMessage(ctx context.Context, userID string, ids []string, conversationID, messageID string) error {
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if _, err := r.db.ExecContext(ctx, `UPDATE attachments
			SET conversation_id = ?, message_id = ?
			WHERE id = ? AND user_id = ?`,
			nullableString(conversationID), nullableString(messageID), id, userID); err != nil {
			return fmt.Errorf("attach %s to message: %w", id, err)
		}
	}
	return nil
}

// ListAttachmentsByMessage returns the attachments linked to one message.
func (r *AttachmentRepo) ListAttachmentsByMessage(ctx context.Context, messageID string) ([]domain.Attachment, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+attachmentColumns+`
		FROM attachments WHERE message_id = ? ORDER BY created_at ASC, id ASC`, messageID)
	if err != nil {
		return nil, fmt.Errorf("list attachments: %w", err)
	}
	defer rows.Close()
	out := []domain.Attachment{}
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan attachment: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
