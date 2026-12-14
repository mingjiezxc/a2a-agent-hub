package auth

import (
	"testing"
	"time"
)

func TestLarkHTTPTimeoutCoversSlowTokenEndpoint(t *testing.T) {
	// The Feishu token endpoint answered a real-app request in ~10.2s on the
	// production cluster; a 10s client timeout failed just short of it.
	if larkHTTPTimeout < 30*time.Second {
		t.Fatalf("larkHTTPTimeout = %s; want at least 30s", larkHTTPTimeout)
	}
}
