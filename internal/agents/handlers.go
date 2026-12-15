package agents

import (
	"net/http"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
)

// Register mounts the agent API routes on mux.
func (s *Service) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/agents", auth.RequireUser(http.HandlerFunc(s.handleList)))
	mux.Handle("POST /api/agents", auth.RequireAdmin(http.HandlerFunc(s.handleCreate)))
	mux.Handle("GET /api/agents/{id}", auth.RequireUser(http.HandlerFunc(s.handleGet)))
	mux.Handle("PATCH /api/agents/{id}", auth.RequireAdmin(http.HandlerFunc(s.handlePatch)))
	mux.Handle("DELETE /api/agents/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleDelete)))
	mux.Handle("POST /api/agents/{id}/refresh", auth.RequireAdmin(http.HandlerFunc(s.handleRefresh)))
	mux.Handle("GET /api/agents/{id}/access", auth.RequireAdmin(http.HandlerFunc(s.handleAccessGet)))
	mux.Handle("PUT /api/agents/{id}/access", auth.RequireAdmin(http.HandlerFunc(s.handleAccessPut)))
	mux.Handle("GET /api/agents/{id}/a2a-cli", auth.RequireAdmin(http.HandlerFunc(s.handleA2ACLIGet)))
	mux.Handle("PUT /api/agents/{id}/a2a-cli", auth.RequireAdmin(http.HandlerFunc(s.handleA2ACLIPut)))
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
	ctx := r.Context()
	list, err := s.List(ctx)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	// Members only ever see the agents their ACL allows; admins see all.
	if p, ok := auth.PrincipalFrom(ctx); ok && !p.IsAdmin() {
		list, err = s.FilterAllowed(ctx, p.User.ID, list)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	}
	items := make([]AgentDTO, 0, len(list))
	for _, agent := range list {
		items = append(items, s.ToDTO(ctx, agent, false))
	}
	httpx.WriteJSON(w, http.StatusOK, items, "ok", httpx.TraceID(ctx))
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	agent, err := s.Get(ctx, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if p, ok := auth.PrincipalFrom(ctx); ok && !p.IsAdmin() {
		allowed, err := s.CanUseAgent(ctx, p.User.ID, agent.ID)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		if !allowed {
			httpx.WriteError(w, r, apperr.Forbidden("无权访问该 Agent"))
			return
		}
	}
	dto := s.ToDTO(ctx, *agent, true)
	// The kagent snapshot can expose internal tool/server names; only admins get
	// the detailed view (members still see the compact source badge).
	if p, ok := auth.PrincipalFrom(ctx); ok && !p.IsAdmin() {
		dto.Kagent = nil
	}
	httpx.WriteJSON(w, http.StatusOK, dto, "ok", httpx.TraceID(ctx))
}

func (s *Service) handleA2ACLIGet(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.A2ACLIConfig(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, cfg, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleA2ACLIPut(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in A2ACLIInput
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if in.Enabled == nil {
		httpx.WriteError(w, r, apperr.Invalid("enabled 不能为空"))
		return
	}
	if _, err := s.SetA2ACLIEnabled(r.Context(), actor, r.PathValue("id"), *in.Enabled); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	cfg, err := s.A2ACLIConfig(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, cfg, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleAccessGet(w http.ResponseWriter, r *http.Request) {
	view, err := s.AccessPolicy(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleAccessPut(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	agentID := r.PathValue("id")
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in AccessInput
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := s.SetAccess(ctx, actor, agentID, in); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	view, err := s.AccessPolicy(ctx, agentID)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view, "ok", httpx.TraceID(ctx))
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in CreateInput
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	agent, err := s.Create(r.Context(), actor, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, s.ToDTO(r.Context(), *agent, true), "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handlePatch(w http.ResponseWriter, r *http.Request) {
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
	agent, err := s.Update(r.Context(), actor, r.PathValue("id"), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s.ToDTO(r.Context(), *agent, true), "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	cascade := parseBool(r.URL.Query().Get("cascade")) || parseBool(r.URL.Query().Get("confirm"))
	if err := s.Delete(r.Context(), actor, r.PathValue("id"), cascade); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true}, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleRefresh(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	agent, err := s.Refresh(r.Context(), actor, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s.ToDTO(r.Context(), *agent, true), "ok", httpx.TraceID(r.Context()))
}

func parseBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
