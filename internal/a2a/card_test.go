package a2a

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

const v1CardJSON = `{
  "name": "Research Agent",
  "description": "Searches the web",
  "version": "1.2.3",
  "supportedInterfaces": [
    {"url": "https://agent.example.com/a2a", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}
  ],
  "capabilities": {"streaming": true, "pushNotifications": false},
  "defaultInputModes": ["text/plain"],
  "defaultOutputModes": ["text/plain"],
  "skills": [{"id": "web", "name": "Web search", "description": "search", "tags": ["web"]}]
}`

const v03CardJSON = `{
  "protocolVersion": "0.3",
  "name": "Legacy Agent",
  "description": "Old protocol",
  "url": "https://legacy.example.com/a2a",
  "preferredTransport": "JSONRPC",
  "version": "0.3.0",
  "capabilities": {"streaming": true},
  "defaultInputModes": ["text/plain"],
  "defaultOutputModes": ["text/plain"],
  "skills": [{"id": "echo", "name": "Echo", "description": "echo", "tags": ["echo"]}]
}`

func TestParseCardV1(t *testing.T) {
	card, err := ParseCard([]byte(v1CardJSON))
	if err != nil {
		t.Fatalf("parse v1 card: %v", err)
	}
	if len(card.SupportedInterfaces) != 1 {
		t.Fatalf("interfaces = %d, want 1", len(card.SupportedInterfaces))
	}
	if got := card.SupportedInterfaces[0].ProtocolBinding; got != a2a.TransportProtocolJSONRPC {
		t.Fatalf("transport = %q", got)
	}
	protocol, transport, legacy := describeCard(card)
	if protocol != ProtocolV1 || transport != "JSONRPC" || legacy {
		t.Fatalf("describe = (%q,%q,%v)", protocol, transport, legacy)
	}
	if card.Name != "Research Agent" || len(card.Skills) != 1 {
		t.Fatalf("card fields not parsed: %+v", card)
	}
}

func TestParseCardV03Fallback(t *testing.T) {
	card, err := ParseCard([]byte(v03CardJSON))
	if err != nil {
		t.Fatalf("parse v0.3 card: %v", err)
	}
	if len(card.SupportedInterfaces) != 1 {
		t.Fatalf("interfaces = %d, want 1", len(card.SupportedInterfaces))
	}
	iface := card.SupportedInterfaces[0]
	if iface.URL != "https://legacy.example.com/a2a" {
		t.Fatalf("url = %q", iface.URL)
	}
	if iface.ProtocolBinding != a2a.TransportProtocolJSONRPC {
		t.Fatalf("transport = %q", iface.ProtocolBinding)
	}
	protocol, transport, legacy := describeCard(card)
	if protocol != ProtocolV0 || transport != "JSONRPC" || !legacy {
		t.Fatalf("describe = (%q,%q,%v)", protocol, transport, legacy)
	}
}

func TestParseCardRejectsGarbage(t *testing.T) {
	if _, err := ParseCard([]byte("{")); err == nil {
		t.Fatal("expected a parse error")
	}
}

func TestCardURLFor(t *testing.T) {
	cases := map[string]string{
		"https://agent.example.com":           "https://agent.example.com/.well-known/agent-card.json",
		"https://agent.example.com/":          "https://agent.example.com/.well-known/agent-card.json",
		"https://agent.example.com/a2a":       "https://agent.example.com/a2a",
		"https://agent.example.com/card.json": "https://agent.example.com/card.json",
		"":                                    "",
	}
	for in, want := range cases {
		if got := CardURLFor(in); got != want {
			t.Fatalf("CardURLFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveCardFromFixture(t *testing.T) {
	agentServer := newFakeAgent(t, echoExecutor(t), true)
	factory := newFactory(t, true)
	resolved, err := factory.ResolveCard(context.Background(), agentServer.baseURL, Auth{})
	if err != nil {
		t.Fatalf("resolve card: %v", err)
	}
	if resolved.ProtocolVersion != ProtocolV1 {
		t.Fatalf("protocol = %q", resolved.ProtocolVersion)
	}
	if resolved.Transport != "JSONRPC" {
		t.Fatalf("transport = %q", resolved.Transport)
	}
	if resolved.CardURL != agentServer.baseURL+WellKnownCardPath {
		t.Fatalf("card url = %q", resolved.CardURL)
	}
	if len(resolved.JSON) == 0 || !strings.Contains(string(resolved.JSON), "Fake Agent") {
		t.Fatalf("raw card json missing: %s", resolved.JSON)
	}
}

func TestResolveCardSendsAuthAndTraceHeaders(t *testing.T) {
	agentServer := newFakeAgent(t, echoExecutor(t), true)
	factory := newFactory(t, true)
	auth := Auth{Type: AuthBearer, Token: "secret-token"}
	headers := map[string]string{HeaderTraceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}
	if _, err := factory.ResolveCardWithTrace(context.Background(), agentServer.baseURL, auth, headers); err != nil {
		t.Fatalf("resolve card: %v", err)
	}
	if got := agentServer.lastHeader("Authorization"); got != "Bearer secret-token" {
		t.Fatalf("authorization header = %q", got)
	}
	if got := agentServer.lastHeader(HeaderTraceparent); !strings.HasPrefix(got, "00-4bf92f") {
		t.Fatalf("traceparent = %q", got)
	}
}

func TestResolveCardLegacyFixture(t *testing.T) {
	legacyServer := newLegacyFakeAgent(t, echoExecutor(t))
	factory := newFactory(t, true)
	resolved, err := factory.ResolveCard(context.Background(), legacyServer.baseURL, Auth{})
	if err != nil {
		t.Fatalf("resolve legacy card: %v", err)
	}
	if resolved.ProtocolVersion != ProtocolV0 || !resolved.Legacy {
		t.Fatalf("protocol = %q legacy=%v", resolved.ProtocolVersion, resolved.Legacy)
	}
}

func TestFactoryValidateURLBlocksMetadata(t *testing.T) {
	factory := newFactory(t, true)
	if err := factory.ValidateURL(context.Background(), "http://169.254.169.254/latest/meta-data/"); err == nil {
		t.Fatal("expected metadata URL to be rejected")
	}
	if err := factory.ValidateURL(context.Background(), "http://127.0.0.1:9999/a2a"); err != nil {
		t.Fatalf("expected loopback to be allowed with A2A_ALLOW_PRIVATE_HOSTS: %v", err)
	}
}

func TestResolveCardFallsBackToWellKnownForPathBase(t *testing.T) {
	const basePath = "/agents/kagent/sre-signoz"
	card := `{"name":"sre_signoz","supportedInterfaces":[{"url":"http://` + "127.0.0.1:9" + basePath + `","protocolBinding":"JSONRPC","protocolVersion":"1.0"}],"capabilities":{"streaming":true},"defaultInputModes":["text"],"defaultOutputModes":["text"],"skills":[]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case basePath:
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		case basePath + WellKnownCardPath:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(card))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	resolver := NewCardResolver(NewGuard(true), 5*time.Second)
	resolved, err := resolver.Resolve(context.Background(), server.URL+basePath, nil)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if resolved.CardURL != server.URL+basePath+WellKnownCardPath {
		t.Fatalf("card url = %q", resolved.CardURL)
	}
	if resolved.Card.Name != "sre_signoz" {
		t.Fatalf("card name = %q", resolved.Card.Name)
	}
}

func TestPinJSONRPCInterfaces(t *testing.T) {
	raw := []byte(`{
	  "name": "sre-dev-agent",
	  "supportedInterfaces": [
	    {"url": "https://kagent.majorc.eu.org/a2a/agents/kagent/sre-dev-agent", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"},
	    {"url": "https://kagent.majorc.eu.org/a2a", "protocolBinding": "GRPC", "protocolVersion": "1.0"}
	  ]
	}`)
	pinned, err := PinJSONRPCInterfaces(raw, "http://kagent-controller.kagent.svc.cluster.local:8083/agents/kagent/sre-dev-agent")
	if err != nil {
		t.Fatalf("pin: %v", err)
	}
	var doc struct {
		SupportedInterfaces []struct {
			URL     string `json:"url"`
			Binding string `json:"protocolBinding"`
		} `json:"supportedInterfaces"`
	}
	if err := json.Unmarshal(pinned, &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if doc.SupportedInterfaces[0].URL != "http://kagent-controller.kagent.svc.cluster.local:8083/agents/kagent/sre-dev-agent" {
		t.Fatalf("jsonrpc url = %q", doc.SupportedInterfaces[0].URL)
	}
	if doc.SupportedInterfaces[1].URL != "https://kagent.majorc.eu.org/a2a" {
		t.Fatalf("grpc url must be untouched, got %q", doc.SupportedInterfaces[1].URL)
	}

	// A card without a JSON-RPC interface is returned unchanged.
	untouched := []byte(`{"supportedInterfaces":[{"url":"https://x/a2a","protocolBinding":"GRPC"}]}`)
	same, err := PinJSONRPCInterfaces(untouched, "http://y")
	if err != nil {
		t.Fatalf("pin untouched: %v", err)
	}
	if string(same) != string(untouched) {
		t.Fatalf("expected unchanged card, got %s", same)
	}

	// Malformed input must not break; callers fall back to the raw card.
	if _, err := PinJSONRPCInterfaces([]byte("not-json"), "http://y"); err == nil {
		t.Fatal("expected an error for malformed json")
	}
}

func TestPinJSONRPCInterfacesV03(t *testing.T) {
	raw := []byte(`{
	  "name": "legacy",
	  "url": "https://gateway.invalid/a2a",
	  "preferredTransport": "JSONRPC",
	  "additionalInterfaces": [
	    {"url": "https://gateway.invalid/grpc", "transport": "GRPC"}
	  ]
	}`)
	pinned, err := PinJSONRPCInterfaces(raw, "http://controller/agents/kagent/legacy")
	if err != nil {
		t.Fatalf("pin: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(pinned, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["url"] != "http://controller/agents/kagent/legacy" {
		t.Fatalf("v0.3 url = %v", doc["url"])
	}
	additional := doc["additionalInterfaces"].([]any)
	if additional[0].(map[string]any)["url"] != "https://gateway.invalid/grpc" {
		t.Fatalf("GRPC interface must stay untouched: %v", additional[0])
	}
}
