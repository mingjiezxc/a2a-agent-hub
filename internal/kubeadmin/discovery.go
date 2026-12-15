package kubeadmin

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

// DiscoveryCandidate is one discovered kagent/agentgateway installation.
type DiscoveryCandidate struct {
	Kind          string `json:"kind"`
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	Associable    bool   `json:"associable"`
	Detail        string `json:"detail"`
	AssociatedID  string `json:"associated_id,omitempty"`
	ControllerURL string `json:"controller_url,omitempty"`
	UIService     string `json:"ui_service,omitempty"`
	GatewayName   string `json:"gateway_name,omitempty"`
	GatewayClass  string `json:"gateway_class,omitempty"`
	Ready         bool   `json:"ready"`
	AgentCount    int    `json:"agent_count,omitempty"`
}

// DiscoveryView is the GET /api/kube/discovery payload.
type DiscoveryView struct {
	Kagent       []DiscoveryCandidate `json:"kagent"`
	Agentgateway []DiscoveryCandidate `json:"agentgateway"`
	Warnings     []string             `json:"warnings"`
}

type serviceSummary struct {
	Name        string
	Namespace   string
	Ports       []servicePort
	Labels      map[string]string
	Annotations map[string]string
}

type servicePort struct {
	Name        string `json:"name"`
	Port        int    `json:"port"`
	AppProtocol string `json:"appProtocol"`
}

type deploymentSummary struct {
	Name      string
	Namespace string
	Ready     int32
	Image     string
	Labels    map[string]string
}

func parseServices(items []kube.Item) []serviceSummary {
	out := make([]serviceSummary, 0, len(items))
	for _, item := range items {
		var obj struct {
			Metadata kube.ObjectMeta `json:"metadata"`
			Spec     struct {
				Ports []servicePort `json:"ports"`
			} `json:"spec"`
		}
		if json.Unmarshal(item.Raw, &obj) != nil || obj.Metadata.Name == "" {
			continue
		}
		out = append(out, serviceSummary{
			Name:        obj.Metadata.Name,
			Namespace:   obj.Metadata.Namespace,
			Ports:       obj.Spec.Ports,
			Labels:      obj.Metadata.Labels,
			Annotations: obj.Metadata.Annotations,
		})
	}
	return out
}

func parseNames(itemRaw []byte) (name, namespace string, labels map[string]string, ok bool) {
	meta, err := kube.Metadata(itemRaw)
	if err != nil {
		return "", "", nil, false
	}
	return meta.Name, meta.Namespace, meta.Labels, meta.Name != ""
}

func (s *Service) discoveryAllowed(namespace string) bool {
	if s.cfg == nil || len(s.cfg.KubeDiscoveryNamespaces) == 0 {
		return true
	}
	for _, allowed := range s.cfg.KubeDiscoveryNamespaces {
		if allowed == namespace {
			return true
		}
	}
	return false
}

func findControllerURL(services []serviceSummary, namespace string) (string, string, string) {
	var controller, ui *serviceSummary
	for i := range services {
		svc := &services[i]
		if svc.Namespace != namespace {
			continue
		}
		lower := strings.ToLower(svc.Name)
		if controller == nil && (lower == "kagent-controller" || strings.Contains(lower, "kagent-controller") ||
			(svc.Labels["app.kubernetes.io/name"] == "kagent" && svc.Labels["app.kubernetes.io/component"] == "controller")) {
			controller = svc
		}
		if ui == nil && (lower == "kagent-ui" || strings.HasSuffix(lower, "-ui") && strings.Contains(lower, "kagent") ||
			(svc.Labels["app.kubernetes.io/name"] == "kagent" && svc.Labels["app.kubernetes.io/component"] == "ui")) {
			ui = svc
		}
	}
	if controller == nil {
		return "", "", ""
	}
	port := 8083
	for _, p := range controller.Ports {
		if p.Port == 8083 || strings.EqualFold(p.Name, "http") || strings.Contains(strings.ToLower(p.Name), "http") {
			port = p.Port
			break
		}
	}
	url := fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", controller.Name, controller.Namespace, port)
	uiName := ""
	if ui != nil {
		uiName = ui.Name
	}
	return url, uiName, controller.Name
}

// Discovery scans the cluster for kagent and agentgateway installations.
func (s *Service) Discovery(ctx context.Context) (DiscoveryView, error) {
	out := DiscoveryView{
		Kagent:       []DiscoveryCandidate{},
		Agentgateway: []DiscoveryCandidate{},
		Warnings:     []string{},
	}
	if err := s.requireKube(); err != nil {
		return out, err
	}
	services := []serviceSummary{}
	if items, err := s.kube.List(ctx, kube.Services, ""); err == nil {
		services = parseServices(items)
	} else if !kube.IsNotFound(err) {
		out.Warnings = append(out.Warnings, "无法列出 Service: "+err.Error())
	}

	kagentAgents := map[string]int{}
	if items, err := s.kube.List(ctx, kube.KagentAgents, ""); err == nil {
		for _, item := range items {
			if _, ns, _, ok := parseNames(item.Raw); ok && s.discoveryAllowed(ns) {
				kagentAgents[ns]++
			}
		}
	} else if !kube.IsNotFound(err) && !kube.IsForbidden(err) {
		out.Warnings = append(out.Warnings, "无法列出 kagent Agent: "+err.Error())
	}

	var existingKagent []string
	if s.kagent != nil {
		sources, err := db.ListAgentSources(ctx, s.db)
		if err == nil {
			for _, src := range sources {
				existingKagent = append(existingKagent, src.ID+"/"+src.Namespace+"/"+src.ControllerURL)
			}
		}
	}

	namespaces := map[string]bool{}
	for ns, count := range kagentAgents {
		if count > 0 {
			namespaces[ns] = true
		}
	}
	for _, svc := range services {
		if s.discoveryAllowed(svc.Namespace) && strings.Contains(strings.ToLower(svc.Name), "kagent") {
			namespaces[svc.Namespace] = true
		}
	}
	for ns := range namespaces {
		controllerURL, uiService, controllerName := findControllerURL(services, ns)
		cand := DiscoveryCandidate{
			Kind:          "kagent",
			Namespace:     ns,
			Name:          "kagent-" + ns,
			ControllerURL: controllerURL,
			UIService:     uiService,
			AgentCount:    kagentAgents[ns],
			Associable:    controllerURL != "",
		}
		if controllerURL == "" {
			cand.Detail = "未找到 kagent-controller Service，无法建立关联"
		} else {
			cand.Ready = true
			cand.Detail = "controller: " + controllerName
		}
		for _, row := range existingKagent {
			parts := strings.SplitN(row, "/", 3)
			if len(parts) == 3 && parts[1] == ns && (parts[2] == controllerURL || controllerURL == "") {
				cand.AssociatedID = parts[0]
				break
			}
		}
		out.Kagent = append(out.Kagent, cand)
	}

	gateways, err := s.gatewayCandidates(ctx, &out)
	if err != nil {
		return out, err
	}
	out.Agentgateway = gateways
	sort.Slice(out.Kagent, func(i, j int) bool {
		return out.Kagent[i].Namespace < out.Kagent[j].Namespace
	})
	return out, nil
}

type gatewaySummary struct {
	Name         string
	Namespace    string
	GatewayClass string
	Controller   string
	Ready        bool
	Detail       string
}

func (s *Service) gatewayCandidates(ctx context.Context, view *DiscoveryView) ([]DiscoveryCandidate, error) {
	classItems, err := s.kube.List(ctx, kube.GatewayClasses, "")
	if err != nil {
		if kube.IsNotFound(err) || kube.IsForbidden(err) {
			if kube.IsForbidden(err) {
				view.Warnings = append(view.Warnings, "无法列出 GatewayClass，跳过 agentgateway 发现")
			}
			return []DiscoveryCandidate{}, nil
		}
		return nil, apperr.Wrap(apperr.CodeUpstream, 502, "无法列出 GatewayClass", err)
	}
	classes := map[string]string{}
	for _, item := range classItems {
		var obj struct {
			Metadata kube.ObjectMeta `json:"metadata"`
			Spec     struct {
				ControllerName string `json:"controllerName"`
			} `json:"spec"`
		}
		if json.Unmarshal(item.Raw, &obj) == nil && obj.Metadata.Name != "" {
			if strings.Contains(strings.ToLower(obj.Spec.ControllerName), "agentgateway") {
				classes[obj.Metadata.Name] = obj.Spec.ControllerName
			}
		}
	}
	if len(classes) == 0 {
		return []DiscoveryCandidate{}, nil
	}
	gatewayItems, err := s.kube.List(ctx, kube.Gateways, "")
	if err != nil {
		if kube.IsNotFound(err) {
			return []DiscoveryCandidate{}, nil
		}
		view.Warnings = append(view.Warnings, "无法列出 Gateway: "+err.Error())
		return []DiscoveryCandidate{}, nil
	}
	existing := map[string]string{}
	if rows, err := db.ListAgentgatewaySources(ctx, s.db); err == nil {
		for _, row := range rows {
			existing[row.Namespace+"/"+row.GatewayName] = row.ID
		}
	}
	out := []DiscoveryCandidate{}
	for _, item := range gatewayItems {
		var obj struct {
			Metadata kube.ObjectMeta `json:"metadata"`
			Spec     struct {
				GatewayClassName string `json:"gatewayClassName"`
			} `json:"spec"`
			Status struct {
				Conditions []struct {
					Type    string `json:"type"`
					Status  string `json:"status"`
					Message string `json:"message"`
					Reason  string `json:"reason"`
				} `json:"conditions"`
			} `json:"status"`
		}
		if json.Unmarshal(item.Raw, &obj) != nil || obj.Metadata.Name == "" {
			continue
		}
		controller, ok := classes[obj.Spec.GatewayClassName]
		if !ok || !s.discoveryAllowed(obj.Metadata.Namespace) {
			continue
		}
		cand := DiscoveryCandidate{
			Kind:         "agentgateway",
			Namespace:    obj.Metadata.Namespace,
			Name:         obj.Metadata.Name,
			GatewayName:  obj.Metadata.Name,
			GatewayClass: obj.Spec.GatewayClassName,
			Associable:   true,
			AssociatedID: existing[obj.Metadata.Namespace+"/"+obj.Metadata.Name],
			Ready:        true,
		}
		for _, cond := range obj.Status.Conditions {
			if cond.Status == "False" && (cond.Type == "Accepted" || cond.Type == "Programmed") {
				cand.Ready = false
				cand.Detail = cond.Type + ": " + cond.Message
			}
		}
		if cand.Detail == "" {
			cand.Detail = "controller: " + controller
		}
		out = append(out, cand)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (s *Service) inspectGateway(ctx context.Context, namespace, name string) (gatewaySummary, error) {
	raw, err := s.kube.Get(ctx, kube.Gateways, namespace, name)
	if err != nil {
		return gatewaySummary{}, err
	}
	var obj struct {
		Spec struct {
			GatewayClassName string `json:"gatewayClassName"`
		} `json:"spec"`
		Status struct {
			Conditions []struct {
				Type    string `json:"type"`
				Status  string `json:"status"`
				Message string `json:"message"`
			} `json:"conditions"`
		} `json:"status"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return gatewaySummary{}, apperr.Wrap(apperr.CodeUpstream, 502, "解析 Gateway 失败", err)
	}
	classRaw, err := s.kube.Get(ctx, kube.GatewayClasses, "", obj.Spec.GatewayClassName)
	if err != nil {
		return gatewaySummary{}, err
	}
	var class struct {
		Spec struct {
			ControllerName string `json:"controllerName"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(classRaw, &class); err != nil {
		return gatewaySummary{}, err
	}
	if !strings.Contains(strings.ToLower(class.Spec.ControllerName), "agentgateway") {
		return gatewaySummary{}, apperr.Invalid("该 Gateway 的 GatewayClass 不是 agentgateway 控制器")
	}
	out := gatewaySummary{
		Name: name, Namespace: namespace,
		GatewayClass: obj.Spec.GatewayClassName,
		Controller:   class.Spec.ControllerName,
		Ready:        true,
	}
	for _, cond := range obj.Status.Conditions {
		if cond.Status == "False" && (cond.Type == "Accepted" || cond.Type == "Programmed") {
			out.Ready = false
			out.Detail = cond.Type + ": " + cond.Message
		}
	}
	return out, nil
}
