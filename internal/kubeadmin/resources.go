package kubeadmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

type resourceDescriptor struct {
	Type            string
	Label           string
	Resource        kube.Resource
	APIVersion      string
	Kind            string
	AssociationKind string
	AllowedKeys     []string
	RequiredKeys    []string
}

// CatalogEntry describes one resource type's concrete Kubernetes kind and the
// spec fields the editor may submit.
type CatalogEntry struct {
	Type            string   `json:"type"`
	Label           string   `json:"label"`
	APIVersion      string   `json:"api_version"`
	Kind            string   `json:"kind"`
	AssociationKind string   `json:"association_kind"`
	AllowedKeys     []string `json:"allowed_keys"`
	RequiredKeys    []string `json:"required_keys"`
}

// Catalog resolves a logical resource type against the installed CRDs.
func (s *Service) Catalog(ctx context.Context, resourceType string) (CatalogEntry, error) {
	desc, err := s.descriptor(ctx, resourceType)
	if err != nil {
		return CatalogEntry{}, err
	}
	return CatalogEntry{
		Type: desc.Type, Label: desc.Label, APIVersion: desc.APIVersion, Kind: desc.Kind,
		AssociationKind: desc.AssociationKind, AllowedKeys: desc.AllowedKeys, RequiredKeys: desc.RequiredKeys,
	}, nil
}

// ResourceSummary is one item in a resource tab.
type ResourceSummary struct {
	Name            string   `json:"name"`
	Namespace       string   `json:"namespace"`
	APIVersion      string   `json:"api_version"`
	Kind            string   `json:"kind"`
	Managed         bool     `json:"managed"`
	Origin          string   `json:"origin,omitempty"`
	Association     string   `json:"association,omitempty"`
	ResourceType    string   `json:"resource_type,omitempty"`
	ExternalManager bool     `json:"external_manager"`
	Status          string   `json:"status,omitempty"`
	Conditions      []string `json:"conditions,omitempty"`
}

// ResourceDetail includes the filtered editable spec and read-only conditions.
type ResourceDetail struct {
	ResourceSummary
	Spec            map[string]any `json:"spec"`
	ResourceVersion string         `json:"resource_version"`
	StatusDetail    string         `json:"status_detail,omitempty"`
}

// ResourceApply is the PUT/preview payload.
type ResourceApply struct {
	Association     string         `json:"association"`
	Spec            map[string]any `json:"spec"`
	ResourceVersion string         `json:"resource_version"`
	Adopt           bool           `json:"adopt"`
}

// ResourcePreview is the non-mutating dry-run result.
type ResourcePreview struct {
	Valid           bool           `json:"valid"`
	Error           string         `json:"error,omitempty"`
	Action          string         `json:"action"`
	APIVersion      string         `json:"api_version"`
	Kind            string         `json:"kind"`
	Namespace       string         `json:"namespace"`
	Name            string         `json:"name"`
	Spec            map[string]any `json:"spec"`
	ResourceVersion string         `json:"resource_version,omitempty"`
}

func (s *Service) gatewayModelDescriptor(ctx context.Context) (resourceDescriptor, error) {
	resources, err := s.kube.ServerResources(ctx, "agentgateway.dev", "v1alpha1")
	if err != nil {
		if kube.IsNotFound(err) {
			return resourceDescriptor{}, apperr.Invalid("集群未安装 agentgateway.dev/v1alpha1 CRD")
		}
		return resourceDescriptor{}, writeError(err, "CRD 不存在", "CRD 冲突", "无权读取 agentgateway discovery", "读取 agentgateway discovery 失败")
	}
	if resources["agentgatewaymodels"] {
		return resourceDescriptor{
			Type: "gateway.models", Label: "Models", Resource: kube.AgentgatewayModels,
			APIVersion: "agentgateway.dev/v1alpha1", Kind: "AgentgatewayModel",
			AssociationKind: "agentgateway",
			AllowedKeys:     []string{"provider", "virtualModel", "baseURL", "match", "visibility"},
			RequiredKeys:    []string{},
		}, nil
	}
	if resources["agentgatewaybackends"] {
		return resourceDescriptor{
			Type: "gateway.models", Label: "Models", Resource: kube.AgentgatewayBackends,
			APIVersion: "agentgateway.dev/v1alpha1", Kind: "AgentgatewayBackend",
			AssociationKind: "agentgateway",
			AllowedKeys:     []string{"ai"},
			RequiredKeys:    []string{"ai"},
		}, nil
	}
	return resourceDescriptor{}, apperr.Invalid("集群未安装 AgentgatewayModel 或 AgentgatewayBackend CRD")
}

func (s *Service) descriptor(ctx context.Context, resourceType string) (resourceDescriptor, error) {
	if err := s.requireKube(); err != nil {
		return resourceDescriptor{}, err
	}
	switch resourceType {
	case "kagent.models":
		return resourceDescriptor{
			Type: resourceType, Label: "Models", Resource: kube.KagentModels,
			APIVersion: "api.kagent.dev/v1alpha3", Kind: "ModelConfig", AssociationKind: "kagent",
			AllowedKeys:  []string{"provider", "model", "apiKeySecret", "apiKeySecretKey", "openAI", "anthropic", "ollama", "azureOpenAI", "gemini", "mistral", "bedrock", "vertexAI"},
			RequiredKeys: []string{"provider", "model"},
		}, nil
	case "kagent.tools":
		return resourceDescriptor{
			Type: resourceType, Label: "Tools", Resource: kube.KagentMCPs,
			APIVersion: "api.kagent.dev/v1alpha3", Kind: "RemoteMCPServer", AssociationKind: "kagent",
			AllowedKeys:  []string{"url", "protocol", "description", "headersFrom", "tools", "timeout", "allowedNamespaces"},
			RequiredKeys: []string{"url"},
		}, nil
	case "kagent.egress":
		return resourceDescriptor{
			Type: resourceType, Label: "Egress Policies", Resource: kube.KagentEgress,
			APIVersion: "api.kagent.dev/v1alpha3", Kind: "EgressPolicy", AssociationKind: "kagent",
			AllowedKeys:  []string{"destinations"},
			RequiredKeys: []string{"destinations"},
		}, nil
	case "gateway.models":
		return s.gatewayModelDescriptor(ctx)
	case "gateway.routers":
		return resourceDescriptor{
			Type: resourceType, Label: "Routers", Resource: kube.HTTPRoutes,
			APIVersion: "gateway.networking.k8s.io/v1", Kind: "HTTPRoute", AssociationKind: "agentgateway",
			AllowedKeys:  []string{"hostnames", "rules"},
			RequiredKeys: []string{"rules"},
		}, nil
	case "gateway.rules":
		return resourceDescriptor{
			Type: resourceType, Label: "Rules", Resource: kube.AgentgatewayPolicies,
			APIVersion: "agentgateway.dev/v1alpha1", Kind: "AgentgatewayPolicy", AssociationKind: "agentgateway",
			AllowedKeys:  []string{"targetRefs", "traffic", "backend", "frontend"},
			RequiredKeys: []string{"targetRefs"},
		}, nil
	case "gateway.vmcps":
		return resourceDescriptor{
			Type: resourceType, Label: "vMCP", Resource: kube.AgentgatewayBackends,
			APIVersion: "agentgateway.dev/v1alpha1", Kind: "AgentgatewayBackend", AssociationKind: "agentgateway",
			AllowedKeys:  []string{"mcp"},
			RequiredKeys: []string{"mcp"},
		}, nil
	default:
		return resourceDescriptor{}, apperr.NotFound("不支持的资源类型")
	}
}

type associationContext struct {
	ID          string
	Kind        string
	Namespace   string
	GatewayName string
}

func (s *Service) associationFor(ctx context.Context, desc resourceDescriptor, id string) (associationContext, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return associationContext{}, apperr.Invalid("缺少 association")
	}
	switch desc.AssociationKind {
	case "kagent":
		src, err := db.GetAgentSource(ctx, s.db, id)
		if errors.Is(err, db.ErrAgentSourceNotFound) {
			return associationContext{}, apperr.NotFound("Kagent 关联不存在")
		}
		if err != nil {
			return associationContext{}, apperr.Internal(err)
		}
		if src.ClusterID != s.currentClusterID() {
			return associationContext{}, apperr.NotFound("Kagent 关联不存在")
		}
		return associationContext{ID: src.ID, Kind: "kagent", Namespace: src.Namespace}, nil
	case "agentgateway":
		row, err := db.GetAgentgatewaySource(ctx, s.db, id)
		if errors.Is(err, db.ErrAgentgatewaySourceNotFound) {
			return associationContext{}, apperr.NotFound("Agentgateway 关联不存在")
		}
		if err != nil {
			return associationContext{}, apperr.Internal(err)
		}
		if row.ClusterID != s.currentClusterID() {
			return associationContext{}, apperr.NotFound("Agentgateway 关联不存在")
		}
		return associationContext{ID: row.ID, Kind: "agentgateway", Namespace: row.Namespace, GatewayName: row.GatewayName}, nil
	default:
		return associationContext{}, apperr.Invalid("不支持的关联类型")
	}
}

func allowedSpec(spec map[string]any, allowed []string) map[string]any {
	out := map[string]any{}
	for _, key := range allowed {
		if value, ok := spec[key]; ok {
			out[key] = value
		}
	}
	return out
}

func validateResourceSpec(desc resourceDescriptor, spec map[string]any) error {
	if len(spec) == 0 {
		return apperr.Invalid("spec 不能为空")
	}
	allowed := map[string]bool{}
	for _, key := range desc.AllowedKeys {
		allowed[key] = true
	}
	for key := range spec {
		if !allowed[key] {
			return apperr.Invalid("不支持的 spec 字段: " + key)
		}
	}
	for _, key := range desc.RequiredKeys {
		value, ok := spec[key]
		if !ok || value == nil {
			return apperr.Invalid("缺少 spec." + key)
		}
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return apperr.Invalid("spec 无法序列化")
	}
	if len(raw) > 256<<10 {
		return apperr.Invalid("spec 不能超过 256 KiB")
	}
	switch desc.Type {
	case "kagent.models":
		if !nonEmptyString(spec["provider"]) || !nonEmptyString(spec["model"]) {
			return apperr.Invalid("ModelConfig 需要 provider 和 model")
		}
	case "kagent.tools":
		u, err := url.Parse(stringValue(spec["url"]))
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
			return apperr.Invalid("MCP Server 地址必须是 http(s) 绝对地址")
		}
	case "kagent.egress":
		if err := validateEgressDestinations(spec["destinations"]); err != nil {
			return err
		}
	case "gateway.vmcps":
		if _, ok := spec["mcp"].(map[string]any); !ok {
			return apperr.Invalid("vMCP 需要 spec.mcp 对象")
		}
	case "gateway.models":
		if desc.Kind == "AgentgatewayBackend" {
			if _, ok := spec["ai"].(map[string]any); !ok {
				return apperr.Invalid("模型 Backend 需要 spec.ai 对象")
			}
		} else if !nonEmptyString(spec["provider"]) && !nonEmptyString(spec["virtualModel"]) {
			return apperr.Invalid("AgentgatewayModel 需要 provider 或 virtualModel")
		}
	case "gateway.routers":
		if _, ok := spec["rules"].([]any); !ok {
			return apperr.Invalid("HTTPRoute 需要 spec.rules 数组")
		}
	case "gateway.rules":
		if refs, ok := spec["targetRefs"].([]any); !ok || len(refs) == 0 {
			return apperr.Invalid("AgentgatewayPolicy 需要非空 spec.targetRefs 数组")
		}
	}
	return nil
}

func validateEgressDestinations(v any) error {
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return apperr.Invalid("EgressPolicy 需要非空 spec.destinations 数组")
	}
	for _, item := range list {
		dest, ok := item.(map[string]any)
		if !ok {
			return apperr.Invalid("destinations 元素必须是对象")
		}
		origin := stringValue(dest["origin"])
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || (u.Path != "" && u.Path != "/") {
			return apperr.Invalid("Egress origin 必须是 http(s) 目标且不含路径和凭据")
		}
		if auth, ok := dest["authentication"].(map[string]any); ok && auth != nil {
			if _, ok := auth["secretKeyRef"]; !ok {
				if _, actor := auth["actorJwt"]; !actor {
					return apperr.Invalid("Egress authentication 需要 secretKeyRef 或 actorJwt")
				}
			}
		}
	}
	return nil
}

func nonEmptyString(v any) bool { return strings.TrimSpace(stringValue(v)) != "" }

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

func (s *Service) buildResourceObject(desc resourceDescriptor, assoc associationContext, name string, spec map[string]any, meta kube.ObjectMeta, origin string) map[string]any {
	labels := map[string]string{}
	annotations := map[string]string{}
	for k, v := range meta.Labels {
		labels[k] = v
	}
	for k, v := range meta.Annotations {
		annotations[k] = v
	}
	for k, v := range hubLabels(assoc.ID, desc.Type) {
		labels[k] = v
	}
	annotations[annOrigin] = origin
	metadata := map[string]any{
		"name": name, "namespace": assoc.Namespace, "labels": labels, "annotations": annotations,
	}
	if meta.ResourceVersion != "" {
		metadata["resourceVersion"] = meta.ResourceVersion
	}
	desiredSpec := map[string]any{}
	for k, v := range spec {
		desiredSpec[k] = v
	}
	if desc.Type == "gateway.routers" {
		desiredSpec = allowedSpecOnly(desiredSpec, []string{"hostnames", "rules"})
		desiredSpec["parentRefs"] = []any{map[string]any{"name": assoc.GatewayName, "namespace": assoc.Namespace}}
	}
	if desc.Type == "gateway.models" && desc.Kind == "AgentgatewayModel" {
		desiredSpec["parentRefs"] = []any{map[string]any{
			"group": "gateway.networking.k8s.io", "kind": "Gateway",
			"name": assoc.GatewayName, "namespace": assoc.Namespace,
		}}
	}
	return map[string]any{
		"apiVersion": desc.APIVersion,
		"kind":       desc.Kind,
		"metadata":   metadata,
		"spec":       desiredSpec,
	}
}

func allowedSpecOnly(spec map[string]any, allowed []string) map[string]any {
	return allowedSpec(spec, allowed)
}

type prepareResult struct {
	Object  map[string]any
	Action  string
	Origin  string
	Exist   bool
	Current kube.ObjectMeta
}

func (s *Service) prepareResource(ctx context.Context, desc resourceDescriptor, assoc associationContext, namespace, name string, in ResourceApply) (prepareResult, error) {
	if namespace != assoc.Namespace {
		return prepareResult{}, apperr.Invalid("资源命名空间必须与关联一致")
	}
	if err := s.requireWriteNamespace(namespace); err != nil {
		return prepareResult{}, err
	}
	if !validDNSName(name) {
		return prepareResult{}, apperr.Invalid("非法的资源名称")
	}
	if err := validateResourceSpec(desc, in.Spec); err != nil {
		return prepareResult{}, err
	}
	if desc.Type == "gateway.rules" {
		if err := validatePolicyTargets(in.Spec, assoc.Namespace); err != nil {
			return prepareResult{}, err
		}
	}
	metaRaw, err := s.kube.GetMetadata(ctx, desc.Resource, namespace, name)
	exists := true
	var meta kube.ObjectMeta
	if err != nil {
		if !kube.IsNotFound(err) {
			return prepareResult{}, writeError(err, "资源不存在", "资源冲突", "无权读取资源", "读取资源失败")
		}
		exists = false
	} else {
		meta, _ = kube.Metadata(metaRaw)
	}
	origin := originCreated
	action := "create"
	if exists {
		own := ownershipOf(meta)
		if !own.Managed {
			if !in.Adopt {
				return prepareResult{}, apperr.Conflict("资源不由 Hub 管理；确认接管后才能修改")
			}
			if own.ExternalManager {
				return prepareResult{}, apperr.Conflict("资源由 Helm/Argo/Flux 等外部工具管理，拒绝接管")
			}
			origin = originAdopted
			action = "adopt"
		} else {
			if own.Association != "" && own.Association != assoc.ID {
				return prepareResult{}, apperr.Conflict("资源已属于其他关联")
			}
			if own.ResourceType != "" && own.ResourceType != desc.Type {
				return prepareResult{}, apperr.Conflict("资源已作为其他类型管理")
			}
			origin = own.Origin
			action = "update"
		}
		if in.ResourceVersion == "" || in.ResourceVersion != meta.ResourceVersion {
			return prepareResult{}, apperr.Conflict("资源已被修改，请重新加载后再保存")
		}
	}
	obj := s.buildResourceObject(desc, assoc, name, in.Spec, meta, origin)
	return prepareResult{
		Object: obj, Action: action, Origin: origin, Exist: exists,
		Current: meta,
	}, nil
}

func validatePolicyTargets(spec map[string]any, namespace string) error {
	refs, ok := spec["targetRefs"].([]any)
	if !ok {
		return apperr.Invalid("AgentgatewayPolicy 需要非空 spec.targetRefs 数组")
	}
	for _, raw := range refs {
		ref, ok := raw.(map[string]any)
		if !ok {
			return apperr.Invalid("targetRefs 元素必须是对象")
		}
		if !nonEmptyString(ref["name"]) {
			return apperr.Invalid("targetRefs[].name 不能为空")
		}
		if targetNS := stringValue(ref["namespace"]); targetNS != "" && targetNS != namespace {
			return apperr.Invalid("targetRefs 必须指向当前关联命名空间内的资源")
		}
	}
	return nil
}

func (s *Service) listResources(ctx context.Context, resourceType, associationID string) ([]ResourceSummary, error) {
	desc, err := s.descriptor(ctx, resourceType)
	if err != nil {
		return nil, err
	}
	assoc, err := s.associationFor(ctx, desc, associationID)
	if err != nil {
		return nil, err
	}
	items, err := s.kube.List(ctx, desc.Resource, assoc.Namespace)
	if err != nil {
		return nil, writeError(err, "资源不存在", "资源冲突", "无权列出资源", "列出资源失败")
	}
	out := make([]ResourceSummary, 0, len(items))
	for _, item := range items {
		summary := summarizeResource(item.Raw, desc)
		if summary.Name == "" {
			continue
		}
		if summary.Managed && summary.ResourceType != "" && summary.ResourceType != desc.Type {
			continue
		}
		out = append(out, summary)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func summarizeResource(raw []byte, desc resourceDescriptor) ResourceSummary {
	var obj struct {
		Metadata   kube.ObjectMeta `json:"metadata"`
		Kind       string          `json:"kind"`
		APIVersion string          `json:"apiVersion"`
		Status     struct {
			Conditions []map[string]any `json:"conditions"`
		} `json:"status"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return ResourceSummary{}
	}
	own := ownershipOf(obj.Metadata)
	summary := ResourceSummary{
		Name: obj.Metadata.Name, Namespace: obj.Metadata.Namespace,
		APIVersion: desc.APIVersion, Kind: desc.Kind,
		Managed: own.Managed, Origin: own.Origin, Association: own.Association,
		ResourceType: own.ResourceType, ExternalManager: own.ExternalManager,
	}
	for _, cond := range obj.Status.Conditions {
		typ, _ := cond["type"].(string)
		status, _ := cond["status"].(string)
		message, _ := cond["message"].(string)
		if typ == "" {
			continue
		}
		summary.Conditions = append(summary.Conditions, typ+"="+status+": "+message)
		if status == "False" && (typ == "Ready" || typ == "Accepted" || typ == "Programmed") {
			summary.Status = "error"
		} else if status == "True" && (typ == "Ready" || typ == "Accepted") && summary.Status == "" {
			summary.Status = "ok"
		}
	}
	return summary
}

func (s *Service) getResource(ctx context.Context, resourceType, associationID, namespace, name string) (ResourceDetail, error) {
	desc, err := s.descriptor(ctx, resourceType)
	if err != nil {
		return ResourceDetail{}, err
	}
	assoc, err := s.associationFor(ctx, desc, associationID)
	if err != nil {
		return ResourceDetail{}, err
	}
	if namespace != assoc.Namespace {
		return ResourceDetail{}, apperr.Invalid("资源命名空间必须与关联一致")
	}
	if !validDNSName(name) {
		return ResourceDetail{}, apperr.Invalid("非法的资源名称")
	}
	raw, err := s.kube.Get(ctx, desc.Resource, namespace, name)
	if err != nil {
		return ResourceDetail{}, writeError(err, "资源不存在", "资源冲突", "无权读取资源", "读取资源失败")
	}
	var obj struct {
		Metadata kube.ObjectMeta `json:"metadata"`
		Spec     map[string]any  `json:"spec"`
		Status   struct {
			Conditions []map[string]any `json:"conditions"`
			Message    string           `json:"message"`
		} `json:"status"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ResourceDetail{}, apperr.Wrap(apperr.CodeUpstream, 502, "解析资源失败", err)
	}
	summary := summarizeResource(raw, desc)
	return ResourceDetail{
		ResourceSummary: summary,
		Spec:            allowedSpec(obj.Spec, desc.AllowedKeys),
		ResourceVersion: obj.Metadata.ResourceVersion,
		StatusDetail:    obj.Status.Message,
	}, nil
}

func (s *Service) previewResource(ctx context.Context, actor agents.Actor, resourceType string, in ResourceApply, namespace, name string) (ResourcePreview, error) {
	desc, err := s.descriptor(ctx, resourceType)
	if err != nil {
		return ResourcePreview{}, err
	}
	assoc, err := s.associationFor(ctx, desc, in.Association)
	if err != nil {
		return ResourcePreview{}, err
	}
	prepared, err := s.prepareResource(ctx, desc, assoc, namespace, name, in)
	if err != nil {
		var ae *apperr.Error
		if errors.As(err, &ae) && (ae.Status == http.StatusBadRequest || ae.Status == http.StatusConflict) {
			return ResourcePreview{
				Valid: false, Error: ae.Message, Action: "preview",
				APIVersion: desc.APIVersion, Kind: desc.Kind, Namespace: namespace, Name: name, Spec: allowedSpec(in.Spec, desc.AllowedKeys),
			}, nil
		}
		return ResourcePreview{}, err
	}
	force := prepared.Action == "adopt"
	if _, err := s.kube.Apply(ctx, desc.Resource, namespace, name, mustJSON(prepared.Object), true, force); err != nil {
		if kube.IsForbidden(err) {
			return ResourcePreview{}, apperr.Forbidden("无权校验该资源")
		}
		var apiErr *kube.APIError
		if errors.As(err, &apiErr) && (apiErr.Status == 400 || apiErr.Status == 422 || apiErr.Status == 409) {
			return ResourcePreview{
				Valid: false, Error: apiErr.Message, Action: prepared.Action,
				APIVersion: desc.APIVersion, Kind: desc.Kind, Namespace: namespace, Name: name, Spec: allowedSpec(in.Spec, desc.AllowedKeys),
			}, nil
		}
		return ResourcePreview{}, writeError(err, "资源不存在", "资源冲突", "无权校验资源", "校验资源失败")
	}
	s.record(ctx, actor, audit.ActionKubeResourcePreview, "kube_resource", resourceType+"/"+namespace+"/"+name,
		domain.AuditOutcomeSuccess, "", map[string]any{"type": resourceType, "association": assoc.ID, "namespace": namespace, "name": name})
	return ResourcePreview{
		Valid: true, Action: prepared.Action,
		APIVersion: desc.APIVersion, Kind: desc.Kind, Namespace: namespace, Name: name,
		Spec:            prepared.Object["spec"].(map[string]any),
		ResourceVersion: prepared.Current.ResourceVersion,
	}, nil
}

func (s *Service) applyResource(ctx context.Context, actor agents.Actor, resourceType, namespace, name string, in ResourceApply) (ResourceDetail, error) {
	desc, err := s.descriptor(ctx, resourceType)
	if err != nil {
		return ResourceDetail{}, err
	}
	assoc, err := s.associationFor(ctx, desc, in.Association)
	if err != nil {
		return ResourceDetail{}, err
	}
	prepared, err := s.prepareResource(ctx, desc, assoc, namespace, name, in)
	if err != nil {
		return ResourceDetail{}, err
	}
	force := prepared.Action == "adopt"
	if _, err := s.kube.Apply(ctx, desc.Resource, namespace, name, mustJSON(prepared.Object), false, force); err != nil {
		return ResourceDetail{}, writeError(err, "资源不存在", "资源被其他操作修改或字段冲突", "无权修改资源", "应用资源失败")
	}
	action := audit.ActionKubeResourceApply
	if prepared.Action == "adopt" {
		action = audit.ActionKubeResourceAdopt
	}
	s.record(ctx, actor, action, "kube_resource", resourceType+"/"+namespace+"/"+name, domain.AuditOutcomeSuccess, "",
		map[string]any{"type": resourceType, "association": assoc.ID, "namespace": namespace, "name": name, "action": prepared.Action})
	return s.getResource(ctx, resourceType, assoc.ID, namespace, name)
}

func (s *Service) deleteResource(ctx context.Context, actor agents.Actor, resourceType, associationID, namespace, name string) error {
	desc, err := s.descriptor(ctx, resourceType)
	if err != nil {
		return err
	}
	assoc, err := s.associationFor(ctx, desc, associationID)
	if err != nil {
		return err
	}
	if namespace != assoc.Namespace {
		return apperr.Invalid("资源命名空间必须与关联一致")
	}
	if err := s.requireWriteNamespace(namespace); err != nil {
		return err
	}
	if !validDNSName(name) {
		return apperr.Invalid("非法的资源名称")
	}
	metaRaw, err := s.kube.GetMetadata(ctx, desc.Resource, namespace, name)
	if err != nil {
		return writeError(err, "资源不存在", "资源冲突", "无权读取资源", "读取资源失败")
	}
	meta, _ := kube.Metadata(metaRaw)
	own := ownershipOf(meta)
	if !own.Managed || own.Origin != originCreated {
		return apperr.Conflict("只能删除由 Hub 创建且未被接管的资源")
	}
	if own.Association != assoc.ID {
		return apperr.Conflict("资源不属于当前关联")
	}
	if own.ResourceType != "" && own.ResourceType != desc.Type {
		return apperr.Conflict("资源属于其他类型")
	}
	if err := s.kube.Delete(ctx, desc.Resource, namespace, name); err != nil {
		return writeError(err, "资源不存在", "资源冲突", "无权删除资源", "删除资源失败")
	}
	s.record(ctx, actor, audit.ActionKubeResourceDelete, "kube_resource", resourceType+"/"+namespace+"/"+name, domain.AuditOutcomeSuccess, "",
		map[string]any{"type": resourceType, "association": assoc.ID, "namespace": namespace, "name": name})
	return nil
}
