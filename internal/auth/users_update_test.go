package auth_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func userUpdateMeta() auth.UserUpdateMeta {
	return auth.UserUpdateMeta{ActorType: "user", IP: "127.0.0.1", UserAgent: "test", TraceID: "trace-1"}
}

func userStrPtr(v string) *string { return &v }

// sessionPair returns the session and CSRF cookies for one user, so unsafe
// requests pass the double-submit CSRF middleware.
func (e *testEnv) sessionPair(t *testing.T, userID string) (*http.Cookie, *http.Cookie) {
	t.Helper()
	tokens, err := e.svc.CreateSession(context.Background(), userID,
		httptest.NewRequest(http.MethodGet, "/api/users", nil))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	return &http.Cookie{Name: auth.SessionCookieName, Value: tokens.SessionToken},
		&http.Cookie{Name: auth.CSRFCookieName, Value: tokens.CSRFToken}
}

func (e *testEnv) patchJSON(t *testing.T, target string, body any, session, csrf *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return e.request(t, http.MethodPatch, target, body,
		[]*http.Cookie{session, csrf}, map[string]string{"X-CSRF-Token": csrf.Value})
}

func requireUserInvalid(t *testing.T, err error, want string) {
	t.Helper()
	appErr := apperr.From(err)
	if appErr == nil || appErr.Status != http.StatusBadRequest || appErr.Message != want {
		t.Fatalf("error = %v, want 400 %q", err, want)
	}
}

func decodeUserBrief(t *testing.T, rec *httptest.ResponseRecorder) domain.UserBrief {
	t.Helper()
	envelope := testutil.ReadEnvelope(t, rec)
	raw, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("marshal envelope data: %v", err)
	}
	var brief domain.UserBrief
	if err := json.Unmarshal(raw, &brief); err != nil {
		t.Fatalf("decode user brief: %v body=%s", err, rec.Body.String())
	}
	return brief
}

func TestUpdateUserRole(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	ctx := context.Background()
	admin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	member := testutil.SeedUser(t, env.db, domain.RoleMember)

	promoted, err := env.svc.UpdateUser(ctx, admin, member.ID,
		auth.UpdateUserInput{Role: userStrPtr(domain.RoleAdmin)}, userUpdateMeta())
	if err != nil {
		t.Fatalf("promote: %v", err)
	}
	if promoted.ID != member.ID || promoted.Role != domain.RoleAdmin {
		t.Fatalf("promoted brief = %+v", promoted)
	}
	stored, err := db.GetUserByID(ctx, env.db, member.ID)
	if err != nil {
		t.Fatalf("read user: %v", err)
	}
	if stored.Role != domain.RoleAdmin {
		t.Fatalf("stored role = %q, want admin", stored.Role)
	}

	rows := listAuditRows(t, env.db, audit.ActionUserRoleUpdate)
	if len(rows) != 1 {
		t.Fatalf("role audit rows = %d, want 1", len(rows))
	}
	if rows[0].TargetID != member.ID || rows[0].TargetType != "user" {
		t.Fatalf("audit target = %s/%s", rows[0].TargetType, rows[0].TargetID)
	}
	var detail struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := json.Unmarshal([]byte(rows[0].DetailJSON), &detail); err != nil {
		t.Fatalf("decode detail %q: %v", rows[0].DetailJSON, err)
	}
	if detail.From != domain.RoleMember || detail.To != domain.RoleAdmin {
		t.Fatalf("audit detail = %+v", detail)
	}

	// Demoting back works and adds a second audit row.
	demoted, err := env.svc.UpdateUser(ctx, admin, member.ID,
		auth.UpdateUserInput{Role: userStrPtr(domain.RoleMember)}, userUpdateMeta())
	if err != nil {
		t.Fatalf("demote: %v", err)
	}
	if demoted.Role != domain.RoleMember {
		t.Fatalf("demoted role = %q", demoted.Role)
	}
	if got := countAudit(t, env.db, audit.ActionUserRoleUpdate, "success"); got != 2 {
		t.Fatalf("role audit rows = %d, want 2", got)
	}

	// A no-op request returns the current brief without an audit row.
	if _, err := env.svc.UpdateUser(ctx, admin, member.ID,
		auth.UpdateUserInput{Role: userStrPtr(domain.RoleMember)}, userUpdateMeta()); err != nil {
		t.Fatalf("no-op update: %v", err)
	}
	if got := countAudit(t, env.db, audit.ActionUserRoleUpdate, "success"); got != 2 {
		t.Fatalf("no-op added an audit row: %d", got)
	}
}

func TestUpdateUserRejectsVirtualServiceIdentity(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	ctx := context.Background()
	admin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	now := domain.Now()
	serviceID := domain.NewID("u")
	if _, err := env.db.ExecContext(ctx, `INSERT INTO users
		(id, lark_open_id, name, role, source, status, created_at)
		VALUES (?,?,?,?,?,?,?)`,
		serviceID, "virtual:vt_test", "Ops Webhook", domain.RoleMember,
		domain.UserSourceVirtual, "active", domain.MS(now)); err != nil {
		t.Fatalf("insert service identity: %v", err)
	}

	_, err := env.svc.UpdateUser(ctx, admin, serviceID,
		auth.UpdateUserInput{Role: userStrPtr(domain.RoleAdmin)}, userUpdateMeta())
	if appErr := apperr.From(err); appErr == nil || appErr.Status != http.StatusNotFound {
		t.Fatalf("update service identity error = %v, want 404", err)
	}
	stored, err := db.GetUserByID(ctx, env.db, serviceID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Role != domain.RoleMember || !stored.IsServiceIdentity() {
		t.Fatalf("service identity changed: %+v", stored)
	}
}

func TestUpdateUserValidation(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	ctx := context.Background()
	admin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	member := testutil.SeedUser(t, env.db, domain.RoleMember)

	for _, tc := range []struct {
		name string
		in   auth.UpdateUserInput
		want string
	}{
		{name: "no fields", in: auth.UpdateUserInput{}, want: "没有需要更新的字段"},
		{
			name: "invalid role",
			in:   auth.UpdateUserInput{Role: userStrPtr("owner")},
			want: "角色必须为 admin 或 member",
		},
		{
			name: "invalid status",
			in:   auth.UpdateUserInput{Status: userStrPtr("paused")},
			want: "状态必须为 active 或 disabled",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.svc.UpdateUser(ctx, admin, member.ID, tc.in, userUpdateMeta())
			requireUserInvalid(t, err, tc.want)
		})
	}

	_, err := env.svc.UpdateUser(ctx, admin, "u_missing",
		auth.UpdateUserInput{Role: userStrPtr(domain.RoleMember)}, userUpdateMeta())
	if err == nil {
		t.Fatal("missing user update must fail")
	}
	if appErr := apperr.From(err); appErr == nil || appErr.Status != http.StatusNotFound {
		t.Fatalf("missing user error = %v, want 404", err)
	}
}

func TestUpdateUserRejectsSelfDemotionAndDisable(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	ctx := context.Background()
	admin := testutil.SeedUser(t, env.db, domain.RoleAdmin)

	_, err := env.svc.UpdateUser(ctx, admin, admin.ID,
		auth.UpdateUserInput{Role: userStrPtr(domain.RoleMember)}, userUpdateMeta())
	requireUserInvalid(t, err, "不能取消自己的管理员权限或禁用自己")

	_, err = env.svc.UpdateUser(ctx, admin, admin.ID,
		auth.UpdateUserInput{Status: userStrPtr("disabled")}, userUpdateMeta())
	requireUserInvalid(t, err, "不能取消自己的管理员权限或禁用自己")

	// Keeping your own role and status is not a change and stays allowed.
	if _, err := env.svc.UpdateUser(ctx, admin, admin.ID,
		auth.UpdateUserInput{Role: userStrPtr(domain.RoleAdmin), Status: userStrPtr("active")},
		userUpdateMeta()); err != nil {
		t.Fatalf("self no-op update: %v", err)
	}
}

func TestUpdateUserKeepsLastActiveAdmin(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	ctx := context.Background()
	lastAdmin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	disabledAdmin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	if _, err := env.db.ExecContext(ctx,
		`UPDATE users SET status = 'disabled' WHERE id = ?`, disabledAdmin.ID); err != nil {
		t.Fatalf("disable second admin: %v", err)
	}

	// A non-active admin may not demote the only active one.
	_, err := env.svc.UpdateUser(ctx, disabledAdmin, lastAdmin.ID,
		auth.UpdateUserInput{Role: userStrPtr(domain.RoleMember)}, userUpdateMeta())
	requireUserInvalid(t, err, "至少保留一名启用状态的管理员")
	_, err = env.svc.UpdateUser(ctx, disabledAdmin, lastAdmin.ID,
		auth.UpdateUserInput{Status: userStrPtr("disabled")}, userUpdateMeta())
	requireUserInvalid(t, err, "至少保留一名启用状态的管理员")

	// With a second active admin the demotion is allowed.
	second := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	if _, err := env.svc.UpdateUser(ctx, second, lastAdmin.ID,
		auth.UpdateUserInput{Role: userStrPtr(domain.RoleMember)}, userUpdateMeta()); err != nil {
		t.Fatalf("demote with another active admin: %v", err)
	}
}

func TestUpdateUserDisableRevokesSessions(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	ctx := context.Background()
	admin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	target := testutil.SeedUser(t, env.db, domain.RoleMember)
	session, _ := env.sessionPair(t, target.ID)

	if rec := env.get(t, "/api/me", session); rec.Code != http.StatusOK {
		t.Fatalf("target /api/me before disable = %d", rec.Code)
	}
	if _, err := env.svc.UpdateUser(ctx, admin, target.ID,
		auth.UpdateUserInput{Status: userStrPtr("disabled")}, userUpdateMeta()); err != nil {
		t.Fatalf("disable user: %v", err)
	}
	if rec := env.get(t, "/api/me", session); rec.Code != http.StatusUnauthorized {
		t.Fatalf("target /api/me after disable = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := countAudit(t, env.db, audit.ActionUserStatusUpdate, "success"); got != 1 {
		t.Fatalf("status audit rows = %d, want 1", got)
	}
}

func TestUpdateUserHandler(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	_, _, adminMe := env.devLogin(t, "admin owner")
	target := testutil.SeedUser(t, env.db, domain.RoleMember)
	memberSession, memberCSRF := env.sessionPair(t, target.ID)

	t.Run("anonymous is rejected", func(t *testing.T) {
		rec := env.request(t, http.MethodPatch, "/api/users/"+target.ID,
			map[string]any{"role": "admin"}, nil, nil)
		if rec.Code < http.StatusBadRequest {
			t.Fatalf("anonymous status = %d, want a rejection", rec.Code)
		}
	})

	t.Run("member is forbidden", func(t *testing.T) {
		rec := env.patchJSON(t, "/api/users/"+target.ID,
			map[string]any{"role": "admin"}, memberSession, memberCSRF)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("member status = %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("admin updates the role", func(t *testing.T) {
		session, csrf := env.sessionPair(t, adminMe.User.ID)
		rec := env.patchJSON(t, "/api/users/"+target.ID,
			map[string]any{"role": "admin"}, session, csrf)
		if rec.Code != http.StatusOK {
			t.Fatalf("admin status = %d body=%s", rec.Code, rec.Body.String())
		}
		brief := decodeUserBrief(t, rec)
		if brief.ID != target.ID || brief.Role != domain.RoleAdmin {
			t.Fatalf("updated brief = %+v", brief)
		}
	})

	t.Run("validation errors surface through the handler", func(t *testing.T) {
		session, csrf := env.sessionPair(t, adminMe.User.ID)
		rec := env.patchJSON(t, "/api/users/"+target.ID, map[string]any{"role": "owner"}, session, csrf)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid role status = %d body=%s", rec.Code, rec.Body.String())
		}
		if got := testutil.ReadEnvelope(t, rec).Message; got != "角色必须为 admin 或 member" {
			t.Fatalf("invalid role message = %q", got)
		}
		rec = env.patchJSON(t, "/api/users/"+target.ID, map[string]any{}, session, csrf)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("empty body status = %d body=%s", rec.Code, rec.Body.String())
		}
		rec = env.patchJSON(t, "/api/users/u_missing", map[string]any{"role": "member"}, session, csrf)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("missing user status = %d body=%s", rec.Code, rec.Body.String())
		}
	})
}
