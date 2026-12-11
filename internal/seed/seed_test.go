package seed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const testBase = "http://agentgateway-proxy.agentgateway-system.svc.cluster.local:9001"

func writeKeys(t *testing.T, dir string, keys map[string]string) {
	t.Helper()
	for name, token := range keys {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(token+"\n"), 0o600); err != nil {
			t.Fatalf("write key %s: %v", name, err)
		}
	}
}

func testManifest(names ...string) Manifest {
	specs := make([]AgentSpec, 0, len(names))
	for _, name := range names {
		specs = append(specs, AgentSpec{Name: name})
	}
	return Manifest{BaseURL: testBase, DefaultAgent: names[0], Agents: specs}
}

func testKeys(names ...string) map[string]string {
	keys := make(map[string]string, len(names))
	for _, name := range names {
		keys[name] = "key-" + name
	}
	return keys
}

// fakeAgents is an in-memory AgentStore. Auth reads back the plaintext token the
// fake stored on create/update, mirroring the real service's decrypt path.
type fakeAgents struct {
	mu     sync.Mutex
	rows   map[string]domain.Agent
	tokens map[string]string
	next   int
	writes int
}

func newFakeAgents() *fakeAgents {
	return &fakeAgents{rows: map[string]domain.Agent{}, tokens: map[string]string{}}
}

func (f *fakeAgents) List(context.Context) ([]domain.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Agent, 0, len(f.rows))
	for _, a := range f.rows {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *fakeAgents) Create(_ context.Context, _ agents.Actor, in agents.CreateInput) (*domain.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.rows {
		if a.URL == in.URL {
			return nil, apperr.Conflict("该地址的 Agent 已存在")
		}
	}
	f.next++
	f.writes++
	a := domain.Agent{
		ID: fmt.Sprintf("ag_%02d", f.next), Name: in.Name, Description: in.Description,
		URL: in.URL, Status: domain.AgentStatusOnline,
		AuthType: in.Auth.Type, AuthSecretEnc: "v1:" + in.Auth.Token,
	}
	f.rows[a.ID] = a
	f.tokens[a.ID] = in.Auth.Token
	cp := a
	return &cp, nil
}

func (f *fakeAgents) Update(_ context.Context, _ agents.Actor, id string, in agents.UpdateInput) (*domain.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.rows[id]
	if !ok {
		return nil, fmt.Errorf("agent %s not found", id)
	}
	if in.Name != nil {
		a.Name = *in.Name
	}
	if in.Description != nil {
		a.Description = *in.Description
	}
	if in.Auth != nil {
		a.AuthType = in.Auth.Type
		a.AuthSecretEnc = "v1:" + in.Auth.Token
		f.tokens[id] = in.Auth.Token
	}
	a.Status = domain.AgentStatusOnline
	f.rows[id] = a
	f.writes++
	cp := a
	return &cp, nil
}

func (f *fakeAgents) Auth(_ context.Context, a *domain.Agent) (a2a.Auth, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	token, ok := f.tokens[a.ID]
	if !ok {
		return a2a.Auth{}, fmt.Errorf("no token for %s", a.ID)
	}
	return a2a.Auth{Type: a.AuthType, Token: token}, nil
}

type fakeLark struct {
	apps    map[string]domain.LarkApp
	updates int
}

func newFakeLark(appID string) *fakeLark {
	return &fakeLark{apps: map[string]domain.LarkApp{
		appID: {
			ID: "la_1", Name: "A2A Agent Hub", AppID: appID,
			Mode: "ws", Brand: "feishu", UseForLogin: true, Enabled: true,
			Status: domain.LarkAppStatusInactive,
		},
	}}
}

func (f *fakeLark) GetByAppID(_ context.Context, appID string) (domain.LarkApp, error) {
	app, ok := f.apps[appID]
	if !ok {
		return domain.LarkApp{}, db.ErrLarkAppNotFound
	}
	return app, nil
}

func (f *fakeLark) Update(_ context.Context, app domain.LarkApp) (domain.LarkApp, error) {
	f.apps[app.AppID] = app
	f.updates++
	return app, nil
}

func newDeps(appID string) (Deps, *fakeAgents, *fakeLark) {
	a := newFakeAgents()
	l := newFakeLark(appID)
	return Deps{
		Agents: a, Lark: l,
		Actor: agents.Actor{ActorType: "system", UserAgent: "seed-agents"},
	}, a, l
}

func TestDecodeManifestAppliesDefaults(t *testing.T) {
	raw := `{"base_url":"` + testBase + `/","default_agent":"sre-investigator",
		"agents":[{"name":"sre-investigator"},{"name":"sre-logs","title":"SRE 日志","description":"查日志"},
		{"name":"custom","url":"http://custom.local:9999/a2a/"}]}`
	m, err := decodeManifest(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if m.BaseURL != testBase {
		t.Fatalf("base_url = %q, want trailing slash trimmed", m.BaseURL)
	}
	if got := m.Agents[0].Title; got != "sre-investigator" {
		t.Fatalf("title default = %q", got)
	}
	if got, want := m.URL(m.Agents[0]), testBase+"/agents/kagent/sre-investigator"; got != want {
		t.Fatalf("derived url = %q, want %q", got, want)
	}
	if got := m.URL(m.Agents[2]); got != "http://custom.local:9999/a2a" {
		t.Fatalf("explicit url = %q", got)
	}
}

func TestDecodeManifestRejectsBadInput(t *testing.T) {
	cases := map[string]string{
		"unknown field":     `{"base_url":"http://x","agents":[{"name":"a","typo":1}]}`,
		"no agents":         `{"base_url":"http://x","agents":[]}`,
		"empty name":        `{"base_url":"http://x","agents":[{"name":" "}]}`,
		"duplicate":         `{"base_url":"http://x","agents":[{"name":"a"},{"name":"a"}]}`,
		"no base and url":   `{"agents":[{"name":"a"}]}`,
		"relative base url": `{"base_url":"/v1","agents":[{"name":"a"}]}`,
	}
	for name, raw := range cases {
		if _, err := decodeManifest(strings.NewReader(raw)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestLoadKeys(t *testing.T) {
	dir := t.TempDir()
	writeKeys(t, dir, map[string]string{"a": "token-a"})
	keys, err := LoadKeys(dir, []string{"a"})
	if err != nil {
		t.Fatalf("load keys: %v", err)
	}
	if keys["a"] != "token-a" {
		t.Fatalf("token = %q", keys["a"])
	}
	if _, err := LoadKeys(dir, []string{"a", "b"}); err == nil || !strings.Contains(err.Error(), "b") {
		t.Fatalf("missing key must name the agent, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "empty"), []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKeys(dir, []string{"empty"}); err == nil {
		t.Fatal("empty key file must fail")
	}
}

func TestRunCreatesAgentsAndBindsApp(t *testing.T) {
	deps, store, lark := newDeps("cli_test")
	opts := Options{Manifest: testManifest("sre-investigator", "sre-logs"), Keys: testKeys("sre-investigator", "sre-logs"), AppID: "cli_test"}

	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Created != 2 || res.Updated != 0 || res.Unchanged != 0 {
		t.Fatalf("counts = %+v", res)
	}
	if len(res.Bound) != 2 || !res.BindingChanged {
		t.Fatalf("binding = %+v", res)
	}
	app := lark.apps["cli_test"]
	if !app.Enabled {
		t.Fatal("app must be enabled after binding")
	}
	if got := parseAgentIDs(app.AgentIDsJSON); len(got) != 2 {
		t.Fatalf("app bindings = %v", got)
	}
	if app.DefaultAgentID != res.Bound[0] {
		t.Fatalf("default agent = %q, want first bound %q", app.DefaultAgentID, res.Bound[0])
	}
	for _, row := range store.rows {
		if row.AuthType != a2a.AuthBearer {
			t.Fatalf("agent %s auth = %q", row.ID, row.AuthType)
		}
	}
}

func TestRunIsIdempotent(t *testing.T) {
	deps, store, lark := newDeps("cli_test")
	opts := Options{Manifest: testManifest("a", "b"), Keys: testKeys("a", "b"), AppID: "cli_test"}
	if _, err := Run(context.Background(), deps, opts); err != nil {
		t.Fatalf("first run: %v", err)
	}
	firstWrites, firstUpdates := store.writes, lark.updates

	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if res.Created != 0 || res.Updated != 0 || res.Unchanged != 2 {
		t.Fatalf("second run counts = %+v", res)
	}
	if res.BindingChanged {
		t.Fatal("binding must not change on an unchanged re-run")
	}
	if store.writes != firstWrites || lark.updates != firstUpdates {
		t.Fatalf("re-run wrote again: store.writes %d -> %d, lark.updates %d -> %d",
			firstWrites, store.writes, firstUpdates, lark.updates)
	}
}

func TestRunRotatesKey(t *testing.T) {
	deps, _, _ := newDeps("cli_test")
	opts := Options{Manifest: testManifest("a"), Keys: testKeys("a"), AppID: "cli_test"}
	if _, err := Run(context.Background(), deps, opts); err != nil {
		t.Fatalf("first run: %v", err)
	}
	opts.Keys = map[string]string{"a": "rotated"}
	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if res.Updated != 1 || res.Created != 0 {
		t.Fatalf("counts = %+v", res)
	}
	if got := res.Agents[0].Action; got != actionUpdated {
		t.Fatalf("action = %q", got)
	}
}

func TestRunPreservesManualBindingsAndDropsDeadOnes(t *testing.T) {
	deps, store, lark := newDeps("cli_test")
	// A manually registered agent that the manifest does not mention, plus a
	// binding whose agent row no longer exists.
	manual, err := store.Create(context.Background(), deps.Actor, agents.CreateInput{
		Name: "manual", URL: testBase + "/agents/somewhere/manual",
		Auth: &agents.AuthInput{Type: a2a.AuthNone},
	})
	if err != nil {
		t.Fatalf("seed manual agent: %v", err)
	}
	app := lark.apps["cli_test"]
	app.AgentIDsJSON = mustJSON([]string{manual.ID, "ag_deleted"})
	app.DefaultAgentID = manual.ID
	lark.apps["cli_test"] = app

	// No manifest default: an operator's existing default must survive.
	m := testManifest("a")
	m.DefaultAgent = ""
	opts := Options{Manifest: m, Keys: testKeys("a"), AppID: "cli_test"}
	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	bound := parseAgentIDs(lark.apps["cli_test"].AgentIDsJSON)
	if len(bound) != 2 {
		t.Fatalf("bindings = %v (want manual + seeded)", bound)
	}
	if bound[0] != manual.ID {
		t.Fatalf("manual binding must be kept, got %v", bound)
	}
	for _, id := range bound {
		if id == "ag_deleted" {
			t.Fatal("a binding to a missing agent must be dropped")
		}
	}
	// The manual default is still bound, so it survives as the default.
	if got := lark.apps["cli_test"].DefaultAgentID; got != manual.ID {
		t.Fatalf("default agent = %q, want kept manual default %q", got, manual.ID)
	}
	if res.DefaultAgentID != manual.ID {
		t.Fatalf("result default = %q", res.DefaultAgentID)
	}
}

func TestRunFallsBackWhenDefaultAgentUnknown(t *testing.T) {
	deps, _, lark := newDeps("cli_test")
	m := testManifest("a", "b")
	m.DefaultAgent = "does-not-exist"
	opts := Options{Manifest: m, Keys: testKeys("a", "b"), AppID: "cli_test"}
	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.DefaultAgentID != res.Bound[0] {
		t.Fatalf("default must fall back to the first bound agent, got %q", res.DefaultAgentID)
	}
	if lark.apps["cli_test"].DefaultAgentID != res.Bound[0] {
		t.Fatal("fallback default must be persisted")
	}
}

func TestRunMissingApp(t *testing.T) {
	deps, _, _ := newDeps("cli_test")
	opts := Options{Manifest: testManifest("a"), Keys: testKeys("a"), AppID: "cli_other"}
	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("missing app must only warn by default: %v", err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "cli_other") {
		t.Fatalf("warnings = %v", res.Warnings)
	}
	opts.RequireApp = true
	if _, err := Run(context.Background(), deps, opts); !errors.Is(err, ErrAppNotFound) {
		t.Fatalf("RequireApp error = %v", err)
	}
}

func TestRunWithoutAppSkipsBinding(t *testing.T) {
	deps, _, lark := newDeps("cli_test")
	opts := Options{Manifest: testManifest("a"), Keys: testKeys("a")}
	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if lark.updates != 0 || len(res.Bound) != 0 {
		t.Fatal("no app id must not touch bindings")
	}
}

func TestRunMissingKeyWritesNothing(t *testing.T) {
	deps, store, _ := newDeps("cli_test")
	// The manifest lists two agents, only one key is provided: the run must fail
	// before creating the first row.
	opts := Options{Manifest: testManifest("a", "b"), Keys: testKeys("a"), AppID: "cli_test"}
	if _, err := Run(context.Background(), deps, opts); err == nil || !strings.Contains(err.Error(), "b") {
		t.Fatalf("expected a missing-key error naming b, got %v", err)
	}
	if len(store.rows) != 0 || store.writes != 0 {
		t.Fatalf("a failed run must not write: rows=%d writes=%d", len(store.rows), store.writes)
	}
}

func TestRunDryRunWritesNothing(t *testing.T) {
	deps, store, lark := newDeps("cli_test")
	opts := Options{Manifest: testManifest("a", "b"), Keys: testKeys("a", "b"), AppID: "cli_test", DryRun: true}
	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Created != 2 {
		t.Fatalf("dry run must report the intents, got %+v", res)
	}
	if res.Agents[0].Action != actionWouldCreate {
		t.Fatalf("action = %q", res.Agents[0].Action)
	}
	if len(store.rows) != 0 || store.writes != 0 || lark.updates != 0 {
		t.Fatal("dry run must not write")
	}
}

func TestResultJSONNeverCarriesTokens(t *testing.T) {
	deps, _, _ := newDeps("cli_test")
	opts := Options{Manifest: testManifest("a"), Keys: map[string]string{"a": "super-secret-token"}, AppID: "cli_test"}
	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), "super-secret-token") {
		t.Fatal("the summary leaked a bearer token")
	}
}

func TestRunRejectsDuplicateResolvedURL(t *testing.T) {
	// The second spec's explicit URL equals the first spec's derived URL: the
	// manifest must be rejected before the first write (otherwise the run dies
	// halfway on the agents.url unique index).
	raw := `{"base_url":"` + testBase + `","agents":[{"name":"a"},{"name":"b","url":"` + testBase + `/agents/kagent/a"}]}`
	if _, err := decodeManifest(strings.NewReader(raw)); err == nil || !strings.Contains(err.Error(), "same url") {
		t.Fatalf("duplicate resolved url must be rejected, got %v", err)
	}
}

func TestRunResolvesDefaultBySpecNameWhenTitleDiffers(t *testing.T) {
	deps, _, lark := newDeps("cli_test")
	m := Manifest{
		BaseURL:      testBase,
		DefaultAgent: "sre-investigator", // kagent spec name
		Agents: []AgentSpec{
			{Name: "sre-investigator", Title: "SRE 调查员"},
			{Name: "sre-logs", Title: "SRE 日志"},
		},
	}
	opts := Options{Manifest: m, Keys: testKeys("sre-investigator", "sre-logs"), AppID: "cli_test"}
	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	app := lark.apps["cli_test"]
	if app.DefaultAgentID != res.Bound[0] {
		t.Fatalf("default must be the titled sre-investigator agent, got %q (bound %v)", app.DefaultAgentID, res.Bound)
	}
	if got := res.Agents[0].Action; got != actionCreated {
		t.Fatalf("first action = %q", got)
	}
}

func TestRunBindingOrderFollowsManifest(t *testing.T) {
	deps, store, lark := newDeps("cli_test")
	opts := Options{Manifest: testManifest("zeta", "alpha", "mike"), Keys: testKeys("zeta", "alpha", "mike"), AppID: "cli_test"}
	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	// The fake assigns ag_01.. in creation order, which follows the manifest.
	var want []string
	for _, name := range []string{"zeta", "alpha", "mike"} {
		for id, a := range store.rows {
			if a.Name == name {
				want = append(want, id)
			}
		}
	}
	if len(res.Bound) != 3 {
		t.Fatalf("bound = %v", res.Bound)
	}
	got := parseAgentIDs(lark.apps["cli_test"].AgentIDsJSON)
	if strings.Join(got, ",") != strings.Join(res.Bound, ",") {
		t.Fatalf("stored binding %v != result %v", got, res.Bound)
	}
	// Deterministic: the same run twice must not reorder the binding.
	if _, err := Run(context.Background(), deps, opts); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if again := parseAgentIDs(lark.apps["cli_test"].AgentIDsJSON); strings.Join(again, ",") != strings.Join(got, ",") {
		t.Fatalf("binding order changed on a re-run: %v -> %v", got, again)
	}
}

func TestRunKeepsDisabledAppDisabled(t *testing.T) {
	deps, _, lark := newDeps("cli_test")
	app := lark.apps["cli_test"]
	app.Enabled = false // an operator stopped the bot on purpose
	lark.apps["cli_test"] = app

	opts := Options{Manifest: testManifest("a"), Keys: testKeys("a"), AppID: "cli_test"}
	if _, err := Run(context.Background(), deps, opts); err != nil {
		t.Fatalf("run: %v", err)
	}
	if lark.apps["cli_test"].Enabled {
		t.Fatal("a seed re-run must not re-enable an app the operator disabled")
	}
	if len(parseAgentIDs(lark.apps["cli_test"].AgentIDsJSON)) != 1 {
		t.Fatal("the binding itself must still be written")
	}
}

func TestRunWarnsWhenDefaultAgentUnknown(t *testing.T) {
	deps, _, _ := newDeps("cli_test")
	m := testManifest("a", "b")
	m.DefaultAgent = "nope"
	res, err := Run(context.Background(), deps, Options{Manifest: m, Keys: testKeys("a", "b"), AppID: "cli_test"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	found := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "nope") {
			found = true
		}
	}
	if !found {
		t.Fatalf("an unresolvable default must warn, got %v", res.Warnings)
	}
}

func TestManifestHasAgent(t *testing.T) {
	m := Manifest{BaseURL: testBase, Agents: []AgentSpec{{Name: "sre-logs", Title: "SRE 日志"}}}
	if err := m.normalize(); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	for _, ref := range []string{"sre-logs", "SRE 日志", " sre-logs "} {
		if !m.HasAgent(ref) {
			t.Errorf("HasAgent(%q) = false", ref)
		}
	}
	for _, ref := range []string{"", "missing"} {
		if m.HasAgent(ref) {
			t.Errorf("HasAgent(%q) = true", ref)
		}
	}
}

func TestRunResolvesDefaultByDisplayTitle(t *testing.T) {
	deps, _, lark := newDeps("cli_test")
	m := Manifest{
		BaseURL:      testBase,
		DefaultAgent: "SRE 日志", // display title, what -default-agent validation accepts
		Agents: []AgentSpec{
			{Name: "sre-investigator", Title: "SRE 调查员"},
			{Name: "sre-logs", Title: "SRE 日志"},
		},
	}
	if !m.HasAgent("SRE 日志") {
		t.Fatal("manifest must accept the title")
	}
	res, err := Run(context.Background(), deps, Options{Manifest: m, Keys: testKeys("sre-investigator", "sre-logs"), AppID: "cli_test"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.DefaultAgentID != res.Bound[1] {
		t.Fatalf("default must be the titled sre-logs agent, got %q (bound %v)", res.DefaultAgentID, res.Bound)
	}
	if res.DefaultAgentID != lark.apps["cli_test"].DefaultAgentID {
		t.Fatal("default must be persisted")
	}
}

func TestRunTitleDefaultDoesNotWarnAndBeatsManualAgent(t *testing.T) {
	deps, store, lark := newDeps("cli_test")
	// A hand-added agent whose display name equals the title used below: it must
	// not win the title lookup.
	manual, err := store.Create(context.Background(), deps.Actor, agents.CreateInput{
		Name: "SRE 日志", URL: testBase + "/agents/elsewhere/logs",
		Auth: &agents.AuthInput{Type: a2a.AuthNone},
	})
	if err != nil {
		t.Fatalf("seed manual agent: %v", err)
	}
	app := lark.apps["cli_test"]
	app.AgentIDsJSON = mustJSON([]string{manual.ID})
	lark.apps["cli_test"] = app

	m := Manifest{
		BaseURL:      testBase,
		DefaultAgent: "SRE 日志",
		Agents: []AgentSpec{
			{Name: "sre-investigator", Title: "SRE 调查员"},
			{Name: "sre-logs", Title: "SRE 日志"},
		},
	}
	res, err := Run(context.Background(), deps, Options{Manifest: m, Keys: testKeys("sre-investigator", "sre-logs"), AppID: "cli_test"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.DefaultAgentID == manual.ID {
		t.Fatal("a manual agent with the same display name must not win the title lookup")
	}
	if res.DefaultAgentID != res.Bound[len(res.Bound)-1] {
		// manifest order puts sre-logs second among the seeded pair
		t.Fatalf("default = %q, bound = %v", res.DefaultAgentID, res.Bound)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("a resolved title must not warn, got %v", res.Warnings)
	}
}
