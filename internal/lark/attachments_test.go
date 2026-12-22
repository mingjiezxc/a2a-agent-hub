package lark

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/attachments"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// fakeResources serves canned downloads keyed by file key.
type fakeResources struct {
	files  map[string]fakeDownload
	errs   map[string]error
	calls  []string
	closed int
}

type fakeDownload struct {
	data []byte
	name string
	mime string
}

func (f *fakeResources) DownloadResource(_ context.Context, _ *AppRuntime, messageID, fileKey, resourceType string) (DownloadedResource, error) {
	f.calls = append(f.calls, messageID+":"+fileKey+":"+resourceType)
	if err, ok := f.errs[fileKey]; ok {
		return DownloadedResource{}, err
	}
	dl, ok := f.files[fileKey]
	if !ok {
		return DownloadedResource{}, errors.New("not found in fake")
	}
	return DownloadedResource{
		Body: &countingCloser{Reader: bytes.NewReader(dl.data)},
		Name: dl.name,
		MIME: dl.mime,
		Size: int64(len(dl.data)),
	}, nil
}

type countingCloser struct {
	io.Reader
	closed *int
}

func (c *countingCloser) Close() error {
	if c.closed != nil {
		*c.closed++
	}
	return nil
}

// fakeAttachmentSaver records Save calls and returns generated rows.
type fakeAttachmentSaver struct {
	calls   []attachments.SaveInput
	failErr error
	seq     int
}

func (f *fakeAttachmentSaver) Save(_ context.Context, in attachments.SaveInput) (domain.Attachment, error) {
	_ = in
	f.calls = append(f.calls, in)
	if f.failErr != nil {
		return domain.Attachment{}, f.failErr
	}
	f.seq++
	id := "att_" + strconv.Itoa(f.seq)
	return domain.Attachment{
		ID: id, UserID: in.UserID, Name: in.Name, Kind: in.Kind, MIME: in.MIME,
		SizeBytes: 5, SHA256: "abc", Bucket: "a2a-hub-attachments",
		ObjectKey: "lark/cli_1/" + id + "/" + in.Name,
	}, nil
}

// realBytesSaver drains Body so tests can assert the download stream reaches
// the saver intact.
type realBytesSaver struct {
	fakeAttachmentSaver
	bodies [][]byte
}

func (r *realBytesSaver) Save(ctx context.Context, in attachments.SaveInput) (domain.Attachment, error) {
	data, _ := io.ReadAll(in.Body)
	r.bodies = append(r.bodies, data)
	in.Body = bytes.NewReader(data)
	return r.fakeAttachmentSaver.Save(ctx, in)
}

func imageMessage(f *handlerFixture) InboundMessage {
	m := f.msg("")
	m.MessageType = MessageTypeImage
	m.Attachments = []InboundAttachment{{FileKey: "img_1", ResourceType: "image", Kind: "image"}}
	return m
}

func TestHandlerSavesAttachmentAndPassesDescription(t *testing.T) {
	resources := &fakeResources{files: map[string]fakeDownload{
		"img_1": {data: []byte("pngdata"), name: "photo.png", mime: "image/png"},
	}}
	saver := &realBytesSaver{}
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Attachments = saver
		o.Resources = resources
	})
	msg := imageMessage(f)
	if err := f.h.HandleMessage(context.Background(), f.rt, msg); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	calls := f.runner.calls()
	if len(calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(calls))
	}
	got := calls[0]
	if !strings.Contains(got.Text, "用户发送了 1 个附件") || !strings.Contains(got.Text, "photo.png") {
		t.Errorf("turn text = %q", got.Text)
	}
	if !strings.Contains(got.Text, "对象键 a2a-hub-attachments/lark/cli_1/att_1/photo.png") {
		t.Errorf("turn text missing object key: %q", got.Text)
	}
	if !strings.Contains(got.Text, "链接 https://hub.example.com/api/attachments/att_1/content") {
		t.Errorf("turn text missing link: %q", got.Text)
	}
	if len(got.Attachments) != 1 {
		t.Fatalf("turn attachments = %+v", got.Attachments)
	}
	att := got.Attachments[0]
	if att.ID != "att_1" || att.Name != "photo.png" || att.Kind != "image" || att.MIME != "image/png" || att.URL != "https://hub.example.com/api/attachments/att_1/content" {
		t.Fatalf("turn attachment = %+v", att)
	}
	if len(saver.calls) != 1 || saver.calls[0].LarkFileKey != "img_1" || saver.calls[0].ResourceType != "image" || saver.calls[0].Kind != "image" {
		t.Fatalf("saver calls = %+v", saver.calls)
	}
	if len(saver.bodies) != 1 || string(saver.bodies[0]) != "pngdata" {
		t.Fatalf("saved bodies = %q", saver.bodies)
	}
	if len(resources.calls) != 1 || resources.calls[0] != "om_1:img_1:image" {
		t.Fatalf("download calls = %+v", resources.calls)
	}
	if saved := f.audit.actions(audit.ActionLarkAttachmentSave); len(saved) != 1 || saved[0].Outcome != domain.AuditOutcomeSuccess {
		t.Fatalf("attachment audit = %+v", saved)
	}
}

func TestHandlerTextPlusAttachmentKeepsTextFirst(t *testing.T) {
	resources := &fakeResources{files: map[string]fakeDownload{
		"file_1": {data: []byte("pdf"), name: "report.pdf", mime: "application/pdf"},
	}}
	saver := &fakeAttachmentSaver{}
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Attachments = saver
		o.Resources = resources
	})
	msg := f.msg("请总结这个报告")
	msg.MessageType = MessageTypeFile
	msg.Attachments = []InboundAttachment{{FileKey: "file_1", ResourceType: "file", Kind: "file"}}
	if err := f.h.HandleMessage(context.Background(), f.rt, msg); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	calls := f.runner.calls()
	if len(calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(calls))
	}
	if !strings.HasPrefix(calls[0].Text, "请总结这个报告\n\n用户发送了 1 个附件") {
		t.Fatalf("turn text = %q", calls[0].Text)
	}
}

func TestHandlerAttachmentFailureWithTextStillRunsTurn(t *testing.T) {
	resources := &fakeResources{errs: map[string]error{"file_1": errors.New("lark resource.download: code=234038 msg=restricted")}}
	saver := &fakeAttachmentSaver{}
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Attachments = saver
		o.Resources = resources
	})
	msg := f.msg("看这个文件")
	msg.MessageType = MessageTypeFile
	msg.Attachments = []InboundAttachment{{FileKey: "file_1", ResourceType: "file", Kind: "file", Name: "secret.pdf"}}
	if err := f.h.HandleMessage(context.Background(), f.rt, msg); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	calls := f.runner.calls()
	if len(calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(calls))
	}
	if !strings.Contains(calls[0].Text, "未能保存的附件") || !strings.Contains(calls[0].Text, "secret.pdf") {
		t.Errorf("turn text = %q", calls[0].Text)
	}
	if len(calls[0].Attachments) != 0 {
		t.Errorf("turn attachments = %+v, want none", calls[0].Attachments)
	}
	if failed := f.audit.actions(audit.ActionLarkAttachmentSave); len(failed) != 1 || failed[0].Outcome != domain.AuditOutcomeFailure {
		t.Fatalf("audit = %+v", failed)
	}
}

func TestHandlerAllAttachmentsFailNoTextRepliesError(t *testing.T) {
	resources := &fakeResources{errs: map[string]error{"file_1": errors.New("boom")}}
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Attachments = &fakeAttachmentSaver{}
		o.Resources = resources
	})
	msg := f.msg("")
	msg.MessageType = MessageTypeFile
	msg.Attachments = []InboundAttachment{{FileKey: "file_1", ResourceType: "file", Kind: "file", Name: "a.pdf"}}
	if err := f.h.HandleMessage(context.Background(), f.rt, msg); err != nil {
		// Handler should still process the message; the reply may error with
		// the fake card but the turn must not run.
		t.Logf("HandleMessage returned: %v", err)
	}
	if got := len(f.runner.calls()); got != 0 {
		t.Fatalf("runner calls = %d, want 0", got)
	}
	waitFor(t, time.Second, func() bool { return len(f.card.snapshot()) > 0 })
	replies := f.card.callsOf("create")
	if len(replies) == 0 || !strings.Contains(replies[len(replies)-1].Content, "未能保存的附件") {
		t.Fatalf("reply card = %+v", f.card.snapshot())
	}
}

func TestHandlerAttachmentStorageDisabled(t *testing.T) {
	f := newHandlerFixture(t, nil) // Attachments nil -> disabled
	msg := imageMessage(f)
	msg.Text = "帮我看图"
	if err := f.h.HandleMessage(context.Background(), f.rt, msg); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	if got := len(f.runner.calls()); got != 0 {
		t.Fatalf("runner calls = %d, want 0", got)
	}
	replies := f.card.callsOf("create")
	if len(replies) == 0 || !strings.Contains(replies[len(replies)-1].Content, "附件保存功能未启用") {
		t.Fatalf("reply = %+v", f.card.snapshot())
	}
}

func TestHandlerSkipsFolderAndCapsAttachments(t *testing.T) {
	files := map[string]fakeDownload{}
	var atts []InboundAttachment
	// Put the folder first to prove it never consumes a save slot.
	atts = append(atts, InboundAttachment{FileKey: "", ResourceType: "file", Kind: "file", Name: "dir", IsFolder: true})
	for i := 0; i < 12; i++ {
		key := "file_" + string(rune('a'+i))
		files[key] = fakeDownload{data: []byte("x"), name: key + ".txt", mime: "text/plain"}
		atts = append(atts, InboundAttachment{FileKey: key, ResourceType: "file", Kind: "file", Name: key + ".txt"})
	}
	resources := &fakeResources{files: files}
	saver := &fakeAttachmentSaver{}
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Attachments = saver
		o.Resources = resources
	})
	msg := f.msg("")
	msg.MessageType = MessageTypePost
	msg.Attachments = atts
	if err := f.h.HandleMessage(context.Background(), f.rt, msg); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	if len(saver.calls) != maxAttachmentsPerMessage {
		t.Fatalf("saved = %d, want %d", len(saver.calls), maxAttachmentsPerMessage)
	}
	for _, call := range saver.calls {
		if call.LarkFileKey == "" {
			t.Fatalf("a folder or empty key reached the saver: %+v", call)
		}
	}
	calls := f.runner.calls()
	if len(calls) != 1 {
		t.Fatalf("runner calls = %d", len(calls))
	}
	if !strings.Contains(calls[0].Text, "文件夹暂不支持下载") || !strings.Contains(calls[0].Text, "dir") {
		t.Errorf("turn text missing folder note: %q", calls[0].Text)
	}
	if !strings.Contains(calls[0].Text, "单条消息最多保存") {
		t.Errorf("turn text missing cap note: %q", calls[0].Text)
	}
}

func TestHandlerSkipsAttachmentSaveForNoAccessUser(t *testing.T) {
	resources := &fakeResources{files: map[string]fakeDownload{
		"img_1": {data: []byte("png"), name: "p.png", mime: "image/png"},
	}}
	saver := &fakeAttachmentSaver{}
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Attachments = saver
		o.Resources = resources
		o.Access = denyAllAccess{}
	})
	msg := imageMessage(f)
	if err := f.h.HandleMessage(context.Background(), f.rt, msg); err == nil {
		t.Fatal("expected access denial to surface")
	}
	if len(saver.calls) != 0 || len(resources.calls) != 0 {
		t.Fatalf("downloads/saves ran before access check: saver=%d downloads=%d", len(saver.calls), len(resources.calls))
	}
	if got := len(f.runner.calls()); got != 0 {
		t.Fatalf("runner calls = %d", got)
	}
}

// denyAllAccess denies every agent for the ACL-before-attachment test.
type denyAllAccess struct{}

func (denyAllAccess) CanUseAgent(context.Context, string, string) (bool, error) {
	return false, nil
}
func (denyAllAccess) FilterAllowed(context.Context, string, []domain.Agent) ([]domain.Agent, error) {
	return nil, nil
}

func TestHandlerTurnAttachmentsURLAndFields(t *testing.T) {
	got := turnAttachments([]domain.Attachment{{
		ID: "att_x", Name: "a.txt", Kind: "file", MIME: "text/plain", SizeBytes: 3,
		SHA256: "s", Bucket: "b", ObjectKey: "k",
	}}, "https://hub.example.com/")
	if len(got) != 1 || got[0].URL != "https://hub.example.com/api/attachments/att_x/content" || got[0].Bucket != "b" {
		t.Fatalf("turn attachments = %+v", got)
	}
	if turnAttachments(nil, "x") != nil {
		t.Fatal("nil saved must yield nil attachments")
	}
}

var _ = turn.SourceLark

func TestFailureReasonsAreUserSafe(t *testing.T) {
	if got := downloadFailureReason(errors.New("lark resource.download: code=234038 msg=restricted detail=<html>secret</html>")); got != "消息受保密或不可见限制，无法下载" {
		t.Errorf("restricted reason = %q", got)
	}
	if got := downloadFailureReason(errors.New("lark resource.download: code=234043 msg=forward sub-message")); got != "合并转发或卡片内的资源暂不支持下载" {
		t.Errorf("forward reason = %q", got)
	}
	if got := downloadFailureReason(errors.New("dial tcp 10.0.0.1:9000: connect: connection refused")); got != "下载失败，请稍后重试" {
		t.Errorf("generic reason = %q", got)
	}
	if got := saveFailureReason(apperr.Wrap(apperr.CodeInternal, 500, "服务内部错误", errors.New("open /tmp/a2a-attachment-1: no space"))); got != "服务内部错误" {
		t.Errorf("save reason = %q", got)
	}
	if got := saveFailureReason(errors.New("raw pgx error")); got != "保存失败，请稍后重试" {
		t.Errorf("raw save reason = %q", got)
	}
}

func TestHumanSizeHandlesTerabytes(t *testing.T) {
	if got := humanSize(1 << 40); got != "1.0 TB" {
		t.Errorf("humanSize(1TB) = %q", got)
	}
}
