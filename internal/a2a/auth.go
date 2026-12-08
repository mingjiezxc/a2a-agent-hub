package a2a

import (
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

// Auth type values stored on agents.auth_type.
const (
	AuthNone   = "none"
	AuthBearer = "bearer"
	AuthHeader = "header"
)

// Auth is the outbound authentication applied to A2A requests. Token holds the
// plaintext secret and must never be serialized.
type Auth struct {
	Type       string
	HeaderName string
	Token      string
}

// IsZero reports whether no authentication is configured.
func (a Auth) IsZero() bool { return a.Type == "" || a.Type == AuthNone || a.Token == "" }

// Headers renders the auth headers. Bearer tokens get the scheme prefix once;
// custom headers send the token verbatim.
func (a Auth) Headers() map[string]string {
	if a.IsZero() {
		return nil
	}
	switch a.Type {
	case AuthBearer:
		token := strings.TrimSpace(a.Token)
		if len(token) >= 7 && strings.EqualFold(token[:7], "bearer ") {
			token = strings.TrimSpace(token[7:])
		}
		if token == "" {
			return nil
		}
		return map[string]string{"Authorization": "Bearer " + token}
	case AuthHeader:
		name := strings.TrimSpace(a.HeaderName)
		if name == "" {
			name = "Authorization"
		}
		return map[string]string{name: strings.TrimSpace(a.Token)}
	default:
		return nil
	}
}

// serviceParams converts auth headers into SDK service params, which the
// JSON-RPC transports send as HTTP headers.
func (a Auth) serviceParams() a2aclient.ServiceParams {
	headers := a.Headers()
	if len(headers) == 0 {
		return nil
	}
	params := make(a2aclient.ServiceParams, len(headers))
	for k, v := range headers {
		params[k] = []string{v}
	}
	return params
}

// HeaderMap merges several header maps; later maps win.
func HeaderMap(maps ...map[string]string) map[string]string {
	out := make(map[string]string)
	for _, m := range maps {
		for k, v := range m {
			if strings.TrimSpace(k) == "" || v == "" {
				continue
			}
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
