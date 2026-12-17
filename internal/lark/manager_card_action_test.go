package lark

import (
	"context"
	"encoding/json"
	"testing"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

type fakeCardActionHandler struct {
	got CardAction
	out *CardActionResponse
	err error
}

func (f *fakeCardActionHandler) HandleMessage(context.Context, *AppRuntime, InboundMessage) error {
	return nil
}

func (f *fakeCardActionHandler) HandleCardAction(_ context.Context, _ *AppRuntime, action CardAction) (*CardActionResponse, error) {
	f.got = action
	return f.out, f.err
}

func TestManagerDispatchesCardAction(t *testing.T) {
	handler := &fakeCardActionHandler{out: &CardActionResponse{
		ToastType: "success",
		Toast:     "已切换",
		CardJSON:  `{"schema":"2.0"}`,
	}}
	m := &Manager{
		log:     testLogger(),
		handler: handler,
		bots: map[string]*bot{"la_1": {
			app: domain.LarkApp{ID: "la_1", AppID: "cli_1"},
		}},
	}
	ev := &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{
			Header: &larkevent.EventHeader{AppID: "cli_1"},
		},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_1"},
			Context:  &larkcallback.Context{OpenChatID: "oc_1"},
			Action: &larkcallback.CallBackAction{Value: map[string]any{
				"action":   CardActionSwitchAgent,
				"agent_id": "ag_2",
			}},
		},
	}
	resp, err := m.dispatchCardAction(context.Background(), "la_1", ev)
	if err != nil {
		t.Fatalf("dispatchCardAction: %v", err)
	}
	if handler.got.OpenID != "ou_1" || handler.got.ChatID != "oc_1" ||
		handler.got.Action != CardActionSwitchAgent || handler.got.AgentID != "ag_2" {
		t.Fatalf("action = %+v", handler.got)
	}
	if resp == nil || resp.Toast == nil || resp.Toast.Type != "success" || resp.Toast.Content != "已切换" {
		t.Fatalf("toast = %+v", resp)
	}
	if resp.Card == nil || resp.Card.Type != "raw" {
		t.Fatalf("card = %+v", resp.Card)
	}
	if raw, ok := resp.Card.Data.(json.RawMessage); !ok || len(raw) == 0 {
		t.Fatalf("card data = %#v", resp.Card.Data)
	}
}

func TestManagerRejectsCardActionForAnotherApp(t *testing.T) {
	m := &Manager{
		log:     testLogger(),
		handler: &fakeCardActionHandler{},
		bots: map[string]*bot{"la_1": {
			app: domain.LarkApp{ID: "la_1", AppID: "cli_1"},
		}},
	}
	ev := &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{
			Header: &larkevent.EventHeader{AppID: "cli_other"},
		},
		Event: &larkcallback.CardActionTriggerRequest{},
	}
	if _, err := m.dispatchCardAction(context.Background(), "la_1", ev); err == nil {
		t.Fatal("app mismatch must be rejected")
	}
}

func TestManagerExtractsFormCallbackFields(t *testing.T) {
	handler := &fakeCardActionHandler{out: &CardActionResponse{Toast: "ok"}}
	m := &Manager{
		log:     testLogger(),
		handler: handler,
		bots: map[string]*bot{"la_1": {
			app: domain.LarkApp{ID: "la_1", AppID: "cli_1"},
		}},
	}
	ev := &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{
			Header: &larkevent.EventHeader{AppID: "cli_1"},
		},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_1"},
			Context: &larkcallback.Context{
				OpenChatID:    "oc_1",
				OpenMessageID: "om_card_1",
			},
			Action: &larkcallback.CallBackAction{
				Tag:  "button",
				Name: hitlCardActionSubmit,
				FormValue: map[string]any{
					"t0": "approve",
				},
			},
		},
	}
	if _, err := m.dispatchCardAction(context.Background(), "la_1", ev); err != nil {
		t.Fatalf("dispatchCardAction: %v", err)
	}
	got := handler.got
	if got.MessageID != "om_card_1" || got.Tag != "button" || got.Name != hitlCardActionSubmit {
		t.Fatalf("action = %+v", got)
	}
	if got.FormValue["t0"] != "approve" {
		t.Fatalf("form value = %+v", got.FormValue)
	}
}
