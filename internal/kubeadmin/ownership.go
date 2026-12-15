package kubeadmin

import (
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

const (
	labelManagedBy    = "app.kubernetes.io/managed-by"
	labelAssociation  = "a2a-agent-hub/association"
	labelResourceType = "a2a-agent-hub/resource-type"
	labelMCP          = "a2a-agent-hub/mcp"
	annOrigin         = "a2a-agent-hub/origin"
	hubManager        = "a2a-agent-hub"
	originCreated     = "created"
	originAdopted     = "adopted"
)

type ownership struct {
	Managed         bool
	Origin          string
	Association     string
	ResourceType    string
	ExternalManager bool
}

func ownershipOf(meta kube.ObjectMeta) ownership {
	out := ownership{
		Managed:      meta.Labels[labelManagedBy] == hubManager,
		Origin:       meta.Annotations[annOrigin],
		Association:  meta.Labels[labelAssociation],
		ResourceType: meta.Labels[labelResourceType],
	}
	if out.Managed && out.Origin == "" {
		out.Origin = originCreated
	}
	manager := strings.ToLower(meta.Labels[labelManagedBy])
	if manager == "helm" || manager == "argocd" || manager == "flux" ||
		meta.Annotations["meta.helm.sh/release-name"] != "" ||
		meta.Labels["argocd.argoproj.io/instance"] != "" ||
		meta.Labels["helm.sh/chart"] != "" {
		out.ExternalManager = true
	}
	return out
}

func hubLabels(association, resourceType string) map[string]string {
	labels := map[string]string{labelManagedBy: hubManager}
	if association != "" {
		labels[labelAssociation] = association
	}
	if resourceType != "" {
		labels[labelResourceType] = resourceType
	}
	return labels
}

func hubAnnotations(origin string) map[string]string {
	return map[string]string{annOrigin: origin}
}
