package kubeadmin

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent/scheduled/apiv1"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeScheduledRunServer struct {
	apiv1.UnimplementedScheduledRunServiceServer
	mu       sync.Mutex
	requests int
	runs     []*apiv1.ScheduledRun
	err      error
}

func (f *fakeScheduledRunServer) ListScheduledRuns(context.Context, *apiv1.ListScheduledRunsRequest) (*apiv1.ListScheduledRunsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if f.err != nil {
		return nil, f.err
	}
	return &apiv1.ListScheduledRunsResponse{ScheduledRuns: f.runs}, nil
}

func (f *fakeScheduledRunServer) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func startFakeScheduledRunServer(t *testing.T, fake *fakeScheduledRunServer) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	apiv1.RegisterScheduledRunServiceServer(srv, fake)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return "http://" + lis.Addr().String()
}

func seedScheduledRunSource(t *testing.T, env *kubeTestEnv, id, controllerURL string) {
	t.Helper()
	now := time.Now().UTC()
	err := db.CreateAgentSource(context.Background(), env.db, domain.AgentSource{
		ID:                id,
		Name:              "kagent-" + id,
		Kind:              domain.AgentSourceKindKagent,
		ClusterID:         env.clusterID,
		Namespace:         "kagent",
		ControllerURL:     controllerURL,
		SyncInterval:      300,
		DefaultAccessMode: "restricted",
		Enabled:           true,
		Status:            domain.AgentSourceStatusOK,
		CreatedAt:         now,
		UpdatedAt:         now,
	})
	if err != nil {
		t.Fatalf("create agent source: %v", err)
	}
}

func newScheduledAdminHandler(t *testing.T, env *kubeTestEnv) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	env.svc.Register(mux)
	admin := domain.User{ID: "u_admin", Name: "Admin", Role: domain.RoleAdmin, Status: "active"}
	return testutil.WithPrincipal(mux, testutil.Principal(admin))
}

func TestKagentScheduledRunsEndpointIsReadOnlyAndClusterScoped(t *testing.T) {
	_, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, nil)
	next := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	fake := &fakeScheduledRunServer{runs: []*apiv1.ScheduledRun{
		{
			Id:      "run_paused",
			Creator: "admin@kagent.dev",
			Agent:   &apiv1.ResourceReference{Namespace: "kagent", Name: "beta"},
			Config: &apiv1.ScheduledRunConfig{
				Name: "Paused check", Schedule: "0 8 * * *", TimeZone: "UTC", Prompt: "second", Paused: true,
			},
		},
		{
			Id:      "run_next",
			Creator: "admin@kagent.dev",
			Agent:   &apiv1.ResourceReference{Namespace: "kagent", Name: "alpha"},
			Config: &apiv1.ScheduledRunConfig{
				Name:             "Daily check",
				Schedule:         "0 9 * * *",
				TimeZone:         "Asia/Shanghai",
				Prompt:           "check pods",
				ExecutionTimeout: durationpb.New(30 * time.Minute),
			},
			NextExecutionTime: timestamppb.New(next),
		},
	}}
	controllerURL := startFakeScheduledRunServer(t, fake)
	seedScheduledRunSource(t, env, "src_sched", controllerURL)
	h := newScheduledAdminHandler(t, env)

	rec := testutil.DoJSON(t, h, http.MethodGet, env.base+"/associations/kagent/src_sched/scheduled-runs", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("scheduled runs status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Runs []struct {
			ID                      string     `json:"id"`
			Name                    string     `json:"name"`
			AgentNamespace          string     `json:"agent_namespace"`
			AgentName               string     `json:"agent_name"`
			Schedule                string     `json:"schedule"`
			TimeZone                string     `json:"time_zone"`
			Prompt                  string     `json:"prompt"`
			Paused                  bool       `json:"paused"`
			ExecutionTimeoutSeconds float64    `json:"execution_timeout_seconds"`
			NextExecutionTime       *time.Time `json:"next_execution_time"`
		} `json:"runs"`
		ReadOnly  bool   `json:"read_only"`
		Note      string `json:"note"`
		Truncated bool   `json:"truncated"`
	}
	data, err := json.Marshal(testutil.ReadEnvelope(t, rec).Data)
	if err != nil {
		t.Fatalf("marshal envelope data: %v", err)
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if !payload.ReadOnly || payload.Note == "" || payload.Truncated {
		t.Fatalf("payload must be marked read-only, complete, with a note: %+v", payload)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if len(payload.Runs) != 2 {
		t.Fatalf("run count = %d, want 2", len(payload.Runs))
	}
	// Schedules with a next execution come first; paused schedules without one follow.
	if payload.Runs[0].ID != "run_next" || payload.Runs[1].ID != "run_paused" {
		t.Fatalf("unexpected order: %s, %s", payload.Runs[0].ID, payload.Runs[1].ID)
	}
	run := payload.Runs[0]
	if run.Name != "Daily check" || run.AgentNamespace != "kagent" || run.AgentName != "alpha" ||
		run.Schedule != "0 9 * * *" || run.TimeZone != "Asia/Shanghai" || run.Prompt != "check pods" ||
		run.Paused || run.ExecutionTimeoutSeconds != 1800 {
		t.Fatalf("unexpected run payload: %+v", run)
	}
	if run.NextExecutionTime == nil || !run.NextExecutionTime.Equal(next) {
		t.Fatalf("next execution = %v, want %v", run.NextExecutionTime, next)
	}
	if fake.requestCount() != 1 {
		t.Fatalf("controller requests = %d, want 1", fake.requestCount())
	}

	rec = testutil.DoJSON(t, h, http.MethodPost, env.base+"/associations/kagent/src_sched/scheduled-runs", map[string]any{}, nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST scheduled runs status = %d, want 405", rec.Code)
	}

	otherID := env.addCluster(t, "other", apiServer, caPEM, nil, nil)
	rec = testutil.DoJSON(t, h, http.MethodGet, "/api/kube/clusters/"+otherID+"/associations/kagent/src_sched/scheduled-runs", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-cluster scheduled runs status = %d, want 404", rec.Code)
	}
	if fake.requestCount() != 1 {
		t.Fatalf("cross-cluster request reached controller: count=%d", fake.requestCount())
	}
}

func TestKagentScheduledRunsEndpointMapsUnsupportedController(t *testing.T) {
	_, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, nil)
	fake := &fakeScheduledRunServer{err: status.Error(codes.Unimplemented, "unknown service")}
	seedScheduledRunSource(t, env, "src_old", startFakeScheduledRunServer(t, fake))
	h := newScheduledAdminHandler(t, env)

	rec := testutil.DoJSON(t, h, http.MethodGet, env.base+"/associations/kagent/src_old/scheduled-runs", nil, nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("unsupported controller status = %d: %s", rec.Code, rec.Body.String())
	}
	envResp := testutil.ReadEnvelope(t, rec)
	if envResp.Code != int(apperr.CodeUpstream) {
		t.Fatalf("error code = %d, want upstream", envResp.Code)
	}
	if envResp.Message == "" {
		t.Fatal("unsupported controller error message is empty")
	}
}

func TestKagentScheduledRunsEndpointValidatesAndMapsErrors(t *testing.T) {
	_, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, nil)
	fake := &fakeScheduledRunServer{}
	controllerURL := startFakeScheduledRunServer(t, fake)
	seedScheduledRunSource(t, env, "src_bad_url", controllerURL+"/prefix")
	seedScheduledRunSource(t, env, "src_missing_url", "")
	seedScheduledRunSource(t, env, "src_ok", controllerURL)
	h := newScheduledAdminHandler(t, env)

	cases := []struct {
		name       string
		path       string
		wantStatus int
	}{
		{name: "invalid target", path: env.base + "/associations/kagent/src_bad_url/scheduled-runs", wantStatus: http.StatusBadRequest},
		{name: "missing controller url", path: env.base + "/associations/kagent/src_missing_url/scheduled-runs", wantStatus: http.StatusBadRequest},
		{name: "non kagent kind", path: env.base + "/associations/agentgateway/src_ok/scheduled-runs", wantStatus: http.StatusNotFound},
		{name: "missing association", path: env.base + "/associations/kagent/missing/scheduled-runs", wantStatus: http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := testutil.DoJSON(t, h, http.MethodGet, tc.path, nil, nil)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
	if fake.requestCount() != 0 {
		t.Fatalf("invalid requests reached controller: count=%d", fake.requestCount())
	}

	mux := http.NewServeMux()
	env.svc.Register(mux)
	member := domain.User{ID: "u_member", Name: "Member", Role: domain.RoleMember, Status: "active"}
	memberHandler := testutil.WithPrincipal(mux, testutil.Principal(member))
	rec := testutil.DoJSON(t, memberHandler, http.MethodGet, env.base+"/associations/kagent/src_ok/scheduled-runs", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member status = %d, want 403", rec.Code)
	}

	fake.mu.Lock()
	fake.err = status.Error(codes.PermissionDenied, "internal upstream detail")
	fake.mu.Unlock()
	rec = testutil.DoJSON(t, h, http.MethodGet, env.base+"/associations/kagent/src_ok/scheduled-runs", nil, nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("permission denied status = %d, want 502", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "internal upstream detail") {
		t.Fatal("response leaked the raw upstream error message")
	}
}
