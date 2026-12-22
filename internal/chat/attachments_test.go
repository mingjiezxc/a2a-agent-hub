package chat_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/chat"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// fakeAttachmentService records links and serves canned bytes.
type fakeAttachmentService struct {
	mu        sync.Mutex
	linked    []linkedAttachment
	files     map[string][]byte
	readErr   map[string]error
	attachErr error
	reads     []string
}

type linkedAttachment struct {
	userID         string
	ids            []string
	conversationID string
	messageID      string
}

func (f *fakeAttachmentService) AttachToMessage(_ context.Context, userID string, ids []string, conversationID, messageID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.attachErr != nil {
		return f.attachErr
	}
	f.linked = append(f.linked, linkedAttachment{userID: userID, ids: append([]string(nil), ids...), conversationID: conversationID, messageID: messageID})
	return nil
}

func (f *fakeAttachmentService) Read(_ context.Context, _ string, att domain.Attachment, _ int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, att.ID)
	if err, ok := f.readErr[att.ID]; ok {
		return nil, err
	}
	data, ok := f.files[att.ID]
	if !ok {
		return nil, errors.New("missing fake attachment")
	}
	return append([]byte(nil), data...), nil
}

func attachment(id, name, kind, mime string, size int64) turn.Attachment {
	return turn.Attachment{
		ID: id, Name: name, Kind: kind, MIME: mime, SizeBytes: size,
		SHA256: "sha-" + id, Bucket: "a2a-hub-attachments",
		ObjectKey: "lark/cli_test/" + id + "/" + name,
		URL:       "/api/attachments/" + id + "/content",
	}
}

func TestChatTurnDeliversAttachmentsToAgentAndMessage(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	files := &fakeAttachmentService{files: map[string][]byte{
		"att_1": []byte("hello file"),
		"att_2": []byte("big content skipped"),
	}}
	env := newTestEnvWithOptions(t, agentSrv.url, envOptions{attachments: files, inlineMax: 10, inlineTotal: 20})
	conv := env.createConversation()

	atts := []turn.Attachment{
		attachment("att_1", "note.txt", "file", "text/plain", 10),
		attachment("att_2", "big.bin", "file", "application/octet-stream", 19),
	}
	res, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "see attached", Source: turn.SourceLark, Attachments: atts,
	}, turn.NoopSink{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.State != turn.StateCompleted {
		t.Fatalf("state = %q", res.State)
	}

	// The A2A message carries text, the inline raw part for att_1, and metadata
	// for both attachments (att_2 exceeded the per-file inline limit).
	msg, ok := agentSrv.lastMessage()
	if !ok {
		t.Fatal("agent received no message")
	}
	if len(msg.Parts) != 2 {
		t.Fatalf("agent parts = %d, want text + one inline file", len(msg.Parts))
	}
	if msg.Parts[0].Text() != "see attached" {
		t.Errorf("first part = %q", msg.Parts[0].Text())
	}
	filePart := msg.Parts[1]
	if string(filePart.Raw()) != "hello file" || filePart.Filename != "note.txt" || filePart.MediaType != "text/plain" {
		t.Errorf("file part = raw %q filename %q mime %q", filePart.Raw(), filePart.Filename, filePart.MediaType)
	}
	hub, _ := msg.Metadata["a2a_hub"].(map[string]any)
	list, _ := hub["attachments"].([]any)
	if len(list) != 2 {
		t.Fatalf("a2a_hub.attachments = %+v", hub)
	}
	first, _ := list[0].(map[string]any)
	second, _ := list[1].(map[string]any)
	if first["id"] != "att_1" || first["key"] != "lark/cli_test/att_1/note.txt" || first["url"] != "/api/attachments/att_1/content" {
		t.Errorf("first attachment metadata = %+v", first)
	}
	if second["id"] != "att_2" || second["name"] != "big.bin" {
		t.Errorf("second attachment metadata = %+v", second)
	}

	// The stored user message links both attachments and records them as parts.
	files.mu.Lock()
	linked := append([]linkedAttachment(nil), files.linked...)
	files.mu.Unlock()
	if len(linked) != 1 || len(linked[0].ids) != 2 || linked[0].conversationID != conv.ID || linked[0].messageID == "" {
		t.Fatalf("linked = %+v", linked)
	}
	_, messages, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("GetConversation: %v", err)
	}
	if len(messages) < 2 || messages[0].Role != "user" {
		t.Fatalf("messages = %+v", messages)
	}
	if len(messages[0].Parts) != 2 {
		t.Fatalf("user message parts = %+v", messages[0].Parts)
	}
	part, _ := messages[0].Parts[0].(map[string]any)
	if part["type"] != "attachment" || part["id"] != "att_1" || part["url"] != "/api/attachments/att_1/content" {
		t.Errorf("stored attachment part = %+v", part)
	}
}

func TestChatTurnAttachmentReadFailureStillSendsTurn(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	files := &fakeAttachmentService{
		files:   map[string][]byte{},
		readErr: map[string]error{"att_1": errors.New("object store down")},
	}
	env := newTestEnvWithOptions(t, agentSrv.url, envOptions{attachments: files})
	conv := env.createConversation()
	_, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "see attached", Source: turn.SourceLark,
		Attachments: []turn.Attachment{attachment("att_1", "a.txt", "file", "text/plain", 3)},
	}, turn.NoopSink{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	msg, _ := agentSrv.lastMessage()
	if len(msg.Parts) != 1 || msg.Parts[0].Text() != "see attached" {
		t.Fatalf("agent parts = %+v", msg.Parts)
	}
	hub, _ := msg.Metadata["a2a_hub"].(map[string]any)
	if list, _ := hub["attachments"].([]any); len(list) != 1 {
		t.Fatalf("metadata attachments = %+v", hub)
	}
}

func TestChatTurnAttachLinkFailureStillSucceeds(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	files := &fakeAttachmentService{
		files:     map[string][]byte{"att_1": []byte("abc")},
		attachErr: errors.New("db down"),
	}
	env := newTestEnvWithOptions(t, agentSrv.url, envOptions{attachments: files})
	conv := env.createConversation()
	res, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "hi", Source: turn.SourceWeb,
		Attachments: []turn.Attachment{attachment("att_1", "a.txt", "file", "text/plain", 3)},
	}, turn.NoopSink{})
	if err != nil || res.State != turn.StateCompleted {
		t.Fatalf("Run = %v state=%q", err, res.State)
	}
}

func TestChatTurnWithoutAttachmentsKeepsPlainMessage(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	files := &fakeAttachmentService{files: map[string][]byte{}}
	env := newTestEnvWithOptions(t, agentSrv.url, envOptions{attachments: files})
	conv := env.createConversation()
	if _, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "plain", Source: turn.SourceWeb,
	}, turn.NoopSink{}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(files.linked) != 0 || len(files.reads) != 0 {
		t.Fatalf("attachment service touched for a turn without attachments: linked=%+v reads=%v", files.linked, files.reads)
	}
	msg, _ := agentSrv.lastMessage()
	if len(msg.Parts) != 1 || !strings.HasPrefix(msg.Parts[0].Text(), "plain") {
		t.Fatalf("parts = %+v", msg.Parts)
	}
	if _, has := msg.Metadata["a2a_hub"].(map[string]any)["attachments"]; has {
		t.Fatalf("metadata unexpectedly carries attachments: %+v", msg.Metadata)
	}
}

var _ chat.AttachmentService = (*fakeAttachmentService)(nil)
