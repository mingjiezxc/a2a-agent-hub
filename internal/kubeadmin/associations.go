package kubeadmin

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

// AssociationDTO is the unified Kube Admin representation of a kagent or
// agentgateway association.
type AssociationDTO struct {
	ID                string     `json:"id"`
	Kind              string     `json:"kind"`
	Name              string     `json:"name"`
	ClusterID         string     `json:"cluster_id"`
	ClusterName       string     `json:"cluster_name,omitempty"`
	Namespace         string     `json:"namespace"`
	Status            string     `json:"status"`
	StatusDetail      string     `json:"status_detail"`
	Enabled           bool       `json:"enabled"`
	ControllerURL     string     `json:"controller_url,omitempty"`
	ConsoleURL        string     `json:"console_url,omitempty"`
	GatewayName       string     `json:"gateway_name,omitempty"`
	GatewayClass      string     `json:"gateway_class,omitempty"`
	SyncInterval      int        `json:"sync_interval,omitempty"`
	DefaultAccessMode string     `json:"default_access_mode,omitempty"`
	AgentCount        int        `json:"agent_count,omitempty"`
	MissingCount      int        `json:"missing_count,omitempty"`
	LastSyncedAt      *time.Time `json:"last_synced_at"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func associationFromKagent(src kagent.SourceDTO, clusterName string) AssociationDTO {
	return AssociationDTO{
		ID: src.ID, Kind: "kagent", Name: src.Name,
		ClusterID: src.ClusterID, ClusterName: clusterName,
		Namespace: src.Namespace,
		Status:    src.Status, StatusDetail: src.StatusDetail, Enabled: src.Enabled,
		ControllerURL: src.ControllerURL, ConsoleURL: src.ConsoleURL,
		SyncInterval: src.SyncInterval, DefaultAccessMode: src.DefaultAccessMode,
		AgentCount: src.AgentCount, MissingCount: src.MissingCount,
		LastSyncedAt: src.LastSyncedAt, CreatedAt: src.CreatedAt, UpdatedAt: src.UpdatedAt,
	}
}

func associationFromGateway(src domain.AgentgatewaySource, clusterName string) AssociationDTO {
	return AssociationDTO{
		ID: src.ID, Kind: "agentgateway", Name: src.Name,
		ClusterID: src.ClusterID, ClusterName: clusterName,
		Namespace: src.Namespace,
		Status:    src.Status, StatusDetail: src.StatusDetail, Enabled: src.Enabled,
		GatewayName: src.GatewayName, GatewayClass: src.GatewayClass,
		LastSyncedAt: src.LastSyncedAt, CreatedAt: src.CreatedAt, UpdatedAt: src.UpdatedAt,
	}
}

// AssociationDetail adds type-specific workspace data.
type AssociationDetail struct {
	Association AssociationDTO         `json:"association"`
	Items       []kagent.SourceItemDTO `json:"items,omitempty"`
	KagentUI    *KagentUIInfo          `json:"kagent_ui,omitempty"`
}

// AssociationInput is the create/update payload for both association kinds.
type AssociationInput struct {
	Kind              string `json:"kind"`
	Name              string `json:"name"`
	Namespace         string `json:"namespace"`
	ControllerURL     string `json:"controller_url"`
	ConsoleURL        string `json:"console_url"`
	GatewayName       string `json:"gateway_name"`
	SyncInterval      int    `json:"sync_interval"`
	DefaultAccessMode string `json:"default_access_mode"`
	Enabled           *bool  `json:"enabled"`
	Sync              bool   `json:"sync"`
}

// AssociationPatch is the PATCH payload. Pointer fields preserve omitted values.
type AssociationPatch struct {
	Name              *string `json:"name"`
	ConsoleURL        *string `json:"console_url"`
	ControllerURL     *string `json:"controller_url"`
	SyncInterval      *int    `json:"sync_interval"`
	DefaultAccessMode *string `json:"default_access_mode"`
	Enabled           *bool   `json:"enabled"`
	Sync              bool    `json:"sync"`
}

// ListAssociations returns both association tables in a stable order.
func (s *Service) ListAssociations(ctx context.Context) ([]AssociationDTO, error) {
	out := []AssociationDTO{}
	clusterID := s.currentClusterID()
	clusterName := s.currentClusterName()
	if s.kagent != nil {
		rows, err := s.kagent.ListByCluster(ctx, clusterID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			out = append(out, associationFromKagent(row, clusterName))
		}
	}
	rows, err := db.ListAgentgatewaySourcesByCluster(ctx, s.db, clusterID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	for _, row := range rows {
		out = append(out, associationFromGateway(row, clusterName))
	}
	return out, nil
}

// GetAssociation returns one association and its workspace metadata.
func (s *Service) GetAssociation(ctx context.Context, kind, id string) (AssociationDetail, error) {
	switch kind {
	case "kagent":
		if s.kagent == nil {
			return AssociationDetail{}, apperr.NotFound("Kagent 关联不存在")
		}
		detail, err := s.kagent.Get(ctx, id)
		if err != nil {
			return AssociationDetail{}, err
		}
		if detail.Source.ClusterID != s.currentClusterID() {
			return AssociationDetail{}, apperr.NotFound("Kagent 关联不存在")
		}
		res := AssociationDetail{
			Association: associationFromKagent(detail.Source, s.currentClusterName()),
			Items:       detail.Items,
		}
		if s.kube != nil {
			res.KagentUI = s.kagentUIInfo(ctx, detail.Source)
		}
		return res, nil
	case "agentgateway":
		row, err := db.GetAgentgatewaySource(ctx, s.db, id)
		if errors.Is(err, db.ErrAgentgatewaySourceNotFound) {
			return AssociationDetail{}, apperr.NotFound("Agentgateway 关联不存在")
		}
		if err != nil {
			return AssociationDetail{}, apperr.Internal(err)
		}
		if row.ClusterID != s.currentClusterID() {
			return AssociationDetail{}, apperr.NotFound("Agentgateway 关联不存在")
		}
		return AssociationDetail{Association: associationFromGateway(row, s.currentClusterName())}, nil
	default:
		return AssociationDetail{}, apperr.NotFound("关联不存在")
	}
}

func (s *Service) createKagentAssociation(ctx context.Context, actor agents.Actor, in AssociationInput) (AssociationDTO, error) {
	if s.kagent == nil {
		return AssociationDTO{}, apperr.Invalid("当前实例未启用 kagent 关联")
	}
	if err := s.requireKube(); err != nil {
		return AssociationDTO{}, err
	}
	ns := strings.TrimSpace(in.Namespace)
	if ns == "" {
		return AssociationDTO{}, apperr.Invalid("命名空间不能为空")
	}
	requested := strings.TrimRight(strings.TrimSpace(in.ControllerURL), "/")
	controllerURL := ""
	if s.currentClusterID() == domain.KubeClusterBuiltInID {
		services, err := s.servicesInNamespace(ctx, ns)
		if err != nil {
			return AssociationDTO{}, writeError(err, "命名空间不存在", "关联冲突", "无法读取 kagent Service", "读取 kagent Service 失败")
		}
		discoveredURL, _, _ := findControllerURL(services, ns)
		if discoveredURL == "" {
			return AssociationDTO{}, apperr.Invalid("该命名空间未发现 kagent-controller Service，不能建立关联")
		}
		if requested != "" && requested != discoveredURL {
			return AssociationDTO{}, apperr.Invalid("内置集群的 controller 地址应与当前发现的 Service 一致，请刷新发现结果")
		}
		controllerURL = discoveredURL
	} else {
		if requested == "" {
			return AssociationDTO{}, apperr.Invalid("外部集群必须填写 Hub 可访问的 kagent Controller 地址")
		}
		controllerURL = requested
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "kagent-" + ns
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	src, _, err := s.kagent.Create(ctx, actor, kagent.CreateInput{
		Name:              name,
		ClusterID:         s.currentClusterID(),
		Namespace:         ns,
		ControllerURL:     controllerURL,
		ConsoleURL:        in.ConsoleURL,
		SyncInterval:      in.SyncInterval,
		DefaultAccessMode: in.DefaultAccessMode,
		Enabled:           &enabled,
		Sync:              in.Sync,
	})
	if err != nil {
		return AssociationDTO{}, err
	}
	s.record(ctx, actor, audit.ActionKubeAssociationCreate, "kube_association", src.ID, domain.AuditOutcomeSuccess, "",
		map[string]any{"kind": "kagent", "namespace": ns, "controller_url": controllerURL})
	return associationFromKagent(src, s.currentClusterName()), nil
}

func (s *Service) createGatewayAssociation(ctx context.Context, actor agents.Actor, in AssociationInput) (AssociationDTO, error) {
	if err := s.requireKube(); err != nil {
		return AssociationDTO{}, err
	}
	ns := strings.TrimSpace(in.Namespace)
	gateway := strings.TrimSpace(in.GatewayName)
	if ns == "" || gateway == "" {
		return AssociationDTO{}, apperr.Invalid("命名空间与 Gateway 名称不能为空")
	}
	info, err := s.inspectGateway(ctx, ns, gateway)
	if err != nil {
		return AssociationDTO{}, writeError(err, "Gateway 不存在", "关联冲突", "无法读取 Gateway", "读取 Gateway 失败")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "gateway-" + ns + "-" + gateway
	}
	if len(name) > 64 {
		return AssociationDTO{}, apperr.Invalid("关联名称不能超过 64 个字符")
	}
	if _, err := db.GetAgentgatewaySourceByNameInCluster(ctx, s.db, s.currentClusterID(), name); err == nil {
		return AssociationDTO{}, apperr.Conflict("该名称的 Agentgateway 关联已存在")
	} else if !errors.Is(err, db.ErrAgentgatewaySourceNotFound) {
		return AssociationDTO{}, apperr.Internal(err)
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := s.now().UTC()
	src := domain.AgentgatewaySource{
		ID: domain.NewID("gws"), Name: name, ClusterID: s.currentClusterID(), Namespace: ns, GatewayName: gateway,
		GatewayClass: info.GatewayClass, Enabled: enabled, Status: domain.AgentSourceStatusOK,
		CreatedBy: actor.User.ID, CreatedAt: now, UpdatedAt: now,
	}
	if !info.Ready {
		src.Status = "error"
		src.StatusDetail = info.Detail
	}
	if err := db.CreateAgentgatewaySource(ctx, s.db, src); err != nil {
		if db.IsUniqueViolation(err) {
			return AssociationDTO{}, apperr.Conflict("该 Gateway 已被关联")
		}
		return AssociationDTO{}, apperr.Internal(err)
	}
	s.record(ctx, actor, audit.ActionKubeAssociationCreate, "kube_association", src.ID, domain.AuditOutcomeSuccess, "",
		map[string]any{"kind": "agentgateway", "namespace": ns, "gateway": gateway})
	return associationFromGateway(src, s.currentClusterName()), nil
}

// CreateAssociation creates a kagent or agentgateway association.
func (s *Service) CreateAssociation(ctx context.Context, actor agents.Actor, in AssociationInput) (AssociationDTO, error) {
	switch strings.TrimSpace(in.Kind) {
	case "kagent":
		return s.createKagentAssociation(ctx, actor, in)
	case "agentgateway":
		return s.createGatewayAssociation(ctx, actor, in)
	default:
		return AssociationDTO{}, apperr.Invalid("关联类型只能是 kagent 或 agentgateway")
	}
}

// UpdateAssociation applies a partial update to one association.
func (s *Service) UpdateAssociation(ctx context.Context, actor agents.Actor, kind, id string, in AssociationPatch) (AssociationDTO, error) {
	switch kind {
	case "kagent":
		if s.kagent == nil {
			return AssociationDTO{}, apperr.NotFound("Kagent 关联不存在")
		}
		existing, err := s.kagent.Get(ctx, id)
		if err != nil {
			return AssociationDTO{}, err
		}
		if existing.Source.ClusterID != s.currentClusterID() {
			return AssociationDTO{}, apperr.NotFound("Kagent 关联不存在")
		}
		src, _, err := s.kagent.Update(ctx, actor, id, kagent.UpdateInput{
			Name: in.Name, ControllerURL: in.ControllerURL, ConsoleURL: in.ConsoleURL,
			SyncInterval: in.SyncInterval, DefaultAccessMode: in.DefaultAccessMode,
			Enabled: in.Enabled, Sync: in.Sync,
		})
		if err != nil {
			return AssociationDTO{}, err
		}
		s.record(ctx, actor, audit.ActionKubeAssociationUpdate, "kube_association", id, domain.AuditOutcomeSuccess, "",
			map[string]any{"kind": "kagent"})
		return associationFromKagent(src, s.currentClusterName()), nil
	case "agentgateway":
		row, err := db.GetAgentgatewaySource(ctx, s.db, id)
		if errors.Is(err, db.ErrAgentgatewaySourceNotFound) {
			return AssociationDTO{}, apperr.NotFound("Agentgateway 关联不存在")
		}
		if err != nil {
			return AssociationDTO{}, apperr.Internal(err)
		}
		if row.ClusterID != s.currentClusterID() {
			return AssociationDTO{}, apperr.NotFound("Agentgateway 关联不存在")
		}
		if in.ControllerURL != nil || in.SyncInterval != nil || in.DefaultAccessMode != nil || in.ConsoleURL != nil {
			return AssociationDTO{}, apperr.Invalid("Agentgateway 关联不支持这些 kagent 设置")
		}
		if in.Name != nil {
			row.Name = strings.TrimSpace(*in.Name)
			if row.Name == "" || len(row.Name) > 64 {
				return AssociationDTO{}, apperr.Invalid("关联名称不能为空且不超过 64 个字符")
			}
		}
		if in.Enabled != nil {
			row.Enabled = *in.Enabled
		}
		if s.kube != nil {
			info, inspectErr := s.inspectGateway(ctx, row.Namespace, row.GatewayName)
			switch {
			case inspectErr == nil:
				row.GatewayClass = info.GatewayClass
				if info.Ready {
					row.Status = domain.AgentSourceStatusOK
					row.StatusDetail = ""
				} else {
					row.Status = "error"
					row.StatusDetail = info.Detail
				}
			case kube.IsNotFound(inspectErr):
				row.Status = "missing"
				row.StatusDetail = "Gateway 不存在"
			default:
				row.Status = "error"
				row.StatusDetail = truncate(inspectErr.Error(), 300)
			}
			now := s.now().UTC()
			row.LastSyncedAt = &now
		}
		row.UpdatedAt = s.now().UTC()
		if err := db.UpdateAgentgatewaySource(ctx, s.db, row); err != nil {
			if db.IsUniqueViolation(err) {
				return AssociationDTO{}, apperr.Conflict("该名称的 Agentgateway 关联已存在")
			}
			return AssociationDTO{}, apperr.Internal(err)
		}
		s.record(ctx, actor, audit.ActionKubeAssociationUpdate, "kube_association", id, domain.AuditOutcomeSuccess, "",
			map[string]any{"kind": "agentgateway"})
		return associationFromGateway(row, s.currentClusterName()), nil
	default:
		return AssociationDTO{}, apperr.NotFound("关联不存在")
	}
}

// DeleteAssociation removes an association without deleting cluster resources.
func (s *Service) DeleteAssociation(ctx context.Context, actor agents.Actor, kind, id string) (int, error) {
	switch kind {
	case "kagent":
		if s.kagent == nil {
			return 0, apperr.NotFound("Kagent 关联不存在")
		}
		existing, err := s.kagent.Get(ctx, id)
		if err != nil {
			return 0, err
		}
		if existing.Source.ClusterID != s.currentClusterID() {
			return 0, apperr.NotFound("Kagent 关联不存在")
		}
		n, err := s.kagent.Delete(ctx, actor, id)
		if err != nil {
			return 0, err
		}
		s.record(ctx, actor, audit.ActionKubeAssociationDelete, "kube_association", id, domain.AuditOutcomeSuccess, "",
			map[string]any{"kind": "kagent"})
		return int(n), nil
	case "agentgateway":
		row, err := db.GetAgentgatewaySource(ctx, s.db, id)
		if errors.Is(err, db.ErrAgentgatewaySourceNotFound) {
			return 0, apperr.NotFound("Agentgateway 关联不存在")
		}
		if err != nil {
			return 0, apperr.Internal(err)
		}
		if row.ClusterID != s.currentClusterID() {
			return 0, apperr.NotFound("Agentgateway 关联不存在")
		}
		if err := db.DeleteAgentgatewaySource(ctx, s.db, id); err != nil {
			return 0, apperr.Internal(err)
		}
		s.record(ctx, actor, audit.ActionKubeAssociationDelete, "kube_association", id, domain.AuditOutcomeSuccess, "",
			map[string]any{"kind": "agentgateway", "gateway": row.GatewayName})
		return 0, nil
	default:
		return 0, apperr.NotFound("关联不存在")
	}
}

// SyncAssociation refreshes one association's status (and kagent agents).
func (s *Service) SyncAssociation(ctx context.Context, actor agents.Actor, kind, id string) (AssociationDTO, error) {
	switch kind {
	case "kagent":
		if s.kagent == nil {
			return AssociationDTO{}, apperr.NotFound("Kagent 关联不存在")
		}
		existing, err := s.kagent.Get(ctx, id)
		if err != nil {
			return AssociationDTO{}, err
		}
		if existing.Source.ClusterID != s.currentClusterID() {
			return AssociationDTO{}, apperr.NotFound("Kagent 关联不存在")
		}
		if _, err := s.kagent.SyncNow(ctx, actor, id); err != nil {
			return AssociationDTO{}, err
		}
		detail, err := s.kagent.Get(ctx, id)
		if err != nil {
			return AssociationDTO{}, err
		}
		s.record(ctx, actor, audit.ActionKubeAssociationSync, "kube_association", id, domain.AuditOutcomeSuccess, "",
			map[string]any{"kind": "kagent"})
		return associationFromKagent(detail.Source, s.currentClusterName()), nil
	case "agentgateway":
		row, err := db.GetAgentgatewaySource(ctx, s.db, id)
		if errors.Is(err, db.ErrAgentgatewaySourceNotFound) {
			return AssociationDTO{}, apperr.NotFound("Agentgateway 关联不存在")
		}
		if err != nil {
			return AssociationDTO{}, apperr.Internal(err)
		}
		if row.ClusterID != s.currentClusterID() {
			return AssociationDTO{}, apperr.NotFound("Agentgateway 关联不存在")
		}
		now := s.now().UTC()
		if s.kube == nil {
			if err := s.requireKube(); err != nil {
				return AssociationDTO{}, err
			}
		}
		info, inspectErr := s.inspectGateway(ctx, row.Namespace, row.GatewayName)
		switch {
		case inspectErr == nil && info.Ready:
			row.Status = domain.AgentSourceStatusOK
			row.StatusDetail = ""
		case inspectErr == nil:
			row.Status = "error"
			row.StatusDetail = info.Detail
		case kube.IsNotFound(inspectErr):
			row.Status = "missing"
			row.StatusDetail = "Gateway 已不存在"
		default:
			row.Status = "error"
			row.StatusDetail = truncate(inspectErr.Error(), 300)
		}
		row.LastSyncedAt = &now
		row.UpdatedAt = now
		if err := db.UpdateAgentgatewaySourceStatus(ctx, s.db, row.ID, row.Status, row.StatusDetail, now); err != nil {
			return AssociationDTO{}, apperr.Internal(err)
		}
		s.record(ctx, actor, audit.ActionKubeAssociationSync, "kube_association", id, domain.AuditOutcomeSuccess, "",
			map[string]any{"kind": "agentgateway", "status": row.Status})
		return associationFromGateway(row, s.currentClusterName()), nil
	default:
		return AssociationDTO{}, apperr.NotFound("关联不存在")
	}
}

func (s *Service) servicesInNamespace(ctx context.Context, namespace string) ([]serviceSummary, error) {
	items, err := s.kube.List(ctx, kube.Services, namespace)
	if err != nil {
		return nil, err
	}
	return parseServices(items), nil
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}
