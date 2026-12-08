// Command mcp-smoke is a tiny MCP client used by scripts/smoke.sh and the
// Playwright E2E suite. It connects to a Streamable HTTP MCP server, performs
// the initialize handshake, lists tools and optionally calls one tool.
//
// Usage:
//
//	mcp-smoke -url http://127.0.0.1:9998/mcp
//	mcp-smoke -url http://127.0.0.1:8788/mcp -token ahub_... \
//	  -tool send_message -args '{"agent":"ag_...","message":"hello"}'
//
// On success it prints a single JSON object to stdout and exits 0. Diagnostics
// go to stderr. Exit codes: 1 connect/list failure, 2 tool missing or tool
// error, 3 invalid arguments.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	url     = flag.String("url", "http://127.0.0.1:9998/mcp", "MCP Streamable HTTP endpoint")
	token   = flag.String("token", "", "bearer token sent as Authorization: Bearer <token>")
	tool    = flag.String("tool", "", "tool name to call after listing tools")
	toolArg = flag.String("args", "", "tool arguments as a JSON object")
	timeout = flag.Duration("timeout", 60*time.Second, "overall request timeout")
)

type toolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type callInfo struct {
	Tool    string          `json:"tool"`
	IsError bool            `json:"is_error"`
	Text    string          `json:"text"`
	Result  json.RawMessage `json:"result"`
}

type smokeOutput struct {
	URL             string         `json:"url"`
	ProtocolVersion string         `json:"protocol_version"`
	Server          map[string]any `json:"server,omitempty"`
	Tools           []toolInfo     `json:"tools"`
	Call            *callInfo      `json:"call,omitempty"`
}

func main() {
	flag.Parse()
	out, call, err := run()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mcp-smoke: %v\n", err)
		switch {
		case errors.Is(err, errTool):
			os.Exit(2)
		case errors.Is(err, errUsage):
			os.Exit(3)
		default:
			os.Exit(1)
		}
	}

	if call != nil && call.IsError {
		// Still print the payload so failures are debuggable, then exit non-zero.
		printJSON(out)
		fmt.Fprintf(os.Stderr, "mcp-smoke: tool %q returned isError\n", call.Tool)
		os.Exit(2)
	}

	printJSON(out)
}

var (
	errTool  = errors.New("tool error")
	errUsage = errors.New("invalid arguments")
)

func run() (*smokeOutput, *callInfo, error) {
	if strings.TrimSpace(*url) == "" {
		return nil, nil, fmt.Errorf("%w: -url is required", errUsage)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	transport := &mcp.StreamableClientTransport{
		Endpoint: *url,
		HTTPClient: &http.Client{
			Timeout:   *timeout,
			Transport: bearerRoundTripper{token: strings.TrimSpace(*token), base: http.DefaultTransport},
		},
	}
	client := mcp.NewClient(&mcp.Implementation{
		Name:    "mcp-smoke",
		Version: "0.1.0",
	}, nil)

	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("connect %s: %w", *url, err)
	}
	defer func() { _ = session.Close() }()

	init := session.InitializeResult()
	out := &smokeOutput{URL: *url}
	var call *callInfo
	if init != nil {
		out.ProtocolVersion = init.ProtocolVersion
		if init.ServerInfo != nil {
			out.Server = map[string]any{
				"name":    init.ServerInfo.Name,
				"version": init.ServerInfo.Version,
			}
		}
	}

	list, err := session.ListTools(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("tools/list: %w", err)
	}
	out.Tools = make([]toolInfo, 0, len(list.Tools))
	for _, t := range list.Tools {
		out.Tools = append(out.Tools, toolInfo{Name: t.Name, Description: t.Description})
	}

	if strings.TrimSpace(*tool) == "" {
		return out, nil, nil
	}

	var found bool
	for _, t := range list.Tools {
		if t.Name == *tool {
			found = true
			break
		}
	}
	if !found {
		return out, nil, fmt.Errorf("%w: tool %q not advertised by %s", errTool, *tool, *url)
	}

	args, err := parseArgs(*toolArg)
	if err != nil {
		return out, nil, err
	}

	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: *tool, Arguments: args})
	if err != nil {
		return out, nil, fmt.Errorf("tools/call %q: %w", *tool, err)
	}

	raw, err := json.Marshal(result)
	if err != nil {
		return out, nil, fmt.Errorf("marshal tool result: %w", err)
	}
	call = &callInfo{
		Tool:    *tool,
		IsError: result.IsError,
		Text:    contentText(result.Content),
		Result:  raw,
	}
	out.Call = call
	return out, call, nil
}

func parseArgs(raw string) (any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}, nil
	}
	var args any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, fmt.Errorf("%w: -args must be a JSON object: %v", errUsage, err)
	}
	if _, ok := args.(map[string]any); !ok {
		return nil, fmt.Errorf("%w: -args must be a JSON object", errUsage)
	}
	return args, nil
}

func contentText(content []mcp.Content) string {
	var b strings.Builder
	for _, c := range content {
		if text, ok := c.(*mcp.TextContent); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "mcp-smoke: encode output: %v\n", err)
		os.Exit(1)
	}
}

type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (t bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.token == "" {
		return t.base.RoundTrip(req)
	}
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+t.token)
	return t.base.RoundTrip(clone)
}
