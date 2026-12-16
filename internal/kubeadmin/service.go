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
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent/scheduled"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kubecluster"
)

// Deps are the Kube Admin collaborators.
type Deps struct {
	DB       *sql.DB
	Clusters *kubecluster.Service
	Kagent   *kagent.Service
	Audit    audit.Recorder
	Config   *config.Config
	Logger   *slog.Logger
}

// Service owns the Kube Admin APIs.
type Service struct {
	db       *sql.DB
	clusters *kubecluster.Service
	kagent   *kagent.Service
	audit    audit.Recorder
	cfg      *config.Config
	log      *slog.Logger
	now      func() time.Time
	sched    *scheduled.Client

	// The fields below describe the cluster scope of one Service value. The
	// root Service used for cluster CRUD has no scope; handler wrappers clone it
	// per request with forCluster so every existing resource method stays
	// physically bound to one cluster.
	cluster     *domain.KubeCluster
	kube        *kube.Client
	kubeErr     error
	writeNS     map[string]bool
	discoveryNS []string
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
		db:       d.DB,
		clusters: d.Clusters,
		kagent:   d.Kagent,
		audit:    rec,
		cfg:      d.Config,
		log:      log,
		now:      time.Now,
		sched:    scheduled.NewClient(),
		writeNS:  map[string]bool{},
	}
	return s
}

// Overview is the Kube Admin capability banner.
type Overview struct {
	ClusterID   string `json:"cluster_id"`
	ClusterName string `json:"cluster_name"`
	AuthType    string `json:"auth_type"`
	BuiltIn     bool   `json:"built_in"`
	Available   bool   `json:"available"`
	// InCluster is the pre-multi-cluster field name retained for clients of
	// the legacy unscoped API. New callers should use Available.
	InCluster           bool     `json:"in_cluster"`
	AvailabilityError   string   `json:"availability_error,omitempty"`
	CanWrite            bool     `json:"can_write"`
	WriteNamespaces     []string `json:"write_namespaces"`
	DiscoveryNamespaces []string `json:"discovery_namespaces"`
}

// forCluster builds a Service copy bound to one Kube Admin connection. A client
// construction failure is retained on the copy so metadata-only calls such as
// overview can still report the cluster as unavailable.
func (s *Service) forCluster(ctx context.Context, clusterID string) (*Service, error) {
	if s.clusters == nil {
		return nil, apperr.Invalid("Kube Admin 集群连接尚未初始化")
	}
	c, err := s.clusters.Get(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	scoped := *s
	scoped.cluster = &c
	scoped.writeNS = map[string]bool{}
	for _, ns := range c.WriteNamespaces {
		scoped.writeNS[ns] = true
	}
	scoped.discoveryNS = append([]string(nil), c.DiscoveryNamespaces...)
	client, clientErr := s.clusters.Client(ctx, c.ID)
	if clientErr != nil {
		scoped.kube = nil
		scoped.kubeErr = clientErr
	} else {
		scoped.kube = client
		scoped.kubeErr = nil
	}
	return &scoped, nil
}

// Overview reports cluster and write capabilities. It uses the cluster record
// and the availability of its client.
func (s *Service) Overview() Overview {
	out := Overview{
		WriteNamespaces:     []string{},
		DiscoveryNamespaces: []string{},
	}
	if s.cluster != nil {
		out.ClusterID = s.cluster.ID
		out.ClusterName = s.cluster.Name
		out.AuthType = s.cluster.AuthType
		out.BuiltIn = s.cluster.BuiltIn()
		out.WriteNamespaces = append(out.WriteNamespaces, s.cluster.WriteNamespaces...)
		out.DiscoveryNamespaces = append(out.DiscoveryNamespaces, s.cluster.DiscoveryNamespaces...)
	}
	sort.Strings(out.WriteNamespaces)
	out.Available = s.kube != nil
	out.InCluster = out.Available
	out.CanWrite = s.kube != nil && len(s.writeNS) > 0
	if s.kubeErr != nil {
		out.AvailabilityError = apperr.From(s.kubeErr).Message
	}
	return out
}

func (s *Service) requireKube() error {
	if s.kube == nil {
		if s.kubeErr != nil {
			var appErr *apperr.Error
			if errors.As(s.kubeErr, &appErr) {
				return appErr
			}
			return apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "无法建立 Kubernetes 连接", s.kubeErr)
		}
		return apperr.Invalid("Kubernetes 集群连接不可用")
	}
	return nil
}

func (s *Service) requireWriteNamespace(namespace string) error {
	if err := s.requireKube(); err != nil {
		return err
	}
	if !s.writeNS[namespace] {
		return apperr.Forbidden("命名空间 " + namespace + " 不在该集群的写入白名单中")
	}
	return nil
}

func (s *Service) allowedNamespace(namespace string) bool {
	return s.writeNS[namespace]
}

func (s *Service) currentClusterID() string {
	if s.cluster != nil {
		return s.cluster.ID
	}
	return domain.KubeClusterBuiltInID
}

func (s *Service) currentClusterName() string {
	if s.cluster != nil {
		return s.cluster.Name
	}
	return ""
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
	if s.cluster != nil {
		copied := make(map[string]any, len(detail)+2)
		for k, v := range detail {
			copied[k] = v
		}
		if _, ok := copied["cluster_id"]; !ok {
			copied["cluster_id"] = s.cluster.ID
			copied["cluster_name"] = s.cluster.Name
		}
		detail = copied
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

// validDNSSubdomain accepts Kubernetes DNS subdomain names, which are used by
// ConfigMaps and Secrets (e.g. kube-root-ca.crt). Each label still follows the
// stricter DNS label rules.
func validDNSSubdomain(name string) bool {
	if len(name) == 0 || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !validDNSName(label) {
			return false
		}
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
