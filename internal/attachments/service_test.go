package attachments

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// seedLarkApp inserts the lark_apps row that attachments reference.
func seedLarkApp(t *testing.T, sqlDB *sql.DB, id string) {
	t.Helper()
	now := domain.Now()
	_, err := sqlDB.Exec(`INSERT INTO lark_apps
		(id, name, app_id, app_secret_enc, mode, brand, use_for_login, status, enabled, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		id, "Test Bot", "cli_"+id, "v1:secret", "ws", "feishu", 0, "inactive", 1,
		domain.MS(now), domain.MS(now))
	if err != nil {
		t.Fatalf("seed lark app: %v", err)
	}
}

func TestSaveStoresObjectAndMetadata(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	seedLarkApp(t, sqlDB, "la_1")
	store := newFakeStore()
	svc, err := New(Deps{DB: sqlDB, Config: enabledConfig(), Store: store})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	content := []byte("hello attachment")
	att, err := svc.Save(context.Background(), SaveInput{
		UserID: user.ID, LarkAppID: "la_1", LarkAppRef: "cli_app",
		LarkChatID: "oc_1", LarkMessageID: "om_1", LarkFileKey: "file_1",
		ResourceType: "file", Kind: "file", Name: "报告.pdf", MIME: "application/pdf",
		Body: bytes.NewReader(content),
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	sum := sha256.Sum256(content)
	if att.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 = %q", att.SHA256)
	}
	if att.SizeBytes != int64(len(content)) {
		t.Fatalf("size = %d", att.SizeBytes)
	}
	if att.Bucket != "a2a-hub-attachments" || !strings.HasPrefix(att.ObjectKey, "lark/cli_app/") {
		t.Fatalf("bucket/key = %q %q", att.Bucket, att.ObjectKey)
	}
	if !strings.HasSuffix(att.ObjectKey, "/"+att.ID+"/报告.pdf") {
		t.Fatalf("object key = %q", att.ObjectKey)
	}
	if store.lastSize != int64(len(content)) || store.lastMime != "application/pdf" {
		t.Fatalf("store put size=%d mime=%q", store.lastSize, store.lastMime)
	}
	stored, ok := store.get(att.Bucket, att.ObjectKey)
	if !ok || !bytes.Equal(stored, content) {
		t.Fatalf("stored bytes mismatch: ok=%v", ok)
	}
	loaded, err := svc.Get(context.Background(), user.ID, false, att.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if loaded.LarkFileKey != "file_1" || loaded.Name != "报告.pdf" {
		t.Fatalf("loaded = %+v", loaded)
	}
}

func TestSaveIsIdempotentPerLarkResource(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	seedLarkApp(t, sqlDB, "la_1")
	store := newFakeStore()
	svc, _ := New(Deps{DB: sqlDB, Config: enabledConfig(), Store: store})
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	in := SaveInput{
		UserID: user.ID, LarkAppID: "la_1", LarkAppRef: "cli_app",
		LarkMessageID: "om_1", LarkFileKey: "file_1", ResourceType: "file", Kind: "file",
		Name: "a.txt", MIME: "text/plain", Body: bytes.NewReader([]byte("one")),
	}
	first, err := svc.Save(context.Background(), in)
	if err != nil {
		t.Fatalf("first Save: %v", err)
	}
	in.Body = bytes.NewReader([]byte("two"))
	second, err := svc.Save(context.Background(), in)
	if err != nil {
		t.Fatalf("second Save: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("second id = %q, want %q", second.ID, first.ID)
	}
	if store.puts != 1 {
		t.Fatalf("puts = %d, want 1", store.puts)
	}
}

func TestSaveRejectsOversizeAndCleansUp(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	seedLarkApp(t, sqlDB, "la_1")
	store := newFakeStore()
	cfg := enabledConfig()
	cfg.AttachmentsMaxBytes = 8
	svc, _ := New(Deps{DB: sqlDB, Config: cfg, Store: store})
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	_, err := svc.Save(context.Background(), SaveInput{
		UserID: user.ID, LarkAppID: "la_1", LarkMessageID: "om_1", LarkFileKey: "file_big",
		ResourceType: "file", Kind: "file", Name: "big.bin",
		Body: bytes.NewReader([]byte("123456789")),
	})
	if err == nil {
		t.Fatal("Save accepted an oversize attachment")
	}
	if store.puts != 0 {
		t.Fatalf("puts = %d, want 0", store.puts)
	}
}

func TestSaveCleansUpObjectWhenPutFails(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	seedLarkApp(t, sqlDB, "la_1")
	store := newFakeStore()
	store.putErr = errors.New("boom")
	svc, _ := New(Deps{DB: sqlDB, Config: enabledConfig(), Store: store})
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	_, err := svc.Save(context.Background(), SaveInput{
		UserID: user.ID, LarkAppID: "la_1", LarkMessageID: "om_1", LarkFileKey: "file_1",
		ResourceType: "file", Kind: "file", Body: bytes.NewReader([]byte("x")),
	})
	if err == nil {
		t.Fatal("Save succeeded with a failing store")
	}
	if store.delCalls != 1 {
		t.Fatalf("delete calls = %d, want 1", store.delCalls)
	}
}

func TestSanitizeName(t *testing.T) {
	cases := []struct{ in, kind, want string }{
		{"../../etc/passwd", "file", "passwd"},
		{"a/b/c.txt", "file", "c.txt"},
		{"", "image", "image"},
		{"...", "file", "file"},
		{"photo.PNG", "image", "photo.PNG"},
		{"bad\r\nname.txt", "file", "badname.txt"},
	}
	for _, tc := range cases {
		if got := sanitizeName(tc.in, tc.kind); got != tc.want {
			t.Errorf("sanitizeName(%q,%q) = %q, want %q", tc.in, tc.kind, got, tc.want)
		}
	}
	long := strings.Repeat("中", 100) + ".pdf"
	got := sanitizeName(long, "file")
	if len(got) > maxNameBytes || !strings.HasSuffix(got, ".pdf") {
		t.Errorf("long name = %q (len %d)", got, len(got))
	}
}

func TestNormalizeMIME(t *testing.T) {
	if got := normalizeMIME("Text/Plain; charset=utf-8", "a.bin"); got != "text/plain" {
		t.Errorf("mime = %q", got)
	}
	if got := normalizeMIME("", "report.pdf"); got != "application/pdf" {
		t.Errorf("mime guess = %q", got)
	}
	if got := normalizeMIME("", "unknown.zzz"); got != "application/octet-stream" {
		t.Errorf("mime fallback = %q", got)
	}
}

func TestReadEnforcesLimit(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	seedLarkApp(t, sqlDB, "la_1")
	store := newFakeStore()
	svc, _ := New(Deps{DB: sqlDB, Config: enabledConfig(), Store: store})
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	att, err := svc.Save(context.Background(), SaveInput{
		UserID: user.ID, LarkAppID: "la_1", LarkMessageID: "om_1", LarkFileKey: "file_1",
		ResourceType: "file", Kind: "file", Name: "a.txt", MIME: "text/plain",
		Body: bytes.NewReader([]byte("0123456789")),
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	buf, err := svc.Read(context.Background(), user.ID, att, 20)
	if err != nil || string(buf) != "0123456789" {
		t.Fatalf("Read = %q, %v", buf, err)
	}
	if _, err := svc.Read(context.Background(), user.ID, att, 4); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Read oversize err = %v", err)
	}
	other := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	if _, err := svc.Read(context.Background(), other.ID, att, 20); err == nil {
		t.Fatal("another user could read the attachment")
	}
}

func TestDownloadHandlerAuthorizationAndHeaders(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	seedLarkApp(t, sqlDB, "la_1")
	store := newFakeStore()
	svc, _ := New(Deps{DB: sqlDB, Config: enabledConfig(), Store: store})
	owner := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	other := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	admin := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	att, err := svc.Save(context.Background(), SaveInput{
		UserID: owner.ID, LarkAppID: "la_1", LarkMessageID: "om_1", LarkFileKey: "file_1",
		ResourceType: "file", Kind: "file", Name: "报告.pdf", MIME: "application/pdf",
		Body: bytes.NewReader([]byte("%PDF-1.4 test")),
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	mux := http.NewServeMux()
	svc.Register(mux)

	if rec := testutil.DoJSON(t, mux, http.MethodGet, "/api/attachments/"+att.ID+"/content", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, want 401", rec.Code)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/attachments/"+att.ID+"/content", nil)
	testutil.WithPrincipal(mux, auth.Principal{User: other}).ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other user status = %d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/attachments/"+att.ID+"/content", nil)
	testutil.WithPrincipal(mux, auth.Principal{User: owner}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner status = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "%PDF-1.4 test" {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment;") || !strings.Contains(got, "filename*=UTF-8''") {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("cache-control = %q", got)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/attachments/"+att.ID+"/content", nil)
	testutil.WithPrincipal(mux, auth.Principal{User: admin}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin status = %d, want 200", rec.Code)
	}
}

func TestDownloadHandlerServesImagesInlineOnlyForSafeTypes(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	seedLarkApp(t, sqlDB, "la_1")
	store := newFakeStore()
	svc, _ := New(Deps{DB: sqlDB, Config: enabledConfig(), Store: store})
	owner := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	image, err := svc.Save(context.Background(), SaveInput{
		UserID: owner.ID, LarkAppID: "la_1", LarkMessageID: "om_1", LarkFileKey: "img_1",
		ResourceType: "image", Kind: "image", Name: "a.png", MIME: "image/png",
		Body: bytes.NewReader([]byte("pngbytes")),
	})
	if err != nil {
		t.Fatalf("Save image: %v", err)
	}
	svg, err := svc.Save(context.Background(), SaveInput{
		UserID: owner.ID, LarkAppID: "la_1", LarkMessageID: "om_1", LarkFileKey: "file_svg",
		ResourceType: "file", Kind: "file", Name: "x.svg", MIME: "text/plain",
		Body: bytes.NewReader([]byte("<svg/>")),
	})
	if err != nil {
		t.Fatalf("Save svg: %v", err)
	}
	mux := http.NewServeMux()
	svc.Register(mux)
	handler := testutil.WithPrincipal(mux, auth.Principal{User: owner})
	for _, tc := range []struct {
		id   string
		want string
	}{
		{image.ID, "inline"},
		{svg.ID, "attachment"},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/attachments/"+tc.id+"/content", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", tc.id, rec.Code)
		}
		if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, tc.want+";") {
			t.Fatalf("%s Content-Disposition = %q, want %s", tc.id, got, tc.want)
		}
	}
}

func TestContentDispositionEscapesRFC5987(t *testing.T) {
	got := contentDisposition("attachment", "a b;%中文:!@=.txt")
	if !strings.HasPrefix(got, "attachment; filename=") || !strings.Contains(got, "filename*=UTF-8''") {
		t.Fatalf("contentDisposition = %q", got)
	}
	star := got[strings.Index(got, "filename*=UTF-8''"):]
	for _, bad := range []string{";", " ", ":", "@", "="} {
		if strings.Contains(star[len("filename*=UTF-8''"):], bad) {
			t.Errorf("filename* contains unescaped %q: %q", bad, star)
		}
	}
	if !strings.Contains(got, "%E4%B8%AD%E6%96%87") {
		t.Errorf("filename* missing UTF-8 encoding: %q", got)
	}
}

func TestAttachToMessage(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	seedLarkApp(t, sqlDB, "la_1")
	store := newFakeStore()
	svc, _ := New(Deps{DB: sqlDB, Config: enabledConfig(), Store: store})
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	agent := testutil.SeedAgent(t, sqlDB, "Test Agent")
	now := domain.Now()
	if _, err := sqlDB.Exec(`INSERT INTO conversations
		(id, user_id, agent_id, title, source, state, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		"cv_1", user.ID, agent.ID, "chat", "lark", "active", domain.MS(now), domain.MS(now)); err != nil {
		t.Fatalf("seed conversation: %v", err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO messages
		(id, conversation_id, role, content, created_at)
		VALUES (?,?,?,?,?)`,
		"msg_1", "cv_1", "user", "hello", domain.MS(now)); err != nil {
		t.Fatalf("seed message: %v", err)
	}
	att, err := svc.Save(context.Background(), SaveInput{
		UserID: user.ID, LarkAppID: "la_1", LarkMessageID: "om_1", LarkFileKey: "file_1",
		ResourceType: "file", Kind: "file", Body: bytes.NewReader([]byte("x")),
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := svc.AttachToMessage(context.Background(), user.ID, []string{att.ID}, "cv_1", "msg_1"); err != nil {
		t.Fatalf("AttachToMessage: %v", err)
	}
	loaded, err := svc.Get(context.Background(), user.ID, false, att.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if loaded.ConversationID != "cv_1" || loaded.MessageID != "msg_1" {
		t.Fatalf("linked = %+v", loaded)
	}
}
