package db_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// TestLarkSessionStore exercises the session-management SQL against PostgreSQL
// (the lark package tests cover the same flows with fakes).
func TestLarkSessionStore(t *testing.T) {
	if strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")) == "" {
		t.Skip("TEST_DATABASE_URL not set; PostgreSQL integration test only")
	}
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	user := testutil.SeedUser(t, sqlDB, "member")
	agent1 := testutil.SeedAgent(t, sqlDB, "Agent One")
	agent2 := testutil.SeedAgent(t, sqlDB, "Agent Two")

	const appID = "la_test"
	now := domain.Now()
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO lark_apps
		(id, name, app_id, app_secret_enc, created_at, updated_at)
		VALUES (?,?,?,?,?,?)`, appID, "Test App", "cli_test", "enc", domain.MS(now), domain.MS(now)); err != nil {
		t.Fatalf("seed lark app: %v", err)
	}

	const chatID = "oc_chat_1"
	repo := db.NewLarkBindingRepo(sqlDB)
	newConv := func(id, aID, title, state string, ago time.Duration, chat string) domain.Conversation {
		return domain.Conversation{
			ID: id, UserID: user.ID, AgentID: aID, Title: title,
			Source: domain.SourceLark, LarkAppID: appID, LarkChatID: chat,
			State: state, CreatedAt: now.Add(-ago), UpdatedAt: now.Add(-ago),
		}
	}
	convs := []domain.Conversation{
		newConv("cv_a", agent1.ID, "old active", "active", 3*time.Hour, chatID),
		newConv("cv_b", agent1.ID, "new active", "active", time.Hour, chatID),
		newConv("cv_c", agent2.ID, "other agent", "active", 2*time.Hour, chatID),
		newConv("cv_archived", agent1.ID, "archived", "archived", 4*time.Hour, chatID),
		newConv("cv_other_chat", agent1.ID, "other chat", "active", 30*time.Minute, "oc_chat_2"),
	}
	for _, c := range convs {
		if err := repo.CreateConversation(ctx, c); err != nil {
			t.Fatalf("create conversation %s: %v", c.ID, err)
		}
	}

	// List: newest first, scoped to chat+agent, archived included.
	list, err := repo.ListRecentConversations(ctx, appID, chatID, agent1.ID, 10)
	if err != nil {
		t.Fatalf("ListRecentConversations: %v", err)
	}
	ids := make([]string, 0, len(list))
	for _, c := range list {
		ids = append(ids, c.ID)
	}
	if strings.Join(ids, ",") != "cv_b,cv_a,cv_archived" {
		t.Fatalf("list = %v, want cv_b,cv_a,cv_archived", ids)
	}
	limited, err := repo.ListRecentConversations(ctx, appID, chatID, agent1.ID, 2)
	if err != nil {
		t.Fatalf("ListRecentConversations limit: %v", err)
	}
	if len(limited) != 2 || limited[0].ID != "cv_b" || limited[1].ID != "cv_a" {
		t.Fatalf("limited list = %+v", limited)
	}

	// Archive all active sessions of the chat, across agents.
	n, err := repo.ArchiveActiveConversations(ctx, appID, chatID, "")
	if err != nil {
		t.Fatalf("ArchiveActiveConversations: %v", err)
	}
	if n != 3 {
		t.Fatalf("archived rows = %d, want 3 (cv_a, cv_b, cv_c)", n)
	}
	if n2, err := repo.ArchiveActiveConversations(ctx, appID, chatID, ""); err != nil || n2 != 0 {
		t.Fatalf("second archive = %d, %v; want 0", n2, err)
	}
	if _, err := repo.ActiveConversation(ctx, appID, chatID, agent1.ID); err == nil {
		t.Fatal("expected no active conversation after /new")
	}

	// Activate an archived session: it becomes the single active one for the
	// agent and its siblings stay archived.
	ok, err := repo.ActivateConversationInChat(ctx, appID, chatID, agent1.ID, "cv_a")
	if err != nil || !ok {
		t.Fatalf("ActivateConversationInChat = %v, %v", ok, err)
	}
	active, err := repo.ActiveConversation(ctx, appID, chatID, agent1.ID)
	if err != nil || active.ID != "cv_a" {
		t.Fatalf("active = %+v, err=%v; want cv_a", active, err)
	}
	if active.UpdatedAt.Before(now) {
		t.Errorf("activation must bump updated_at: %v", active.UpdatedAt)
	}
	// The freshly activated session must sort first even though archived
	// siblings were updated in the same millisecond.
	list, err = repo.ListRecentConversations(ctx, appID, chatID, agent1.ID, 10)
	if err != nil {
		t.Fatalf("ListRecentConversations after switch: %v", err)
	}
	if len(list) == 0 || list[0].ID != "cv_a" {
		t.Fatalf("list after switch = %+v, want cv_a first", list)
	}

	// Mismatched agent and missing targets are rejected without changing state.
	if ok, err := repo.ActivateConversationInChat(ctx, appID, chatID, agent2.ID, "cv_a"); err != nil || ok {
		t.Fatalf("wrong-agent activate = %v, %v; want false", ok, err)
	}
	if ok, err := repo.ActivateConversationInChat(ctx, appID, chatID, agent1.ID, "cv_missing"); err != nil || ok {
		t.Fatalf("missing activate = %v, %v; want false", ok, err)
	}
	active, err = repo.ActiveConversation(ctx, appID, chatID, agent1.ID)
	if err != nil || active.ID != "cv_a" {
		t.Fatalf("rejected switches changed state: %+v, err=%v", active, err)
	}

	// Other agents' sessions remain independently switchable.
	if ok, err := repo.ActivateConversationInChat(ctx, appID, chatID, agent2.ID, "cv_c"); err != nil || !ok {
		t.Fatalf("activate other agent = %v, %v", ok, err)
	}
	otherActive, err := repo.ActiveConversation(ctx, appID, chatID, agent2.ID)
	if err != nil || otherActive.ID != "cv_c" {
		t.Fatalf("other agent active = %+v, err=%v", otherActive, err)
	}
}
