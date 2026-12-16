package kubeadmin

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

const (
	annMCPSpec = "a2a-agent-hub/mcp-spec"
	annMCPRV   = "a2a-agent-hub/mcp-input"
)

var (
	envNamePattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	quantityPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?(n|u|m|k|M|G|T|P|E|Ki|Mi|Gi|Ti|Pi|Ei)?$`)
)

// MCPTemplate is a server-owned deployment recipe.
type MCPTemplate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Protocol    string `json:"protocol"`
	Port        int    `json:"port"`
	Path        string `json:"path"`
}

var mcpTemplates = []MCPTemplate{
	{ID: "streamable-http", Name: "Streamable HTTP", Description: "标准 MCP Streamable HTTP 服务", Protocol: "STREAMABLE_HTTP", Port: 8080, Path: "/mcp"},
	{ID: "sse", Name: "SSE", Description: "旧版 MCP SSE 服务", Protocol: "SSE", Port: 8080, Path: "/sse"},
}

// MCPEnvVar is one environment entry: a literal, or a ConfigMap/Secret key
// reference. Secret values are never part of this DTO.
type MCPEnvVar struct {
	Kind          string `json:"kind,omitempty"` // UI source hint: literal | configmap | secret
	Name          string `json:"name"`
	Value         string `json:"value,omitempty"`
	ConfigMapName string `json:"config_map_name,omitempty"`
	ConfigMapKey  string `json:"config_map_key,omitempty"`
	SecretName    string `json:"secret_name,omitempty"`
	SecretKey     string `json:"secret_key,omitempty"`
}

// MCPFileMount projects one ConfigMap/Secret key to a container file.
type MCPFileMount struct {
	Kind      string `json:"kind"` // configmap | secret
	Name      string `json:"name"`
	Key       string `json:"key"`
	MountPath string `json:"mount_path"`
}

// MCPDeployInput is the MCP deployment wizard payload.
type MCPDeployInput struct {
	Namespace        string         `json:"namespace"`
	Name             string         `json:"name"`
	Template         string         `json:"template"`
	Image            string         `json:"image"`
	Protocol         string         `json:"protocol"`
	Port             int            `json:"port"`
	Path             string         `json:"path"`
	Replicas         int32          `json:"replicas"`
	Env              []MCPEnvVar    `json:"env"`
	FileMounts       []MCPFileMount `json:"file_mounts"`
	ImagePullSecrets []string       `json:"image_pull_secrets"`
	CPURequest       string         `json:"cpu_request"`
	CPULimit         string         `json:"cpu_limit"`
	MemoryRequest    string         `json:"memory_request"`
	MemoryLimit      string         `json:"memory_limit"`
	ResourceVersion  string         `json:"resource_version"`
}

// MCPDeploymentSummary is one Hub-managed MCP workload.
type MCPDeploymentSummary struct {
	Name            string `json:"name"`
	Namespace       string `json:"namespace"`
	Image           string `json:"image"`
	Path            string `json:"path"`
	Port            int    `json:"port"`
	Protocol        string `json:"protocol"`
	DesiredReplicas int32  `json:"desired_replicas"`
	ReadyReplicas   int32  `json:"ready_replicas"`
	Status          string `json:"status"`
	StatusDetail    string `json:"status_detail,omitempty"`
	ServiceURL      string `json:"service_url"`
	ResourceVersion string `json:"resource_version"`
	Managed         bool   `json:"managed"`
	Origin          string `json:"origin,omitempty"`
}

// MCPDeploymentDetail adds the editable input to a summary.
type MCPDeploymentDetail struct {
	MCPDeploymentSummary
	Spec MCPDeployInput `json:"spec"`
}

// MCPManifest is one object returned by preview.
type MCPManifest struct {
	Kind   string         `json:"kind"`
	Name   string         `json:"name"`
	Object map[string]any `json:"object"`
}

func normalizeMCPInput(in *MCPDeployInput) (MCPTemplate, error) {
	in.Template = strings.TrimSpace(in.Template)
	if in.Template == "" {
		in.Template = "streamable-http"
	}
	var tpl *MCPTemplate
	for i := range mcpTemplates {
		if mcpTemplates[i].ID == in.Template {
			tpl = &mcpTemplates[i]
			break
		}
	}
	if tpl == nil {
		return MCPTemplate{}, apperr.Invalid("未知的 MCP 模板")
	}
	if in.Protocol == "" {
		in.Protocol = tpl.Protocol
	}
	if in.Protocol != "STREAMABLE_HTTP" && in.Protocol != "SSE" {
		return MCPTemplate{}, apperr.Invalid("协议只能是 STREAMABLE_HTTP 或 SSE")
	}
	if in.Port == 0 {
		in.Port = tpl.Port
	}
	if in.Path == "" {
		in.Path = tpl.Path
	}
	if in.Replicas == 0 {
		in.Replicas = 1
	}
	if in.Replicas < 1 || in.Replicas > 10 {
		return MCPTemplate{}, apperr.Invalid("replicas 必须在 1 到 10 之间")
	}
	if in.Port < 1 || in.Port > 65535 {
		return MCPTemplate{}, apperr.Invalid("端口必须在 1 到 65535 之间")
	}
	if !strings.HasPrefix(in.Path, "/") || len(in.Path) > 200 || strings.Contains(in.Path, "..") || strings.ContainsAny(in.Path, "?#") {
		return MCPTemplate{}, apperr.Invalid("MCP 路径必须以 / 开头且不能包含 ..、? 或 #")
	}
	in.Image = strings.TrimSpace(in.Image)
	if in.Image == "" || len(in.Image) > 512 || strings.ContainsAny(in.Image, " \t\r\n") {
		return MCPTemplate{}, apperr.Invalid("镜像地址不能为空且不能包含空白")
	}
	if in.CPURequest == "" {
		in.CPURequest = "100m"
	}
	if in.CPULimit == "" {
		in.CPULimit = "1"
	}
	if in.MemoryRequest == "" {
		in.MemoryRequest = "128Mi"
	}
	if in.MemoryLimit == "" {
		in.MemoryLimit = "512Mi"
	}
	for _, q := range []string{in.CPURequest, in.CPULimit, in.MemoryRequest, in.MemoryLimit} {
		if !quantityPattern.MatchString(q) {
			return MCPTemplate{}, apperr.Invalid("资源 requests/limits 必须是简单 Kubernetes 数量，如 100m、128Mi、1")
		}
	}
	if len(in.Env) > 100 || len(in.FileMounts) > 20 || len(in.ImagePullSecrets) > 10 {
		return MCPTemplate{}, apperr.Invalid("env/文件挂载/imagePullSecrets 数量超过上限")
	}
	envNames := map[string]bool{}
	for i := range in.Env {
		e := &in.Env[i]
		e.Name = strings.TrimSpace(e.Name)
		if !envNamePattern.MatchString(e.Name) || envNames[e.Name] {
			return MCPTemplate{}, apperr.Invalid("环境变量名非法或重复: " + e.Name)
		}
		envNames[e.Name] = true
		sources := 0
		if e.Value != "" {
			sources++
		}
		if e.ConfigMapName != "" || e.ConfigMapKey != "" {
			sources++
			if !validDNSSubdomain(e.ConfigMapName) || !dataKeyPattern.MatchString(e.ConfigMapKey) {
				return MCPTemplate{}, apperr.Invalid("环境变量 " + e.Name + " 的 ConfigMap 引用不完整")
			}
		}
		if e.SecretName != "" || e.SecretKey != "" {
			sources++
			if !validDNSSubdomain(e.SecretName) || !dataKeyPattern.MatchString(e.SecretKey) {
				return MCPTemplate{}, apperr.Invalid("环境变量 " + e.Name + " 的 Secret 引用不完整")
			}
		}
		if sources > 1 {
			return MCPTemplate{}, apperr.Invalid("环境变量 " + e.Name + " 只能设置一个字面量或一个引用")
		}
	}
	mountPaths := map[string]bool{}
	for i := range in.FileMounts {
		m := &in.FileMounts[i]
		if m.Kind != "configmap" && m.Kind != "secret" {
			return MCPTemplate{}, apperr.Invalid("文件挂载类型必须是 configmap 或 secret")
		}
		if !validDNSSubdomain(m.Name) || !dataKeyPattern.MatchString(m.Key) {
			return MCPTemplate{}, apperr.Invalid("文件挂载引用不完整")
		}
		clean := path.Clean(m.MountPath)
		if !path.IsAbs(m.MountPath) || clean != m.MountPath || m.MountPath == "/" ||
			clean == "/proc" || strings.HasPrefix(clean, "/proc/") ||
			clean == "/sys" || strings.HasPrefix(clean, "/sys/") ||
			clean == "/dev" || strings.HasPrefix(clean, "/dev/") ||
			path.Base(clean) == "." || path.Base(clean) == "/" {
			return MCPTemplate{}, apperr.Invalid("文件挂载路径必须是 / 下的绝对文件路径，且不能位于 /proc、/sys、/dev")
		}
		if mountPaths[clean] {
			return MCPTemplate{}, apperr.Invalid("文件挂载路径不能重复")
		}
		mountPaths[clean] = true
	}
	seenPulls := map[string]bool{}
	pulls := make([]string, 0, len(in.ImagePullSecrets))
	for _, raw := range in.ImagePullSecrets {
		name := strings.TrimSpace(raw)
		if !validDNSSubdomain(name) {
			return MCPTemplate{}, apperr.Invalid("imagePullSecrets 名称非法")
		}
		if seenPulls[name] {
			continue
		}
		seenPulls[name] = true
		pulls = append(pulls, name)
	}
	in.ImagePullSecrets = pulls
	in.Namespace = strings.TrimSpace(in.Namespace)
	in.Name = strings.TrimSpace(in.Name)
	if !validDNSName(in.Name) {
		return MCPTemplate{}, apperr.Invalid("MCP 服务名称必须是小写 DNS 标签")
	}
	if len(in.Env) > 0 {
		encoded, _ := json.Marshal(in.Env)
		if len(encoded) > 64<<10 {
			return MCPTemplate{}, apperr.Invalid("环境配置过大")
		}
	}
	if in.Env == nil {
		in.Env = []MCPEnvVar{}
	}
	if in.FileMounts == nil {
		in.FileMounts = []MCPFileMount{}
	}
	return *tpl, nil
}

func mcpLabels(name string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name": name,
		labelManagedBy:           hubManager,
		labelMCP:                 "true",
	}
}

func (s *Service) validateMCPReferences(ctx context.Context, in MCPDeployInput) error {
	checkConfigMapKey := func(name, key string) error {
		raw, err := s.kube.Get(ctx, kube.ConfigMaps, in.Namespace, name)
		if err != nil {
			return writeError(err, "ConfigMap "+name+" 不存在", "引用冲突", "无权读取 ConfigMap", "读取 ConfigMap 失败")
		}
		var cm struct {
			Data map[string]string `json:"data"`
		}
		if json.Unmarshal(raw, &cm) != nil {
			return apperr.Invalid("读取 ConfigMap 失败: " + name)
		}
		if _, ok := cm.Data[key]; !ok {
			return apperr.Invalid("ConfigMap " + name + " 中不存在 key " + key)
		}
		return nil
	}
	checkSecretKey := func(name, key string) error {
		raw, err := s.kube.Get(ctx, kube.Secrets, in.Namespace, name)
		if err != nil {
			return writeError(err, "Secret "+name+" 不存在", "引用冲突", "无权读取 Secret", "读取 Secret 失败")
		}
		info, err := kube.ExtractSecretKeys(raw)
		if err != nil {
			return apperr.Invalid("读取 Secret key 失败: " + name)
		}
		for _, k := range info.Keys {
			if k == key {
				return nil
			}
		}
		return apperr.Invalid("Secret " + name + " 中不存在 key " + key)
	}
	for _, e := range in.Env {
		if e.ConfigMapName != "" {
			if err := checkConfigMapKey(e.ConfigMapName, e.ConfigMapKey); err != nil {
				return err
			}
		}
		if e.SecretName != "" {
			if err := checkSecretKey(e.SecretName, e.SecretKey); err != nil {
				return err
			}
		}
	}
	for _, m := range in.FileMounts {
		if m.Kind == "configmap" {
			if err := checkConfigMapKey(m.Name, m.Key); err != nil {
				return err
			}
		} else {
			if err := checkSecretKey(m.Name, m.Key); err != nil {
				return err
			}
		}
	}
	for _, pullSecret := range in.ImagePullSecrets {
		if _, err := s.kube.GetMetadata(ctx, kube.Secrets, in.Namespace, pullSecret); err != nil {
			return writeError(err, "imagePullSecret "+pullSecret+" 不存在", "引用冲突", "无权读取 imagePullSecret", "读取 imagePullSecret 失败")
		}
	}
	return nil
}

func mcpManifestObjects(in MCPDeployInput, meta kube.ObjectMeta, origin string) (map[string]any, map[string]any) {
	labels := map[string]string{}
	annotations := map[string]string{}
	for k, v := range meta.Labels {
		labels[k] = v
	}
	for k, v := range meta.Annotations {
		annotations[k] = v
	}
	for k, v := range mcpLabels(in.Name) {
		labels[k] = v
	}
	annotations[annOrigin] = origin
	annotations[annMCPSpec] = string(mustJSON(mcpSpecForAnnotation(in)))
	serviceAnnotations := map[string]string{}
	for k, v := range annotations {
		if k == annMCPSpec {
			continue
		}
		serviceAnnotations[k] = v
	}
	selector := map[string]string{"app.kubernetes.io/name": in.Name, labelMCP: "true"}
	container := map[string]any{
		"name":  "mcp",
		"image": in.Image,
		"ports": []any{map[string]any{"name": "mcp", "containerPort": in.Port, "protocol": "TCP"}},
		"securityContext": map[string]any{
			"allowPrivilegeEscalation": false,
			"capabilities":             map[string]any{"drop": []any{"ALL"}},
		},
		"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": in.Port}},
		"resources": map[string]any{
			"requests": map[string]any{"cpu": in.CPURequest, "memory": in.MemoryRequest},
			"limits":   map[string]any{"cpu": in.CPULimit, "memory": in.MemoryLimit},
		},
	}
	if len(in.Env) > 0 {
		env := make([]any, 0, len(in.Env))
		for _, e := range in.Env {
			item := map[string]any{"name": e.Name}
			switch {
			case e.ConfigMapName != "":
				item["valueFrom"] = map[string]any{"configMapKeyRef": map[string]any{"name": e.ConfigMapName, "key": e.ConfigMapKey}}
			case e.SecretName != "":
				item["valueFrom"] = map[string]any{"secretKeyRef": map[string]any{"name": e.SecretName, "key": e.SecretKey}}
			default:
				item["value"] = e.Value
			}
			env = append(env, item)
		}
		container["env"] = env
	}
	volumes := []any{}
	mounts := []any{}
	for i, m := range in.FileMounts {
		volName := "cm-" + strconv.Itoa(i)
		if m.Kind == "secret" {
			volName = "secret-" + strconv.Itoa(i)
		}
		mounts = append(mounts, map[string]any{
			"name": volName, "mountPath": m.MountPath, "subPath": path.Base(m.MountPath), "readOnly": true,
		})
		item := map[string]any{"key": m.Key, "path": path.Base(m.MountPath)}
		if m.Kind == "secret" {
			volumes = append(volumes, map[string]any{
				"name": volName, "secret": map[string]any{"secretName": m.Name, "items": []any{item}},
			})
		} else {
			volumes = append(volumes, map[string]any{
				"name": volName, "configMap": map[string]any{"name": m.Name, "items": []any{item}},
			})
		}
	}
	if len(mounts) > 0 {
		container["volumeMounts"] = mounts
	}
	podSpec := map[string]any{
		"containers": []any{container},
		"securityContext": map[string]any{
			"runAsNonRoot":   true,
			"seccompProfile": map[string]any{"type": "RuntimeDefault"},
		},
	}
	if len(volumes) > 0 {
		podSpec["volumes"] = volumes
	}
	if len(in.ImagePullSecrets) > 0 {
		pulls := make([]any, 0, len(in.ImagePullSecrets))
		for _, name := range in.ImagePullSecrets {
			pulls = append(pulls, map[string]any{"name": name})
		}
		podSpec["imagePullSecrets"] = pulls
	}
	deployment := map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata": map[string]any{
			"name": in.Name, "namespace": in.Namespace, "labels": labels, "annotations": annotations,
		},
		"spec": map[string]any{
			"replicas": in.Replicas,
			"selector": map[string]any{"matchLabels": selector},
			"template": map[string]any{
				"metadata": map[string]any{"labels": selector},
				"spec":     podSpec,
			},
		},
	}
	if meta.ResourceVersion != "" {
		deployment["metadata"].(map[string]any)["resourceVersion"] = meta.ResourceVersion
	}
	serviceMetadata := map[string]any{
		"name": in.Name, "namespace": in.Namespace, "labels": labels, "annotations": serviceAnnotations,
	}
	if meta.ResourceVersion != "" {
		serviceMetadata["resourceVersion"] = meta.ResourceVersion
	}
	service := map[string]any{
		"apiVersion": "v1",
		"kind":       "Service",
		"metadata":   serviceMetadata,
		"spec": map[string]any{
			"type":     "ClusterIP",
			"selector": map[string]string{"app.kubernetes.io/name": in.Name, labelMCP: "true"},
			"ports": []any{map[string]any{
				"name": "mcp", "port": in.Port, "targetPort": in.Port, "protocol": "TCP",
				"appProtocol": mcpAppProtocol(in.Protocol),
			}},
		},
	}
	return service, deployment
}

func mcpAppProtocol(protocol string) string {
	if protocol == "SSE" {
		return "agentgateway.dev/mcp-sse"
	}
	return "agentgateway.dev/mcp"
}

func mcpSpecForAnnotation(in MCPDeployInput) MCPDeployInput {
	in.ResourceVersion = ""
	return in
}

func (s *Service) mcpDeploymentSummary(raw []byte, desc string) MCPDeploymentSummary {
	var obj struct {
		Metadata kube.ObjectMeta `json:"metadata"`
		Spec     struct {
			Replicas int32 `json:"replicas"`
			Template struct {
				Spec struct {
					Containers []struct {
						Image string `json:"image"`
						Ports []struct {
							ContainerPort int `json:"containerPort"`
						} `json:"ports"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
		Status struct {
			ReadyReplicas int32 `json:"readyReplicas"`
			Conditions    []struct {
				Type    string `json:"type"`
				Status  string `json:"status"`
				Message string `json:"message"`
			} `json:"conditions"`
		} `json:"status"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return MCPDeploymentSummary{}
	}
	own := ownershipOf(obj.Metadata)
	out := MCPDeploymentSummary{
		Name: obj.Metadata.Name, Namespace: obj.Metadata.Namespace,
		DesiredReplicas: obj.Spec.Replicas, ReadyReplicas: obj.Status.ReadyReplicas,
		ResourceVersion: obj.Metadata.ResourceVersion, Managed: own.Managed, Origin: own.Origin,
		Status: "pending",
	}
	if len(obj.Spec.Template.Spec.Containers) > 0 {
		out.Image = obj.Spec.Template.Spec.Containers[0].Image
		if ports := obj.Spec.Template.Spec.Containers[0].Ports; len(ports) > 0 {
			out.Port = ports[0].ContainerPort
		}
	}
	if rawSpec := obj.Metadata.Annotations[annMCPSpec]; rawSpec != "" {
		var spec MCPDeployInput
		if json.Unmarshal([]byte(rawSpec), &spec) == nil {
			out.Path = spec.Path
			out.Protocol = spec.Protocol
			if spec.Port != 0 {
				out.Port = spec.Port
			}
			if spec.Image != "" {
				out.Image = spec.Image
			}
		}
	}
	if out.Port == 0 {
		out.Port = 8080
	}
	out.ServiceURL = "http://" + out.Name + "." + out.Namespace + ".svc.cluster.local:" + strconv.Itoa(out.Port) + out.Path
	for _, cond := range obj.Status.Conditions {
		if cond.Status == "False" && (cond.Type == "Available" || cond.Type == "ReplicaFailure" || cond.Type == "Progressing") {
			out.Status = "error"
			out.StatusDetail = cond.Type + ": " + cond.Message
		}
	}
	if out.Status == "pending" {
		if out.DesiredReplicas == 0 || (out.DesiredReplicas > 0 && out.ReadyReplicas >= out.DesiredReplicas) {
			out.Status = "ok"
		}
	}
	return out
}

func (s *Service) listMCPDeployments(ctx context.Context) ([]MCPDeploymentSummary, error) {
	if err := s.requireKube(); err != nil {
		return nil, err
	}
	namespaces := make([]string, 0, len(s.writeNS))
	for ns := range s.writeNS {
		namespaces = append(namespaces, ns)
	}
	sort.Strings(namespaces)
	out := []MCPDeploymentSummary{}
	for _, ns := range namespaces {
		items, err := s.kube.List(ctx, kube.Deployments, ns)
		if err != nil {
			if kube.IsForbidden(err) || kube.IsNotFound(err) {
				continue
			}
			return nil, writeError(err, "MCP 部署不存在", "MCP 部署冲突", "无权列出 Deployment", "列出 MCP 部署失败")
		}
		for _, item := range items {
			var meta struct {
				Metadata kube.ObjectMeta `json:"metadata"`
			}
			if json.Unmarshal(item.Raw, &meta) != nil {
				continue
			}
			if meta.Metadata.Labels[labelMCP] != "true" || meta.Metadata.Labels[labelManagedBy] != hubManager {
				continue
			}
			summary := s.mcpDeploymentSummary(item.Raw, "")
			if summary.Name != "" {
				out = append(out, summary)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (s *Service) getMCPDeployment(ctx context.Context, namespace, name string) (MCPDeploymentDetail, error) {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return MCPDeploymentDetail{}, err
	}
	if !validDNSName(name) {
		return MCPDeploymentDetail{}, apperr.Invalid("非法的 MCP 服务名称")
	}
	raw, err := s.kube.Get(ctx, kube.Deployments, namespace, name)
	if err != nil {
		return MCPDeploymentDetail{}, writeError(err, "MCP 部署不存在", "MCP 部署冲突", "无权读取 MCP 部署", "读取 MCP 部署失败")
	}
	var meta struct {
		Metadata kube.ObjectMeta `json:"metadata"`
	}
	if json.Unmarshal(raw, &meta) != nil || meta.Metadata.Labels[labelMCP] != "true" || meta.Metadata.Labels[labelManagedBy] != hubManager {
		return MCPDeploymentDetail{}, apperr.NotFound("MCP 部署不存在")
	}
	summary := s.mcpDeploymentSummary(raw, "")
	detail := MCPDeploymentDetail{MCPDeploymentSummary: summary}
	if rawSpec := meta.Metadata.Annotations[annMCPSpec]; rawSpec != "" {
		if json.Unmarshal([]byte(rawSpec), &detail.Spec) != nil {
			return MCPDeploymentDetail{}, apperr.Internal(errors.New("invalid stored MCP spec"))
		}
	}
	detail.Spec.ResourceVersion = summary.ResourceVersion
	return detail, nil
}

func (s *Service) previewMCPDeployment(ctx context.Context, in MCPDeployInput) ([]MCPManifest, error) {
	if err := s.requireWriteNamespace(in.Namespace); err != nil {
		return nil, err
	}
	if _, err := normalizeMCPInput(&in); err != nil {
		return nil, err
	}
	if err := s.validateMCPReferences(ctx, in); err != nil {
		return nil, err
	}
	depMetaRaw, depErr := s.kube.GetMetadata(ctx, kube.Deployments, in.Namespace, in.Name)
	svcMetaRaw, svcErr := s.kube.GetMetadata(ctx, kube.Services, in.Namespace, in.Name)
	depExists, svcExists := depErr == nil, svcErr == nil
	if depErr != nil && !kube.IsNotFound(depErr) {
		return nil, writeError(depErr, "MCP 部署不存在", "MCP 部署冲突", "无权读取 MCP 部署", "读取 MCP 部署失败")
	}
	if svcErr != nil && !kube.IsNotFound(svcErr) {
		return nil, writeError(svcErr, "Service 不存在", "MCP 部署冲突", "无权读取 Service", "读取 Service 失败")
	}
	var service, deployment map[string]any
	switch {
	case !depExists && !svcExists:
		if in.ResourceVersion != "" {
			return nil, apperr.NotFound("MCP 部署不存在")
		}
		service, deployment = mcpManifestObjects(in, kube.ObjectMeta{}, originCreated)
	case depExists && svcExists:
		if in.ResourceVersion == "" {
			return nil, apperr.Conflict("同名 MCP 部署已存在；如需更新请从编辑入口进入")
		}
		depMeta, _ := kube.Metadata(depMetaRaw)
		svcMeta, _ := kube.Metadata(svcMetaRaw)
		depOwn, svcOwn := ownershipOf(depMeta), ownershipOf(svcMeta)
		if !depOwn.Managed || !svcOwn.Managed || depOwn.Origin != originCreated || svcOwn.Origin != originCreated ||
			depMeta.Labels[labelMCP] != "true" || svcMeta.Labels[labelMCP] != "true" {
			return nil, apperr.Conflict("同名 MCP 部署或 Service 不由 Hub 管理")
		}
		if in.ResourceVersion != depMeta.ResourceVersion {
			return nil, apperr.Conflict("MCP 部署已被修改，请重新加载后再保存")
		}
		service, _ = mcpManifestObjects(in, svcMeta, originCreated)
		_, deployment = mcpManifestObjects(in, depMeta, originCreated)
	default:
		return nil, apperr.Conflict("MCP 部署缺少 Deployment 或同名 Service 已被占用")
	}
	// Use dry-run to let admission/validation reject invalid objects.
	objects := []map[string]any{service, deployment}
	manifests := make([]MCPManifest, 0, 2)
	for _, obj := range objects {
		kind := obj["kind"].(string)
		res := kube.Services
		if kind == "Deployment" {
			res = kube.Deployments
		}
		if _, err := s.kube.Apply(ctx, res, in.Namespace, in.Name, mustJSON(obj), true, false); err != nil {
			if kube.IsForbidden(err) {
				return nil, apperr.Forbidden("无权预览 MCP 部署")
			}
			var apiErr *kube.APIError
			if errors.As(err, &apiErr) && (apiErr.Status == 400 || apiErr.Status == 422 || apiErr.Status == 409) {
				return nil, apperr.Invalid("预览校验失败: " + apiErr.Message)
			}
			return nil, writeError(err, "MCP 部署不存在", "MCP 部署冲突", "无权预览 MCP 部署", "预览 MCP 部署失败")
		}
		manifests = append(manifests, MCPManifest{Kind: kind, Name: in.Name, Object: obj})
	}
	return manifests, nil
}

func (s *Service) createMCPDeployment(ctx context.Context, actor agents.Actor, in MCPDeployInput) (MCPDeploymentDetail, error) {
	if err := s.requireWriteNamespace(in.Namespace); err != nil {
		return MCPDeploymentDetail{}, err
	}
	if _, err := normalizeMCPInput(&in); err != nil {
		return MCPDeploymentDetail{}, err
	}
	if err := s.validateMCPReferences(ctx, in); err != nil {
		return MCPDeploymentDetail{}, err
	}
	if _, err := s.kube.GetMetadata(ctx, kube.Deployments, in.Namespace, in.Name); err == nil {
		return MCPDeploymentDetail{}, apperr.Conflict("同名 MCP 部署已存在")
	} else if !kube.IsNotFound(err) {
		return MCPDeploymentDetail{}, writeError(err, "MCP 部署不存在", "MCP 部署冲突", "无权读取 MCP 部署", "读取 MCP 部署失败")
	}
	if _, err := s.kube.GetMetadata(ctx, kube.Services, in.Namespace, in.Name); err == nil {
		return MCPDeploymentDetail{}, apperr.Conflict("同名 Service 已存在；请确认归属或改名")
	} else if !kube.IsNotFound(err) {
		return MCPDeploymentDetail{}, writeError(err, "Service 不存在", "MCP 部署冲突", "无权读取 Service", "读取 Service 失败")
	}
	service, deployment := mcpManifestObjects(in, kube.ObjectMeta{}, originCreated)
	if _, err := s.kube.Apply(ctx, kube.Services, in.Namespace, in.Name, mustJSON(service), false, false); err != nil {
		return MCPDeploymentDetail{}, writeError(err, "MCP 部署不存在", "MCP 部署冲突", "无权创建 Service", "创建 Service 失败")
	}
	if _, err := s.kube.Apply(ctx, kube.Deployments, in.Namespace, in.Name, mustJSON(deployment), false, false); err != nil {
		// Best-effort compensation for the newly created Service.
		_ = s.kube.Delete(ctx, kube.Services, in.Namespace, in.Name)
		return MCPDeploymentDetail{}, writeError(err, "MCP 部署不存在", "MCP 部署冲突", "无权创建 Deployment", "创建 MCP Deployment 失败")
	}
	s.record(ctx, actor, audit.ActionKubeMCPDeploy, "mcp_deployment", in.Namespace+"/"+in.Name, domain.AuditOutcomeSuccess, "",
		map[string]any{"namespace": in.Namespace, "name": in.Name, "image": in.Image, "replicas": in.Replicas})
	detail, err := s.getMCPDeployment(ctx, in.Namespace, in.Name)
	if err != nil {
		return MCPDeploymentDetail{}, err
	}
	return detail, nil
}

func (s *Service) updateMCPDeployment(ctx context.Context, actor agents.Actor, namespace, name string, in MCPDeployInput) (MCPDeploymentDetail, error) {
	if in.Namespace != "" && in.Namespace != namespace {
		return MCPDeploymentDetail{}, apperr.Invalid("不能修改 MCP 部署的命名空间")
	}
	if in.Name != "" && in.Name != name {
		return MCPDeploymentDetail{}, apperr.Invalid("不能修改 MCP 部署的名称")
	}
	in.Namespace = namespace
	in.Name = name
	if err := s.requireWriteNamespace(namespace); err != nil {
		return MCPDeploymentDetail{}, err
	}
	if _, err := normalizeMCPInput(&in); err != nil {
		return MCPDeploymentDetail{}, err
	}
	// Reuse the validated input to update both objects while preserving
	// existing labels and the Service resourceVersion.
	if err := s.validateMCPReferences(ctx, in); err != nil {
		return MCPDeploymentDetail{}, err
	}
	depMetaRaw, err := s.kube.GetMetadata(ctx, kube.Deployments, namespace, name)
	if err != nil {
		return MCPDeploymentDetail{}, writeError(err, "MCP 部署不存在", "MCP 部署冲突", "无权读取 MCP 部署", "读取 MCP 部署失败")
	}
	depMeta, _ := kube.Metadata(depMetaRaw)
	svcMetaRaw, err := s.kube.GetMetadata(ctx, kube.Services, namespace, name)
	if err != nil {
		return MCPDeploymentDetail{}, writeError(err, "Service 不存在", "MCP 部署冲突", "无权读取 Service", "读取 Service 失败")
	}
	svcMeta, _ := kube.Metadata(svcMetaRaw)
	depOwn, svcOwn := ownershipOf(depMeta), ownershipOf(svcMeta)
	if !depOwn.Managed || !svcOwn.Managed || depOwn.Origin != originCreated || svcOwn.Origin != originCreated ||
		depMeta.Labels[labelMCP] != "true" || svcMeta.Labels[labelMCP] != "true" {
		return MCPDeploymentDetail{}, apperr.Conflict("只能更新由 Hub 创建的 MCP 部署")
	}
	if in.ResourceVersion == "" || in.ResourceVersion != depMeta.ResourceVersion {
		return MCPDeploymentDetail{}, apperr.Conflict("MCP 部署已被修改，请重新加载后再保存")
	}
	service, _ := mcpManifestObjects(in, kube.ObjectMeta{
		ResourceVersion: svcMeta.ResourceVersion, Labels: svcMeta.Labels, Annotations: svcMeta.Annotations,
	}, originCreated)
	_, deployment := mcpManifestObjects(in, kube.ObjectMeta{
		ResourceVersion: depMeta.ResourceVersion, Labels: depMeta.Labels, Annotations: depMeta.Annotations,
	}, originCreated)
	// Validate both changes with server-side dry-run before mutating either
	// object; this avoids a half-updated Service/Deployment on admission or
	// field-conflict errors.
	if _, err := s.kube.Apply(ctx, kube.Services, namespace, name, mustJSON(service), true, false); err != nil {
		return MCPDeploymentDetail{}, writeError(err, "Service 不存在", "Service 已被修改", "无权修改 Service", "校验 Service 修改失败")
	}
	if _, err := s.kube.Apply(ctx, kube.Deployments, namespace, name, mustJSON(deployment), true, false); err != nil {
		return MCPDeploymentDetail{}, writeError(err, "MCP 部署不存在", "MCP 部署已被修改", "无权修改 Deployment", "校验 MCP 部署修改失败")
	}
	if _, err := s.kube.Apply(ctx, kube.Services, namespace, name, mustJSON(service), false, false); err != nil {
		return MCPDeploymentDetail{}, writeError(err, "Service 不存在", "Service 已被修改", "无权修改 Service", "修改 Service 失败")
	}
	if _, err := s.kube.Apply(ctx, kube.Deployments, namespace, name, mustJSON(deployment), false, false); err != nil {
		return MCPDeploymentDetail{}, writeError(err, "MCP 部署不存在", "MCP 部署已被修改", "无权修改 Deployment", "修改 MCP 部署失败")
	}
	s.record(ctx, actor, audit.ActionKubeMCPUpdate, "mcp_deployment", namespace+"/"+name, domain.AuditOutcomeSuccess, "",
		map[string]any{"namespace": namespace, "name": name, "image": in.Image, "replicas": in.Replicas})
	return s.getMCPDeployment(ctx, namespace, name)
}

func (s *Service) deleteMCPDeployment(ctx context.Context, actor agents.Actor, namespace, name string) error {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return err
	}
	if !validDNSName(name) {
		return apperr.Invalid("非法的 MCP 服务名称")
	}
	depMetaRaw, err := s.kube.GetMetadata(ctx, kube.Deployments, namespace, name)
	if err != nil {
		return writeError(err, "MCP 部署不存在", "MCP 部署冲突", "无权读取 MCP 部署", "读取 MCP 部署失败")
	}
	depMeta, _ := kube.Metadata(depMetaRaw)
	depOwn := ownershipOf(depMeta)
	if !depOwn.Managed || depOwn.Origin != originCreated || depMeta.Labels[labelMCP] != "true" {
		return apperr.Conflict("只能删除由 Hub 创建的 MCP 部署")
	}
	svcMetaRaw, svcErr := s.kube.GetMetadata(ctx, kube.Services, namespace, name)
	if svcErr == nil {
		svcMeta, _ := kube.Metadata(svcMetaRaw)
		svcOwn := ownershipOf(svcMeta)
		if !svcOwn.Managed || svcOwn.Origin != originCreated || svcMeta.Labels[labelMCP] != "true" {
			return apperr.Conflict("Service 不由 Hub 管理，拒绝删除")
		}
	} else if !kube.IsNotFound(svcErr) {
		return writeError(svcErr, "Service 不存在", "Service 冲突", "无权读取 Service", "读取 Service 失败")
	}
	if svcErr == nil {
		if err := s.kube.Delete(ctx, kube.Services, namespace, name); err != nil {
			return writeError(err, "Service 不存在", "Service 冲突", "无权删除 Service", "删除 Service 失败")
		}
	}
	if err := s.kube.Delete(ctx, kube.Deployments, namespace, name); err != nil {
		return writeError(err, "MCP 部署不存在", "MCP 部署冲突", "无权删除 MCP 部署", "删除 MCP 部署失败")
	}
	s.record(ctx, actor, audit.ActionKubeMCPDelete, "mcp_deployment", namespace+"/"+name, domain.AuditOutcomeSuccess, "",
		map[string]any{"namespace": namespace, "name": name})
	return nil
}
