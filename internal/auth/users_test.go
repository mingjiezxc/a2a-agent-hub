package auth_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// pickerItem mirrors the admin user picker payload of GET /api/users.
type pickerItem struct {
	ID          string  `json:"id"`
	OpenID      string  `json:"open_id"`
	Name        string  `json:"name"`
	Email       string  `json:"email"`
	AvatarURL   string  `json:"avatar_url"`
	Role        string  `json:"role"`
	Source      string  `json:"source"`
	Status      string  `json:"status"`
	CreatedAt   string  `json:"created_at"`
	LastLoginAt *string `json:"last_login_at"`
}

type pickerResponse struct {
	Items []pickerItem `json:"items"`
}

func decodePicker(t *testing.T, rec *httptest.ResponseRecorder) pickerResponse {
	t.Helper()
	env := testutil.ReadEnvelope(t, rec)
	raw, err := json.Marshal(env.Data)
	if err != nil {
		t.Fatalf("marshal picker data: %v", err)
	}
	var out pickerResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode picker data: %v raw=%s", err, raw)
	}
	return out
}

func seedPickerUser(t *testing.T, sqlDB *sql.DB, name, openID, email, role string) domain.User {
	t.Helper()
	now := domain.Now()
	u := domain.User{
		ID:         domain.NewID("u"),
		LarkOpenID: openID,
		Name:       name,
		Email:      email,
		Role:       role,
		Source:     auth.SourceLarkBot,
		Status:     "active",
		CreatedAt:  now,
	}
	if _, err := sqlDB.ExecContext(context.Background(), `INSERT INTO users
		(id, lark_open_id, name, email, role, source, status, created_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		u.ID, u.LarkOpenID, u.Name, u.Email, u.Role, u.Source, u.Status, domain.MS(now)); err != nil {
		t.Fatalf("seed picker user: %v", err)
	}
	return u
}

// sessionCookies creates a browser session for a seeded user.
func (e *testEnv) sessionCookies(t *testing.T, userID string) []*http.Cookie {
	t.Helper()
	tokens, err := e.svc.CreateSession(context.Background(), userID, httptest.NewRequest(http.MethodGet, "/api/users", nil))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	return []*http.Cookie{{Name: auth.SessionCookieName, Value: tokens.SessionToken}}
}

func TestUsersPickerEndpoint(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	adminCookie, _, adminMe := env.devLogin(t, "alice")
	member := testutil.SeedUser(t, env.db, domain.RoleMember)
	aliceZhang := seedPickerUser(t, env.db, "Alice Zhang", "ou_zhang", "zhang@example.com", domain.RoleMember)
	bobMail := seedPickerUser(t, env.db, "Bob Mail", "ou_target_open", "bob@example.com", domain.RoleAdmin)
	memberCookie := env.sessionCookies(t, member.ID)

	t.Run("anonymous is rejected", func(t *testing.T) {
		rec := env.get(t, "/api/users")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("member is forbidden", func(t *testing.T) {
		rec := env.get(t, "/api/users", memberCookie...)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		if code := testutil.ErrorCode(t, rec); code != apperr.CodeForbidden {
			t.Fatalf("code = %d, want forbidden", code)
		}
	})

	t.Run("admin lists users with picker labels", func(t *testing.T) {
		rec := env.get(t, "/api/users", adminCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		items := decodePicker(t, rec).Items
		byID := make(map[string]pickerItem, len(items))
		for _, item := range items {
			byID[item.ID] = item
		}
		if len(byID) != 4 {
			t.Fatalf("items = %d, want 4 (%+v)", len(byID), byID)
		}
		self, ok := byID[adminMe.User.ID]
		if !ok {
			t.Fatalf("admin missing from items: %+v", byID)
		}
		if self.Role != domain.RoleAdmin || self.Status != "active" || self.OpenID != adminMe.User.OpenID {
			t.Fatalf("admin item = %+v", self)
		}
		if self.CreatedAt == "" || self.LastLoginAt == nil {
			t.Fatalf("admin timestamps = created %q last_login %v", self.CreatedAt, self.LastLoginAt)
		}
		memberItem, ok := byID[member.ID]
		if !ok {
			t.Fatalf("member missing from items: %+v", byID)
		}
		if memberItem.Role != domain.RoleMember || memberItem.Source != domain.SourceDev ||
			memberItem.Status != "active" || memberItem.Name != member.Name {
			t.Fatalf("member item = %+v", memberItem)
		}
		if memberItem.LastLoginAt != nil {
			t.Fatalf("member last_login_at = %v, want null", memberItem.LastLoginAt)
		}
		if item := byID[aliceZhang.ID]; item.OpenID != "ou_zhang" || item.Email != "zhang@example.com" || item.Role != domain.RoleMember {
			t.Fatalf("alice zhang item = %+v", item)
		}
		if item := byID[bobMail.ID]; item.Role != domain.RoleAdmin || item.Source != auth.SourceLarkBot {
			t.Fatalf("bob mail item = %+v", item)
		}
	})

	t.Run("query filters name email and open id", func(t *testing.T) {
		cases := []struct {
			query string
			want  []string
		}{
			{query: "zhaNG", want: []string{aliceZhang.ID}},
			{query: "example.com", want: []string{aliceZhang.ID, bobMail.ID}},
			{query: "OU_TARGET", want: []string{bobMail.ID}},
			{query: "nobody-matches-this", want: nil},
		}
		for _, tc := range cases {
			rec := env.request(t, http.MethodGet, "/api/users?q="+tc.query, nil, []*http.Cookie{adminCookie}, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("q=%s status = %d body=%s", tc.query, rec.Code, rec.Body.String())
			}
			items := decodePicker(t, rec).Items
			got := make(map[string]bool, len(items))
			for _, item := range items {
				got[item.ID] = true
			}
			if len(got) != len(tc.want) {
				t.Fatalf("q=%s items = %v, want %v", tc.query, got, tc.want)
			}
			for _, id := range tc.want {
				if !got[id] {
					t.Fatalf("q=%s items = %v, want %v", tc.query, got, tc.want)
				}
			}
		}
	})

	t.Run("limit is parsed and defaults", func(t *testing.T) {
		cases := []struct {
			target string
			want   int
		}{
			{target: "/api/users?limit=1", want: 1},
			{target: "/api/users?limit=0", want: 4},
			{target: "/api/users?limit=-3", want: 4},
			{target: "/api/users?limit=abc", want: 4},
		}
		for _, tc := range cases {
			rec := env.get(t, tc.target, adminCookie)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d body=%s", tc.target, rec.Code, rec.Body.String())
			}
			if items := decodePicker(t, rec).Items; len(items) != tc.want {
				t.Fatalf("%s items = %d, want %d", tc.target, len(items), tc.want)
			}
		}
	})
}

func TestUsersPickerLimitClamp(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	adminCookie, _, _ := env.devLogin(t, "alice")

	ctx := context.Background()
	tx, err := env.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < 520; i++ {
		now := domain.MS(domain.Now())
		if _, err := tx.ExecContext(ctx, `INSERT INTO users
			(id, lark_open_id, name, email, role, source, status, created_at)
			VALUES (?,?,?,?,?,?,?,?)`,
			fmt.Sprintf("u_bulk_%03d", i), fmt.Sprintf("ou_bulk_%03d", i),
			fmt.Sprintf("Bulk User %03d", i), fmt.Sprintf("bulk%03d@example.com", i),
			domain.RoleMember, auth.SourceLarkBot, "active", now); err != nil {
			t.Fatalf("seed bulk user: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	rec := env.get(t, "/api/users", adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("default status = %d body=%s", rec.Code, rec.Body.String())
	}
	if items := decodePicker(t, rec).Items; len(items) != 200 {
		t.Fatalf("default items = %d, want 200", len(items))
	}

	rec = env.request(t, http.MethodGet, "/api/users?limit=999", nil, []*http.Cookie{adminCookie}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clamped status = %d body=%s", rec.Code, rec.Body.String())
	}
	if items := decodePicker(t, rec).Items; len(items) != 500 {
		t.Fatalf("clamped items = %d, want 500", len(items))
	}
}
