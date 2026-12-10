package groups

import (
	"net/http"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
)

// Register mounts the group API routes on mux. Every route is admin-only: a
// member never sees group names or memberships.
func (s *Service) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/groups", auth.RequireAdmin(http.HandlerFunc(s.handleList)))
	mux.Handle("POST /api/groups", auth.RequireAdmin(http.HandlerFunc(s.handleCreate)))
	mux.Handle("GET /api/groups/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleGet)))
	mux.Handle("PATCH /api/groups/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleUpdate)))
	mux.Handle("DELETE /api/groups/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleDelete)))
}

// groupListResponse is the list payload.
type groupListResponse struct {
	Items []View `json:"items"`
}

// groupDeleteResponse reports the cascade so the console can explain it.
type groupDeleteResponse struct {
	Deleted        bool `json:"deleted"`
	AgentsAffected int  `json:"agents_affected"`
}

func (s *Service) actor(r *http.Request) (Actor, error) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return Actor{}, apperr.Unauthorized("请先登录")
	}
	actorType := "user"
	if p.Via == "token" {
		actorType = "token"
	}
	trustProxy := s.config != nil && s.config.TrustProxy
	return Actor{
		User:      p.User,
		ActorType: actorType,
		IP:        httpx.ClientIP(r, trustProxy),
		UserAgent: r.UserAgent(),
		TraceID:   httpx.TraceID(r.Context()),
	}, nil
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	items, err := s.List(r.Context())
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, groupListResponse{Items: items}, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	view, err := s.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, view, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in Input
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	view, err := s.Create(r.Context(), actor, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, view, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in UpdateInput
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	view, err := s.Update(r.Context(), actor, r.PathValue("id"), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	affected, err := s.Delete(r.Context(), actor, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, groupDeleteResponse{Deleted: true, AgentsAffected: affected},
		"ok", httpx.TraceID(r.Context()))
}
