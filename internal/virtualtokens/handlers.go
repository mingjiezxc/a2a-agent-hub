package virtualtokens

import (
	"net/http"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
)

// Register mounts the admin virtual-token routes.
func (s *Service) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/virtual-tokens", auth.RequireAdmin(http.HandlerFunc(s.handleList)))
	mux.Handle("POST /api/virtual-tokens", auth.RequireAdmin(http.HandlerFunc(s.handleCreate)))
	mux.Handle("PATCH /api/virtual-tokens/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleUpdate)))
	mux.Handle("DELETE /api/virtual-tokens/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleRevoke)))
}

// managementActor accepts only an admin browser session. Virtual tokens and
// other bearer principals can never manage the feature that issued them.
func managementActor(r *http.Request) (domain.User, error) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return domain.User{}, apperr.Unauthorized("请先登录")
	}
	if !p.IsAdmin() {
		return domain.User{}, apperr.Forbidden("需要管理员权限")
	}
	if p.Via != "session" {
		return domain.User{}, apperr.Forbidden("该接口仅支持管理员浏览器会话")
	}
	return p.User, nil
}

func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	actor, err := managementActor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	views, err := s.List(r.Context(), actor)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	noStore(w)
	httpx.WriteJSON(w, http.StatusOK, views, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	actor, err := managementActor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in CreateInput
	if err := httpx.DecodeJSON(w, r, &in, 64<<10); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	created, err := s.Create(r.Context(), actor, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	noStore(w)
	httpx.WriteJSON(w, http.StatusOK, created, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	actor, err := managementActor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in UpdateInput
	if err := httpx.DecodeJSON(w, r, &in, 64<<10); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	view, err := s.Update(r.Context(), actor, r.PathValue("id"), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	noStore(w)
	httpx.WriteJSON(w, http.StatusOK, view, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleRevoke(w http.ResponseWriter, r *http.Request) {
	actor, err := managementActor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		httpx.WriteError(w, r, apperr.Invalid("缺少虚拟令牌 id"))
		return
	}
	if err := s.Revoke(r.Context(), actor, id); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	noStore(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "revoked": true}, "ok", httpx.TraceID(r.Context()))
}
