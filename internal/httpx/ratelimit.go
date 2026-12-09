package httpx

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
)

// RateRule limits a method/path prefix. PerMinute <= 0 disables the rule.
type RateRule struct {
	Method    string
	Prefix    string
	PerMinute int
	Burst     int
}

type rateEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// PathRateLimiter applies per-key token buckets to matching routes. Auth
// routes are keyed by client IP; /mcp is keyed by bearer token when present.
// It is process-local and intentionally small; a reversed proxy deployment with
// TRUST_PROXY=true uses the forwarded client IP.
type PathRateLimiter struct {
	trustProxy bool
	rules      []RateRule
	mu         sync.Mutex
	buckets    map[string]*rateEntry
	now        func() time.Time
}

func NewPathRateLimiter(trustProxy bool, rules ...RateRule) *PathRateLimiter {
	return &PathRateLimiter{
		trustProxy: trustProxy,
		rules:      rules,
		buckets:    make(map[string]*rateEntry),
		now:        time.Now,
	}
}

func (l *PathRateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rule, ok := l.match(r)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		key := l.key(r)
		if !l.allow(key, rule) {
			WriteError(w, r, apperr.RateLimited("请求过于频繁，请稍后再试"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (l *PathRateLimiter) match(r *http.Request) (RateRule, bool) {
	for _, rule := range l.rules {
		if rule.PerMinute <= 0 {
			continue
		}
		if rule.Method != "" && !strings.EqualFold(rule.Method, r.Method) {
			continue
		}
		if strings.HasPrefix(r.URL.Path, rule.Prefix) {
			return rule, true
		}
	}
	return RateRule{}, false
}

func (l *PathRateLimiter) key(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, "/mcp") {
		if token := BearerToken(r); token != "" {
			return "mcp:" + token
		}
	}
	return "ip:" + ClientIP(r, l.trustProxy)
}

func (l *PathRateLimiter) allow(key string, rule RateRule) bool {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	// Opportunistic cleanup keeps the map bounded under scanning traffic.
	if len(l.buckets) > 4096 {
		for k, e := range l.buckets {
			if now.Sub(e.lastSeen) > 10*time.Minute {
				delete(l.buckets, k)
			}
		}
	}

	e, ok := l.buckets[key]
	if !ok {
		burst := rule.Burst
		if burst <= 0 {
			burst = 1
		}
		e = &rateEntry{limiter: rate.NewLimiter(rate.Every(time.Minute/time.Duration(rule.PerMinute)), burst)}
		l.buckets[key] = e
	}
	e.lastSeen = now
	return e.limiter.Allow()
}
