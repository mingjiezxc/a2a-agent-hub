package a2a

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestGuardAlwaysBlocksMetadataAddresses(t *testing.T) {
	for _, allowPrivate := range []bool{false, true} {
		guard := NewGuard(allowPrivate)
		cases := []string{
			"http://169.254.169.254/latest/meta-data/",
			"http://169.254.169.254:80/a2a",
			"http://100.100.100.200/",
			"http://192.0.0.192/",
			"http://[fd00:ec2::254]/",
			"http://[fe80::1]/",
			"http://0.0.0.0/",
			"http://[::ffff:169.254.169.254]/",
		}
		for _, raw := range cases {
			_, err := guard.ValidateURL(context.Background(), raw)
			if err == nil {
				t.Fatalf("allowPrivate=%v: expected %s to be rejected", allowPrivate, raw)
			}
			if !errors.Is(err, ErrBlockedHost) {
				t.Fatalf("allowPrivate=%v: %s: expected ErrBlockedHost, got %v", allowPrivate, raw, err)
			}
		}
	}
}

func TestGuardPrivateHostsPolicy(t *testing.T) {
	strict := NewGuard(false)
	permissive := NewGuard(true)

	for _, raw := range []string{
		"http://127.0.0.1:8788/",
		"http://localhost:8788/a2a",
		"http://10.0.0.5:9999/",
		"http://192.168.188.11/a2a",
		"http://172.16.3.4/",
		"http://[::1]:8788/",
		"http://[fc00::1]/",
	} {
		if _, err := strict.ValidateURL(context.Background(), raw); err == nil {
			t.Fatalf("strict guard accepted private target %s", raw)
		}
		if _, err := permissive.ValidateURL(context.Background(), raw); err != nil {
			t.Fatalf("permissive guard rejected private target %s: %v", raw, err)
		}
	}
}

func TestGuardRejectsInvalidTargets(t *testing.T) {
	guard := NewGuard(true)
	for _, raw := range []string{
		"",
		"ftp://agent.example.com/a2a",
		"file:///etc/passwd",
		"not-a-url",
		"http://",
		"http://user:pass@agent.example.com/",
	} {
		if _, err := guard.ValidateURL(context.Background(), raw); err == nil {
			t.Fatalf("expected %q to be rejected", raw)
		}
	}
}

func TestGuardDialContextBlocksMetadata(t *testing.T) {
	guard := NewGuard(true)
	_, err := guard.DialContext(context.Background(), "tcp", "169.254.169.254:80")
	if err == nil {
		t.Fatal("expected dial to the metadata address to fail")
	}
	if !errors.Is(err, ErrBlockedHost) {
		t.Fatalf("expected ErrBlockedHost, got %v", err)
	}
	if !strings.Contains(err.Error(), "元数据") {
		t.Fatalf("expected a metadata-specific message, got %v", err)
	}
}

func TestGuardCheckIP(t *testing.T) {
	guard := NewGuard(false)
	cases := map[string]bool{
		"8.8.8.8":              true,
		"1.1.1.1":              true,
		"93.184.216.34":        true,
		"127.0.0.1":            false,
		"10.1.2.3":             false,
		"192.168.1.1":          false,
		"169.254.169.254":      false,
		"0.0.0.0":              false,
		"224.0.0.1":            false,
		"100.64.1.1":           false,
		"::1":                  false,
		"fe80::1":              false,
		"2001:4860:4860::8888": true,
	}
	for raw, want := range cases {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("bad test ip %s", raw)
		}
		if got := guard.CheckIP(ip) == nil; got != want {
			t.Fatalf("CheckIP(%s) allowed=%v want %v", raw, got, want)
		}
	}
}

func TestGuardRejectsCrossHostAndDowngradeRedirects(t *testing.T) {
	g := NewGuard(true)
	first, _ := http.NewRequest(http.MethodGet, "https://agent.example.com/.well-known/agent-card.json", nil)

	cross, _ := http.NewRequest(http.MethodGet, "https://evil.example.com/steal", nil)
	if err := g.checkRedirect(cross, []*http.Request{first}); err == nil {
		t.Fatal("cross-host redirect was accepted")
	}

	downgrade, _ := http.NewRequest(http.MethodGet, "http://agent.example.com/steal", nil)
	if err := g.checkRedirect(downgrade, []*http.Request{first}); err == nil {
		t.Fatal("https -> http redirect was accepted")
	}

	same, _ := http.NewRequest(http.MethodGet, "https://agent.example.com/next", nil)
	if err := g.checkRedirect(same, []*http.Request{first}); err != nil {
		t.Fatalf("same-origin redirect rejected: %v", err)
	}
}
