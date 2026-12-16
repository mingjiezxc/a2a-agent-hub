package kubeadmin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

var dataKeyPattern = regexp.MustCompile(`^[-._a-zA-Z0-9]+$`)

// ConfigMapSummary is one entry in the ConfigMap list.
type ConfigMapSummary struct {
	Name            string `json:"name"`
	Namespace       string `json:"namespace"`
	Managed         bool   `json:"managed"`
	Origin          string `json:"origin,omitempty"`
	ExternalManager bool   `json:"external_manager"`
}

// ConfigMapDetail exposes editable data and read-only binaryData key names.
type ConfigMapDetail struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	Data            map[string]string `json:"data"`
	BinaryKeys      []string          `json:"binary_keys"`
	ResourceVersion string            `json:"resource_version"`
	Managed         bool              `json:"managed"`
	Origin          string            `json:"origin,omitempty"`
	ExternalManager bool              `json:"external_manager"`
}

// ConfigMapKeys exposes only the data key names that MCP references can
// select. ConfigMap values and binaryData are never part of this response.
type ConfigMapKeys struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Keys      []string `json:"keys"`
}

// ConfigMapInput is a ConfigMap create/update payload.
type ConfigMapInput struct {
	Namespace       string            `json:"namespace"`
	Name            string            `json:"name"`
	Data            map[string]string `json:"data"`
	ResourceVersion string            `json:"resource_version"`
	Adopt           bool              `json:"adopt"`
}

// SecretSummary is one entry in the metadata-only Secret list.
type SecretSummary struct {
	Name            string `json:"name"`
	Namespace       string `json:"namespace"`
	Managed         bool   `json:"managed"`
	Origin          string `json:"origin,omitempty"`
	ExternalManager bool   `json:"external_manager"`
}

// SecretDetail contains key names only, never Secret values.
type SecretDetail struct {
	Name            string   `json:"name"`
	Namespace       string   `json:"namespace"`
	Type            string   `json:"type"`
	Keys            []string `json:"keys"`
	ResourceVersion string   `json:"resource_version"`
	Managed         bool     `json:"managed"`
	Origin          string   `json:"origin,omitempty"`
	ExternalManager bool     `json:"external_manager"`
}

// SecretInput creates a write-only Secret.
type SecretInput struct {
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Type      string            `json:"type"`
	Data      map[string]string `json:"data"`
}

// SecretPatch adds/rotates and removes Secret keys without reading old data.
type SecretPatch struct {
	Set             map[string]string `json:"set"`
	Remove          []string          `json:"remove"`
	ResourceVersion string            `json:"resource_version"`
	Adopt           bool              `json:"adopt"`
}

func normalizeConfigMapInput(in *ConfigMapInput) error {
	if in.Data == nil {
		in.Data = map[string]string{}
	}
	if err := validateKeyMap(in.Data); err != nil {
		return err
	}
	if len(in.Data) > 200 {
		return apperr.Invalid("ConfigMap 最多配置 200 个 key")
	}
	return nil
}

func normalizeSecretInput(in *SecretInput) error {
	in.Type = strings.TrimSpace(in.Type)
	if in.Type == "" {
		in.Type = "Opaque"
	}
	if systemSecretType(in.Type) {
		return apperr.Invalid("系统管理的 Secret 类型不可由 Hub 创建")
	}
	if len(in.Type) > 253 {
		return apperr.Invalid("Secret 类型过长")
	}
	if err := validateKeyMap(in.Data); err != nil {
		return err
	}
	if len(in.Data) == 0 || len(in.Data) > 200 {
		return apperr.Invalid("Secret 需要 1 到 200 个 key")
	}
	return nil
}

func validateSecretPatch(in *SecretPatch) error {
	if len(in.Set) == 0 && len(in.Remove) == 0 {
		return apperr.Invalid("至少提供要新增、替换或删除的 key")
	}
	if len(in.Set)+len(in.Remove) > 200 {
		return apperr.Invalid("单次最多修改 200 个 key")
	}
	if err := validateKeyMap(in.Set); err != nil {
		return err
	}
	for _, key := range in.Remove {
		if !dataKeyPattern.MatchString(key) || len(key) > 253 {
			return apperr.Invalid("非法的 Secret key")
		}
		if _, both := in.Set[key]; both {
			return apperr.Invalid("同一个 key 不能同时设置和删除")
		}
	}
	return nil
}

func validateKeyMap(values map[string]string) error {
	total := 0
	for key, value := range values {
		if !dataKeyPattern.MatchString(key) || len(key) > 253 {
			return apperr.Invalid("配置 key 只能包含字母、数字、-、_ 和 .")
		}
		total += len(value)
	}
	if total > 1<<20 {
		return apperr.Invalid("配置内容不能超过 1 MiB")
	}
	return nil
}

func (s *Service) listConfigMaps(ctx context.Context, namespace string) ([]ConfigMapSummary, error) {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return nil, err
	}
	items, err := s.kube.ListMetadata(ctx, kube.ConfigMaps, namespace)
	if err != nil {
		return nil, writeError(err, "ConfigMap 不存在", "ConfigMap 冲突", "无权列出 ConfigMap", "列出 ConfigMap 失败")
	}
	out := make([]ConfigMapSummary, 0, len(items))
	for _, item := range items {
		meta, err := kube.Metadata(item.Raw)
		if err != nil {
			continue
		}
		own := ownershipOf(meta)
		out = append(out, ConfigMapSummary{
			Name: meta.Name, Namespace: attrNamespace(meta, namespace),
			Managed: own.Managed, Origin: own.Origin, ExternalManager: own.ExternalManager,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func attrNamespace(meta kube.ObjectMeta, fallback string) string {
	if meta.Namespace != "" {
		return meta.Namespace
	}
	return fallback
}

func (s *Service) getConfigMap(ctx context.Context, namespace, name string) (ConfigMapDetail, error) {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return ConfigMapDetail{}, err
	}
	if !validDNSSubdomain(name) {
		return ConfigMapDetail{}, apperr.Invalid("非法的 ConfigMap 名称")
	}
	raw, err := s.kube.Get(ctx, kube.ConfigMaps, namespace, name)
	if err != nil {
		return ConfigMapDetail{}, writeError(err, "ConfigMap 不存在", "ConfigMap 冲突", "无权读取 ConfigMap", "读取 ConfigMap 失败")
	}
	var obj struct {
		Metadata kube.ObjectMeta            `json:"metadata"`
		Data     map[string]string          `json:"data"`
		Binary   map[string]json.RawMessage `json:"binaryData"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ConfigMapDetail{}, apperr.Wrap(apperr.CodeUpstream, 502, "解析 ConfigMap 失败", err)
	}
	own := ownershipOf(obj.Metadata)
	if obj.Data == nil {
		obj.Data = map[string]string{}
	}
	return ConfigMapDetail{
		Name: name, Namespace: namespace, Data: obj.Data, BinaryKeys: sortedKeys(obj.Binary),
		ResourceVersion: obj.Metadata.ResourceVersion, Managed: own.Managed, Origin: own.Origin,
		ExternalManager: own.ExternalManager,
	}, nil
}

func (s *Service) getConfigMapKeys(ctx context.Context, namespace, name string) (ConfigMapKeys, error) {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return ConfigMapKeys{}, err
	}
	if !validDNSSubdomain(name) {
		return ConfigMapKeys{}, apperr.Invalid("非法的 ConfigMap 名称")
	}
	raw, err := s.kube.Get(ctx, kube.ConfigMaps, namespace, name)
	if err != nil {
		return ConfigMapKeys{}, writeError(err, "ConfigMap 不存在", "ConfigMap 冲突", "无权读取 ConfigMap", "读取 ConfigMap 失败")
	}
	var obj struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ConfigMapKeys{}, apperr.Wrap(apperr.CodeUpstream, 502, "解析 ConfigMap 失败", err)
	}
	return ConfigMapKeys{Name: name, Namespace: namespace, Keys: sortedKeys(obj.Data)}, nil
}

func configMapObject(namespace, name string, data map[string]string, meta kube.ObjectMeta, origin string) map[string]any {
	labels := map[string]string{}
	annotations := map[string]string{}
	for k, v := range meta.Labels {
		labels[k] = v
	}
	for k, v := range meta.Annotations {
		annotations[k] = v
	}
	for k, v := range hubLabels("", "kube.configmap") {
		labels[k] = v
	}
	annotations[annOrigin] = origin
	return map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name": name, "namespace": namespace, "labels": labels, "annotations": annotations,
		},
		"data": data,
	}
}

func (s *Service) createConfigMap(ctx context.Context, actor agents.Actor, in ConfigMapInput) (ConfigMapDetail, error) {
	if err := s.requireWriteNamespace(in.Namespace); err != nil {
		return ConfigMapDetail{}, err
	}
	if !validDNSSubdomain(in.Name) {
		return ConfigMapDetail{}, apperr.Invalid("非法的 ConfigMap 名称")
	}
	if err := normalizeConfigMapInput(&in); err != nil {
		return ConfigMapDetail{}, err
	}
	if _, err := s.kube.GetMetadata(ctx, kube.ConfigMaps, in.Namespace, in.Name); err == nil {
		return ConfigMapDetail{}, apperr.Conflict("ConfigMap 已存在；如需修改请进入编辑并确认接管")
	} else if !kube.IsNotFound(err) {
		return ConfigMapDetail{}, writeError(err, "ConfigMap 不存在", "ConfigMap 冲突", "无权读取 ConfigMap", "读取 ConfigMap 失败")
	}
	obj := configMapObject(in.Namespace, in.Name, in.Data, kube.ObjectMeta{}, originCreated)
	raw, err := s.kube.Apply(ctx, kube.ConfigMaps, in.Namespace, in.Name, mustJSON(obj), false, false)
	if err != nil {
		return ConfigMapDetail{}, writeError(err, "ConfigMap 不存在", "ConfigMap 冲突", "无权创建 ConfigMap", "创建 ConfigMap 失败")
	}
	meta, _ := kube.Metadata(raw)
	s.record(ctx, actor, audit.ActionKubeConfigMapCreate, "configmap", in.Namespace+"/"+in.Name, domain.AuditOutcomeSuccess, "",
		map[string]any{"namespace": in.Namespace, "name": in.Name, "keys": len(in.Data)})
	return ConfigMapDetail{
		Name: in.Name, Namespace: in.Namespace, Data: in.Data, BinaryKeys: []string{},
		ResourceVersion: meta.ResourceVersion, Managed: true, Origin: originCreated,
	}, nil
}

func (s *Service) updateConfigMap(ctx context.Context, actor agents.Actor, namespace, name string, in ConfigMapInput) (ConfigMapDetail, error) {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return ConfigMapDetail{}, err
	}
	if !validDNSSubdomain(name) {
		return ConfigMapDetail{}, apperr.Invalid("非法的 ConfigMap 名称")
	}
	if err := normalizeConfigMapInput(&in); err != nil {
		return ConfigMapDetail{}, err
	}
	current, err := s.getConfigMap(ctx, namespace, name)
	if err != nil {
		return ConfigMapDetail{}, err
	}
	if in.ResourceVersion == "" || in.ResourceVersion != current.ResourceVersion {
		return ConfigMapDetail{}, apperr.Conflict("ConfigMap 已被修改，请重新加载后再保存")
	}
	metaRaw, err := s.kube.GetMetadata(ctx, kube.ConfigMaps, namespace, name)
	if err != nil {
		return ConfigMapDetail{}, writeError(err, "ConfigMap 不存在", "ConfigMap 冲突", "无权读取 ConfigMap", "读取 ConfigMap 失败")
	}
	meta, _ := kube.Metadata(metaRaw)
	own := ownershipOf(meta)
	origin := originCreated
	if !own.Managed {
		if !in.Adopt {
			return ConfigMapDetail{}, apperr.Conflict("ConfigMap 不由 Hub 管理；确认接管后才能修改")
		}
		if own.ExternalManager {
			return ConfigMapDetail{}, apperr.Conflict("ConfigMap 由 Helm/Argo/Flux 等外部工具管理，拒绝接管")
		}
		origin = originAdopted
	} else {
		origin = own.Origin
	}
	removed := []string{}
	for key := range current.Data {
		if _, keep := in.Data[key]; !keep {
			removed = append(removed, key)
		}
	}
	if len(removed) > 0 {
		if refs, refErr := s.referencedByHubMCP(ctx, namespace, "configmap", name, removed); refErr != nil {
			return ConfigMapDetail{}, refErr
		} else if len(refs) > 0 {
			return ConfigMapDetail{}, apperr.Conflict("ConfigMap key 正被 MCP 部署引用: " + strings.Join(refs, ", "))
		}
	}
	patchData := map[string]any{}
	for key, value := range in.Data {
		patchData[key] = value
	}
	for _, key := range removed {
		patchData[key] = nil
	}
	patch := map[string]any{
		"metadata": map[string]any{"resourceVersion": current.ResourceVersion},
		"data":     patchData,
	}
	if !own.Managed {
		labels := map[string]string{}
		annotations := map[string]string{}
		for k, v := range meta.Labels {
			labels[k] = v
		}
		for k, v := range meta.Annotations {
			annotations[k] = v
		}
		for k, v := range hubLabels("", "kube.configmap") {
			labels[k] = v
		}
		annotations[annOrigin] = origin
		patch["metadata"].(map[string]any)["labels"] = labels
		patch["metadata"].(map[string]any)["annotations"] = annotations
	}
	raw, err := s.kube.PatchMerge(ctx, kube.ConfigMaps, namespace, name, mustJSON(patch))
	if err != nil {
		return ConfigMapDetail{}, writeError(err, "ConfigMap 不存在", "ConfigMap 已被修改", "无权修改 ConfigMap", "修改 ConfigMap 失败")
	}
	updatedMeta, _ := kube.Metadata(raw)
	action := audit.ActionKubeConfigMapUpdate
	s.record(ctx, actor, action, "configmap", namespace+"/"+name, domain.AuditOutcomeSuccess, "",
		map[string]any{"namespace": namespace, "name": name, "keys": len(in.Data), "adopt": origin == originAdopted})
	return ConfigMapDetail{
		Name: name, Namespace: namespace, Data: in.Data, BinaryKeys: current.BinaryKeys,
		ResourceVersion: updatedMeta.ResourceVersion, Managed: true, Origin: origin,
	}, nil
}

func (s *Service) deleteConfigMap(ctx context.Context, actor agents.Actor, namespace, name string) error {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return err
	}
	if !validDNSSubdomain(name) {
		return apperr.Invalid("非法的 ConfigMap 名称")
	}
	metaRaw, err := s.kube.GetMetadata(ctx, kube.ConfigMaps, namespace, name)
	if err != nil {
		return writeError(err, "ConfigMap 不存在", "ConfigMap 冲突", "无权读取 ConfigMap", "读取 ConfigMap 失败")
	}
	meta, _ := kube.Metadata(metaRaw)
	own := ownershipOf(meta)
	if !own.Managed || own.Origin != originCreated {
		return apperr.Conflict("只能删除由 Hub 创建且未被接管的 ConfigMap")
	}
	refs, err := s.referencedByHubMCP(ctx, namespace, "configmap", name, nil)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return apperr.Conflict("ConfigMap 正被 MCP 部署引用: " + strings.Join(refs, ", "))
	}
	if err := s.kube.Delete(ctx, kube.ConfigMaps, namespace, name); err != nil {
		return writeError(err, "ConfigMap 不存在", "ConfigMap 冲突", "无权删除 ConfigMap", "删除 ConfigMap 失败")
	}
	s.record(ctx, actor, audit.ActionKubeConfigMapDelete, "configmap", namespace+"/"+name, domain.AuditOutcomeSuccess, "",
		map[string]any{"namespace": namespace, "name": name})
	return nil
}

func (s *Service) listSecrets(ctx context.Context, namespace string) ([]SecretSummary, error) {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return nil, err
	}
	items, err := s.kube.ListMetadata(ctx, kube.Secrets, namespace)
	if err != nil {
		return nil, writeError(err, "Secret 不存在", "Secret 冲突", "无权列出 Secret", "列出 Secret 失败")
	}
	out := make([]SecretSummary, 0, len(items))
	for _, item := range items {
		meta, err := kube.Metadata(item.Raw)
		if err != nil {
			continue
		}
		own := ownershipOf(meta)
		out = append(out, SecretSummary{
			Name: meta.Name, Namespace: attrNamespace(meta, namespace),
			Managed: own.Managed, Origin: own.Origin, ExternalManager: own.ExternalManager,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Service) getSecretKeys(ctx context.Context, namespace, name string) (SecretDetail, error) {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return SecretDetail{}, err
	}
	if !validDNSSubdomain(name) {
		return SecretDetail{}, apperr.Invalid("非法的 Secret 名称")
	}
	raw, err := s.kube.Get(ctx, kube.Secrets, namespace, name)
	if err != nil {
		return SecretDetail{}, writeError(err, "Secret 不存在", "Secret 冲突", "无权读取 Secret", "读取 Secret 失败")
	}
	info, err := kube.ExtractSecretKeys(raw)
	if err != nil {
		return SecretDetail{}, apperr.Wrap(apperr.CodeUpstream, 502, "解析 Secret 失败", err)
	}
	own := ownershipOf(info.Metadata)
	return SecretDetail{
		Name: name, Namespace: namespace, Type: info.Type, Keys: info.Keys,
		ResourceVersion: info.Metadata.ResourceVersion, Managed: own.Managed, Origin: own.Origin,
		ExternalManager: own.ExternalManager,
	}, nil
}

func (s *Service) createSecret(ctx context.Context, actor agents.Actor, in SecretInput) (SecretDetail, error) {
	if err := s.requireWriteNamespace(in.Namespace); err != nil {
		return SecretDetail{}, err
	}
	if !validDNSSubdomain(in.Name) {
		return SecretDetail{}, apperr.Invalid("非法的 Secret 名称")
	}
	if err := normalizeSecretInput(&in); err != nil {
		return SecretDetail{}, err
	}
	if _, err := s.kube.GetMetadata(ctx, kube.Secrets, in.Namespace, in.Name); err == nil {
		return SecretDetail{}, apperr.Conflict("Secret 已存在；如需修改请进入编辑并确认接管")
	} else if !kube.IsNotFound(err) {
		return SecretDetail{}, writeError(err, "Secret 不存在", "Secret 冲突", "无权读取 Secret", "读取 Secret 失败")
	}
	data := make(map[string]string, len(in.Data))
	keys := make([]string, 0, len(in.Data))
	for key, value := range in.Data {
		data[key] = base64.StdEncoding.EncodeToString([]byte(value))
		keys = append(keys, key)
	}
	sort.Strings(keys)
	obj := map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]any{
			"name": in.Name, "namespace": in.Namespace,
			"labels":      hubLabels("", "kube.secret"),
			"annotations": hubAnnotations(originCreated),
		},
		"type": in.Type,
		"data": data,
	}
	raw, err := s.kube.Apply(ctx, kube.Secrets, in.Namespace, in.Name, mustJSON(obj), false, false)
	if err != nil {
		return SecretDetail{}, writeError(err, "Secret 不存在", "Secret 冲突", "无权创建 Secret", "创建 Secret 失败")
	}
	meta, _ := kube.Metadata(raw)
	s.record(ctx, actor, audit.ActionKubeSecretCreate, "secret", in.Namespace+"/"+in.Name, domain.AuditOutcomeSuccess, "",
		map[string]any{"namespace": in.Namespace, "name": in.Name, "type": in.Type, "keys": keys})
	return SecretDetail{
		Name: in.Name, Namespace: in.Namespace, Type: in.Type, Keys: keys,
		ResourceVersion: meta.ResourceVersion, Managed: true, Origin: originCreated,
	}, nil
}

func (s *Service) updateSecret(ctx context.Context, actor agents.Actor, namespace, name string, in SecretPatch) (SecretDetail, error) {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return SecretDetail{}, err
	}
	if !validDNSSubdomain(name) {
		return SecretDetail{}, apperr.Invalid("非法的 Secret 名称")
	}
	if err := validateSecretPatch(&in); err != nil {
		return SecretDetail{}, err
	}
	rawSecret, err := s.kube.Get(ctx, kube.Secrets, namespace, name)
	if err != nil {
		return SecretDetail{}, writeError(err, "Secret 不存在", "Secret 冲突", "无权读取 Secret", "读取 Secret 失败")
	}
	info, err := kube.ExtractSecretKeys(rawSecret)
	if err != nil {
		return SecretDetail{}, apperr.Wrap(apperr.CodeUpstream, 502, "解析 Secret 失败", err)
	}
	if systemSecretType(info.Type) {
		return SecretDetail{}, apperr.Conflict("系统管理的 Secret 类型不可由 Hub 修改")
	}
	meta := info.Metadata
	own := ownershipOf(meta)
	if in.ResourceVersion == "" || in.ResourceVersion != meta.ResourceVersion {
		return SecretDetail{}, apperr.Conflict("Secret 已被修改，请重新加载后再保存")
	}
	origin := originCreated
	if !own.Managed {
		if !in.Adopt {
			return SecretDetail{}, apperr.Conflict("Secret 不由 Hub 管理；确认接管后才能修改")
		}
		if own.ExternalManager {
			return SecretDetail{}, apperr.Conflict("Secret 由 Helm/Argo/Flux 等外部工具管理，拒绝接管")
		}
		origin = originAdopted
	} else {
		origin = own.Origin
	}
	if len(in.Remove) > 0 {
		if refs, refErr := s.referencedByHubMCP(ctx, namespace, "secret", name, in.Remove); refErr != nil {
			return SecretDetail{}, refErr
		} else if len(refs) > 0 {
			return SecretDetail{}, apperr.Conflict("被删除的 Secret key 正被 MCP 部署引用: " + strings.Join(refs, ", "))
		}
	}
	data := map[string]any{}
	for key, value := range in.Set {
		data[key] = base64.StdEncoding.EncodeToString([]byte(value))
	}
	for _, key := range in.Remove {
		data[key] = nil
	}
	patch := map[string]any{
		"metadata": map[string]any{"resourceVersion": meta.ResourceVersion},
		"data":     data,
	}
	if !own.Managed {
		labels := map[string]string{}
		annotations := map[string]string{}
		for k, v := range meta.Labels {
			labels[k] = v
		}
		for k, v := range meta.Annotations {
			annotations[k] = v
		}
		for k, v := range hubLabels("", "kube.secret") {
			labels[k] = v
		}
		annotations[annOrigin] = origin
		patch["metadata"].(map[string]any)["labels"] = labels
		patch["metadata"].(map[string]any)["annotations"] = annotations
	}
	raw, err := s.kube.PatchMerge(ctx, kube.Secrets, namespace, name, mustJSON(patch))
	if err != nil {
		return SecretDetail{}, writeError(err, "Secret 不存在", "Secret 已被修改", "无权修改 Secret", "修改 Secret 失败")
	}
	updatedMeta, _ := kube.Metadata(raw)
	s.record(ctx, actor, audit.ActionKubeSecretUpdate, "secret", namespace+"/"+name, domain.AuditOutcomeSuccess, "",
		map[string]any{"namespace": namespace, "name": name, "keys": sortedKeys(in.Set), "removed": in.Remove, "adopt": origin == originAdopted})
	keys := mergeSecretKeys(info.Keys, in.Set, in.Remove)
	return SecretDetail{
		Name: name, Namespace: namespace, Type: info.Type, Keys: keys,
		ResourceVersion: updatedMeta.ResourceVersion, Managed: true, Origin: origin,
	}, nil
}

func systemSecretType(typ string) bool {
	switch typ {
	case "kubernetes.io/service-account-token", "bootstrap.kubernetes.io/token":
		return true
	default:
		return false
	}
}

func mergeSecretKeys(existing []string, set map[string]string, remove []string) []string {
	all := map[string]bool{}
	for _, key := range existing {
		all[key] = true
	}
	for key := range set {
		all[key] = true
	}
	for _, key := range remove {
		delete(all, key)
	}
	return sortedKeys(all)
}

func (s *Service) deleteSecret(ctx context.Context, actor agents.Actor, namespace, name string) error {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return err
	}
	if !validDNSSubdomain(name) {
		return apperr.Invalid("非法的 Secret 名称")
	}
	metaRaw, err := s.kube.GetMetadata(ctx, kube.Secrets, namespace, name)
	if err != nil {
		return writeError(err, "Secret 不存在", "Secret 冲突", "无权读取 Secret", "读取 Secret 失败")
	}
	meta, _ := kube.Metadata(metaRaw)
	own := ownershipOf(meta)
	if !own.Managed || own.Origin != originCreated {
		return apperr.Conflict("只能删除由 Hub 创建且未被接管的 Secret")
	}
	refs, err := s.referencedByHubMCP(ctx, namespace, "secret", name, nil)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return apperr.Conflict("Secret 正被 MCP 部署引用: " + strings.Join(refs, ", "))
	}
	if err := s.kube.Delete(ctx, kube.Secrets, namespace, name); err != nil {
		return writeError(err, "Secret 不存在", "Secret 冲突", "无权删除 Secret", "删除 Secret 失败")
	}
	s.record(ctx, actor, audit.ActionKubeSecretDelete, "secret", namespace+"/"+name, domain.AuditOutcomeSuccess, "",
		map[string]any{"namespace": namespace, "name": name})
	return nil
}

func (s *Service) previewConfigMap(ctx context.Context, namespace, name string, data map[string]string) error {
	if err := s.requireWriteNamespace(namespace); err != nil {
		return err
	}
	if !validDNSSubdomain(name) {
		return apperr.Invalid("非法的 ConfigMap 名称")
	}
	if err := validateKeyMap(data); err != nil {
		return err
	}
	if len(data) > 200 {
		return apperr.Invalid("ConfigMap 最多配置 200 个 key")
	}
	obj := configMapObject(namespace, name, data, kube.ObjectMeta{}, originCreated)
	if _, err := s.kube.Apply(ctx, kube.ConfigMaps, namespace, name, mustJSON(obj), true, false); err != nil {
		if kube.IsConflict(err) {
			return apperr.Conflict("同名的 ConfigMap 已存在，不能从此处创建；请编辑并接管")
		}
		return writeError(err, "ConfigMap 不存在", "ConfigMap 冲突", "无权校验 ConfigMap", "ConfigMap 校验失败")
	}
	return nil
}

// referencedByHubMCP returns Hub-managed MCP Deployment names that reference a
// Secret/ConfigMap. When keys is empty it reports any reference to the object;
// otherwise only matching keys.
type mcpRefDeployment struct {
	Metadata kube.ObjectMeta `json:"metadata"`
	Spec     struct {
		Template struct {
			Spec struct {
				ImagePullSecrets []struct {
					Name string `json:"name"`
				} `json:"imagePullSecrets"`
				InitContainers []mcpRefContainer `json:"initContainers"`
				Containers     []mcpRefContainer `json:"containers"`
				Volumes        []struct {
					Secret *struct {
						SecretName string `json:"secretName"`
					} `json:"secret"`
					ConfigMap *struct {
						Name string `json:"name"`
					} `json:"configMap"`
					Projected *struct {
						Sources []struct {
							Secret *struct {
								Name string `json:"name"`
							} `json:"secret"`
							ConfigMap *struct {
								Name string `json:"name"`
							} `json:"configMap"`
						} `json:"sources"`
					} `json:"projected"`
				} `json:"volumes"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
}

type mcpRefContainer struct {
	Env []struct {
		ValueFrom struct {
			SecretKeyRef *struct {
				Name string `json:"name"`
				Key  string `json:"key"`
			} `json:"secretKeyRef"`
			ConfigMapKeyRef *struct {
				Name string `json:"name"`
				Key  string `json:"key"`
			} `json:"configMapKeyRef"`
		} `json:"valueFrom"`
	} `json:"env"`
	EnvFrom []struct {
		SecretRef *struct {
			Name string `json:"name"`
		} `json:"secretRef"`
		ConfigMapRef *struct {
			Name string `json:"name"`
		} `json:"configMapRef"`
	} `json:"envFrom"`
}

func (s *Service) referencedByHubMCP(ctx context.Context, namespace, kind, name string, keys []string) ([]string, error) {
	items, err := s.kube.List(ctx, kube.Deployments, namespace)
	if err != nil {
		if kube.IsNotFound(err) {
			return nil, nil
		}
		return nil, apperr.Wrap(apperr.CodeUpstream, 502, "检查 MCP 引用失败", err)
	}
	wanted := map[string]bool{}
	for _, key := range keys {
		wanted[key] = true
	}
	var out []string
	for _, item := range items {
		var obj mcpRefDeployment
		if json.Unmarshal(item.Raw, &obj) != nil {
			continue
		}
		own := ownershipOf(obj.Metadata)
		if !own.Managed || obj.Metadata.Labels[labelMCP] != "true" {
			continue
		}
		matched := false
		if kind == "secret" {
			for _, pull := range obj.Spec.Template.Spec.ImagePullSecrets {
				if pull.Name == name {
					matched = true
				}
			}
		}
		containers := make([]mcpRefContainer, 0, len(obj.Spec.Template.Spec.Containers)+len(obj.Spec.Template.Spec.InitContainers))
		containers = append(containers, obj.Spec.Template.Spec.Containers...)
		containers = append(containers, obj.Spec.Template.Spec.InitContainers...)
		for _, c := range containers {
			for _, e := range c.Env {
				if kind == "secret" && e.ValueFrom.SecretKeyRef != nil &&
					e.ValueFrom.SecretKeyRef.Name == name &&
					(len(keys) == 0 || wanted[e.ValueFrom.SecretKeyRef.Key]) {
					matched = true
				}
				if kind == "configmap" && e.ValueFrom.ConfigMapKeyRef != nil &&
					e.ValueFrom.ConfigMapKeyRef.Name == name &&
					(len(keys) == 0 || wanted[e.ValueFrom.ConfigMapKeyRef.Key]) {
					matched = true
				}
			}
			for _, ef := range c.EnvFrom {
				if kind == "secret" && ef.SecretRef != nil && ef.SecretRef.Name == name {
					matched = true
				}
				if kind == "configmap" && ef.ConfigMapRef != nil && ef.ConfigMapRef.Name == name {
					matched = true
				}
			}
		}
		for _, v := range obj.Spec.Template.Spec.Volumes {
			if kind == "secret" && v.Secret != nil && v.Secret.SecretName == name {
				matched = true
			}
			if kind == "configmap" && v.ConfigMap != nil && v.ConfigMap.Name == name {
				matched = true
			}
			if v.Projected != nil {
				for _, source := range v.Projected.Sources {
					if kind == "secret" && source.Secret != nil && source.Secret.Name == name {
						matched = true
					}
					if kind == "configmap" && source.ConfigMap != nil && source.ConfigMap.Name == name {
						matched = true
					}
				}
			}
		}
		if matched {
			out = append(out, obj.Metadata.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}

func mustJSON(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("kubeadmin: marshal JSON: %v", err))
	}
	return raw
}
