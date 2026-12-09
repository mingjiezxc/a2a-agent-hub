package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPathRateLimiter(t *testing.T) {
	l := NewPathRateLimiter(false, RateRule{Method: http.MethodPost, Prefix: "/api/auth/", PerMinute: 1, Burst: 1})
	h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	first := httptest.NewRequest(http.MethodPost, "/api/auth/dev-login", nil)
	first.RemoteAddr = "203.0.113.7:1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, first)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("first request = %d, want 204", rec.Code)
	}

	second := httptest.NewRequest(http.MethodPost, "/api/auth/dev-login", nil)
	second.RemoteAddr = "203.0.113.7:1234"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, second)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second request = %d, want 429", rec.Code)
	}

	other := httptest.NewRequest(http.MethodPost, "/api/auth/dev-login", nil)
	other.RemoteAddr = "203.0.113.8:1234"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, other)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("other IP = %d, want 204", rec.Code)
	}

	get := httptest.NewRequest(http.MethodGet, "/api/auth/config", nil)
	get.RemoteAddr = "203.0.113.7:1234"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, get)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("GET not matched by POST rule, got %d", rec.Code)
	}
}
