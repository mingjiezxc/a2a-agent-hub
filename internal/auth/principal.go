package auth

import (
	"context"
	"net/http"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
)

// Principal is the authenticated caller for an HTTP request.
type Principal struct {
	User     domain.User
	TokenID  string
	Scopes   []string
	AgentIDs []string
	Via      string // session | token | dev
}

func (p Principal) IsAdmin() bool { return p.User.IsAdmin() }

func (p Principal) HasScope(scope string) bool {
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// AllowsAgent reports whether the principal may use the agent.
// An empty AgentIDs list means all agents.
func (p Principal) AllowsAgent(agentID string) bool {
	if len(p.AgentIDs) == 0 {
		return true
	}
	for _, id := range p.AgentIDs {
		if id == agentID {
			return true
		}
	}
	return false
}

type principalKey struct{}

func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

func UserFrom(ctx context.Context) (domain.User, bool) {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return domain.User{}, false
	}
	return p.User, true
}

func RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := PrincipalFrom(r.Context()); !ok {
			httpx.WriteError(w, r, apperr.Unauthorized("请先登录"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFrom(r.Context())
		if !ok {
			httpx.WriteError(w, r, apperr.Unauthorized("请先登录"))
			return
		}
		if !p.IsAdmin() {
			httpx.WriteError(w, r, apperr.Forbidden("需要管理员权限"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func RequireScope(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFrom(r.Context())
			if !ok {
				httpx.WriteError(w, r, apperr.Unauthorized("请先登录"))
				return
			}
			if !p.HasScope(scope) {
				httpx.WriteError(w, r, apperr.Forbidden("Token 缺少 scope: "+scope))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
