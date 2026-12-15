package kubeadmin

import (
	"errors"
	"net/http"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent"
)

// Register mounts the admin-only Kube Admin API.
func (s *Service) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/kube/overview", auth.RequireAdmin(http.HandlerFunc(s.handleOverview)))
	mux.Handle("GET /api/kube/discovery", auth.RequireAdmin(http.HandlerFunc(s.handleDiscovery)))
	mux.Handle("GET /api/kube/associations", auth.RequireAdmin(http.HandlerFunc(s.handleAssociationList)))
	mux.Handle("POST /api/kube/associations", auth.RequireAdmin(http.HandlerFunc(s.handleAssociationCreate)))
	mux.Handle("GET /api/kube/associations/{kind}/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleAssociationGet)))
	mux.Handle("PATCH /api/kube/associations/{kind}/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleAssociationUpdate)))
	mux.Handle("DELETE /api/kube/associations/{kind}/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleAssociationDelete)))
	mux.Handle("POST /api/kube/associations/{kind}/{id}/sync", auth.RequireAdmin(http.HandlerFunc(s.handleAssociationSync)))

	mux.Handle("GET /api/kube/resources/{type}", auth.RequireAdmin(http.HandlerFunc(s.handleResourceList)))
	mux.Handle("GET /api/kube/catalog/{type}", auth.RequireAdmin(http.HandlerFunc(s.handleCatalog)))
	mux.Handle("POST /api/kube/resources/{type}/preview", auth.RequireAdmin(http.HandlerFunc(s.handleResourcePreview)))
	mux.Handle("GET /api/kube/resources/{type}/{namespace}/{name}", auth.RequireAdmin(http.HandlerFunc(s.handleResourceGet)))
	mux.Handle("PUT /api/kube/resources/{type}/{namespace}/{name}", auth.RequireAdmin(http.HandlerFunc(s.handleResourceApply)))
	mux.Handle("DELETE /api/kube/resources/{type}/{namespace}/{name}", auth.RequireAdmin(http.HandlerFunc(s.handleResourceDelete)))

	mux.Handle("GET /api/kube/configmaps", auth.RequireAdmin(http.HandlerFunc(s.handleConfigMapList)))
	mux.Handle("POST /api/kube/configmaps", auth.RequireAdmin(http.HandlerFunc(s.handleConfigMapCreate)))
	mux.Handle("POST /api/kube/configmaps/preview", auth.RequireAdmin(http.HandlerFunc(s.handleConfigMapPreview)))
	mux.Handle("GET /api/kube/configmaps/{namespace}/{name}", auth.RequireAdmin(http.HandlerFunc(s.handleConfigMapGet)))
	mux.Handle("PUT /api/kube/configmaps/{namespace}/{name}", auth.RequireAdmin(http.HandlerFunc(s.handleConfigMapUpdate)))
	mux.Handle("DELETE /api/kube/configmaps/{namespace}/{name}", auth.RequireAdmin(http.HandlerFunc(s.handleConfigMapDelete)))

	mux.Handle("GET /api/kube/secrets", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleSecretList))))
	mux.Handle("POST /api/kube/secrets", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleSecretCreate))))
	mux.Handle("GET /api/kube/secrets/{namespace}/{name}/keys", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleSecretKeys))))
	mux.Handle("PATCH /api/kube/secrets/{namespace}/{name}", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleSecretUpdate))))
	mux.Handle("DELETE /api/kube/secrets/{namespace}/{name}", auth.RequireAdmin(noStore(http.HandlerFunc(s.handleSecretDelete))))

	mux.Handle("GET /api/kube/mcp-templates", auth.RequireAdmin(http.HandlerFunc(s.handleMCPTemplates)))
	mux.Handle("GET /api/kube/mcp-services", auth.RequireAdmin(http.HandlerFunc(s.handleMCPList)))
	mux.Handle("POST /api/kube/mcp-services/preview", auth.RequireAdmin(http.HandlerFunc(s.handleMCPPreview)))
	mux.Handle("POST /api/kube/mcp-services", auth.RequireAdmin(http.HandlerFunc(s.handleMCPCreate)))
	mux.Handle("GET /api/kube/mcp-services/{namespace}/{name}", auth.RequireAdmin(http.HandlerFunc(s.handleMCPGet)))
	mux.Handle("PUT /api/kube/mcp-services/{namespace}/{name}", auth.RequireAdmin(http.HandlerFunc(s.handleMCPUpdate)))
	mux.Handle("DELETE /api/kube/mcp-services/{namespace}/{name}", auth.RequireAdmin(http.HandlerFunc(s.handleMCPDelete)))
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
