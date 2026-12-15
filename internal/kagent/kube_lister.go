package kagent

import (
	"context"
	"encoding/json"

	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

// kubeLister adapts the shared Kube Admin client to the narrow namespaced
// listing surface the kagent sync needs.
type kubeLister struct {
	client    *kube.Client
	namespace string
}

func kagentResource(plural string) kube.Resource {
	switch plural {
	case "agents":
		return kube.KagentAgents
	case "agenttemplates":
		return kube.KagentTemplates
	case "modelconfigs":
		return kube.KagentModels
	case "remotemcpservers":
		return kube.KagentMCPs
	default:
		return kube.Resource{Group: "api.kagent.dev", Version: "v1alpha3", Plural: plural, Namespaced: true}
	}
}

func (l *kubeLister) List(ctx context.Context, plural string) ([]json.RawMessage, error) {
	items, err := l.client.List(ctx, kagentResource(plural), l.namespace)
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, len(items))
	for _, item := range items {
		out = append(out, item.Raw)
	}
	return out, nil
}
