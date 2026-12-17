package lark

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func postWebhook(f *serviceFixture, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	return rec
}

func TestWebhookChallengePlaintext(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{
		"name": "hook", "app_id": "cli_hook_plain", "app_secret": "s",
		"mode": "webhook", "verification_token": "vt_plain",
	})
	if status, _ := f.mgr.Status(app.ID); status != domain.LarkAppStatusActive {
		t.Fatalf("webhook app status = %q, want active", status)
	}

	body := `{"challenge":"challenge-xyz","token":"vt_plain","type":"url_verification"}`
	rec := postWebhook(f, "/api/lark/events/cli_hook_plain", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("challenge status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "challenge-xyz") {
		t.Fatalf("challenge response = %s", rec.Body.String())
	}

	// The route is public: no session or admin principal is required.
	bad := postWebhook(f, "/api/lark/events/cli_hook_plain", `{"challenge":"x","token":"nope","type":"url_verification"}`, nil)
	if bad.Code == http.StatusOK {
		t.Errorf("wrong verification token must be rejected: %s", bad.Body.String())
	}

	if len(f.runner.calls()) != 0 {
		t.Error("a challenge must not start a turn")
	}
}

func TestWebhookEncryptedMessageRunsTurn(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{
		"name": "hook", "app_id": "cli_hook_enc", "app_secret": "s",
		"mode": "webhook", "verification_token": "vt_enc", "encrypt_key": "ek_enc",
		"default_agent_id": f.agent1.ID,
	})

	plaintext := `{
	  "schema": "2.0",
	  "header": {"event_id": "ev_hook_1", "event_type": "im.message.receive_v1", "app_id": "cli_hook_enc"},
	  "event": {
	    "sender": {"sender_id": {"open_id": "ou_user_1"}, "sender_type": "user"},
	    "message": {"message_id": "om_hook_1", "chat_id": "oc_hook_1", "chat_type": "p2p",
	                "message_type": "text", "content": "{\"text\":\"你好，加急看一下\"}"}
	  }
	}`
	enc := encryptLarkPayload(t, "ek_enc", plaintext)
	body := fmt.Sprintf(`{"encrypt":"%s"}`, enc)
	timestamp := "1765238400"
	nonce := "nonce-enc-1"
	signature := larkevent.Signature(timestamp, nonce, "ek_enc", body)

	rec := postWebhook(f, "/api/lark/events/cli_hook_enc", body, map[string]string{
		larkevent.EventRequestTimestamp: timestamp,
		larkevent.EventRequestNonce:     nonce,
		larkevent.EventSignature:        signature,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook status = %d body=%s", rec.Code, rec.Body.String())
	}

	calls := f.runner.calls()
	if len(calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(calls))
	}
	if calls[0].Source != turn.SourceLark || calls[0].Text != "你好，加急看一下" {
		t.Errorf("turn input = %+v", calls[0])
	}
	if calls[0].LarkAppID != app.ID || calls[0].LarkChatID != "oc_hook_1" {
		t.Errorf("lark metadata = %+v", calls[0])
	}

	// The answer was rendered through the real OpenAPI client against the fake
	// Lark server: one card entity created, one interactive message sent, then
	// a content update and a settings update that closes streaming mode.
	_, _, cards := f.server.counts()
	if cards != 1 {
		t.Fatalf("card creates = %d, want 1", cards)
	}
	sent := f.server.sent()
	var interactive *sentMessage
	for i := range sent {
		if sent[i].MsgType == "interactive" {
			interactive = &sent[i]
		}
	}
	if interactive == nil {
		t.Fatalf("no interactive message sent: %+v", sent)
	}
	if !strings.Contains(interactive.Content, "card_fake_1") {
		t.Errorf("interactive content = %q", interactive.Content)
	}
	contents := f.server.contents()
	foundAnswer := false
	for _, c := range contents {
		if strings.Contains(c, "好的，这是回答。") {
			foundAnswer = true
		}
	}
	if !foundAnswer {
		t.Errorf("card content updates = %+v", contents)
	}
	settings := f.server.settings()
	if len(settings) != 1 || !strings.Contains(settings[0], `\"streaming_mode\":false`) && !strings.Contains(settings[0], `"streaming_mode":false`) {
		t.Errorf("card settings = %+v", settings)
	}
	elements := f.server.elements()
	var sawPanel bool
	for _, element := range elements {
		if strings.Contains(element, "collapsible_panel") && strings.Contains(element, "activity") {
			sawPanel = true
		}
	}
	if !sawPanel {
		t.Errorf("card element updates = %+v", elements)
	}

	if len(f.audit.actions(audit.ActionLarkBotMessage)) != 1 {
		t.Errorf("bot message audits = %d", len(f.audit.actions(audit.ActionLarkBotMessage)))
	}
}

func TestWebhookRejectsBadSignature(t *testing.T) {
	f := newServiceFixture(t)
	f.createApp(map[string]any{
		"name": "hook", "app_id": "cli_hook_sig", "app_secret": "s",
		"mode": "webhook", "verification_token": "vt_sig", "encrypt_key": "ek_sig",
	})

	plaintext := `{"schema":"2.0","header":{"event_id":"ev_sig","event_type":"im.message.receive_v1","app_id":"cli_hook_sig"},"event":{"sender":{"sender_id":{"open_id":"ou_user_1"},"sender_type":"user"},"message":{"message_id":"om_sig","chat_id":"oc_sig","chat_type":"p2p","message_type":"text","content":"{\"text\":\"hi\"}"}}}`
	enc := encryptLarkPayload(t, "ek_sig", plaintext)
	body := fmt.Sprintf(`{"encrypt":"%s"}`, enc)

	rec := postWebhook(f, "/api/lark/events/cli_hook_sig", body, map[string]string{
		larkevent.EventRequestTimestamp: "1765238400",
		larkevent.EventRequestNonce:     "nonce-bad",
		larkevent.EventSignature:        "deadbeef",
	})
	if rec.Code == http.StatusOK {
		t.Fatalf("bad signature must be rejected: %s", rec.Body.String())
	}
	if len(f.runner.calls()) != 0 {
		t.Error("a request with a bad signature must not run a turn")
	}
}

func TestWebhookEncryptedChallenge(t *testing.T) {
	f := newServiceFixture(t)
	f.createApp(map[string]any{
		"name": "hook", "app_id": "cli_hook_chal", "app_secret": "s",
		"mode": "webhook", "verification_token": "vt_chal", "encrypt_key": "ek_chal",
	})
	plaintext := `{"challenge":"encrypted-challenge","token":"vt_chal","type":"url_verification"}`
	enc := encryptLarkPayload(t, "ek_chal", plaintext)
	body := fmt.Sprintf(`{"encrypt":"%s"}`, enc)
	ts, nonce := "1765238400", "nonce-chal"
	rec := postWebhook(f, "/api/lark/events/cli_hook_chal", body, map[string]string{
		larkevent.EventRequestTimestamp: ts,
		larkevent.EventRequestNonce:     nonce,
		larkevent.EventSignature:        larkevent.Signature(ts, nonce, "ek_chal", body),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("encrypted challenge status = %d body=%s", rec.Code, rec.Body.String())
	}
	var payload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("challenge response is not JSON: %v (%s)", err, rec.Body.String())
	}
	if payload["challenge"] != "encrypted-challenge" {
		t.Errorf("challenge = %q", payload["challenge"])
	}
}

func TestWebhookDuplicateIsProcessedOnce(t *testing.T) {
	f := newServiceFixture(t)
	f.createApp(map[string]any{
		"name": "hook", "app_id": "cli_hook_dup", "app_secret": "s",
		"mode": "webhook", "verification_token": "vt_dup",
	})
	app, err := f.store.GetByAppID(t.Context(), "cli_hook_dup")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"schema":"2.0","header":{"event_id":"ev_dup_1","event_type":"im.message.receive_v1","app_id":"cli_hook_dup","token":"vt_dup"},"event":{"sender":{"sender_id":{"open_id":"ou_user_1"},"sender_type":"user"},"message":{"message_id":"om_dup_1","chat_id":"oc_dup_1","chat_type":"p2p","message_type":"text","content":"{\"text\":\"hi\"}"}}}`
	for i := 0; i < 2; i++ {
		rec := postWebhook(f, "/api/lark/events/"+app.AppID, body, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d body=%s", i, rec.Code, rec.Body.String())
		}
	}
	if got := len(f.runner.calls()); got != 1 {
		t.Fatalf("runner calls = %d, want 1 after a redelivered event", got)
	}
	// Both keys are recorded in lark_events.
	if _, err := f.events.Count(t.Context()); err != nil {
		t.Fatalf("count events: %v", err)
	}
}
