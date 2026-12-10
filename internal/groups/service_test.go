package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

type testEnv struct {
	svc      *Service
	db       *sql.DB
	admin    domain.User
	member   domain.User
	recorder *recordingAudit
	mux      *http.ServeMux
}

type recordingAudit struct{ events []audit.Event }

func (r *recordingAudit) Record(_ context.Context, e audit.Event) error {
	r.events = append(r.events, e)
	return nil
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	recorder := &recordingAudit{}
	svc := NewService(Deps{DB: sqlDB, Audit: recorder, Config: testutil.NewConfig(t)})
	mux := http.NewServeMux()
	svc.Register(mux)
	return &testEnv{
		svc:      svc,
		db:       sqlDB,
		admin:    testutil.SeedUser(t, sqlDB, domain.RoleAdmin),
		member:   testutil.SeedUser(t, sqlDB, domain.RoleMember),
		recorder: recorder,
		mux:      mux,
	}
}

func (e *testEnv) actor(u domain.User) Actor {
	return Actor{User: u, ActorType: "user", IP: "127.0.0.1", UserAgent: "test", TraceID: "trace-1"}
}

func doJSON(t *testing.T, mux *http.ServeMux, user domain.User, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	h := testutil.WithPrincipal(mux, testutil.Principal(user))
	return testutil.DoJSON(t, h, method, target, body, nil)
}

func decodeEnvelopeData(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	env := testutil.ReadEnvelope(t, rec)
	raw, err := json.Marshal(env.Data)
	if err != nil {
		t.Fatalf("marshal envelope data: %v", err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("decode envelope data: %v body=%s", err, rec.Body.String())
	}
}

func requireInvalid(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an invalid error %q, got nil", want)
	}
	appErr := apperr.From(err)
	if appErr == nil || appErr.Status != http.StatusBadRequest || appErr.Message != want {
		t.Fatalf("error = %v, want 400 %q", err, want)
	}
}

func TestCreateGroupValidation(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	tooMany := make([]string, 501)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("u_bulk_%03d", i)
	}
	cases := []struct {
		name string
		in   Input
		want string
	}{
		{name: "empty name", in: Input{Name: "  "}, want: "用户组名称不能为空"},
		{
			name: "name too long",
			in:   Input{Name: strings.Repeat("组", 65)},
			want: "用户组名称最多 64 个字符",
		},
		{
			name: "description too long",
			in:   Input{Name: "描述超长", Description: strings.Repeat("描", 201)},
			want: "用户组描述最多 200 个字符",
		},
		{
			name: "unknown member",
			in:   Input{Name: "未知成员", MemberIDs: []string{"u_missing"}},
			want: "所选用户不存在或已被删除: u_missing",
		},
		{
			name: "too many members",
			in:   Input{Name: "成员超限", MemberIDs: tooMany},
			want: "一个用户组最多 500 名成员",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.svc.Create(ctx, env.actor(env.admin), tc.in)
			requireInvalid(t, err, tc.want)
		})
	}

	// A trimmed name, description and members are stored and normalized.
	group, err := env.svc.Create(ctx, env.actor(env.admin), Input{
		Name:        "  研发组  ",
		Description: "  负责平台  ",
		IsDefault:   true,
		MemberIDs:   []string{" " + env.member.ID + " ", env.member.ID, ""},
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if group.Name != "研发组" || group.Description != "负责平台" || !group.IsDefault {
		t.Fatalf("created group = %+v", group)
	}
	if group.MemberCount != 1 || len(group.Members) != 1 || group.Members[0].ID != env.member.ID {
		t.Fatalf("created group members = %+v", group.Members)
	}

	// Names are unique case-insensitively.
	_, err = env.svc.Create(ctx, env.actor(env.admin), Input{Name: "研发组"})
	requireConflict(t, err, "已存在同名用户组")

	// The creation is audited with the default flag and member ids.
	event := lastEvent(t, env.recorder, audit.ActionGroupCreate)
	if event.TargetType != "group" || event.TargetID != group.ID || event.ActorUserID != env.admin.ID {
		t.Fatalf("audit target = %s/%s actor=%s", event.TargetType, event.TargetID, event.ActorUserID)
	}
	var detail struct {
		Name        string   `json:"name"`
		IsDefault   bool     `json:"is_default"`
		MemberCount int      `json:"member_count"`
		MemberIDs   []string `json:"member_ids"`
	}
	if err := json.Unmarshal([]byte(event.DetailJSON), &detail); err != nil {
		t.Fatalf("decode audit detail %q: %v", event.DetailJSON, err)
	}
	if detail.Name != "研发组" || !detail.IsDefault || detail.MemberCount != 1 ||
		len(detail.MemberIDs) != 1 || detail.MemberIDs[0] != env.member.ID {
		t.Fatalf("audit detail = %+v", detail)
	}
}

func requireConflict(t *testing.T, err error, want string) {
	t.Helper()
	appErr := apperr.From(err)
	if appErr == nil || appErr.Status != http.StatusConflict || appErr.Message != want {
		t.Fatalf("error = %v, want 409 %q", err, want)
	}
}

func lastEvent(t *testing.T, recorder *recordingAudit, action string) audit.Event {
	t.Helper()
	for i := len(recorder.events) - 1; i >= 0; i-- {
		if recorder.events[i].Action == action {
			return recorder.events[i]
		}
	}
	t.Fatalf("audit action %s missing: %+v", action, recorder.events)
	return audit.Event{}
}

func TestUpdateGroupReplacesMembersOnlyWhenGiven(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	extra := testutil.SeedUser(t, env.db, domain.RoleMember)

	group, err := env.svc.Create(ctx, env.actor(env.admin), Input{
		Name: "运维组", MemberIDs: []string{env.member.ID, extra.ID},
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}

	// nil member_ids keeps the stored members; the other fields still change.
	renamed := "运维组改"
	updated, err := env.svc.Update(ctx, env.actor(env.admin), group.ID, UpdateInput{Name: &renamed})
	if err != nil {
		t.Fatalf("rename group: %v", err)
	}
	if updated.Name != "运维组改" || updated.MemberCount != 2 {
		t.Fatalf("renamed group = %+v, want 2 members kept", updated)
	}
	// A partial update still audits the stored member set instead of null.
	renameEvent := lastEvent(t, env.recorder, audit.ActionGroupUpdate)
	var renameDetail struct {
		MemberIDs   []string `json:"member_ids"`
		MemberCount int      `json:"member_count"`
	}
	if err := json.Unmarshal([]byte(renameEvent.DetailJSON), &renameDetail); err != nil {
		t.Fatalf("decode rename detail %q: %v", renameEvent.DetailJSON, err)
	}
	if renameDetail.MemberCount != 2 || len(renameDetail.MemberIDs) != 2 {
		t.Fatalf("rename audit detail = %+v, want the 2 stored members", renameDetail)
	}

	// An explicit empty list clears the members and the default flag flips.
	empty := []string{}
	off := false
	cleared, err := env.svc.Update(ctx, env.actor(env.admin), group.ID, UpdateInput{
		MemberIDs: &empty, IsDefault: &off,
	})
	if err != nil {
		t.Fatalf("clear members: %v", err)
	}
	if cleared.MemberCount != 0 || len(cleared.Members) != 0 || cleared.IsDefault {
		t.Fatalf("cleared group = %+v", cleared)
	}

	// A new set replaces the old one and the update is audited.
	memberIDs := []string{extra.ID}
	on := true
	replaced, err := env.svc.Update(ctx, env.actor(env.admin), group.ID, UpdateInput{
		MemberIDs: &memberIDs, IsDefault: &on, Description: strPtr("新描述"),
	})
	if err != nil {
		t.Fatalf("replace members: %v", err)
	}
	if replaced.MemberCount != 1 || !replaced.IsDefault || replaced.Description != "新描述" {
		t.Fatalf("replaced group = %+v", replaced)
	}
	event := lastEvent(t, env.recorder, audit.ActionGroupUpdate)
	if event.TargetID != group.ID {
		t.Fatalf("update audit target = %s", event.TargetID)
	}

	// Unknown groups map to 404 through the sentinel.
	_, err = env.svc.Update(ctx, env.actor(env.admin), "grp_missing", UpdateInput{})
	if err != ErrNotFound {
		t.Fatalf("missing group error = %v, want ErrNotFound", err)
	}
}

func strPtr(v string) *string { return &v }

func TestDeleteGroupReturnsAgentsAffectedAndAudits(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	agent := testutil.SeedAgent(t, env.db, "group delete agent")
	group, err := env.svc.Create(ctx, env.actor(env.admin), Input{
		Name: "待删组", MemberIDs: []string{env.member.ID},
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if _, err := env.db.ExecContext(ctx,
		`INSERT INTO agent_group_access_entries (agent_id, group_id, effect, created_at) VALUES (?,?,?,?)`,
		agent.ID, group.ID, domain.AgentAccessAllow, domain.MS(domain.Now())); err != nil {
		t.Fatalf("seed group entry: %v", err)
	}

	affected, err := env.svc.Delete(ctx, env.actor(env.admin), group.ID)
	if err != nil {
		t.Fatalf("delete group: %v", err)
	}
	if affected != 1 {
		t.Fatalf("agents affected = %d, want 1", affected)
	}
	event := lastEvent(t, env.recorder, audit.ActionGroupDelete)
	var detail struct {
		Name        string `json:"name"`
		MemberCount int    `json:"member_count"`
		AgentCount  int    `json:"agent_count"`
	}
	if err := json.Unmarshal([]byte(event.DetailJSON), &detail); err != nil {
		t.Fatalf("decode audit detail %q: %v", event.DetailJSON, err)
	}
	if detail.Name != "待删组" || detail.MemberCount != 1 || detail.AgentCount != 1 {
		t.Fatalf("audit detail = %+v", detail)
	}

	if _, err := env.svc.Delete(ctx, env.actor(env.admin), group.ID); err != ErrNotFound {
		t.Fatalf("second delete error = %v, want ErrNotFound", err)
	}
}

func TestGroupHandlersAuthz(t *testing.T) {
	env := newTestEnv(t)

	// Anonymous callers get 401 from the admin guard.
	rec := testutil.DoJSON(t, env.mux, http.MethodGet, "/api/groups", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d body=%s", rec.Code, rec.Body.String())
	}

	// Members are forbidden on every route.
	for _, tc := range []struct {
		method string
		target string
		body   any
	}{
		{http.MethodGet, "/api/groups", nil},
		{http.MethodPost, "/api/groups", map[string]any{"name": "x"}},
		{http.MethodGet, "/api/groups/grp_x", nil},
		{http.MethodPatch, "/api/groups/grp_x", map[string]any{"name": "y"}},
		{http.MethodDelete, "/api/groups/grp_x", nil},
	} {
		rec := doJSON(t, env.mux, env.member, tc.method, tc.target, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s member status = %d", tc.method, tc.target, rec.Code)
		}
	}

	// Admin CRUD over HTTP.
	rec = doJSON(t, env.mux, env.admin, http.MethodPost, "/api/groups", map[string]any{
		"name": "HTTP 组", "description": "通过接口创建", "is_default": true,
		"member_ids": []string{env.member.ID},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	var created View
	decodeEnvelopeData(t, rec, &created)
	if created.Name != "HTTP 组" || !created.IsDefault || created.MemberCount != 1 {
		t.Fatalf("created view = %+v", created)
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodGet, "/api/groups", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	var list struct {
		Items []View `json:"items"`
	}
	decodeEnvelopeData(t, rec, &list)
	if len(list.Items) != 1 || list.Items[0].ID != created.ID || len(list.Items[0].Members) != 0 {
		t.Fatalf("list items = %+v, want one group without members", list.Items)
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodGet, "/api/groups/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d", rec.Code)
	}
	var detail View
	decodeEnvelopeData(t, rec, &detail)
	if len(detail.Members) != 1 || detail.Members[0].ID != env.member.ID {
		t.Fatalf("detail members = %+v", detail.Members)
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodPatch, "/api/groups/"+created.ID, map[string]any{
		"name": "HTTP 组改", "is_default": false,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d body=%s", rec.Code, rec.Body.String())
	}
	var patched View
	decodeEnvelopeData(t, rec, &patched)
	if patched.Name != "HTTP 组改" || patched.IsDefault || patched.MemberCount != 1 {
		t.Fatalf("patched view = %+v", patched)
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodDelete, "/api/groups/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", rec.Code, rec.Body.String())
	}
	var deleted struct {
		Deleted        bool `json:"deleted"`
		AgentsAffected int  `json:"agents_affected"`
	}
	decodeEnvelopeData(t, rec, &deleted)
	if !deleted.Deleted || deleted.AgentsAffected != 0 {
		t.Fatalf("delete response = %+v", deleted)
	}
	if rec := doJSON(t, env.mux, env.admin, http.MethodGet, "/api/groups/"+created.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted status = %d", rec.Code)
	}
	if rec := doJSON(t, env.mux, env.admin, http.MethodGet, "/api/groups/grp_missing", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get missing status = %d", rec.Code)
	}
}

func TestGroupListCounts(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	agent := testutil.SeedAgent(t, env.db, "group counts agent")
	withMembers, err := env.svc.Create(ctx, env.actor(env.admin), Input{
		Name: "有成员", MemberIDs: []string{env.member.ID, env.admin.ID},
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	empty, err := env.svc.Create(ctx, env.actor(env.admin), Input{Name: "空组"})
	if err != nil {
		t.Fatalf("create empty group: %v", err)
	}
	if _, err := env.db.ExecContext(ctx,
		`INSERT INTO agent_group_access_entries (agent_id, group_id, effect, created_at) VALUES (?,?,?,?)`,
		agent.ID, withMembers.ID, domain.AgentAccessAllow, domain.MS(domain.Now())); err != nil {
		t.Fatalf("seed group entry: %v", err)
	}

	list, err := env.svc.List(ctx)
	if err != nil {
		t.Fatalf("list groups: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("groups = %d, want 2", len(list))
	}
	byID := make(map[string]View, len(list))
	for _, view := range list {
		byID[view.ID] = view
	}
	if got := byID[withMembers.ID]; got.MemberCount != 2 || got.AgentCount != 1 {
		t.Fatalf("counted group = %+v, want 2 members and 1 agent", got)
	}
	if got := byID[empty.ID]; got.MemberCount != 0 || got.AgentCount != 0 {
		t.Fatalf("empty group = %+v", got)
	}
}

func TestGroupNameUniquenessAcrossDialects(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	first, err := env.svc.Create(ctx, env.actor(env.admin), Input{Name: "Dev-Ö"})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	other, err := env.svc.Create(ctx, env.actor(env.admin), Input{Name: "Other"})
	if err != nil {
		t.Fatalf("create other group: %v", err)
	}

	// The Go-level check folds Unicode case, which SQLite's NOCASE would miss.
	_, err = env.svc.Create(ctx, env.actor(env.admin), Input{Name: "dev-ö"})
	requireConflict(t, err, "已存在同名用户组")

	// Renaming onto another group's name is rejected too, including a case variant.
	duplicate := first.Name
	_, err = env.svc.Update(ctx, env.actor(env.admin), other.ID, UpdateInput{Name: &duplicate})
	requireConflict(t, err, "已存在同名用户组")
	variant := "dev-Ö"
	_, err = env.svc.Update(ctx, env.actor(env.admin), other.ID, UpdateInput{Name: &variant})
	requireConflict(t, err, "已存在同名用户组")

	// Renaming a group to its own name is allowed (it is not a duplicate).
	_, err = env.svc.Update(ctx, env.actor(env.admin), first.ID, UpdateInput{Name: &duplicate})
	if err != nil {
		t.Fatalf("self rename: %v", err)
	}
}

func TestGroupViewAlwaysCarriesMembersArray(t *testing.T) {
	env := newTestEnv(t)

	rec := doJSON(t, env.mux, env.admin, http.MethodPost, "/api/groups", map[string]any{
		"name": "空成员组",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"members":[]`) {
		t.Fatalf("create body = %s, want an empty members array", rec.Body.String())
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodGet, "/api/groups", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"members":[]`) {
		t.Fatalf("list body = %s, want an empty members array", rec.Body.String())
	}
}
