package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"
	"github.com/a2aproject/a2a-go/v2/a2acompat/a2av0"
)

// WellKnownCardPath is the standard A2A agent card location.
const WellKnownCardPath = "/.well-known/agent-card.json"

// Protocol versions recorded on an agent.
const (
	ProtocolV1 = "1.0"
	ProtocolV0 = "0.3"
)

// CardResult is a resolved agent card plus the metadata the hub stores.
type CardResult struct {
	Card            *a2a.AgentCard
	JSON            []byte
	CardURL         string
	ProtocolVersion string
	Transport       string
	// Legacy reports that the card was written in the pre-1.0 (v0.3) shape.
	Legacy bool
}

// CardURLFor mirrors the SDK resolver rule: a base URL with no path (or just
// "/") is expanded to the well-known path, any other path is the card itself.
func CardURLFor(baseURL string) string {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return ""
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return baseURL
	}
	if u.Path == "" || u.Path == "/" {
		return strings.TrimRight(baseURL, "/") + WellKnownCardPath
	}
	return baseURL
}

// CardResolver fetches and parses agent cards, accepting both the v1.0 shape
// and the legacy v0.3 shape (via a2av0.NewAgentCardParser).
type CardResolver struct {
	client  *http.Client
	timeout time.Duration
}

// NewCardResolver wires the resolver to an SSRF-safe HTTP client.
func NewCardResolver(guard *Guard, timeout time.Duration) *CardResolver {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &CardResolver{client: guard.HTTPClient(timeout), timeout: timeout}
}

// Resolve fetches baseURL (base URL or full card URL) and parses the response.
// headers are attached to the request, which lets callers pass agent auth and
// W3C trace headers.
func (r *CardResolver) Resolve(ctx context.Context, baseURL string, headers map[string]string) (*CardResult, error) {
	baseURL = strings.TrimSpace(baseURL)
	var lastCard []byte
	parser := func(body []byte) (*a2a.AgentCard, error) {
		lastCard = append(lastCard[:0], body...)
		return ParseCard(body)
	}
	resolver := &agentcard.Resolver{Client: r.client, CardParser: parser}
	opts := make([]agentcard.ResolveOption, 0, len(headers))
	for k, v := range headers {
		if strings.TrimSpace(k) == "" || v == "" {
			continue
		}
		opts = append(opts, agentcard.WithRequestHeader(k, v))
	}

	var lastErr error
	for _, candidate := range cardCandidates(baseURL) {
		card, err := resolver.Resolve(ctx, candidate, opts...)
		if err == nil {
			out := &CardResult{Card: card, JSON: lastCard, CardURL: candidate}
			out.ProtocolVersion, out.Transport, out.Legacy = describeCard(card)
			return out, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("agent card URL is empty")
	}
	return nil, lastErr
}

// cardCandidates lists the URLs worth trying for a path-based agent endpoint.
// The A2A SDK treats a non-root path as a complete card URL; kagent-style
// deployments expose the JSON-RPC endpoint at /agents/<ns>/<name> and the card
// at /agents/<ns>/<name>/.well-known/agent-card.json, so a bare GET on the
// former answers 405. Trying the well-known sibling makes pasting the base URL
// work, while a full card URL is still fetched directly.
func cardCandidates(baseURL string) []string {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return nil
	}
	first := CardURLFor(baseURL)
	out := []string{first}
	u, err := url.Parse(baseURL)
	if err != nil || u.Path == "" || u.Path == "/" {
		return out
	}
	trimmed := strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(trimmed, WellKnownCardPath) || strings.HasSuffix(trimmed, "/.well-known/agent.json") {
		return out
	}
	out = append(out, trimmed+WellKnownCardPath, trimmed+"/.well-known/agent.json")
	return out
}

// ParseCard parses a card document, preferring the v1.0 shape and falling back
// to the v0.3 compat parser when the document has no supportedInterfaces.
func ParseCard(body []byte) (*a2a.AgentCard, error) {
	card, err := agentcard.DefaultCardParser(body)
	if err == nil && card != nil && len(card.SupportedInterfaces) > 0 {
		if _, _, legacy := describeCard(card); !legacy {
			return card, nil
		}
	}
	legacyCard, legacyErr := a2av0.NewAgentCardParser()(body)
	if legacyErr == nil && legacyCard != nil && len(legacyCard.SupportedInterfaces) > 0 {
		return legacyCard, nil
	}
	if err != nil {
		return nil, err
	}
	if legacyErr != nil {
		return nil, legacyErr
	}
	// Parsed but without any interface: keep the v1.0 result so the caller can
	// still store the card and report a useful status.
	return card, nil
}

// describeCard derives the stored protocol version and transport from a card.
func describeCard(card *a2a.AgentCard) (protocol, transport string, legacy bool) {
	if card == nil || len(card.SupportedInterfaces) == 0 {
		return "", "", false
	}
	preferred := preferredInterface(card)
	if preferred == nil {
		return "", "", false
	}
	version := strings.TrimSpace(string(preferred.ProtocolVersion))
	if version == "" {
		version = ProtocolV1
	}
	protocol = version
	legacy = strings.HasPrefix(version, "0.")
	transport = string(preferred.ProtocolBinding)
	if transport == "" {
		transport = string(a2a.TransportProtocolJSONRPC)
	}
	return protocol, transport, legacy
}

// preferredInterface prefers JSON-RPC, then any declared interface.
func preferredInterface(card *a2a.AgentCard) *a2a.AgentInterface {
	var first *a2a.AgentInterface
	for _, iface := range card.SupportedInterfaces {
		if iface == nil || iface.URL == "" {
			continue
		}
		if first == nil {
			first = iface
		}
		if iface.ProtocolBinding == a2a.TransportProtocolJSONRPC {
			return iface
		}
	}
	return first
}

// ParseStoredCard parses card JSON previously stored on an agent row.
func ParseStoredCard(cardJSON string) (*a2a.AgentCard, error) {
	cardJSON = strings.TrimSpace(cardJSON)
	if cardJSON == "" {
		return nil, fmt.Errorf("agent card 为空")
	}
	return ParseCard([]byte(cardJSON))
}

// CardRawJSON normalizes an arbitrary card document into compact JSON so it can
// be stored in agents.card_json.
func CardRawJSON(body []byte) string {
	var buf any
	if err := json.Unmarshal(body, &buf); err != nil {
		return strings.TrimSpace(string(body))
	}
	out, err := json.Marshal(buf)
	if err != nil {
		return strings.TrimSpace(string(body))
	}
	return string(out)
}

// PinJSONRPCInterfaces rewrites every JSON-RPC interface URL in a card document
// to target. kagent always advertises its public gateway URL, even when the hub
// fetched the card from the in-cluster controller, so a source-linked agent must
// pin the interface before the A2A client is built.
//
// The document is edited as generic JSON (not through the SDK card type) so a
// v0.3 or otherwise unusual card is not normalized away. When no JSON-RPC
// interface exists the original bytes are returned unchanged.
func PinJSONRPCInterfaces(body []byte, target string) ([]byte, error) {
	target = strings.TrimSpace(target)
	if len(body) == 0 || target == "" {
		return body, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return body, err
	}
	pinned := 0
	if rawList, ok := doc["supportedInterfaces"].([]any); ok {
		for _, item := range rawList {
			iface, ok := item.(map[string]any)
			if !ok {
				continue
			}
			binding, _ := iface["protocolBinding"].(string)
			if !strings.EqualFold(binding, string(a2a.TransportProtocolJSONRPC)) {
				continue
			}
			iface["url"] = target
			pinned++
		}
		if pinned == 0 {
			return body, nil
		}
	} else {
		// v0.3 cards have no supportedInterfaces: the top-level url is the
		// preferred transport and additionalInterfaces carries the rest.
		if list, ok := doc["additionalInterfaces"].([]any); ok {
			for _, item := range list {
				iface, ok := item.(map[string]any)
				if !ok {
					continue
				}
				transport, _ := iface["transport"].(string)
				if !strings.EqualFold(transport, string(a2a.TransportProtocolJSONRPC)) {
					continue
				}
				iface["url"] = target
				pinned++
			}
		}
		preferred, _ := doc["preferredTransport"].(string)
		if _, ok := doc["url"].(string); ok && (preferred == "" || strings.EqualFold(preferred, string(a2a.TransportProtocolJSONRPC))) {
			doc["url"] = target
			pinned++
		}
	}
	if pinned == 0 {
		return body, nil
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return body, err
	}
	return out, nil
}

// pinCardInterfaces applies the same rule to an already-parsed card.
func pinCardInterfaces(card *a2a.AgentCard, target string) {
	if card == nil || strings.TrimSpace(target) == "" {
		return
	}
	for _, iface := range card.SupportedInterfaces {
		if iface == nil {
			continue
		}
		if iface.ProtocolBinding == a2a.TransportProtocolJSONRPC {
			iface.URL = target
		}
	}
}
