// Package scheduled reads kagent scheduled runs for the read-only Kube Admin
// view. kagent 1.0 stores schedules in its own database and exposes them only
// through the controller's gRPC ScheduledRunService; this package speaks the
// ListScheduledRuns RPC and never writes or triggers schedules.
package scheduled

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent/scheduled/apiv1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	defaultTimeout = 10 * time.Second
	pageLimit      = 100
	maxPages       = 10
)

var (
	// ErrInvalidTarget means the association's controller URL cannot be used as
	// a gRPC target.
	ErrInvalidTarget = errors.New("kagent controller 地址无效")
	// ErrUnsupported means the controller has no ScheduledRunService (an older
	// kagent version).
	ErrUnsupported = errors.New("kagent controller 不支持定时任务 API")
	// ErrUnauthorized means the controller refused the read. Schedule reads are
	// creator-scoped, so deployments with controller auth may deny an anonymous
	// Hub call.
	ErrUnauthorized = errors.New("kagent controller 拒绝了定时任务读取")
	// ErrUnreachable means the controller gRPC endpoint could not be reached.
	ErrUnreachable = errors.New("kagent controller gRPC 接口不可达")
)

// Run is one scheduled run returned by the controller.
type Run struct {
	ID                      string
	Name                    string
	Creator                 string
	AgentNamespace          string
	AgentName               string
	Schedule                string
	TimeZone                string
	Prompt                  string
	Paused                  bool
	ExecutionTimeoutSeconds float64
	NextExecutionTime       *time.Time
	CreatedAt               *time.Time
	UpdatedAt               *time.Time
	DeletedAt               *time.Time
}

// Client lists schedules through a kagent controller.
type Client struct {
	// Timeout bounds one list operation across all pages. Zero uses 10s.
	Timeout time.Duration
}

// NewClient returns a client with the default timeout.
func NewClient() *Client {
	return &Client{Timeout: defaultTimeout}
}

// List returns the schedules the controller exposes to the hub. The boolean is
// true when the read stopped at maxPages and more schedules remain. The hub
// sends no kagent user identity header: schedules are creator-scoped, and the
// hub must not impersonate a kagent user.
func (c *Client) List(ctx context.Context, controllerURL string) ([]Run, bool, error) {
	target, useTLS, err := parseControllerTarget(controllerURL)
	if err != nil {
		return nil, false, err
	}
	timeout := defaultTimeout
	if c != nil && c.Timeout > 0 {
		timeout = c.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var creds credentials.TransportCredentials
	if useTLS {
		host, _, splitErr := net.SplitHostPort(target)
		if splitErr != nil {
			return nil, false, fmt.Errorf("解析 kagent controller 地址失败: %w", splitErr)
		}
		creds = credentials.NewTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	} else {
		creds = insecure.NewCredentials()
	}
	// One short-lived connection per read keeps the client free of cached
	// resolver/subchannel state: the tab is admin-driven and low-frequency, and
	// an association's controller URL can change or its cluster be removed
	// without leaving a still-live connection behind.
	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(creds), grpc.WithUserAgent("a2a-agent-hub"))
	if err != nil {
		return nil, false, fmt.Errorf("创建 kagent gRPC 客户端失败: %w", err)
	}
	defer func() { _ = conn.Close() }()

	client := apiv1.NewScheduledRunServiceClient(conn)
	runs := make([]Run, 0)
	pageToken := ""
	for page := 0; page < maxPages; page++ {
		resp, err := client.ListScheduledRuns(ctx, &apiv1.ListScheduledRunsRequest{
			Page: &apiv1.PageRequest{Limit: pageLimit, PageToken: pageToken},
		})
		if err != nil {
			return nil, false, classifyListError(err)
		}
		for _, item := range resp.GetScheduledRuns() {
			if item == nil {
				continue
			}
			runs = append(runs, fromProto(item))
		}
		next := resp.GetPage().GetNextPageToken()
		if next == "" {
			return runs, false, nil
		}
		if next == pageToken {
			return nil, false, fmt.Errorf("kagent 定时任务分页游标重复，已中止读取")
		}
		pageToken = next
	}
	return runs, true, nil
}

func parseControllerTarget(controllerURL string) (target string, useTLS bool, err error) {
	raw := strings.TrimSpace(controllerURL)
	if raw == "" {
		return "", false, fmt.Errorf("%w：地址为空", ErrInvalidTarget)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", false, fmt.Errorf("%w：必须是 http(s) 绝对地址", ErrInvalidTarget)
	}
	if parsed.User != nil {
		return "", false, fmt.Errorf("%w：不允许携带凭据", ErrInvalidTarget)
	}
	if (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", false, fmt.Errorf("%w：gRPC 需要 origin 根地址（不能带路径、查询或片段）", ErrInvalidTarget)
	}
	host := parsed.Hostname()
	if host == "" {
		return "", false, fmt.Errorf("%w：缺少主机名", ErrInvalidTarget)
	}
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(host, port), parsed.Scheme == "https", nil
}

func classifyListError(err error) error {
	st, ok := status.FromError(err)
	if !ok {
		return fmt.Errorf("kagent 定时任务请求失败: %w", err)
	}
	message := cleanGRPCMessage(st.Message())
	switch st.Code() {
	case codes.Unimplemented:
		return fmt.Errorf("%w（需要 kagent 1.0+）: %s", ErrUnsupported, message)
	case codes.Unauthenticated, codes.PermissionDenied:
		return fmt.Errorf("%w（%s）", ErrUnauthorized, message)
	case codes.Unavailable, codes.DeadlineExceeded:
		return fmt.Errorf("%w（%s）", ErrUnreachable, message)
	default:
		return fmt.Errorf("kagent 定时任务请求失败（%s: %s）", st.Code(), message)
	}
}

func cleanGRPCMessage(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	runes := []rune(message)
	if len(runes) > 200 {
		return string(runes[:200]) + "…"
	}
	return message
}

func fromProto(item *apiv1.ScheduledRun) Run {
	cfg := item.GetConfig()
	run := Run{
		ID:                      item.GetId(),
		Name:                    cfg.GetName(),
		Creator:                 item.GetCreator(),
		AgentNamespace:          item.GetAgent().GetNamespace(),
		AgentName:               item.GetAgent().GetName(),
		Schedule:                cfg.GetSchedule(),
		TimeZone:                cfg.GetTimeZone(),
		Prompt:                  cfg.GetPrompt(),
		Paused:                  cfg.GetPaused(),
		ExecutionTimeoutSeconds: 0,
		NextExecutionTime:       timestamp(item.GetNextExecutionTime()),
		CreatedAt:               timestamp(item.GetCreatedAt()),
		UpdatedAt:               timestamp(item.GetUpdatedAt()),
		DeletedAt:               timestamp(item.GetDeletedAt()),
	}
	if timeout := cfg.GetExecutionTimeout(); timeout != nil && timeout.AsDuration() > 0 {
		// Zero means kagent did not report a timeout and applies its own default.
		run.ExecutionTimeoutSeconds = timeout.AsDuration().Seconds()
	}
	return run
}

func timestamp(ts *timestamppb.Timestamp) *time.Time {
	if ts == nil {
		return nil
	}
	value := ts.AsTime().UTC()
	return &value
}
