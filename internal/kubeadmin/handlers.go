package kubeadmin

import (
	"errors"
	"net/http"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent"
)

// Register mounts the admin-only Kube Admin API.
func (s *Service) Register(mux *http.ServeMux) {
	// Cluster connection management (admin-only).
	mux.Handle("GET /api/kube/clusters", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleClusterList))))
	mux.Handle("POST /api/kube/clusters", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleClusterCreate))))
	mux.Handle("POST /api/kube/clusters/test", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleClusterTestCandidate))))
	mux.Handle("POST /api/kube/clusters/import-kubeconfig", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleClusterImportKubeconfig))))
	mux.Handle("POST /api/kube/kubeconfig/preview", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleKubeconfigPreview))))
	mux.Handle("GET /api/kube/clusters/{clusterId}", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleClusterGet))))
	mux.Handle("PATCH /api/kube/clusters/{clusterId}", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleClusterUpdate))))
	mux.Handle("DELETE /api/kube/clusters/{clusterId}", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleClusterDelete))))
	mux.Handle("POST /api/kube/clusters/{clusterId}/test", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleClusterTestSaved))))

	// Every cluster-scoped route is canonical under /api/kube/clusters/{clusterId}.
	// The same route table is mounted unscoped as a compatibility alias bound to
	// the built-in in-cluster connection.
	routes := []kubeRoute{
		{"GET", "/overview", (*Service).handleOverview, false},
		{"GET", "/discovery", (*Service).handleDiscovery, false},
		{"GET", "/associations", (*Service).handleAssociationList, false},
		{"POST", "/associations", (*Service).handleAssociationCreate, false},
		{"GET", "/associations/{kind}/{id}", (*Service).handleAssociationGet, false},
		{"PATCH", "/associations/{kind}/{id}", (*Service).handleAssociationUpdate, false},
		{"DELETE", "/associations/{kind}/{id}", (*Service).handleAssociationDelete, false},
		{"POST", "/associations/{kind}/{id}/sync", (*Service).handleAssociationSync, false},
		{"GET", "/associations/{kind}/{id}/scheduled-runs", (*Service).handleKagentScheduledRuns, true},
		{"GET", "/resources/{type}", (*Service).handleResourceList, false},
		{"GET", "/catalog/{type}", (*Service).handleCatalog, false},
		{"POST", "/resources/{type}/preview", (*Service).handleResourcePreview, false},
		{"GET", "/resources/{type}/{namespace}/{name}", (*Service).handleResourceGet, false},
		{"PUT", "/resources/{type}/{namespace}/{name}", (*Service).handleResourceApply, false},
		{"DELETE", "/resources/{type}/{namespace}/{name}", (*Service).handleResourceDelete, false},
		{"GET", "/configmaps", (*Service).handleConfigMapList, false},
		{"POST", "/configmaps", (*Service).handleConfigMapCreate, false},
		{"POST", "/configmaps/preview", (*Service).handleConfigMapPreview, false},
		{"GET", "/configmaps/{namespace}/{name}", (*Service).handleConfigMapGet, false},
		{"GET", "/configmaps/{namespace}/{name}/keys", (*Service).handleConfigMapKeys, false},
		{"PUT", "/configmaps/{namespace}/{name}", (*Service).handleConfigMapUpdate, false},
		{"DELETE", "/configmaps/{namespace}/{name}", (*Service).handleConfigMapDelete, false},
		{"GET", "/secrets", (*Service).handleSecretList, true},
		{"POST", "/secrets", (*Service).handleSecretCreate, true},
		{"GET", "/secrets/{namespace}/{name}/keys", (*Service).handleSecretKeys, true},
		{"PATCH", "/secrets/{namespace}/{name}", (*Service).handleSecretUpdate, true},
		{"DELETE", "/secrets/{namespace}/{name}", (*Service).handleSecretDelete, true},
		{"GET", "/mcp-templates", (*Service).handleMCPTemplates, false},
		{"GET", "/mcp-services", (*Service).handleMCPList, false},
		{"POST", "/mcp-services/preview", (*Service).handleMCPPreview, false},
		{"POST", "/mcp-services", (*Service).handleMCPCreate, false},
		{"GET", "/mcp-services/{namespace}/{name}", (*Service).handleMCPGet, false},
		{"PUT", "/mcp-services/{namespace}/{name}", (*Service).handleMCPUpdate, false},
		{"DELETE", "/mcp-services/{namespace}/{name}", (*Service).handleMCPDelete, false},
	}
	for _, rt := range routes {
		var handler http.Handler = s.scopedHandler(rt.handler)
		if rt.noStore {
			handler = noStore(handler)
		}
		mux.Handle(rt.method+" /api/kube/clusters/{clusterId}"+rt.suffix, auth.RequireAdmin(handler))

		var legacy http.Handler = s.builtInHandler(rt.handler)
		if rt.noStore {
			legacy = noStore(legacy)
		}
		mux.Handle(rt.method+" /api/kube"+rt.suffix, auth.RequireAdmin(legacy))
	}
}

type serviceHandler func(*Service, http.ResponseWriter, *http.Request)

type kubeRoute struct {
	method  string
	suffix  string
	handler serviceHandler
	noStore bool
}

func (s *Service) scopedHandler(h serviceHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scoped, err := s.forCluster(r.Context(), r.PathValue("clusterId"))
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		h(scoped, w, r)
	}
}

func (s *Service) builtInHandler(h serviceHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scoped, err := s.forCluster(r.Context(), domain.KubeClusterBuiltInID)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		h(scoped, w, r)
	}
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		next.ServeHTTP(w, r)
	})
}

func (s *Service) ok(w http.ResponseWriter, r *http.Request, data any, message string) {
	httpx.WriteJSON(w, http.StatusOK, data, message, httpx.TraceID(r.Context()))
}

func (s *Service) created(w http.ResponseWriter, r *http.Request, data any) {
	httpx.WriteJSON(w, http.StatusCreated, data, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleOverview(w http.ResponseWriter, r *http.Request) {
	s.ok(w, r, s.Overview(), "ok")
}

func (s *Service) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	view, err := s.Discovery(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, view, "ok")
}

func (s *Service) handleAssociationList(w http.ResponseWriter, r *http.Request) {
	list, err := s.ListAssociations(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, list, "ok")
}

func (s *Service) handleAssociationCreate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in AssociationInput
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out, err := s.CreateAssociation(r.Context(), actor, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.created(w, r, out)
}

func (s *Service) handleAssociationGet(w http.ResponseWriter, r *http.Request) {
	out, err := s.GetAssociation(r.Context(), r.PathValue("kind"), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "ok")
}

func (s *Service) handleAssociationUpdate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in AssociationPatch
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out, err := s.UpdateAssociation(r.Context(), actor, r.PathValue("kind"), r.PathValue("id"), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "已保存")
}

func (s *Service) handleAssociationDelete(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	unlinked, err := s.DeleteAssociation(r.Context(), actor, r.PathValue("kind"), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, map[string]int{"unlinked": unlinked}, "已解除关联")
}

func (s *Service) handleAssociationSync(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out, err := s.SyncAssociation(r.Context(), actor, r.PathValue("kind"), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, kagent.ErrSyncBusy) {
			httpx.WriteError(w, r, apperr.Conflict("该关联正在同步，请稍后再试"))
			return
		}
		var appErr *apperr.Error
		if errors.As(err, &appErr) {
			httpx.WriteError(w, r, appErr)
			return
		}
		httpx.WriteError(w, r, apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "关联同步失败", err))
		return
	}
	s.ok(w, r, out, "已同步")
}

func (s *Service) handleResourceList(w http.ResponseWriter, r *http.Request) {
	list, err := s.listResources(r.Context(), r.PathValue("type"), r.URL.Query().Get("association"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, list, "ok")
}

func (s *Service) handleCatalog(w http.ResponseWriter, r *http.Request) {
	entry, err := s.Catalog(r.Context(), r.PathValue("type"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, entry, "ok")
}

func (s *Service) handleResourceGet(w http.ResponseWriter, r *http.Request) {
	out, err := s.getResource(r.Context(), r.PathValue("type"), r.URL.Query().Get("association"),
		r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "ok")
}

func (s *Service) handleResourcePreview(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in ResourceApply
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	q := r.URL.Query()
	out, err := s.previewResource(r.Context(), actor, r.PathValue("type"), in, q.Get("namespace"), q.Get("name"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "已校验")
}

func (s *Service) handleResourceApply(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in ResourceApply
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out, err := s.applyResource(r.Context(), actor, r.PathValue("type"), r.PathValue("namespace"), r.PathValue("name"), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "已应用")
}

func (s *Service) handleResourceDelete(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := s.deleteResource(r.Context(), actor, r.PathValue("type"), r.URL.Query().Get("association"),
		r.PathValue("namespace"), r.PathValue("name")); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, nil, "已删除")
}

func (s *Service) handleConfigMapList(w http.ResponseWriter, r *http.Request) {
	list, err := s.listConfigMaps(r.Context(), r.URL.Query().Get("namespace"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, list, "ok")
}

func (s *Service) handleConfigMapGet(w http.ResponseWriter, r *http.Request) {
	out, err := s.getConfigMap(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "ok")
}

func (s *Service) handleConfigMapKeys(w http.ResponseWriter, r *http.Request) {
	out, err := s.getConfigMapKeys(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "ok")
}

func (s *Service) handleConfigMapCreate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in ConfigMapInput
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out, err := s.createConfigMap(r.Context(), actor, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.created(w, r, out)
}

func (s *Service) handleConfigMapUpdate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in ConfigMapInput
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	in.Namespace = r.PathValue("namespace")
	in.Name = r.PathValue("name")
	out, err := s.updateConfigMap(r.Context(), actor, in.Namespace, in.Name, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "已保存")
}

func (s *Service) handleConfigMapPreview(w http.ResponseWriter, r *http.Request) {
	var in ConfigMapInput
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := s.previewConfigMap(r.Context(), in.Namespace, in.Name, in.Data); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, map[string]bool{"valid": true}, "校验通过")
}

func (s *Service) handleConfigMapDelete(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := s.deleteConfigMap(r.Context(), actor, r.PathValue("namespace"), r.PathValue("name")); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, nil, "已删除")
}

func (s *Service) handleSecretList(w http.ResponseWriter, r *http.Request) {
	list, err := s.listSecrets(r.Context(), r.URL.Query().Get("namespace"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, list, "ok")
}

func (s *Service) handleSecretKeys(w http.ResponseWriter, r *http.Request) {
	out, err := s.getSecretKeys(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "ok")
}

func (s *Service) handleSecretCreate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in SecretInput
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out, err := s.createSecret(r.Context(), actor, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.created(w, r, out)
}

func (s *Service) handleSecretUpdate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in SecretPatch
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out, err := s.updateSecret(r.Context(), actor, r.PathValue("namespace"), r.PathValue("name"), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "已保存")
}

func (s *Service) handleSecretDelete(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := s.deleteSecret(r.Context(), actor, r.PathValue("namespace"), r.PathValue("name")); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, nil, "已删除")
}

func (s *Service) handleMCPTemplates(w http.ResponseWriter, r *http.Request) {
	s.ok(w, r, mcpTemplates, "ok")
}

func (s *Service) handleMCPList(w http.ResponseWriter, r *http.Request) {
	list, err := s.listMCPDeployments(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, list, "ok")
}

func (s *Service) handleMCPPreview(w http.ResponseWriter, r *http.Request) {
	var in MCPDeployInput
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out, err := s.previewMCPDeployment(r.Context(), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "已校验")
}

func (s *Service) handleMCPCreate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in MCPDeployInput
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out, err := s.createMCPDeployment(r.Context(), actor, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.created(w, r, out)
}

func (s *Service) handleMCPGet(w http.ResponseWriter, r *http.Request) {
	out, err := s.getMCPDeployment(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "ok")
}

func (s *Service) handleMCPUpdate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in MCPDeployInput
	if err := httpx.DecodeJSON(w, r, &in, 2<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	out, err := s.updateMCPDeployment(r.Context(), actor, r.PathValue("namespace"), r.PathValue("name"), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, out, "已保存")
}

func (s *Service) handleMCPDelete(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := s.deleteMCPDeployment(r.Context(), actor, r.PathValue("namespace"), r.PathValue("name")); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.ok(w, r, nil, "已删除")
}
