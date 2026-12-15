package kubeadmin

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent/scheduled"
)

const scheduledRunsReadOnlyNote = "kagent 1.0 的定时任务（Scheduled runs）保存在 kagent 自身数据库中，不是 Kubernetes 资源；Hub 仅只读展示，新建、修改、暂停、触发和删除请在 Kagent UI 的 Schedules 页面操作。"

// KagentScheduledRunDTO is one read-only kagent scheduled run.
type KagentScheduledRunDTO struct {
	ID                      string     `json:"id"`
	Name                    string     `json:"name"`
	Creator                 string     `json:"creator"`
	AgentNamespace          string     `json:"agent_namespace"`
	AgentName               string     `json:"agent_name"`
	Schedule                string     `json:"schedule"`
	TimeZone                string     `json:"time_zone"`
	Prompt                  string     `json:"prompt"`
	Paused                  bool       `json:"paused"`
	ExecutionTimeoutSeconds float64    `json:"execution_timeout_seconds"`
	NextExecutionTime       *time.Time `json:"next_execution_time"`
	CreatedAt               *time.Time `json:"created_at"`
	UpdatedAt               *time.Time `json:"updated_at"`
	DeletedAt               *time.Time `json:"deleted_at"`
}

// KagentScheduledRunsView is the read-only schedule list payload.
type KagentScheduledRunsView struct {
	Runs      []KagentScheduledRunDTO `json:"runs"`
	ReadOnly  bool                    `json:"read_only"`
	Note      string                  `json:"note"`
	Truncated bool                    `json:"truncated"`
}

// ListKagentScheduledRuns reads the schedules of one kagent association via the
// controller gRPC API. It never creates, updates, triggers, or deletes a
// schedule: those operations stay in kagent's UI/API.
func (s *Service) ListKagentScheduledRuns(ctx context.Context, kind, id string) (KagentScheduledRunsView, error) {
	if kind != "kagent" {
		return KagentScheduledRunsView{}, apperr.NotFound("Kagent 关联不存在")
	}
	src, err := db.GetAgentSource(ctx, s.db, strings.TrimSpace(id))
	if errors.Is(err, db.ErrAgentSourceNotFound) {
		return KagentScheduledRunsView{}, apperr.NotFound("Kagent 关联不存在")
	}
	if err != nil {
		return KagentScheduledRunsView{}, apperr.Internal(err)
	}
	if src.ClusterID != s.currentClusterID() {
		return KagentScheduledRunsView{}, apperr.NotFound("Kagent 关联不存在")
	}
	controllerURL := strings.TrimSpace(src.ControllerURL)
	if controllerURL == "" {
		return KagentScheduledRunsView{}, apperr.Invalid("该 Kagent 关联未配置 Controller 地址")
	}
	client := s.sched
	if client == nil {
		client = scheduled.NewClient()
	}
	runs, truncated, err := client.List(ctx, controllerURL)
	if err != nil {
		return KagentScheduledRunsView{}, scheduledRunReadError(err)
	}
	out := make([]KagentScheduledRunDTO, 0, len(runs))
	for _, run := range runs {
		out = append(out, KagentScheduledRunDTO{
			ID:                      run.ID,
			Name:                    run.Name,
			Creator:                 run.Creator,
			AgentNamespace:          run.AgentNamespace,
			AgentName:               run.AgentName,
			Schedule:                run.Schedule,
			TimeZone:                run.TimeZone,
			Prompt:                  run.Prompt,
			Paused:                  run.Paused,
			ExecutionTimeoutSeconds: run.ExecutionTimeoutSeconds,
			NextExecutionTime:       run.NextExecutionTime,
			CreatedAt:               run.CreatedAt,
			UpdatedAt:               run.UpdatedAt,
			DeletedAt:               run.DeletedAt,
		})
	}
	sortScheduledRuns(out)
	return KagentScheduledRunsView{Runs: out, ReadOnly: true, Note: scheduledRunsReadOnlyNote, Truncated: truncated}, nil
}

// sortScheduledRuns orders active schedules with the nearest execution first;
// paused and deleted schedules without a next execution follow by name.
func sortScheduledRuns(runs []KagentScheduledRunDTO) {
	sort.SliceStable(runs, func(i, j int) bool {
		a, b := runs[i], runs[j]
		if (a.DeletedAt != nil) != (b.DeletedAt != nil) {
			return a.DeletedAt == nil
		}
		if a.Paused != b.Paused {
			return !a.Paused
		}
		switch {
		case a.NextExecutionTime != nil && b.NextExecutionTime != nil:
			if !a.NextExecutionTime.Equal(*b.NextExecutionTime) {
				return a.NextExecutionTime.Before(*b.NextExecutionTime)
			}
		case a.NextExecutionTime != nil:
			return true
		case b.NextExecutionTime != nil:
			return false
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
}

func scheduledRunReadError(err error) error {
	switch {
	case errors.Is(err, scheduled.ErrInvalidTarget):
		return apperr.Wrap(apperr.CodeInvalidRequest, http.StatusBadRequest, "该 Kagent 关联的 Controller 地址无效，无法读取定时任务", err)
	case errors.Is(err, scheduled.ErrUnsupported):
		return apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "当前 kagent 版本不支持读取定时任务（需要 kagent 1.0+）", err)
	case errors.Is(err, scheduled.ErrUnauthorized):
		return apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "kagent Controller 拒绝读取定时任务；定时任务仅对创建者可见，请检查 Controller 认证模式", err)
	case errors.Is(err, scheduled.ErrUnreachable):
		return apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "无法连接 kagent Controller 的 gRPC 接口", err)
	default:
		return apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "读取 kagent 定时任务失败", err)
	}
}

func (s *Service) handleKagentScheduledRuns(w http.ResponseWriter, r *http.Request) {
	view, err := s.ListKagentScheduledRuns(r.Context(), r.PathValue("kind"), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, view, "ok")
}
