package scheduled

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent/scheduled/apiv1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeScheduledServer struct {
	apiv1.UnimplementedScheduledRunServiceServer
	responses []*apiv1.ListScheduledRunsResponse
	errs      []error
	requests  []*apiv1.ListScheduledRunsRequest
	md        []metadata.MD
}

func (f *fakeScheduledServer) ListScheduledRuns(ctx context.Context, req *apiv1.ListScheduledRunsRequest) (*apiv1.ListScheduledRunsResponse, error) {
	index := len(f.requests)
	f.requests = append(f.requests, req)
	incoming, _ := metadata.FromIncomingContext(ctx)
	f.md = append(f.md, incoming)
	if index < len(f.errs) && f.errs[index] != nil {
		return nil, f.errs[index]
	}
	if index < len(f.responses) {
		return f.responses[index], nil
	}
	return nil, status.Error(codes.Internal, "unexpected call")
}

func startFakeScheduledServer(t *testing.T, fake *fakeScheduledServer) string {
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

func TestListScheduledRunsPaginatesAndMapsFields(t *testing.T) {
	next := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	created := time.Date(2026, 12, 1, 2, 3, 4, 0, time.UTC)
	updated := created.Add(time.Hour)
	deleted := created.Add(2 * time.Hour)

	fake := &fakeScheduledServer{responses: []*apiv1.ListScheduledRunsResponse{
		{
			ScheduledRuns: []*apiv1.ScheduledRun{{
				Id:      "run_1",
				Creator: "admin@kagent.dev",
				Agent:   &apiv1.ResourceReference{Namespace: "kagent", Name: "alpha"},
				Config: &apiv1.ScheduledRunConfig{
					Name:             "Daily check",
					Schedule:         "0 9 * * *",
					TimeZone:         "Asia/Shanghai",
					Prompt:           "check pods",
					Paused:           true,
					ExecutionTimeout: durationpb.New(30 * time.Minute),
				},
				NextExecutionTime: timestamppb.New(next),
				CreatedAt:         timestamppb.New(created),
				UpdatedAt:         timestamppb.New(updated),
				DeletedAt:         timestamppb.New(deleted),
			}},
			Page: &apiv1.PageResponse{NextPageToken: "page-2"},
		},
		{
			ScheduledRuns: []*apiv1.ScheduledRun{{
				Id:    "run_2",
				Agent: &apiv1.ResourceReference{Namespace: "team", Name: "beta"},
				Config: &apiv1.ScheduledRunConfig{
					Schedule: "*/15 * * * *",
					Prompt:   "ping",
				},
				CreatedAt: timestamppb.New(created),
			}},
		},
	}}
	controllerURL := startFakeScheduledServer(t, fake)

	runs, truncated, err := NewClient().List(context.Background(), controllerURL)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if truncated {
		t.Fatal("unexpected truncation for a complete two-page list")
	}
	if len(runs) != 2 {
		t.Fatalf("run count = %d, want 2", len(runs))
	}
	first := runs[0]
	if first.ID != "run_1" || first.Name != "Daily check" || first.Creator != "admin@kagent.dev" {
		t.Fatalf("unexpected first run identity: %+v", first)
	}
	if first.AgentNamespace != "kagent" || first.AgentName != "alpha" {
		t.Fatalf("unexpected agent ref: %+v", first)
	}
	if first.Schedule != "0 9 * * *" || first.TimeZone != "Asia/Shanghai" || first.Prompt != "check pods" || !first.Paused {
		t.Fatalf("unexpected config: %+v", first)
	}
	if first.ExecutionTimeoutSeconds != 1800 {
		t.Fatalf("timeout = %v, want 1800", first.ExecutionTimeoutSeconds)
	}
	if first.NextExecutionTime == nil || !first.NextExecutionTime.Equal(next) {
		t.Fatalf("next execution = %v, want %v", first.NextExecutionTime, next)
	}
	if first.DeletedAt == nil || !first.DeletedAt.Equal(deleted) {
		t.Fatalf("deleted at = %v, want %v", first.DeletedAt, deleted)
	}
	second := runs[1]
	if second.TimeZone != "" || second.ExecutionTimeoutSeconds != 0 {
		t.Fatalf("second run should keep omitted values: %+v", second)
	}
	if len(fake.requests) != 2 {
		t.Fatalf("request count = %d, want 2", len(fake.requests))
	}
	for i, req := range fake.requests {
		if req.GetPage().GetLimit() != pageLimit {
			t.Errorf("request %d limit = %d, want %d", i, req.GetPage().GetLimit(), pageLimit)
		}
	}
	if fake.requests[0].GetPage().GetPageToken() != "" || fake.requests[1].GetPage().GetPageToken() != "page-2" {
		t.Fatalf("page tokens = %q, %q", fake.requests[0].GetPage().GetPageToken(), fake.requests[1].GetPage().GetPageToken())
	}
	for i, md := range fake.md {
		if got := md.Get("x-user-id"); len(got) > 0 {
			t.Fatalf("request %d sent x-user-id %v; the hub must not claim a kagent creator", i, got)
		}
	}
}

func TestListScheduledRunsClassifiesErrors(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantSent error
	}{
		{name: "unimplemented", err: status.Error(codes.Unimplemented, "unknown service"), wantSent: ErrUnsupported},
		{name: "unauthenticated", err: status.Error(codes.Unauthenticated, "auth"), wantSent: ErrUnauthorized},
		{name: "permission denied", err: status.Error(codes.PermissionDenied, "denied"), wantSent: ErrUnauthorized},
		{name: "unavailable", err: status.Error(codes.Unavailable, "down"), wantSent: ErrUnreachable},
		{name: "deadline exceeded", err: status.Error(codes.DeadlineExceeded, "slow"), wantSent: ErrUnreachable},
		{name: "invalid argument", err: status.Error(codes.InvalidArgument, "bad page"), wantSent: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeScheduledServer{errs: []error{tt.err}}
			_, _, err := NewClient().List(context.Background(), startFakeScheduledServer(t, fake))
			if err == nil {
				t.Fatal("expected error")
			}
			if tt.wantSent == nil {
				if errors.Is(err, ErrUnsupported) || errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrUnreachable) {
					t.Fatalf("unexpected sentinel classification: %v", err)
				}
				return
			}
			if !errors.Is(err, tt.wantSent) {
				t.Fatalf("error = %v, want errors.Is(_, %v)", err, tt.wantSent)
			}
		})
	}
}

func TestListScheduledRunsRejectsRepeatedPageToken(t *testing.T) {
	fake := &fakeScheduledServer{responses: []*apiv1.ListScheduledRunsResponse{
		{Page: &apiv1.PageResponse{NextPageToken: "same"}},
		{Page: &apiv1.PageResponse{NextPageToken: "same"}},
	}}
	_, _, err := NewClient().List(context.Background(), startFakeScheduledServer(t, fake))
	if err == nil {
		t.Fatal("expected repeated page token error")
	}
}

func TestListScheduledRunsMarksTruncationInsteadOfFailing(t *testing.T) {
	responses := make([]*apiv1.ListScheduledRunsResponse, 0, maxPages)
	for i := 0; i < maxPages; i++ {
		responses = append(responses, &apiv1.ListScheduledRunsResponse{
			ScheduledRuns: []*apiv1.ScheduledRun{{
				Id:     "run_" + string(rune('a'+i)),
				Config: &apiv1.ScheduledRunConfig{Prompt: "p"},
			}},
			Page: &apiv1.PageResponse{NextPageToken: "page-" + string(rune('a'+i+1))},
		})
	}
	fake := &fakeScheduledServer{responses: responses}
	runs, truncated, err := NewClient().List(context.Background(), startFakeScheduledServer(t, fake))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if !truncated {
		t.Fatal("expected truncated=true when pages remain")
	}
	if len(runs) != maxPages || len(fake.requests) != maxPages {
		t.Fatalf("runs=%d requests=%d, want %d", len(runs), len(fake.requests), maxPages)
	}
}

func TestParseControllerTarget(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantHost  string
		wantTLS   bool
		wantError bool
	}{
		{name: "http with port", input: "http://kagent-controller.kagent.svc.cluster.local:8083", wantHost: "kagent-controller.kagent.svc.cluster.local:8083"},
		{name: "https default port", input: "https://kagent.example.com", wantHost: "kagent.example.com:443", wantTLS: true},
		{name: "http root slash", input: "http://kagent.example.com/", wantHost: "kagent.example.com:80"},
		{name: "ipv6", input: "http://[::1]:8083", wantHost: "[::1]:8083"},
		{name: "path rejected", input: "http://kagent.example.com/prefix", wantError: true},
		{name: "query rejected", input: "http://kagent.example.com?x=1", wantError: true},
		{name: "fragment rejected", input: "http://kagent.example.com#frag", wantError: true},
		{name: "empty", input: "", wantError: true},
		{name: "missing scheme", input: "kagent-controller:8083", wantError: true},
		{name: "unsupported scheme", input: "ftp://kagent.example.com", wantError: true},
		{name: "userinfo", input: "http://user:pass@kagent.example.com:8083", wantError: true},
		{name: "missing host", input: "http://:8083", wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, useTLS, err := parseControllerTarget(tt.input)
			if tt.wantError {
				if err == nil {
					t.Fatalf("expected error for %q", tt.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if target != tt.wantHost || useTLS != tt.wantTLS {
				t.Fatalf("got (%q, %v), want (%q, %v)", target, useTLS, tt.wantHost, tt.wantTLS)
			}
		})
	}
}
