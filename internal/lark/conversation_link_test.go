package lark

import (
	"context"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

func TestConversationWebLinkUsesConversationIDParam(t *testing.T) {
	const convID = "cv_01a28306766d7e59a4eb4a22baa4264c"
	f := newHandlerFixture(t, nil)
	if got := f.h.cardConversationURL(convID); got != "https://hub.example.com/?c="+convID {
		t.Fatalf("cardConversationURL = %q", got)
	}
	f.convs.convs = []domain.Conversation{{
		ID: convID, UserID: "u_ou_user_1", AgentID: "ag_1", Source: domain.SourceLark,
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", ContextID: "ctx_old", State: "active",
	}}
	ctx := context.Background()
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("继续聊")); err != nil {
		t.Fatal(err)
	}
	creates := f.card.callsOf("create")
	if len(creates) == 0 {
		t.Fatal("turn card was not created")
	}
	raw := creates[0].Content
	want := `"default_url":"https://hub.example.com/?c=` + convID + `"`
	if !strings.Contains(raw, want) {
		t.Errorf("card open_url missing conversation id: want %s in %s", want, raw)
	}
	if strings.Contains(raw, "?conversation=") {
		t.Errorf("card must not use the old conversation query param: %s", raw)
	}
}
