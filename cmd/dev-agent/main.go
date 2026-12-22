// Command dev-agent is a deterministic A2A 1.0 agent used by the hub's
// end-to-end tests and local smoke scripts.
//
// It listens on http://127.0.0.1:9999 by default and exposes:
//
//	GET  /.well-known/agent-card.json  agent card (JSONRPC interface at /invoke)
//	POST /invoke                       A2A JSON-RPC 1.0 (SendMessage,
//	                                   SendStreamingMessage, CancelTask, ...)
//	POST /                             same JSON-RPC handler, for clients that
//	                                   post to the bare agent URL
//	GET  /healthz                      readiness probe
//
// Streaming behaviour:
//
//	plain text         -> "dev-agent echo: <text>" streamed as one artifact in
//	                      several chunks (LastChunk on the final chunk)
//	text with /input_required -> task pauses in TASK_STATE_INPUT_REQUIRED; the
//	                      next message that references the task id resumes and
//	                      completes
//	text with /slow    -> ~8s stream so clients can cancel it
//	text with /error   -> task fails with TASK_STATE_FAILED
//
// The final artifact chunk and the terminal status update carry
// metadata.a2a_hub.usage = {input_tokens:128, output_tokens:64, total_tokens:192}
// and metadata.a2a_hub.tools = [{name:"web_search", status:"ok", duration_ms:120}]
// as described in docs/api-contract.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"iter"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

const (
	fixtureInputTokens  = 128
	fixtureOutputTokens = 64
	fixtureTotalTokens  = fixtureInputTokens + fixtureOutputTokens

	artifactName = "response"

	triggerInputRequired = "/input_required"
	triggerHITL          = "/hitl"
	triggerSlow          = "/slow"
	triggerError         = "/error"
	triggerShell         = "/shell"

	hitlExtensionURI = "https://kagent.dev/extensions/hitl/v1"

	kagentThoughtKey    = "kagent.dev/a2a/thought"
	kagentPartTypeKey   = "kagent.dev/a2a/part-type"
	partTypeFunctionCall     = "function_call"
	partTypeFunctionResponse = "function_response"

	maxChunkRunes = 18
)

var (
	addr         = flag.String("addr", envOr("DEV_AGENT_ADDR", "127.0.0.1:9999"), "listen address")
	baseURL      = flag.String("base-url", envOr("DEV_AGENT_PUBLIC_URL", "http://127.0.0.1:9999"), "public base URL advertised in the agent card")
	chunkDelay   = flag.Duration("chunk-delay", 30*time.Millisecond, "delay between streamed artifact chunks")
	slowDelay    = flag.Duration("slow-delay", 200*time.Millisecond, "delay between chunks for the /slow trigger")
	shutdownWait = flag.Duration("shutdown-wait", 5*time.Second, "graceful shutdown timeout")
	logLevel     = flag.String("log-level", envOr("LOG_LEVEL", "info"), "log level: debug|info|warn|error")
)

func main() {
	flag.Parse()
	if err := run(); err != nil {
		slog.Error("dev-agent stopped", "err", err)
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

	public := strings.TrimRight(*baseURL, "/")
	if public == "" {
		return errors.New("base-url must not be empty")
	}

	executor := &streamingExecutor{chunkDelay: *chunkDelay, slowDelay: *slowDelay}
	handler := a2asrv.NewHandler(executor, a2asrv.WithLogger(logger))
	jsonrpcHandler := a2asrv.NewJSONRPCHandler(handler)
	card := newAgentCard(public)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "agent": "dev-agent"})
	})
	mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	mux.Handle("/invoke", jsonrpcHandler)
	// Be tolerant of clients that treat the agent URL itself as the JSON-RPC
	// endpoint: paths without a more specific route fall through to "/".
	mux.Handle("/", jsonrpcHandler)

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
		logger.Info("dev-agent listening", "addr", listener.Addr().String(), "card", public+a2asrv.WellKnownAgentCardPath)
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutting down dev-agent")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), *shutdownWait)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func newAgentCard(publicURL string) *a2a.AgentCard {
	return &a2a.AgentCard{
		Name:        "Dev Echo Agent",
		Description: "Deterministic A2A fixture used to test the A2A Agent Hub: echoes text, streams chunks and reports fixed token usage and tool calls.",
		SupportedInterfaces: []*a2a.AgentInterface{
			a2a.NewAgentInterface(publicURL+"/invoke", a2a.TransportProtocolJSONRPC),
		},
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
		Capabilities: a2a.AgentCapabilities{
			Streaming: true,
			Extensions: []a2a.AgentExtension{{
				URI:         hitlExtensionURI,
				Description: "Human approval and user input",
			}},
		},
		Skills: []a2a.AgentSkill{
			{
				ID:          "echo",
				Name:        "Echo",
				Description: "Replies with \"dev-agent echo: <text>\" and reports fixture usage 128/64/192.",
				Tags:        []string{"echo", "fixture", "streaming"},
				Examples:    []string{"hello", "say something"},
			},
			{
				ID:          "input_required",
				Name:        "Input required",
				Description: "Pauses the task in input-required state when the message contains " + triggerInputRequired + "; send another message with the task id to resume.",
				Tags:        []string{"input-required", "multi-turn"},
				Examples:    []string{"please ask me " + triggerInputRequired},
			},
			{
				ID:          "slow",
				Name:        "Slow stream",
				Description: "Streams for about eight seconds when the message contains " + triggerSlow + ", so the client can exercise cancellation.",
				Tags:        []string{"cancel", "streaming"},
				Examples:    []string{"work slowly " + triggerSlow},
			},
			{
				ID:          "hitl",
				Name:        "Human approval",
				Description: "Pauses for a structured tool approval when the message contains " + triggerHITL + "; send a tool_approval_response to resume.",
				Tags:        []string{"hitl", "approval", "multi-turn"},
				Examples:    []string{"please ask approval " + triggerHITL},
			},
		},
	}
}

// streamingExecutor implements a2asrv.AgentExecutor. Cancellation is handled by
// the AgentExecutorFunc-style Cancel below: the server emits a canceled status
// update and Execute stops because the yield returns false / ctx is canceled.
type streamingExecutor struct {
	chunkDelay time.Duration
	slowDelay  time.Duration

	// executed counts Execute calls; useful in logs and for tests.
	executed atomic.Int64
}

func (e *streamingExecutor) Execute(ctx context.Context, execCtx *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		n := e.executed.Add(1)
		text := messageText(execCtx.Message)
		resumed := execCtx.StoredTask != nil
		slog.Info("execute", "call", n, "task_id", execCtx.TaskID, "context_id", execCtx.ContextID,
			"resumed", resumed, "input", truncate(text, 80))

		if !resumed {
			if !yield(a2a.NewSubmittedTask(execCtx, execCtx.Message), nil) {
				return
			}
		}

		working := a2a.NewStatusUpdateEvent(execCtx, a2a.TaskStateWorking, nil)
		if !yield(working, nil) {
			return
		}

		lower := strings.ToLower(text)

		if isHITLResume(execCtx) {
			reply := "dev-agent received hitl: " + hitlResponseSummary(execCtx.Message)
			if !e.streamText(ctx, execCtx, reply, e.chunkDelay, yield) {
				return
			}
			e.complete(execCtx, yield)
			return
		}

		switch {
		case strings.Contains(lower, triggerError):
			failed := a2a.NewStatusUpdateEvent(execCtx, a2a.TaskStateFailed,
				a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("dev-agent requested failure via "+triggerError)))
			yield(failed, nil)
			return
		case strings.Contains(lower, triggerInputRequired) && !isInputRequiredResume(execCtx):
			question := a2a.NewMessage(a2a.MessageRoleAgent,
				a2a.NewTextPart("dev-agent needs one more input: reply with your favourite colour."))
			paused := a2a.NewStatusUpdateEvent(execCtx, a2a.TaskStateInputRequired, question)
			paused.SetMeta("a2a_hub", fixtureMetadata())
			yield(paused, nil)
			return
		case strings.Contains(lower, triggerHITL):
			question := a2a.NewMessageForTask(a2a.MessageRoleAgent, execCtx,
				a2a.NewTextPart("dev-agent needs approval for kubectl_apply"))
			question.Extensions = []string{hitlExtensionURI}
			question.Metadata = map[string]any{
				hitlExtensionURI: map[string]any{
					"type": "tool_approval_request",
					"hint": "approve the fixture tool call",
					"tools": []any{map[string]any{
						"id": "tool-1", "call_id": "call-1", "name": "kubectl_apply",
						"args": map[string]any{"namespace": "mystore", "image": "example:v2"},
					}},
				},
			}
			paused := a2a.NewStatusUpdateEvent(execCtx, a2a.TaskStateInputRequired, question)
			paused.SetMeta("a2a_hub", fixtureMetadata())
			yield(paused, nil)
			return
		case isInputRequiredResume(execCtx):
			reply := "dev-agent received your input: " + text
			if !e.streamText(ctx, execCtx, reply, e.chunkDelay, yield) {
				return
			}
			e.complete(execCtx, yield)
			return
		case strings.Contains(lower, triggerSlow):
			reply := "dev-agent slow response " + strings.Repeat(".", 60) + " done"
			if !e.streamText(ctx, execCtx, reply, e.slowDelay, yield) {
				return
			}
			e.complete(execCtx, yield)
			return
		case strings.Contains(lower, triggerShell):
			// Deterministic process log for exercising the web console's
			// "思考与工具过程" panel: a long reasoning stream plus a
			// tool call/response pair carrying args and result.
			if !e.streamProcess(ctx, execCtx, text, yield) {
				return
			}
			e.complete(execCtx, yield)
			return
		default:
			reply := "dev-agent echo: " + text
			if !e.streamText(ctx, execCtx, reply, e.chunkDelay, yield) {
				return
			}
			e.complete(execCtx, yield)
		}
	}
}

// Cancel implements a2asrv.AgentExecutor. It is only invoked when no execution
// is running for the task (the server cancels an in-flight Execute when the
// client asks while it is streaming).
func (e *streamingExecutor) Cancel(_ context.Context, execCtx *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(execCtx, a2a.TaskStateCanceled, nil), nil)
	}
}

// thoughtTextPart marks a text part as model reasoning, following kagent's
// kagent.dev/a2a/thought convention understood by the hub.
func thoughtTextPart(text string) *a2a.Part {
	part := a2a.NewTextPart(text)
	part.SetMeta(kagentThoughtKey, true)
	return part
}

func processDataPart(kind string, data map[string]any) *a2a.Part {
	part := a2a.NewDataPart(data)
	part.SetMeta(kagentPartTypeKey, kind)
	return part
}

// streamProcess emits a long reasoning stream plus a function call/response
// pair so the hub receives thought SSE events, running/terminal tool events,
// and full args/result without needing an LLM or a real shell.
func (e *streamingExecutor) streamProcess(
	ctx context.Context,
	execCtx *a2asrv.ExecutorContext,
	text string,
	yield func(a2a.Event, error) bool,
) bool {
	cmd := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(text, triggerShell), ":"))
	if cmd == "" {
		cmd = "echo dev-agent-ok"
	}
	thoughts := strings.Repeat("推理步骤：先确认命令，再执行，最后核对输出。\n", 60)
	reasoning := a2a.NewArtifactEvent(execCtx, thoughtTextPart(thoughts))
	reasoning.Artifact.ID = "dev-agent-thought"
	if !yield(reasoning, nil) {
		return false
	}
	call := a2a.NewArtifactEvent(execCtx, processDataPart(partTypeFunctionCall, map[string]any{
		"id": "dev-call-1", "name": "run_shell", "args": map[string]any{"command": cmd},
	}))
	call.Artifact.ID = "dev-agent-process"
	if !yield(call, nil) {
		return false
	}
	response := a2a.NewArtifactUpdateEvent(execCtx, "dev-agent-process", processDataPart(partTypeFunctionResponse, map[string]any{
		"id": "dev-call-1", "name": "run_shell",
		"response": map[string]any{"command": cmd, "exit_code": 0, "stdout": "dev-agent-ok\n"},
	}))
	if !yield(response, nil) {
		return false
	}
	answer := a2a.NewArtifactEvent(execCtx, a2a.NewTextPart("dev-agent process: "+cmd+" -> dev-agent-ok"))
	answer.Artifact.ID = "dev-agent-answer"
	answer.LastChunk = true
	answer.SetMeta("a2a_hub", fixtureMetadata())
	return yield(answer, nil)
}

func (e *streamingExecutor) streamText(
	ctx context.Context,
	execCtx *a2asrv.ExecutorContext,
	text string,
	delay time.Duration,
	yield func(a2a.Event, error) bool,
) bool {
	chunks := splitChunks(text, maxChunkRunes)
	var artifactID a2a.ArtifactID
	for i, chunk := range chunks {
		if ctx.Err() != nil {
			return false
		}
		if i > 0 && delay > 0 {
			if !sleep(ctx, delay) {
				return false
			}
		}

		var event *a2a.TaskArtifactUpdateEvent
		if artifactID == "" {
			event = a2a.NewArtifactEvent(execCtx, a2a.NewTextPart(chunk))
			event.Artifact.Name = artifactName
			artifactID = event.Artifact.ID
		} else {
			event = a2a.NewArtifactUpdateEvent(execCtx, artifactID, a2a.NewTextPart(chunk))
		}
		if i == len(chunks)-1 {
			event.LastChunk = true
			event.SetMeta("a2a_hub", fixtureMetadata())
		}
		if !yield(event, nil) {
			return false
		}
	}
	return true
}

func (e *streamingExecutor) complete(execCtx *a2asrv.ExecutorContext, yield func(a2a.Event, error) bool) {
	done := a2a.NewStatusUpdateEvent(execCtx, a2a.TaskStateCompleted, nil)
	done.SetMeta("a2a_hub", fixtureMetadata())
	yield(done, nil)
}

func isInputRequiredResume(execCtx *a2asrv.ExecutorContext) bool {
	return execCtx.StoredTask != nil && execCtx.StoredTask.Status.State == a2a.TaskStateInputRequired
}

func isHITLResume(execCtx *a2asrv.ExecutorContext) bool {
	if execCtx.StoredTask == nil || execCtx.StoredTask.Status.State != a2a.TaskStateInputRequired {
		return false
	}
	msg := execCtx.StoredTask.Status.Message
	if msg == nil {
		return false
	}
	for _, uri := range msg.Extensions {
		if uri == hitlExtensionURI {
			return true
		}
	}
	return false
}

func hitlResponseSummary(msg *a2a.Message) string {
	if msg == nil {
		return "missing response"
	}
	payload, _ := msg.Metadata[hitlExtensionURI].(map[string]any)
	if payload == nil {
		return "missing payload"
	}
	if typ, _ := payload["type"].(string); typ != "" {
		return typ
	}
	return "unknown payload"
}

// fixtureMetadata mirrors the metadata convention agents report back to the
// hub (docs/api-contract.md, docs/otlp-conventions.md).
func fixtureMetadata() map[string]any {
	return map[string]any{
		"usage": map[string]any{
			"input_tokens":  fixtureInputTokens,
			"output_tokens": fixtureOutputTokens,
			"total_tokens":  fixtureTotalTokens,
		},
		"tools": []any{
			map[string]any{
				"name":        "web_search",
				"status":      "ok",
				"duration_ms": 120,
			},
		},
	}
}

func messageText(msg *a2a.Message) string {
	if msg == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range msg.Parts {
		b.WriteString(part.Text())
	}
	return strings.TrimSpace(b.String())
}

func splitChunks(text string, size int) []string {
	if text == "" {
		return []string{""}
	}
	if size < 1 {
		size = 1
	}
	var chunks []string
	for len(text) > 0 {
		count := 0
		idx := 0
		for idx < len(text) && count < size {
			_, w := utf8.DecodeRuneInString(text[idx:])
			idx += w
			count++
		}
		chunks = append(chunks, text[:idx])
		text = text[idx:]
	}
	return chunks
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
