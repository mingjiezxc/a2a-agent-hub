package kagent

import (
	"context"
	"errors"
	"net/http"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
)

// Register mounts the admin-only source API.
func (s *Service) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/kagent/config", auth.RequireAdmin(http.HandlerFunc(s.handleConfig)))
	mux.Handle("GET /api/kagent/sources", auth.RequireAdmin(http.HandlerFunc(s.handleList)))
	mux.Handle("POST /api/kagent/sources", auth.RequireAdmin(http.HandlerFunc(s.handleCreate)))
	mux.Handle("GET /api/kagent/sources/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleGet)))
	mux.Handle("PATCH /api/kagent/sources/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleUpdate)))
	mux.Handle("DELETE /api/kagent/sources/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleDelete)))
	mux.Handle("POST /api/kagent/sources/{id}/sync", auth.RequireAdmin(http.HandlerFunc(s.handleSync)))
}

func (s *Service) actor(r *http.Request) (agents.Actor, error) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return agents.Actor{}, apperr.Unauthorized("请先登录")
	}
	actorType := "user"
	if p.Via == "token" {
		actorType = "token"
	}
	trustProxy := s.cfg != nil && s.cfg.TrustProxy
	return agents.Actor{
		User:      p.User,
		ActorType: actorType,
		IP:        httpx.ClientIP(r, trustProxy),
		UserAgent: r.UserAgent(),
		TraceID:   httpx.TraceID(r.Context()),
	}, nil
}

func (s *Service) handleConfig(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, s.Config(), "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	// The legacy API is the pre-multi-cluster console surface and stays bound
	// to the built-in in-cluster connection. Kube Admin uses its own scoped
	// endpoints for other clusters.
	list, err := s.ListByCluster(r.Context(), domain.KubeClusterBuiltInID)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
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
	in.ClusterID = domain.KubeClusterBuiltInID
	source, sync, err := s.Create(ctx, actor, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"source": source, "sync": sync}, "ok", httpx.TraceID(ctx))
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	detail, err := s.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if detail.Source.ClusterID != domain.KubeClusterBuiltInID {
		httpx.WriteError(w, r, ErrNotFound)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, detail, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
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
	if err := s.requireBuiltInSource(ctx, r.PathValue("id")); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	source, sync, err := s.Update(ctx, actor, r.PathValue("id"), in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"source": source, "sync": sync}, "ok", httpx.TraceID(ctx))
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := s.requireBuiltInSource(r.Context(), r.PathValue("id")); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	unlinked, err := s.Delete(r.Context(), actor, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"unlinked": unlinked}, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleSync(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	actor, err := s.actor(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := s.requireBuiltInSource(ctx, r.PathValue("id")); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	res, err := s.SyncNow(ctx, actor, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ErrSyncBusy) {
			httpx.WriteError(w, r, ErrSyncBusy)
			return
		}
		var appErr *apperr.Error
		if errors.As(err, &appErr) {
			// Source-not-found and validation errors keep their own status;
			// only transport/upstream failures become 502.
			httpx.WriteError(w, r, err)
			return
		}
		// The source row already carries the failure; return the upstream
		// error so the console can toast it.
		httpx.WriteError(w, r, apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "Kagent 同步失败", err))
		return
	}
	source, err := s.Get(ctx, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"source": source.Source, "sync": res}, "ok", httpx.TraceID(ctx))
}

func (s *Service) requireBuiltInSource(ctx context.Context, id string) error {
	detail, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if detail.Source.ClusterID != domain.KubeClusterBuiltInID {
		return ErrNotFound
	}
	return nil
}
