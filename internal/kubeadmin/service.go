// Package kubeadmin implements the Kube Admin console: cluster discovery,
// associations, typed Kubernetes resource management, ConfigMap/Secret
// editing, and MCP workload deployment.
package kubeadmin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

// Deps are the Kube Admin collaborators.
type Deps struct {
	DB     *sql.DB
	Kube   *kube.Client
	Kagent *kagent.Service
	Audit  audit.Recorder
	Config *config.Config
	Logger *slog.Logger
}

// Service owns the Kube Admin APIs.
type Service struct {
	db      *sql.DB
	kube    *kube.Client
	kagent  *kagent.Service
	audit   audit.Recorder
	cfg     *config.Config
	log     *slog.Logger
	now     func() time.Time
	writeNS map[string]bool
}

// NewService builds the Kube Admin service.
func NewService(d Deps) *Service {
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	rec := d.Audit
	if rec == nil {
		rec = audit.Noop{}
	}
	s := &Service{
		db:      d.DB,
		kube:    d.Kube,
		kagent:  d.Kagent,
		audit:   rec,
		cfg:     d.Config,
		log:     log,
		now:     time.Now,
		writeNS: map[string]bool{},
	}
	if d.Config != nil {
		for _, ns := range d.Config.KubeWriteNamespaces {
			if ns = strings.TrimSpace(ns); ns != "" {
				s.writeNS[ns] = true
			}
		}
	}
	return s
}

// Overview is the Kube Admin capability banner.
type Overview struct {
	InCluster           bool     `json:"in_cluster"`
	CanWrite            bool     `json:"can_write"`
	WriteNamespaces     []string `json:"write_namespaces"`
	DiscoveryNamespaces []string `json:"discovery_namespaces"`
}

// Overview reports cluster and write capabilities without touching the DB.
func (s *Service) Overview() Overview {
	write := make([]string, 0, len(s.writeNS))
	for ns := range s.writeNS {
		write = append(write, ns)
	}
	sort.Strings(write)
	discovery := []string{}
	if s.cfg != nil {
		for _, ns := range s.cfg.KubeDiscoveryNamespaces {
			if ns = strings.TrimSpace(ns); ns != "" {
				discovery = append(discovery, ns)
			}
		}
	}
	return Overview{
		InCluster:           s.kube != nil,
		CanWrite:            s.kube != nil && len(write) > 0,
		WriteNamespaces:     write,
		DiscoveryNamespaces: discovery,
	}
}

func (s *Service) requireKube() error {
	if s.kube == nil {
		return apperr.Invalid("当前实例不在 Kubernetes 集群内（未检测到 ServiceAccount）")
	}
	return nil
}

func (s *Service) requireWriteNamespace(namespace string) error {
	if err := s.requireKube(); err != nil {
		return err
	}
	if !s.writeNS[namespace] {
		return apperr.Forbidden("命名空间 " + namespace + " 不在 Kube 写入白名单中")
	}
	return nil
}

func (s *Service) allowedNamespace(namespace string) bool {
	return s.writeNS[namespace]
}

func (s *Service) actor(r *http.Request) (agents.Actor, error) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return agents.Actor{}, apperr.Unauthorized("请先登录")
	}
	actorType := "user"
	if p.Via == "token" {
		actorType = "token"
	}
	trustProxy := s.cfg != nil && s.cfg.TrustProxy
	return agents.Actor{
		User:      p.User,
		ActorType: actorType,
		IP:        httpx.ClientIP(r, trustProxy),
		UserAgent: r.UserAgent(),
		TraceID:   httpx.TraceID(r.Context()),
	}, nil
}

func (s *Service) record(ctx context.Context, actor agents.Actor, action, targetType, targetID, outcome, reason string, detail map[string]any) {
	if s.audit == nil {
		return
	}
	actorType := actor.ActorType
	if actorType == "" {
		actorType = "user"
	}
	detailJSON := ""
	if len(detail) > 0 {
		if raw, err := json.Marshal(detail); err == nil {
			detailJSON = string(raw)
		}
	}
	_ = s.audit.Record(ctx, audit.Event{
		ActorUserID: actor.User.ID,
		ActorType:   actorType,
		Action:      action,
		TargetType:  targetType,
		TargetID:    targetID,
		Outcome:     outcome,
		Reason:      reason,
		DetailJSON:  detailJSON,
		IP:          actor.IP,
		UserAgent:   actor.UserAgent,
		TraceID:     actor.TraceID,
	})
}

// writeError maps Kubernetes API errors onto the application error contract.
func writeError(err error, notFound, conflict, forbidden, invalid string) error {
	if err == nil {
		return nil
	}
	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		return appErr
	}
	switch {
	case kube.IsNotFound(err):
		return apperr.NotFound(notFound)
	case kube.IsForbidden(err):
		return apperr.Forbidden(forbidden)
	case kube.IsConflict(err):
		return apperr.Conflict(conflict)
	}
	var apiErr *kube.APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusUnprocessableEntity || apiErr.Status == http.StatusBadRequest) {
		return apperr.Invalid(invalid + ": " + apiErr.Message)
	}
	return apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "Kubernetes API 请求失败", err)
}

func validDNSName(name string) bool {
	if len(name) == 0 || len(name) > 63 {
		return false
	}
	for i, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			continue
		}
		if r == '-' && i != 0 && i != len(name)-1 {
			continue
		}
		return false
	}
	return true
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
