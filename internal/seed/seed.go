// Package seed registers A2A agents and binds them to a Lark app.
//
// A fresh installation has no administrator session (the first admin only
// appears after a Lark OAuth login) and the Lark bot refuses to start for an
// app without bound agents, so the console cannot be used to bootstrap the
// directory. This package is driven by cmd/seed-agents as a one-shot job: it
// registers every agent of a manifest, then points the bot at them.
//
// Every step is idempotent: re-running after kagent grows adds the new agents
// and keeps the existing rows, their ACLs and any manually added bindings.
package seed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// agentsPath is the kagent A2A path shape behind the agentgateway listener:
// <base>/agents/kagent/<name>. A spec may override it with an explicit URL.
const agentsPath = "/agents/kagent/"

// AgentSpec is one agent of the manifest.
type AgentSpec struct {
	// Name is the kagent agent name: it builds the A2A URL and names the key
	// file in the keys directory.
	Name string `json:"name"`
	// Title is the console/bot display name. Defaults to Name.
	Title string `json:"title,omitempty"`
	// Description is stored as-is; the agent card description fills it in when
	// empty.
	Description string `json:"description,omitempty"`
	// URL overrides the derived URL (an agent that is not behind kagent).
	URL string `json:"url,omitempty"`
}

// Manifest is the JSON document that describes what to register.
type Manifest struct {
	// BaseURL is the agentgateway A2A listener, for example
	// http://agentgateway-proxy.agentgateway-system.svc.cluster.local:9001.
	BaseURL string `json:"base_url"`
	// DefaultAgent is the spec Name that handles new bot chats. Falls back to
	// the first agent when empty or unknown.
	DefaultAgent string      `json:"default_agent,omitempty"`
	Agents       []AgentSpec `json:"agents"`
}

// LoadManifest reads and validates the manifest file.
func LoadManifest(path string) (Manifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("open manifest: %w", err)
	}
	defer f.Close()
	return decodeManifest(f)
}

func decodeManifest(r io.Reader) (Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("parse manifest: %w", err)
	}
	if err := m.normalize(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// normalize trims input, applies defaults and rejects unusable manifests.
func (m *Manifest) normalize() error {
	m.BaseURL = strings.TrimRight(strings.TrimSpace(m.BaseURL), "/")
	m.DefaultAgent = strings.TrimSpace(m.DefaultAgent)
	if m.BaseURL != "" {
		u, err := url.Parse(m.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("manifest base_url must be an absolute http(s) URL, got %q", m.BaseURL)
		}
	}
	if len(m.Agents) == 0 {
		return errors.New("manifest has no agents")
	}
	seen := make(map[string]struct{}, len(m.Agents))
	// Two specs that resolve to the same URL would collide on the agents.url
	// unique index halfway through a run; reject the manifest up front.
	seenURL := make(map[string]string, len(m.Agents))
	agents := m.Agents[:0]
	for _, spec := range m.Agents {
		spec.Name = strings.TrimSpace(spec.Name)
		spec.Title = strings.TrimSpace(spec.Title)
		spec.Description = strings.TrimSpace(spec.Description)
		spec.URL = strings.TrimRight(strings.TrimSpace(spec.URL), "/")
		if spec.Name == "" {
			return errors.New("manifest agent has an empty name")
		}
		if _, dup := seen[spec.Name]; dup {
			return fmt.Errorf("manifest agent %q is declared twice", spec.Name)
		}
		seen[spec.Name] = struct{}{}
		if spec.URL == "" && m.BaseURL == "" {
			return fmt.Errorf("manifest agent %q needs base_url or its own url", spec.Name)
		}
		if spec.URL != "" {
			u, err := url.Parse(spec.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("manifest agent %q url must be absolute, got %q", spec.Name, spec.URL)
			}
		}
		if spec.Title == "" {
			spec.Title = spec.Name
		}
		target := spec.URL
		if target == "" {
			target = m.BaseURL + agentsPath + spec.Name
		}
		if other, dup := seenURL[target]; dup {
			return fmt.Errorf("manifest agents %q and %q resolve to the same url %q", other, spec.Name, target)
		}
		seenURL[target] = spec.Name
		agents = append(agents, spec)
	}
	m.Agents = agents
	return nil
}

// HasAgent reports whether ref names a spec (by kagent name or display title).
func (m Manifest) HasAgent(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	for _, spec := range m.Agents {
		if spec.Name == ref || spec.Title == ref {
			return true
		}
	}
	return false
}

// URL returns the A2A endpoint of one spec.
func (m Manifest) URL(spec AgentSpec) string {
	if spec.URL != "" {
		return spec.URL
	}
	return m.BaseURL + agentsPath + spec.Name
}

// LoadKeys reads one bearer token per agent from dir: the file name is the
// kagent agent name and the content is the token.
func LoadKeys(dir string, names []string) (map[string]string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("keys directory is required")
	}
	keys := make(map[string]string, len(names))
	var missing []string
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				missing = append(missing, name)
				continue
			}
			return nil, fmt.Errorf("read key for %q: %w", name, err)
		}
		token := strings.TrimSpace(string(raw))
		if token == "" {
			return nil, fmt.Errorf("key file for %q is empty", name)
		}
		keys[name] = token
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing key file(s) in %s: %s", dir, strings.Join(missing, ", "))
	}
	return keys, nil
}

// AgentStore is the slice of agents.Service the seed needs.
type AgentStore interface {
	List(ctx context.Context) ([]domain.Agent, error)
	Create(ctx context.Context, actor agents.Actor, in agents.CreateInput) (*domain.Agent, error)
	Update(ctx context.Context, actor agents.Actor, id string, in agents.UpdateInput) (*domain.Agent, error)
	Auth(ctx context.Context, a *domain.Agent) (a2a.Auth, error)
}

// LarkStore is the slice of db.LarkAppRepo the seed needs.
type LarkStore interface {
	GetByAppID(ctx context.Context, appID string) (domain.LarkApp, error)
	Update(ctx context.Context, app domain.LarkApp) (domain.LarkApp, error)
}

// Options are the run inputs.
type Options struct {
	Manifest Manifest
	Keys     map[string]string
	// AppID binds the agents to this Lark app. Empty skips binding.
	AppID string
	// DefaultAgent overrides Manifest.DefaultAgent when set.
	DefaultAgent string
	// RequireApp fails the run when AppID is set but the app row is missing.
	RequireApp bool
	// Refresh re-resolves agent cards even when nothing else changed.
	Refresh bool
	// DryRun reports the actions without writing.
	DryRun bool
}

// Deps are the run collaborators.
type Deps struct {
	Agents AgentStore
	Lark   LarkStore
	Actor  agents.Actor
	Logger *slog.Logger
}

// AgentResult is the per-agent outcome of a run.
type AgentResult struct {
	Name   string `json:"name"`
	ID     string `json:"id"`
	URL    string `json:"url"`
	Status string `json:"status"`
	Action string `json:"action"` // created | updated | unchanged | would-create | would-update
}

// Result is the run summary. It never carries credentials.
type Result struct {
	Created        int           `json:"created"`
	Updated        int           `json:"updated"`
	Unchanged      int           `json:"unchanged"`
	Agents         []AgentResult `json:"agents"`
	Bound          []string      `json:"bound,omitempty"`
	DefaultAgentID string        `json:"default_agent_id,omitempty"`
	BindingChanged bool          `json:"binding_changed"`
	Warnings       []string      `json:"warnings,omitempty"`
}

// ErrAppNotFound reports that the binding target app is not in the database.
var ErrAppNotFound = errors.New("seed: Lark app not found")

// Run applies the manifest. It stops at the first write error so a failed job
// is never mistaken for a complete one.
func Run(ctx context.Context, deps Deps, opts Options) (Result, error) {
	if deps.Agents == nil {
		return Result{}, errors.New("seed: agent store is required")
	}
	manifest := opts.Manifest
	if err := manifest.normalize(); err != nil {
		return Result{}, err
	}
	if len(opts.Keys) == 0 {
		return Result{}, errors.New("seed: no keys loaded")
	}
	log := deps.Logger
	if log == nil {
		log = slog.Default()
	}
	opts.Manifest = manifest

	res := Result{Agents: make([]AgentResult, 0, len(manifest.Agents))}
	existing, err := deps.Agents.List(ctx)
	if err != nil {
		return res, fmt.Errorf("list agents: %w", err)
	}
	byURL := make(map[string]domain.Agent, len(existing))
	byID := make(map[string]domain.Agent, len(existing))
	for _, a := range existing {
		byURL[a.URL] = a
		byID[a.ID] = a
	}

	// Resolve every token before the first write: a manifest with one missing
	// key must not leave a half-registered directory behind.
	tokens := make(map[string]string, len(manifest.Agents))
	for _, spec := range manifest.Agents {
		token, ok := opts.Keys[spec.Name]
		if !ok || strings.TrimSpace(token) == "" {
			return res, fmt.Errorf("seed: no bearer key for agent %q", spec.Name)
		}
		tokens[spec.Name] = strings.TrimSpace(token)
	}

	// registered keeps the manifest order; it is what the bot binds to.
	registered := make([]AgentResult, 0, len(manifest.Agents))
	for _, spec := range manifest.Agents {
		token := tokens[spec.Name]
		target := manifest.URL(spec)
		if cur, found := byURL[target]; found {
			action, out, err := updateAgent(ctx, deps, opts, cur, spec, token)
			if err != nil {
				return res, err
			}
			byID[out.ID] = out
			res.add(action)
			registered = append(registered, AgentResult{
				Name: spec.Name, ID: out.ID, URL: out.URL, Status: out.Status, Action: action,
			})
			continue
		}
		created, action, err := createAgent(ctx, deps, opts, spec, token, target)
		if err != nil {
			return res, err
		}
		byID[created.ID] = *created
		res.add(action)
		registered = append(registered, AgentResult{
			Name: spec.Name, ID: created.ID, URL: created.URL, Status: created.Status, Action: action,
		})
	}

	res.Agents = registered
	if opts.AppID == "" {
		res.Warnings = append(res.Warnings, "no app id: agent binding skipped")
		return res, nil
	}
	if opts.DryRun {
		// Nothing was written, so there are no real agent ids to bind.
		res.Warnings = append(res.Warnings, "dry run: agent binding not evaluated")
		return res, nil
	}
	bind, err := bindAgents(ctx, deps, opts, byID, registered)
	if err != nil {
		if errors.Is(err, ErrAppNotFound) && !opts.RequireApp {
			res.Warnings = append(res.Warnings, "Lark app "+opts.AppID+" not found: binding skipped")
			return res, nil
		}
		return res, err
	}
	res.Bound = bind.ids
	res.DefaultAgentID = bind.defaultAgentID
	res.BindingChanged = bind.changed
	if bind.defaultFellBack {
		want := opts.DefaultAgent
		if strings.TrimSpace(want) == "" {
			want = manifest.DefaultAgent
		}
		res.Warnings = append(res.Warnings, fmt.Sprintf("default agent %q did not match a manifest agent; kept %q", want, bind.defaultAgentID))
	}
	if bind.changed {
		log.Info("bound agents to lark app", "app_id", opts.AppID, "agents", len(bind.ids), "default_agent_id", bind.defaultAgentID)
	}
	return res, nil
}

const (
	actionCreated     = "created"
	actionUpdated     = "updated"
	actionUnchanged   = "unchanged"
	actionWouldCreate = "would-create"
	actionWouldUpdate = "would-update"
)

// add counts intents: a dry run reports the same numbers, the actions say the
// write did not happen.
func (r *Result) add(action string) {
	switch action {
	case actionCreated, actionWouldCreate:
		r.Created++
	case actionUpdated, actionWouldUpdate:
		r.Updated++
	default:
		r.Unchanged++
	}
}

func createAgent(ctx context.Context, deps Deps, opts Options, spec AgentSpec, token, target string) (*domain.Agent, string, error) {
	if opts.DryRun {
		return &domain.Agent{ID: "(dry-run)", Name: spec.Title, URL: target, Status: "unknown"}, actionWouldCreate, nil
	}
	created, err := deps.Agents.Create(ctx, deps.Actor, agents.CreateInput{
		Name:        spec.Title,
		Description: spec.Description,
		URL:         target,
		Auth:        &agents.AuthInput{Type: a2a.AuthBearer, Token: token},
	})
	if err != nil {
		return nil, "", fmt.Errorf("create agent %q: %w", spec.Name, err)
	}
	return created, actionCreated, nil
}

// updateAgent converges an existing row: it only writes what differs, so a
// re-run of an unchanged manifest writes nothing (re-resolving the card is
// opt-in through Options.Refresh).
func updateAgent(ctx context.Context, deps Deps, opts Options, cur domain.Agent, spec AgentSpec, token string) (string, domain.Agent, error) {
	in := agents.UpdateInput{}
	changed := false

	if spec.Title != "" && spec.Title != cur.Name {
		v := spec.Title
		in.Name = &v
		changed = true
	}
	if spec.Description != "" && spec.Description != cur.Description {
		v := spec.Description
		in.Description = &v
		changed = true
	}
	plain, err := deps.Agents.Auth(ctx, &cur)
	if err != nil {
		return "", cur, fmt.Errorf("decrypt auth of agent %q: %w", spec.Name, err)
	}
	if plain.Type != a2a.AuthBearer || plain.Token != token {
		in.Auth = &agents.AuthInput{Type: a2a.AuthBearer, Token: token}
		changed = true
	}
	if opts.Refresh {
		u := cur.URL
		in.URL = &u
		changed = true
	}
	if !changed {
		return actionUnchanged, cur, nil
	}
	if opts.DryRun {
		return actionWouldUpdate, cur, nil
	}
	updated, err := deps.Agents.Update(ctx, deps.Actor, cur.ID, in)
	if err != nil {
		return "", cur, fmt.Errorf("update agent %q: %w", spec.Name, err)
	}
	return actionUpdated, *updated, nil
}

type binding struct {
	ids             []string
	defaultAgentID  string
	changed         bool
	defaultFellBack bool
}

// bindAgents unions the manifest agents with bindings an operator already made
// by hand in the console, drops bindings whose agent row is gone, and keeps a
// usable default agent.
//
// ordered is the manifest order (kagent name + id), so the stored binding list
// is deterministic: a map range would shuffle it on every run.
func bindAgents(ctx context.Context, deps Deps, opts Options, byID map[string]domain.Agent, ordered []AgentResult) (binding, error) {
	if deps.Lark == nil {
		return binding{}, errors.New("seed: lark store is required to bind agents")
	}
	app, err := deps.Lark.GetByAppID(ctx, opts.AppID)
	if err != nil {
		if errors.Is(err, db.ErrLarkAppNotFound) {
			return binding{}, ErrAppNotFound
		}
		return binding{}, fmt.Errorf("load lark app %s: %w", opts.AppID, err)
	}

	before := append([]string(nil), parseAgentIDs(app.AgentIDsJSON)...)
	out := make([]string, 0, len(before)+len(byID))
	seen := make(map[string]struct{}, len(before)+len(byID))
	for _, id := range before {
		if _, alive := byID[id]; !alive {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, a := range ordered {
		if a.ID == "" {
			continue
		}
		if _, dup := seen[a.ID]; dup {
			continue
		}
		seen[a.ID] = struct{}{}
		out = append(out, a.ID)
	}
	if len(out) == 0 {
		return binding{}, fmt.Errorf("seed: no registered agent to bind to app %s", opts.AppID)
	}

	want := strings.TrimSpace(opts.DefaultAgent)
	if want == "" {
		want = strings.TrimSpace(opts.Manifest.DefaultAgent)
	}
	// want is either a kagent spec name (what the manifest documents) or an
	// agent id. The display name may differ from the spec name, so resolve the
	// spec name against the manifest order first.
	def := ""
	if want != "" {
		for _, a := range ordered {
			if a.Name == want && a.ID != "" {
				def = a.ID
				break
			}
		}
		if def == "" {
			// Then an agent id, then the stored display name (a spec's Title,
			// which HasAgent already accepts so validation cannot disagree).
			for _, id := range out {
				if id == want {
					def = id
					break
				}
			}
		}
		if def == "" {
			for _, id := range out {
				if a := byID[id]; a.Name == want {
					def = id
					break
				}
			}
		}
	}
	if def == "" && app.DefaultAgentID != "" {
		if _, ok := seen[app.DefaultAgentID]; ok {
			def = app.DefaultAgentID
		}
	}
	if def == "" {
		def = out[0]
	}
	// A requested default that matched nothing must not change routing silently.
	warnedDefault := want != "" && !defaultMatched(ordered, out, want, def)

	// Enabled is deliberately not part of the convergence: the bootstrap row is
	// created enabled, and forcing it back on would undo an operator who stopped
	// the bot by disabling the app.
	changed := !sameIDs(before, out) || app.DefaultAgentID != def
	if changed && !opts.DryRun {
		updated := app
		updated.AgentIDsJSON = mustJSON(out)
		updated.DefaultAgentID = def
		if _, err := deps.Lark.Update(ctx, updated); err != nil {
			return binding{}, fmt.Errorf("bind agents to lark app %s: %w", opts.AppID, err)
		}
	}
	return binding{ids: out, defaultAgentID: def, changed: changed, defaultFellBack: warnedDefault}, nil
}

// defaultMatched reports whether want resolved to def (spec name, id, or the
// agent that kept its existing default).
func defaultMatched(ordered []AgentResult, out []string, want, def string) bool {
	for _, a := range ordered {
		if a.Name == want && a.ID == def {
			return true
		}
	}
	for _, id := range out {
		if id == want && id == def {
			return true
		}
	}
	return false
}

// parseAgentIDs tolerates a blank or malformed binding column: the console
// rewrites it on the next edit, and the seed must not fail on old rows.
func parseAgentIDs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return nil
	}
	return ids
}

func mustJSON(ids []string) string {
	raw, err := json.Marshal(ids)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func sameIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
