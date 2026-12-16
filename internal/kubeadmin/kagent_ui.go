package kubeadmin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

// KagentUIInfo is the read-only view of a Kagent UI installation. The UI's
// Helm-owned runtime settings are never modified by the hub.
type KagentUIInfo struct {
	ServiceName  string `json:"service_name,omitempty"`
	ClusterURL   string `json:"cluster_url,omitempty"`
	ExternalURL  string `json:"external_url,omitempty"`
	Ready        bool   `json:"ready"`
	AuthProxy    bool   `json:"auth_proxy"`
	HelmManaged  bool   `json:"helm_managed"`
	ReadOnlyNote string `json:"read_only_note"`
}

func (s *Service) kagentUIInfo(ctx context.Context, src kagent.SourceDTO) *KagentUIInfo {
	info := &KagentUIInfo{
		ReadOnlyNote: "Kagent UI 的 basePath、externalUrl 等运行参数由 Helm 管理；Hub 只读展示并提供独立入口跳转，不代理或内嵌 Kagent UI。",
	}
	services, err := s.servicesInNamespace(ctx, src.Namespace)
	if err != nil {
		return info
	}
	_, uiName, _ := findControllerURL(services, src.Namespace)
	var ui *serviceSummary
	for i := range services {
		if services[i].Name == uiName {
			ui = &services[i]
			break
		}
	}
	if ui == nil {
		info.ReadOnlyNote += " 未发现 kagent-ui Service。"
		return info
	}
	info.ServiceName = ui.Name
	port := 8080
	if len(ui.Ports) > 0 && ui.Ports[0].Port > 0 {
		port = ui.Ports[0].Port
	}
	info.ClusterURL = fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", ui.Name, ui.Namespace, port)
	info.HelmManaged = ui.Annotations["meta.helm.sh/release-name"] != "" || strings.EqualFold(ui.Labels["app.kubernetes.io/managed-by"], "Helm")

	if deployments, err := s.kube.List(ctx, kube.Deployments, src.Namespace); err == nil {
		for _, item := range deployments {
			var obj struct {
				Metadata kube.ObjectMeta `json:"metadata"`
				Spec     struct {
					Template struct {
						Spec struct {
							Containers []struct {
								Image string `json:"image"`
							} `json:"containers"`
						} `json:"spec"`
					} `json:"template"`
				} `json:"spec"`
				Status struct {
					ReadyReplicas int32 `json:"readyReplicas"`
				} `json:"status"`
			}
			if json.Unmarshal(item.Raw, &obj) != nil {
				continue
			}
			lower := strings.ToLower(obj.Metadata.Name)
			if strings.Contains(lower, "oauth2-proxy") {
				info.AuthProxy = true
			}
			if obj.Metadata.Name == ui.Name || (strings.Contains(lower, "kagent") && strings.Contains(lower, "ui")) {
				if obj.Status.ReadyReplicas > 0 {
					info.Ready = true
				}
				if obj.Metadata.Annotations["meta.helm.sh/release-name"] != "" {
					info.HelmManaged = true
				}
			}
		}
	}
	for _, svc := range services {
		if strings.Contains(strings.ToLower(svc.Name), "oauth2-proxy") {
			info.AuthProxy = true
		}
	}

	if routes, err := s.kube.List(ctx, kube.HTTPRoutes, src.Namespace); err == nil {
		for _, item := range routes {
			var obj struct {
				Spec struct {
					Hostnames []string `json:"hostnames"`
					Rules     []struct {
						BackendRefs []struct {
							Name string `json:"name"`
						} `json:"backendRefs"`
					} `json:"rules"`
				} `json:"spec"`
			}
			if json.Unmarshal(item.Raw, &obj) != nil || len(obj.Spec.Hostnames) == 0 {
				continue
			}
			for _, rule := range obj.Spec.Rules {
				for _, ref := range rule.BackendRefs {
					if ref.Name == ui.Name {
						info.ExternalURL = "https://" + obj.Spec.Hostnames[0]
						break
					}
				}
			}
			if info.ExternalURL != "" {
				break
			}
		}
	}
	if info.ExternalURL == "" {
		if ingresses, err := s.kube.List(ctx, kube.Ingresses, src.Namespace); err == nil {
			for _, item := range ingresses {
				var obj struct {
					Spec struct {
						Rules []struct {
							Host string `json:"host"`
							HTTP struct {
								Paths []struct {
									Backend struct {
										Service struct {
											Name string `json:"name"`
										} `json:"service"`
									} `json:"backend"`
								} `json:"paths"`
							} `json:"http"`
						} `json:"rules"`
						TLS []json.RawMessage `json:"tls"`
					} `json:"spec"`
				}
				if json.Unmarshal(item.Raw, &obj) != nil {
					continue
				}
				scheme := "http"
				if len(obj.Spec.TLS) > 0 {
					scheme = "https"
				}
				for _, rule := range obj.Spec.Rules {
					if rule.Host == "" {
						continue
					}
					for _, path := range rule.HTTP.Paths {
						if path.Backend.Service.Name == ui.Name {
							info.ExternalURL = scheme + "://" + rule.Host
							break
						}
					}
					if info.ExternalURL != "" {
						break
					}
				}
				if info.ExternalURL != "" {
					break
				}
			}
		}
	}
	return info
}
