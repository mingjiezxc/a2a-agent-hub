package lark

import (
	"context"
	"testing"
)

func TestServiceDelegatesCardAction(t *testing.T) {
	f := newHandlerFixture(t, nil)
	svc := &Service{handler: f.h}
	resp, err := svc.HandleCardAction(context.Background(), f.rt, CardAction{
		OpenID:  "ou_user_1",
		ChatID:  "oc_p2p_1",
		Action:  CardActionSwitchAgent,
		AgentID: "ag_2",
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "success" {
		t.Fatalf("response = %+v", resp)
	}
	binding, err := f.convs.GetBinding(context.Background(), "la_1", "oc_p2p_1")
	if err != nil || binding.AgentID != "ag_2" {
		t.Fatalf("bind = %+v err=%v", binding, err)
	}
}

func TestServiceWithoutHandlerRejectsCardAction(t *testing.T) {
	svc := &Service{}
	if _, err := svc.HandleCardAction(context.Background(), &AppRuntime{}, CardAction{}); err == nil {
		t.Fatal("a service without a handler must reject card actions")
	}
}
