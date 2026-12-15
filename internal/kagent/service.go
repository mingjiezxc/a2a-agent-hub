package kagent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

// ErrNotFound reports a missing source row.
var ErrNotFound = apperr.NotFound("Kagent 关联不存在")

// syncTimeout bounds one whole source sync (all list calls plus card refresh).
const syncTimeout = 120 * time.Second

// kubeNamespacePattern validates a Kubernetes namespace label.
var kubeNamespacePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// Deps are the service collaborators.
type Deps struct {
	DB       *sql.DB
	Agents   *agents.Service
	Audit    audit.Recorder
	Config   *config.Config
	Logger   *slog.Logger
	Clusters ClusterClients
}

// ClusterClients resolves an authenticated Kubernetes client for one Kube
// Admin connection.
type ClusterClients interface {
	Client(ctx context.Context, id string) (*kube.Client, error)
}

// Service manages agent sources and runs their discovery sync.
type Service struct {
	db        *sql.DB
	agents    *agents.Service
	audit     audit.Recorder
	cfg       *config.Config
	log       *slog.Logger
	now       func() time.Time
	inCluster bool
	// newClient is a seam: production resolves the owning cluster's client and
	// wraps it as a namespaced kagent lister; tests inject a fake.
	newClient func(ctx context.Context, clusterID, namespace string) (Lister, error)

	lockMu sync.Mutex
	locks  map[string]struct{}
}

// NewService builds the source service.
func NewService(d Deps) *Service {
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	rec := d.Audit
	if rec == nil {
		rec = audit.Noop{}
	}
	svc := &Service{
		db:        d.DB,
		agents:    d.Agents,
		audit:     rec,
		cfg:       d.Config,
		log:       log,
		now:       domain.Now,
		inCluster: InClusterAvailable(),
		locks:     map[string]struct{}{},
	}
	if d.Clusters != nil {
		svc.newClient = func(ctx context.Context, clusterID, namespace string) (Lister, error) {
			client, err := d.Clusters.Client(ctx, clusterID)
			if err != nil {
				return nil, err
			}
			return &kubeLister{client: client, namespace: namespace}, nil
		}
	} else {
		svc.newClient = func(_ context.Context, _, namespace string) (Lister, error) {
			return NewInClusterClient(namespace, 15*time.Second)
		}
	}
	return svc
}

// ConfigView is the public discovery configuration (never a credential).
type ConfigView struct {
	InCluster            bool   `json:"in_cluster"`
	DefaultNamespace     string `json:"default_namespace"`
	DefaultControllerURL string `json:"default_controller_url"`
}

// Config reports whether this instance can discover a cluster and which
// defaults the dialog should show.
func (s *Service) Config() ConfigView {
	view := ConfigView{
		InCluster:            s.inCluster,
		DefaultNamespace:     "kagent",
		DefaultControllerURL: "http://kagent-controller.kagent.svc.cluster.local:8083",
	}
	if s.cfg != nil {
		if s.cfg.KagentSourceNamespace != "" {
			view.DefaultNamespace = s.cfg.KagentSourceNamespace
		}
		if s.cfg.KagentSourceControllerURL != "" {
			view.DefaultControllerURL = s.cfg.KagentSourceControllerURL
		}
	}
	return view
}

// SourceDTO is the list/detail representation of one source.
type SourceDTO struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	ClusterID     string `json:"cluster_id"`
	Namespace     string `json:"namespace"`
	ControllerURL string `json:"controller_url"`
	ConsoleURL    string `json:"console_url"`
	SyncInterval  int    `json:"sync_interval"`
	// DefaultAccessMode is applied to agents created by this source; existing
	// agents keep their own ACL.
	DefaultAccessMode string     `json:"default_access_mode"`
	Enabled           bool       `json:"enabled"`
	Status            string     `json:"status"`
	StatusDetail      string     `json:"status_detail"`
	LastSyncedAt      *time.Time `json:"last_synced_at"`
	AgentCount        int        `json:"agent_count"`
	MissingCount      int        `json:"missing_count"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// SourceItemDTO is one discovered/ linked agent on the detail page.
type SourceItemDTO struct {
	Ref         string `json:"ref"`
	Name        string `json:"name"`
	Template    string `json:"template"`
	Model       string `json:"model"`
	Ready       bool   `json:"ready"`
	State       string `json:"state"`
	AgentID     string `json:"agent_id"`
	AgentName   string `json:"agent_name"`
	AgentURL    string `json:"agent_url"`
	AgentStatus string `json:"agent_status"`
}

// SourceDetail is the GET /api/kagent/sources/{id} payload.
type SourceDetail struct {
	Source SourceDTO       `json:"source"`
	Items  []SourceItemDTO `json:"items"`
}

// CreateInput is the POST payload.
type CreateInput struct {
	Name          string `json:"name"`
	ClusterID     string `json:"cluster_id"`
	Namespace     string `json:"namespace"`
	ControllerURL string `json:"controller_url"`
	ConsoleURL    string `json:"console_url"`
	SyncInterval  int    `json:"sync_interval"`
	// DefaultAccessMode defaults to "restricted" when omitted.
	DefaultAccessMode string `json:"default_access_mode"`
	Enabled           *bool  `json:"enabled"`
	Sync              bool   `json:"sync"`
}

// UpdateInput is the PATCH payload. Omitted fields are kept.
type UpdateInput struct {
	Name              *string `json:"name"`
	Namespace         *string `json:"namespace"`
	ControllerURL     *string `json:"controller_url"`
	ConsoleURL        *string `json:"console_url"`
	SyncInterval      *int    `json:"sync_interval"`
	DefaultAccessMode *string `json:"default_access_mode"`
	Enabled           *bool   `json:"enabled"`
	Sync              bool    `json:"sync"`
}

func toSourceDTO(src domain.AgentSource) SourceDTO {
	return SourceDTO{
		ID:                src.ID,
		Name:              src.Name,
		Kind:              src.Kind,
		ClusterID:         src.ClusterID,
		Namespace:         src.Namespace,
		ControllerURL:     src.ControllerURL,
		ConsoleURL:        src.ConsoleURL,
		SyncInterval:      src.SyncInterval,
		DefaultAccessMode: src.DefaultAccessMode,
		Enabled:           src.Enabled,
		Status:            src.Status,
		StatusDetail:      src.StatusDetail,
		LastSyncedAt:      src.LastSyncedAt,
		AgentCount:        src.AgentCount,
		MissingCount:      src.MissingCount,
		CreatedAt:         src.CreatedAt,
		UpdatedAt:         src.UpdatedAt,
	}
}

// ListByCluster returns sources attached to one Kube Admin cluster.
func (s *Service) ListByCluster(ctx context.Context, clusterID string) ([]SourceDTO, error) {
	rows, err := db.ListAgentSourcesByCluster(ctx, s.db, clusterID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]SourceDTO, 0, len(rows))
	for _, src := range rows {
		out = append(out, toSourceDTO(src))
	}
	return out, nil
}

// List returns every source, newest last (manifest order is stable).
func (s *Service) List(ctx context.Context) ([]SourceDTO, error) {
	rows, err := db.ListAgentSources(ctx, s.db)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]SourceDTO, 0, len(rows))
	for _, src := range rows {
		out = append(out, toSourceDTO(src))
	}
	return out, nil
}

// Get returns one source and its linked agents.
func (s *Service) Get(ctx context.Context, id string) (SourceDetail, error) {
	src, err := db.GetAgentSource(ctx, s.db, strings.TrimSpace(id))
	if errors.Is(err, db.ErrAgentSourceNotFound) {
		return SourceDetail{}, ErrNotFound
	}
	if err != nil {
		return SourceDetail{}, apperr.Internal(err)
	}
	list, err := s.agents.ListBySource(ctx, src.ID)
	if err != nil {
		return SourceDetail{}, err
	}
	items := make([]SourceItemDTO, 0)
	for _, agent := range list {
		items = append(items, toItemDTO(agent))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Ref < items[j].Ref })
	return SourceDetail{Source: toSourceDTO(src), Items: items}, nil
}

func toItemDTO(agent domain.Agent) SourceItemDTO {
	meta := agents.ParseKagentMeta(agent.SourceMeta)
	item := SourceItemDTO{
		Ref:         agent.SourceRef,
		Name:        agent.Name,
		State:       agent.SourceState,
		AgentID:     agent.ID,
		AgentName:   agent.Name,
		AgentURL:    agent.URL,
		AgentStatus: agent.Status,
	}
	if meta != nil {
		item.Template = meta.Template
		item.Ready = meta.Ready
		item.Name = meta.Name
		if meta.Model != nil {
			if meta.Model.Provider != "" {
				item.Model = meta.Model.Provider + "/" + meta.Model.Model
			} else {
				item.Model = meta.Model.Model
			}
		}
	}
	return item
}

// Create validates and stores a source, optionally running the first sync.
func (s *Service) Create(ctx context.Context, actor agents.Actor, in CreateInput) (SourceDTO, *SyncResult, error) {
	if !s.inCluster && (strings.TrimSpace(in.ClusterID) == "" || strings.TrimSpace(in.ClusterID) == domain.KubeClusterBuiltInID) {
		return SourceDTO{}, nil, apperr.Invalid("仅支持在 Kubernetes 集群内发现内置集群的 kagent；外部集群请通过 Kube Admin 添加连接")
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	src, err := s.normalize(domain.AgentSource{
		Name:              in.Name,
		Kind:              domain.AgentSourceKindKagent,
		ClusterID:         in.ClusterID,
		Namespace:         in.Namespace,
		ControllerURL:     in.ControllerURL,
		ConsoleURL:        in.ConsoleURL,
		SyncInterval:      in.SyncInterval,
		DefaultAccessMode: in.DefaultAccessMode,
		Enabled:           enabled,
	})
	if err != nil {
		return SourceDTO{}, nil, err
	}
	if _, err := db.GetAgentSourceByNameInCluster(ctx, s.db, src.ClusterID, src.Name); err == nil {
		return SourceDTO{}, nil, apperr.Conflict("该名称的 Kagent 关联已存在")
	} else if !errors.Is(err, db.ErrAgentSourceNotFound) {
		return SourceDTO{}, nil, apperr.Internal(err)
	}
	now := s.now()
	src.ID = domain.NewID("src")
	src.Status = domain.AgentSourceStatusUnknown
	src.CreatedBy = actor.User.ID
	src.CreatedAt = now
	src.UpdatedAt = now
	if err := db.CreateAgentSource(ctx, s.db, src); err != nil {
		if db.IsUniqueViolation(err) {
			return SourceDTO{}, nil, apperr.Conflict("该命名空间与 controller 地址的关联已存在")
		}
		return SourceDTO{}, nil, apperr.Internal(err)
	}
	s.record(actor, audit.ActionAgentSourceCreate, src.ID, domain.AuditOutcomeSuccess, "", map[string]any{
		"cluster_id":     src.ClusterID,
		"name":           src.Name,
		"namespace":      src.Namespace,
		"controller_url": src.ControllerURL,
	})

	var syncRes *SyncResult
	if in.Sync {
		res, syncErr := s.SyncNow(ctx, actor, src.ID)
		if syncErr != nil && !errors.Is(syncErr, ErrSyncBusy) {
			// The source exists; surface the sync failure in its result rather
			// than losing the created row.
			s.log.Warn("kagent source initial sync failed", "source", src.ID, "err", syncErr)
			res.Errors = append(res.Errors, truncate(syncErr.Error(), 500))
		}
		syncRes = &res
	}
	reloaded, err := db.GetAgentSource(ctx, s.db, src.ID)
	if err != nil {
		return SourceDTO{}, syncRes, apperr.Internal(err)
	}
	return toSourceDTO(reloaded), syncRes, nil
}

// Update applies a partial source update, optionally syncing afterwards.
func (s *Service) Update(ctx context.Context, actor agents.Actor, id string, in UpdateInput) (SourceDTO, *SyncResult, error) {
	src, err := db.GetAgentSource(ctx, s.db, strings.TrimSpace(id))
	if errors.Is(err, db.ErrAgentSourceNotFound) {
		return SourceDTO{}, nil, ErrNotFound
	}
	if err != nil {
		return SourceDTO{}, nil, apperr.Internal(err)
	}
	previousNamespace := src.Namespace
	if in.Name != nil {
		src.Name = *in.Name
	}
	if in.Namespace != nil {
		src.Namespace = *in.Namespace
	}
	if in.ControllerURL != nil {
		src.ControllerURL = *in.ControllerURL
	}
	if in.ConsoleURL != nil {
		src.ConsoleURL = *in.ConsoleURL
	}
	if in.SyncInterval != nil {
		src.SyncInterval = *in.SyncInterval
	}
	if in.DefaultAccessMode != nil {
		src.DefaultAccessMode = *in.DefaultAccessMode
	}
	if in.Enabled != nil {
		src.Enabled = *in.Enabled
	}
	src, err = s.normalize(src)
	if err != nil {
		return SourceDTO{}, nil, err
	}
	if src.Namespace != previousNamespace && src.AgentCount > 0 {
		return SourceDTO{}, nil, apperr.Conflict("该关联已有 Agent，不能修改命名空间；请先删除关联或保持原命名空间")
	}
	src.UpdatedAt = s.now()
	if err := db.UpdateAgentSource(ctx, s.db, src); err != nil {
		if db.IsUniqueViolation(err) {
			return SourceDTO{}, nil, apperr.Conflict("该名称或命名空间+controller 地址的关联已存在")
		}
		if errors.Is(err, db.ErrAgentSourceNotFound) {
			return SourceDTO{}, nil, ErrNotFound
		}
		return SourceDTO{}, nil, apperr.Internal(err)
	}
	s.record(actor, audit.ActionAgentSourceUpdate, src.ID, domain.AuditOutcomeSuccess, "", map[string]any{
		"cluster_id": src.ClusterID,
		"name":       src.Name,
		"namespace":  src.Namespace,
		"enabled":    src.Enabled,
	})
	var syncRes *SyncResult
	if in.Sync {
		res, syncErr := s.SyncNow(ctx, actor, src.ID)
		if syncErr != nil && !errors.Is(syncErr, ErrSyncBusy) {
			s.log.Warn("kagent source sync after update failed", "source", src.ID, "err", syncErr)
			res.Errors = append(res.Errors, truncate(syncErr.Error(), 500))
		}
		syncRes = &res
	}
	reloaded, err := db.GetAgentSource(ctx, s.db, src.ID)
	if err != nil {
		return SourceDTO{}, syncRes, apperr.Internal(err)
	}
	return toSourceDTO(reloaded), syncRes, nil
}

// Delete removes a source and unlinks its agents (the agents stay).
func (s *Service) Delete(ctx context.Context, actor agents.Actor, id string) (int64, error) {
	src, err := db.GetAgentSource(ctx, s.db, strings.TrimSpace(id))
	if errors.Is(err, db.ErrAgentSourceNotFound) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, apperr.Internal(err)
	}
	unlinked, err := s.agents.UnlinkSource(ctx, src.ID)
	if err != nil {
		return 0, err
	}
	if err := db.DeleteAgentSource(ctx, s.db, src.ID); err != nil {
		if errors.Is(err, db.ErrAgentSourceNotFound) {
			return 0, ErrNotFound
		}
		return 0, apperr.Internal(err)
	}
	s.record(actor, audit.ActionAgentSourceDelete, src.ID, domain.AuditOutcomeSuccess, "", map[string]any{
		"cluster_id": src.ClusterID,
		"name":       src.Name,
		"unlinked":   unlinked,
	})
	return unlinked, nil
}

// ErrSyncBusy reports that another sync of the same source is already running.
var ErrSyncBusy = apperr.Conflict("该 Kagent 关联正在同步，请稍后再试")

// SyncNow runs one sync for a source (manual path, always audited).
func (s *Service) SyncNow(ctx context.Context, actor agents.Actor, id string) (SyncResult, error) {
	src, err := db.GetAgentSource(ctx, s.db, strings.TrimSpace(id))
	if errors.Is(err, db.ErrAgentSourceNotFound) {
		return SyncResult{}, ErrNotFound
	}
	if err != nil {
		return SyncResult{}, apperr.Internal(err)
	}
	release, ok := s.tryLock(src.ID)
	if !ok {
		return SyncResult{}, ErrSyncBusy
	}
	defer release()
	syncCtx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	return s.syncSource(syncCtx, src, actor, true)
}

func (s *Service) normalize(src domain.AgentSource) (domain.AgentSource, error) {
	src.Name = strings.TrimSpace(src.Name)
	src.ClusterID = strings.TrimSpace(src.ClusterID)
	if src.ClusterID == "" {
		src.ClusterID = domain.KubeClusterBuiltInID
	}
	src.Namespace = strings.TrimSpace(src.Namespace)
	src.ControllerURL = strings.TrimRight(strings.TrimSpace(src.ControllerURL), "/")
	src.ConsoleURL = strings.TrimRight(strings.TrimSpace(src.ConsoleURL), "/")
	src.Kind = domain.AgentSourceKindKagent
	src.DefaultAccessMode = strings.TrimSpace(src.DefaultAccessMode)
	if src.DefaultAccessMode == "" {
		src.DefaultAccessMode = domain.AgentAccessRestricted
	}
	if src.DefaultAccessMode != domain.AgentAccessRestricted && src.DefaultAccessMode != domain.AgentAccessOpen {
		return src, apperr.Invalid("默认权限只能是 restricted 或 open")
	}
	if src.Name == "" || len(src.Name) > 64 {
		return src, apperr.Invalid("关联名称不能为空且不超过 64 个字符")
	}
	if src.Namespace == "" {
		src.Namespace = "kagent"
	}
	if len(src.Namespace) > 63 || !kubeNamespacePattern.MatchString(src.Namespace) {
		return src, apperr.Invalid("命名空间必须是小写 Kubernetes 标签")
	}
	u, err := url.Parse(src.ControllerURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return src, apperr.Invalid("controller 地址必须是 http(s) 绝对地址")
	}
	if src.ConsoleURL != "" {
		u, err := url.Parse(src.ConsoleURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
			return src, apperr.Invalid("Kagent UI 地址必须是 http(s) 绝对地址")
		}
	}
	if src.SyncInterval <= 0 {
		src.SyncInterval = 300
	}
	if src.SyncInterval < 60 || src.SyncInterval > 86400 {
		return src, apperr.Invalid("同步间隔必须在 60 到 86400 秒之间")
	}
	return src, nil
}

func (s *Service) tryLock(sourceID string) (func(), bool) {
	s.lockMu.Lock()
	if _, busy := s.locks[sourceID]; busy {
		s.lockMu.Unlock()
		return nil, false
	}
	s.locks[sourceID] = struct{}{}
	s.lockMu.Unlock()
	return func() {
		s.lockMu.Lock()
		delete(s.locks, sourceID)
		s.lockMu.Unlock()
	}, true
}

func (s *Service) record(actor agents.Actor, action, targetID, outcome, reason string, detail map[string]any) {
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
	_ = s.audit.Record(context.Background(), audit.Event{
		ActorUserID: actor.User.ID,
		ActorType:   actorType,
		Action:      action,
		TargetType:  "agent_source",
		TargetID:    targetID,
		Outcome:     outcome,
		Reason:      reason,
		DetailJSON:  detailJSON,
		IP:          actor.IP,
		UserAgent:   actor.UserAgent,
		TraceID:     actor.TraceID,
	})
}

// EnsureBootstrapSource creates the source named by KAGENT_SOURCE_NAME when it
// does not exist yet. An existing row is never overwritten: console edits win.
func (s *Service) EnsureBootstrapSource(ctx context.Context) error {
	if s.cfg == nil || !s.inCluster {
		return nil
	}
	name := strings.TrimSpace(s.cfg.KagentSourceName)
	if name == "" {
		return nil
	}
	if _, err := db.GetAgentSourceByNameInCluster(ctx, s.db, domain.KubeClusterBuiltInID, name); err == nil {
		return nil
	} else if !errors.Is(err, db.ErrAgentSourceNotFound) {
		return fmt.Errorf("load bootstrap kagent source: %w", err)
	}
	now := s.now()
	src := domain.AgentSource{
		ID:                domain.NewID("src"),
		Name:              name,
		Kind:              domain.AgentSourceKindKagent,
		ClusterID:         domain.KubeClusterBuiltInID,
		Namespace:         s.cfg.KagentSourceNamespace,
		ControllerURL:     s.cfg.KagentSourceControllerURL,
		SyncInterval:      int(s.cfg.KagentSourceSyncInterval / time.Second),
		DefaultAccessMode: domain.AgentAccessRestricted,
		Enabled:           true,
		Status:            domain.AgentSourceStatusUnknown,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	src, err := s.normalize(src)
	if err != nil {
		return err
	}
	if err := db.CreateAgentSource(ctx, s.db, src); err != nil {
		if db.IsUniqueViolation(err) {
			return nil
		}
		return fmt.Errorf("create bootstrap kagent source: %w", err)
	}
	s.record(agents.Actor{ActorType: "system"}, audit.ActionAgentSourceCreate, src.ID, domain.AuditOutcomeSuccess, "bootstrap", map[string]any{
		"cluster_id":     src.ClusterID,
		"name":           src.Name,
		"namespace":      src.Namespace,
		"controller_url": src.ControllerURL,
	})
	s.log.Info("bootstrapped kagent source", "source", src.ID, "namespace", src.Namespace)
	return nil
}

// StartScheduler runs due sources once a minute. KAGENT_SYNC_ENABLED=0 turns
// the background loop off while leaving manual sync available.
func (s *Service) StartScheduler(ctx context.Context) {
	if s.cfg != nil && !s.cfg.KagentSyncEnabled {
		s.log.Info("kagent scheduler disabled")
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		s.syncDue(ctx)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.syncDue(ctx)
			}
		}
	}()
}

func (s *Service) syncDue(ctx context.Context) {
	due, err := db.DueAgentSources(ctx, s.db, domain.MS(s.now()))
	if err != nil {
		s.log.Warn("list due kagent sources failed", "err", err)
		return
	}
	for _, src := range due {
		release, ok := s.tryLock(src.ID)
		if !ok {
			continue
		}
		syncCtx, cancel := context.WithTimeout(ctx, syncTimeout)
		res, err := s.syncSource(syncCtx, src, agents.Actor{ActorType: "system"}, false)
		cancel()
		release()
		if err != nil {
			s.log.Warn("kagent source sync failed", "source", src.ID, "err", err)
			continue
		}
		if res.Created+res.Adopted+res.Updated+res.Missing+res.URLChanged+res.AuthCleared > 0 {
			s.log.Info("kagent source synced", "source", src.ID,
				"scanned", res.Scanned, "created", res.Created, "adopted", res.Adopted,
				"updated", res.Updated, "missing", res.Missing)
		}
	}
}
