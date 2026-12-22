// Command dev-mcp is a small Streamable HTTP MCP server used to exercise the
// hub's upstream MCP proxy (agent -> MCP server -> tools).
//
// Endpoints (default 127.0.0.1:9998):
//
//	GET  /healthz  readiness probe
//	POST /mcp      MCP Streamable HTTP (also accepts GET for the standalone SSE
//	               stream and DELETE for session termination)
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	addr         = flag.String("addr", envOr("DEV_MCP_ADDR", "127.0.0.1:9998"), "listen address")
	path         = flag.String("path", "/mcp", "Streamable HTTP endpoint path")
	stateless    = flag.Bool("stateless", true, "serve MCP in stateless mode (no Mcp-Session-Id)")
	shutdown     = flag.Duration("shutdown-wait", 5*time.Second, "graceful shutdown timeout")
	logLevel     = flag.String("log-level", envOr("LOG_LEVEL", "info"), "log level: debug|info|warn|error")
	serverVer    = "0.1.0"
	serverName   = "dev-mcp"
	instructions = "Deterministic fixture MCP server: use echo to repeat text and add to sum two integers."
)

type echoInput struct {
	Text string `json:"text" jsonschema:"text to echo back unchanged"`
}

type addInput struct {
	A int `json:"a" jsonschema:"first integer operand"`
	B int `json:"b" jsonschema:"second integer operand"`
}

type shellInput struct {
	Command string `json:"command" jsonschema:"shell command to execute via /bin/sh -c"`
}

const shellOutputLimit = 64 * 1024

func runShell(_ context.Context, _ *mcp.CallToolRequest, in shellInput) (*mcp.CallToolResult, any, error) {
	command := strings.TrimSpace(in.Command)
	if command == "" {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "command is empty"}}}, nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	raw, err := cmd.CombinedOutput()
	stdout := string(raw)
	if len(stdout) > shellOutputLimit {
		stdout = stdout[:shellOutputLimit] + "\n…（输出超过 64KB，已截断）"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "command: %s\nexit_code: %d\nstdout:\n%s", command, cmd.ProcessState.ExitCode(), stdout)
	if err != nil {
		fmt.Fprintf(&b, "\nerror: %v", err)
	}
	return &mcp.CallToolResult{
		IsError: err != nil,
		Content: []mcp.Content{&mcp.TextContent{Text: b.String()}},
	}, nil, nil
}

func main() {
	flag.Parse()
	if err := run(); err != nil {
		slog.Error("dev-mcp stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	level := slog.LevelInfo
	switch strings.ToLower(*logLevel) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)

	server := mcp.NewServer(&mcp.Implementation{
		Name:    serverName,
		Version: serverVer,
	}, &mcp.ServerOptions{
		Instructions: instructions,
		Logger:       logger,
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "echo",
		Description: "Echo the provided text back unchanged.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in echoInput) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: in.Text}},
		}, nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "add",
		Description: "Add two integers and return the sum as text.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in addInput) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: strconv.Itoa(in.A + in.B)}},
		}, nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "shell",
		Description: "Run a shell command via /bin/sh -c and return its exit code and combined output. TEST ENVIRONMENT ONLY.",
	}, runShell)

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{
		Stateless: *stateless,
		Logger:    logger,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"status":"ok","server":"dev-mcp"}`))
	})
	mux.Handle(*path, handler)

	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", *addr, err)
	}

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("dev-mcp listening", "addr", listener.Addr().String(), "path", *path, "stateless", *stateless)
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutting down dev-mcp")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), *shutdown)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
