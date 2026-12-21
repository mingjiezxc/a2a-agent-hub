package lark

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// contactCall records one directory lookup so tests can assert the request
// shape (path id, user_id_type query and tenant token header).
type contactCall struct {
	path      string
	userIDTyp string
	auth      string
}

type contactFakeServer struct {
	*httptest.Server

	mu    sync.Mutex
	calls []contactCall
}

// newContactFakeServer serves the tenant token endpoint and delegates the
// contact user endpoint to respond.
func newContactFakeServer(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) *contactFakeServer {
	t.Helper()
	f := &contactFakeServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "tenant_access_token": "t-fake", "expire": 7200})
	})
	mux.HandleFunc("GET /open-apis/contact/v3/users/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, contactCall{
			path:      r.URL.Path,
			userIDTyp: r.URL.Query().Get("user_id_type"),
			auth:      r.Header.Get("Authorization"),
		})
		f.mu.Unlock()
		respond(w, r)
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func (f *contactFakeServer) recorded() []contactCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]contactCall(nil), f.calls...)
}

func newContactAPI(t *testing.T, srv *httptest.Server) *OpenAPI {
	t.Helper()
	client, err := newSDKClient("cli_test", "test-secret", srv.URL, 0)
	if err != nil {
		t.Fatalf("newSDKClient: %v", err)
	}
	return NewOpenAPI(client)
}

func TestUserProfileSuccess(t *testing.T) {
	srv := newContactFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"user": map[string]any{
			"name":       "张三",
			"en_name":    "Zhang San",
			"avatar_url": "https://example.com/a.png",
			"open_id":    "ou_1",
			"union_id":   "on_1",
			"user_id":    "uid_1",
		}}})
	})
	api := newContactAPI(t, srv.Server)

	profile, err := api.UserProfile(context.Background(), "open_id", "ou_1")
	if err != nil {
		t.Fatalf("UserProfile: %v", err)
	}
	want := UserProfile{
		Name: "张三", EnName: "Zhang San", AvatarURL: "https://example.com/a.png",
		OpenID: "ou_1", UnionID: "on_1", UserID: "uid_1",
	}
	if profile != want {
		t.Errorf("profile = %+v, want %+v", profile, want)
	}

	calls := srv.recorded()
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].path != "/open-apis/contact/v3/users/ou_1" {
		t.Errorf("path = %q", calls[0].path)
	}
	if calls[0].userIDTyp != "open_id" {
		t.Errorf("user_id_type = %q", calls[0].userIDTyp)
	}
	if calls[0].auth != "Bearer t-fake" {
		t.Errorf("authorization = %q, want the tenant token", calls[0].auth)
	}
}

func TestUserProfileFallsBackToEnName(t *testing.T) {
	srv := newContactFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"user": map[string]any{
			"name":    "",
			"en_name": "Ada Lovelace",
			"open_id": "ou_2",
		}}})
	})
	api := newContactAPI(t, srv.Server)

	profile, err := api.UserProfile(context.Background(), "open_id", "ou_2")
	if err != nil {
		t.Fatalf("UserProfile: %v", err)
	}
	if profile.Name != "Ada Lovelace" {
		t.Errorf("name = %q, want the en_name fallback", profile.Name)
	}
	if profile.EnName != "Ada Lovelace" {
		t.Errorf("en_name = %q", profile.EnName)
	}
}

func TestUserProfileIDTypes(t *testing.T) {
	for _, idType := range []string{"open_id", "union_id", "user_id", " OPEN_ID "} {
		t.Run(idType, func(t *testing.T) {
			srv := newContactFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"user": map[string]any{
					"open_id": "ou_9",
				}}})
			})
			api := newContactAPI(t, srv.Server)

			if _, err := api.UserProfile(context.Background(), idType, "id-9"); err != nil {
				t.Fatalf("UserProfile(%q): %v", idType, err)
			}
			calls := srv.recorded()
			if len(calls) != 1 {
				t.Fatalf("calls = %+v", calls)
			}
			if calls[0].path != "/open-apis/contact/v3/users/id-9" {
				t.Errorf("path = %q", calls[0].path)
			}
			if want := strings.ToLower(strings.TrimSpace(idType)); calls[0].userIDTyp != want {
				t.Errorf("user_id_type = %q, want %q", calls[0].userIDTyp, want)
			}
		})
	}
}

func TestUserProfileRejectsBadArguments(t *testing.T) {
	srv := newContactFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("no request may be sent for invalid arguments")
		writeJSONBody(w, map[string]any{"code": 0})
	})
	api := newContactAPI(t, srv.Server)
	ctx := context.Background()

	if _, err := api.UserProfile(ctx, "email", "a@b.c"); err == nil || !strings.Contains(err.Error(), "user_id_type") {
		t.Errorf("bad id type error = %v", err)
	}
	if _, err := api.UserProfile(ctx, "open_id", "  "); err == nil || !strings.Contains(err.Error(), "user id") {
		t.Errorf("empty id error = %v", err)
	}
	if _, err := api.UserProfile(ctx, "", "ou_1"); err == nil {
		t.Error("empty id type must fail")
	}
	if calls := srv.recorded(); len(calls) != 0 {
		t.Errorf("invalid arguments must not hit the API: %+v", calls)
	}

	var nilClient *OpenAPI
	if _, err := nilClient.UserProfile(ctx, "open_id", "ou_1"); err == nil {
		t.Error("nil client must fail")
	}
}

func TestUserProfileAPIError(t *testing.T) {
	srv := newContactFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSONBody(w, map[string]any{"code": 41050, "msg": "no user authority"})
	})
	api := newContactAPI(t, srv.Server)

	_, err := api.UserProfile(context.Background(), "open_id", "ou_denied")
	if err == nil {
		t.Fatal("Lark error code must surface")
	}
	if !strings.Contains(err.Error(), "code=41050") || !strings.Contains(err.Error(), "no user authority") {
		t.Errorf("error = %v", err)
	}
}

func TestUserProfileEmptyResponse(t *testing.T) {
	t.Run("empty body", func(t *testing.T) {
		srv := newContactFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		api := newContactAPI(t, srv.Server)
		_, err := api.UserProfile(context.Background(), "open_id", "ou_1")
		if err == nil || !strings.Contains(err.Error(), "decode response") {
			t.Errorf("error = %v", err)
		}
	})

	t.Run("no user object", func(t *testing.T) {
		srv := newContactFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{}})
		})
		api := newContactAPI(t, srv.Server)
		_, err := api.UserProfile(context.Background(), "open_id", "ou_1")
		if err == nil || !strings.Contains(err.Error(), "no user") {
			t.Errorf("error = %v", err)
		}
	})
}

func newBotInfoAPIServer(t *testing.T, body string) *OpenAPI {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "tenant_access_token": "t-fake", "expire": 7200})
	})
	mux.HandleFunc("GET /open-apis/bot/v3/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client, err := newSDKClient("cli_test", "test-secret", srv.URL, 0)
	if err != nil {
		t.Fatalf("newSDKClient: %v", err)
	}
	return NewOpenAPI(client)
}

func TestBotInfoShapes(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "top level bot (live /bot/v3/info)",
			body: `{"code":0,"msg":"ok","bot":{"activate_status":2,"app_name":"云店SRE","open_id":"ou_bot_live","avatar_url":"https://example.com/a.png"}}`,
		},
		{
			name: "data wrapped bot (legacy)",
			body: `{"code":0,"msg":"ok","data":{"bot":{"activate_status":2,"app_name":"云店SRE","open_id":"ou_bot_live","avatar_url":"https://example.com/a.png"}}}`,
		},
		{
			name: "partial legacy merged with top level",
			body: `{"code":0,"msg":"ok","bot":{"activate_status":2,"app_name":"云店SRE","open_id":"ou_bot_live","avatar_url":"https://example.com/a.png"},"data":{"bot":{"app_name":"legacy name"}}}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info, err := newBotInfoAPIServer(t, tc.body).BotInfo(context.Background())
			if err != nil {
				t.Fatalf("BotInfo: %v", err)
			}
			if info.Name != "云店SRE" || info.OpenID != "ou_bot_live" || info.ActivateStatus != 2 || info.AvatarURL != "https://example.com/a.png" {
				t.Errorf("BotInfo = %+v", info)
			}
		})
	}
}

func TestBotInfoAPIError(t *testing.T) {
	api := newBotInfoAPIServer(t, `{"code":10003,"msg":"bot not enabled"}`)
	if _, err := api.BotInfo(context.Background()); err == nil || !strings.Contains(err.Error(), "code=10003") {
		t.Errorf("error = %v", err)
	}
}
