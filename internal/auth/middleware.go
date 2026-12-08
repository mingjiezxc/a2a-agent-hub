package auth

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
)

// sessionState is request-scoped state of the cookie session, used by the CSRF
// middleware and logout handler.
type sessionState struct {
	ID       string
	UserID   string
	CSRFHash string
}

type sessionStateKey struct{}

func withSessionState(ctx context.Context, st sessionState) context.Context {
	return context.WithValue(ctx, sessionStateKey{}, st)
}

func sessionStateFrom(ctx context.Context) (sessionState, bool) {
	st, ok := ctx.Value(sessionStateKey{}).(sessionState)
	return st, ok
}

// SessionState is the request-scoped session exposed to other packages (for
// example a logout endpoint in another service). ok is false for token/dev
// callers that have no browser session.
func SessionState(ctx context.Context) (sessionID, userID string, ok bool) {
	st, found := sessionStateFrom(ctx)
	if !found {
		return "", "", false
	}
	return st.ID, st.UserID, true
}

// Middleware loads the a2a_session cookie (when present) into an auth.Principal
// on the request context. Requests without a valid session continue
// unauthenticated so public endpoints keep working.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(SessionCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" {
			next.ServeHTTP(w, r)
			return
		}
		sess, user, err := s.SessionFromToken(r.Context(), cookie.Value)
		if err != nil {
			if s.logger != nil && !isInvalidSession(err) {
				s.logger.WarnContext(r.Context(), "session lookup failed", "err", err,
					"path", r.URL.Path, "ip", httpx.ClientIP(r, s.cfg.TrustProxy))
			}
			next.ServeHTTP(w, r)
			return
		}
		ctx := WithPrincipal(r.Context(), Principal{User: user, Via: "session"})
		ctx = withSessionState(ctx, sessionState{ID: sess.ID, UserID: sess.UserID, CSRFHash: sess.CSRFHash})
		// Touch last_seen at most every few minutes to avoid a write per request.
		if s.now().UTC().Sub(sess.LastSeenAt) >= seenTouchInterval {
			if err := db.TouchSessionSeen(ctx, s.db, sess.ID, s.now().UTC()); err != nil && s.logger != nil {
				s.logger.DebugContext(ctx, "touch session failed", "err", err)
			}
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// CSRFMiddleware enforces the double-submit CSRF token for unsafe /api
// requests: X-CSRF-Token must equal the a2a_csrf cookie, and for cookie
// sessions the header must also hash to the session's stored CSRF hash.
// /api/auth/* (login/logout/bootstrap), the Lark webhook under
// /api/lark/events/* (signature-authenticated) and non-/api paths such as /mcp
// are exempt.
func (s *Service) CSRFMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !csrfProtected(r) {
			next.ServeHTTP(w, r)
			return
		}
		header := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
		cookie, err := r.Cookie(CSRFCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" || header == "" ||
			subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(header)) != 1 {
			httpx.WriteError(w, r, apperr.Forbidden("CSRF 校验失败，请刷新页面后重试"))
			return
		}
		if st, ok := sessionStateFrom(r.Context()); ok && st.CSRFHash != "" {
			if !secrets.EqualHash(secrets.HashToken(header), st.CSRFHash) {
				httpx.WriteError(w, r, apperr.Forbidden("CSRF 校验失败，请刷新页面后重试"))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// csrfProtected reports whether a request mutates state and must carry the CSRF
// header. Browser flows under /api/auth/* are exempt (login/logout happen before
// a session CSRF hash exists), /mcp authenticates with a bearer token, and the
// Lark webhook is authenticated by its signature/encrypt key rather than cookies.
func csrfProtected(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return false
	}
	path := r.URL.Path
	if !strings.HasPrefix(path, "/api/") {
		return false
	}
	if strings.HasPrefix(path, "/api/auth/") {
		return false
	}
	if path == "/api/lark/events" || strings.HasPrefix(path, "/api/lark/events/") {
		return false
	}
	return true
}

func isInvalidSession(err error) bool {
	return err == ErrInvalidSession
}
