package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/telemetry"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
	"github.com/mingjiezxc/a2a-agent-hub/internal/usage"
)

// Span names used by the chat turn instrumentation (docs/otlp-conventions.md).
const (
	SpanChatTurn  = "chat.turn"
	SpanA2ASend   = "a2a.send_streaming_message"
	SpanAgentTool = "agent.tool"
)

// AgentProvider is the narrow agent surface chat needs (implemented by
// agents.Service).
type AgentProvider interface {
	Get(ctx context.Context, id string) (*domain.Agent, error)
	Auth(ctx context.Context, a *domain.Agent) (a2a.Auth, error)
}

// AgentAccess enforces the per-agent user ACL (implemented by agents.Service).
// A nil dependency keeps the historical behavior without ACL checks.
type AgentAccess interface {
	CanUseAgent(ctx context.Context, userID, agentID string) (bool, error)
}

// AttachmentService links saved attachments to messages and reads their bytes
// for inline A2A delivery (implemented by attachments.Service). A nil
// dependency keeps the text-only behavior.
type AttachmentService interface {
	// AttachToMessage links attachments owned by userID to the message.
	AttachToMessage(ctx context.Context, userID string, ids []string, conversationID, messageID string) error
	// Read returns at most maxBytes of one attachment owned by userID; an
	// attachment owned by someone else is reported as not found.
	Read(ctx context.Context, userID string, att domain.Attachment, maxBytes int64) ([]byte, error)
}

// Deps are the chat service collaborators.
type Deps struct {
	DB     *sql.DB
	Agents AgentProvider
	// Access enforces the per-agent user ACL. Nil disables the check.
	Access AgentAccess
	// Attachments links inbound attachments and reads small files for inline
	// A2A delivery. Nil keeps text-only turns.
	Attachments AttachmentService
	// AttachmentInlineMaxBytes / AttachmentInlineTotalBytes bound how much of
	// one attachment and one turn is inlined into the A2A message. Zero uses
	// the defaults (2 MiB per file, 6 MiB per message).
	AttachmentInlineMaxBytes   int64
	AttachmentInlineTotalBytes int64
	A2A                        *a2a.Factory
	Usage                      usage.Recorder
	Audit                      audit.Recorder
	// TracerProvider receives the chat.turn spans. Defaults to the global
	// provider, which is a no-op when OTLP is disabled.
	TracerProvider trace.TracerProvider
	// Metrics records chat/token counters. May be nil.
	Metrics *telemetry.Metrics
}

// Service runs chat turns and manages conversations for every entry point.
type Service struct {
	db               *sql.DB
	repo             repo
	agents           AgentProvider
	access           AgentAccess
	attachments      AttachmentService
	inlineMaxBytes   int64
	inlineTotalBytes int64
	a2a              *a2a.Factory
	usage            usage.Recorder
	audit            audit.Recorder
	now              func() time.Time
	tracer           trace.Tracer
	metrics          *telemetry.Metrics

	mu      sync.Mutex
	running map[string]*runningTurn
	// shuttingDown rejects new turns once graceful shutdown begins.
	shuttingDown bool
}

// NewService builds the chat service.
func NewService(d Deps) *Service {
	log := d.Audit
	if log == nil {
		log = audit.Noop{}
	}
	recorder := d.Usage
	if recorder == nil {
		recorder = usage.Noop{}
	}
	tp := d.TracerProvider
	if tp == nil {
		tp = otel.GetTracerProvider()
	}
	return &Service{
		db:               d.DB,
		repo:             repo{db: d.DB},
		agents:           d.Agents,
		access:           d.Access,
		attachments:      d.Attachments,
		inlineMaxBytes:   inlineMaxBytes(d.AttachmentInlineMaxBytes),
		inlineTotalBytes: inlineTotalBytes(d.AttachmentInlineTotalBytes, d.AttachmentInlineMaxBytes),
		a2a:              d.A2A,
		usage:            recorder,
		audit:            log,
		now:              domain.Now,
		tracer:           tp.Tracer(telemetry.InstrumentationName),
		metrics:          d.Metrics,
		running:          make(map[string]*runningTurn),
	}
}

// Default attachment inline limits for A2A delivery. kagent's ADK A2A server
// caps one JSON-RPC body at 10 MiB and base64 expands bytes by ~4/3, so 2 MiB
// per file and 6 MiB per message leave room for text, metadata and JSON
// framing.
const (
	defaultAttachmentInlineMaxBytes   = int64(2 << 20)
	defaultAttachmentInlineTotalBytes = int64(6 << 20)
)

func inlineMaxBytes(v int64) int64 {
	if v <= 0 {
		return defaultAttachmentInlineMaxBytes
	}
	return v
}

func inlineTotalBytes(total, perFile int64) int64 {
	if total <= 0 {
		total = defaultAttachmentInlineTotalBytes
	}
	if per := inlineMaxBytes(perFile); total < per {
		total = per
	}
	return total
}

// runningTurn is the in-process cancel handle for one executing turn.
type runningTurn struct {
	TurnID         string
	UserID         string
	AgentID        string
	ConversationID string
	cancel         context.CancelFunc

	mu        sync.Mutex
	taskID    string
	contextID string
}

func (r *runningTurn) setTask(taskID, contextID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if taskID != "" {
		r.taskID = taskID
	}
	if contextID != "" {
		r.contextID = contextID
	}
}

func (r *runningTurn) task() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.taskID
}

// turnState tracks a single turn from begin to persist.
type turnState struct {
	input        turn.Input
	conversation *conversationRow
	agent        *domain.Agent
	auth         a2a.Auth
	request      *turn.InputRequest
	turnID       string
	userMsgID    string
	traceID      string
	startedAt    time.Time
	ctx          context.Context
	otelCtx      context.Context
	span         trace.Span
	cancel       context.CancelFunc
	running      *runningTurn
}

func (s *turnState) taskID() string { return s.running.task() }

// findLarkConversation is the shared implementation behind the exported
// FindLarkConversation helpers.
func (s *Service) findLarkConversation(ctx context.Context, appID, chatID, threadID string) (*domain.Conversation, error) {
	appID = strings.TrimSpace(appID)
	chatID = strings.TrimSpace(chatID)
	if appID == "" || chatID == "" {
		return nil, apperr.Invalid("Lark app_id 与 chat_id 不能为空")
	}
	row, err := s.repo.findLarkConversation(ctx, "", appID, chatID, strings.TrimSpace(threadID))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if row == nil {
		return nil, ErrNotFound
	}
	out := row.Conversation
	return &out, nil
}

// FindLarkConversation returns the newest conversation bound to a Lark chat.
// The Lark bot uses it to resolve a chat to its agent/context.
func (s *Service) FindLarkConversation(ctx context.Context, appID, chatID string) (*domain.Conversation, error) {
	return s.findLarkConversation(ctx, appID, chatID, "")
}

// FindLarkThreadConversation is FindLarkConversation restricted to a topic
// thread.
func (s *Service) FindLarkThreadConversation(ctx context.Context, appID, chatID, threadID string) (*domain.Conversation, error) {
	return s.findLarkConversation(ctx, appID, chatID, threadID)
}

// ConversationParams describes a conversation to create or reuse.
type ConversationParams struct {
	UserID       string
	AgentID      string
	Source       turn.Source
	Title        string
	LarkAppID    string
	LarkChatID   string
	LarkThreadID string
}

// EnsureConversation finds or creates the conversation for an entry point.
// Lark chats and MCP sessions reuse their existing conversation.
func (s *Service) EnsureConversation(ctx context.Context, p ConversationParams) (*domain.Conversation, error) {
	p.UserID = strings.TrimSpace(p.UserID)
	p.AgentID = strings.TrimSpace(p.AgentID)
	if p.UserID == "" {
		return nil, apperr.Unauthorized("请先登录")
	}
	if p.Source == "" {
		p.Source = turn.SourceWeb
	}
	if p.AgentID == "" {
		return nil, apperr.Invalid("必须指定 Agent")
	}
	if _, err := s.agents.Get(ctx, p.AgentID); err != nil {
		return nil, err
	}
	switch p.Source {
	case turn.SourceLark:
		if strings.TrimSpace(p.LarkAppID) != "" && strings.TrimSpace(p.LarkChatID) != "" {
			row, err := s.repo.findLarkConversation(ctx, p.UserID, p.LarkAppID, p.LarkChatID, p.LarkThreadID)
			if err != nil {
				return nil, apperr.Internal(err)
			}
			if row != nil {
				out := row.Conversation
				return &out, nil
			}
		}
	case turn.SourceMCP:
		row, err := s.repo.findLatestBySource(ctx, p.UserID, p.AgentID, string(turn.SourceMCP))
		if err != nil {
			return nil, apperr.Internal(err)
		}
		if row != nil {
			out := row.Conversation
			return &out, nil
		}
	}
	conv, err := s.createConversation(ctx, p)
	if err != nil {
		return nil, err
	}
	return conv, nil
}

// ResolveA2AContext binds an inbound A2A context to a Hub conversation. An
// empty context opens a fresh a2a conversation and returns its ID; an existing
// context must belong to the same user and agent.
func (s *Service) ResolveA2AContext(ctx context.Context, userID, agentID, contextID string) (string, error) {
	userID = strings.TrimSpace(userID)
	agentID = strings.TrimSpace(agentID)
	if userID == "" {
		return "", apperr.Unauthorized("请先登录")
	}
	if agentID == "" {
		return "", apperr.Invalid("必须指定 Agent")
	}
	contextID = strings.TrimSpace(contextID)
	if contextID == "" {
		conv, err := s.EnsureConversation(ctx, ConversationParams{
			UserID: userID, AgentID: agentID, Source: turn.SourceA2A,
		})
		if err != nil {
			return "", err
		}
		return conv.ID, nil
	}
	row, err := s.repo.getConversation(ctx, contextID)
	if err != nil {
		return "", err
	}
	if row.UserID != userID || row.AgentID != agentID {
		return "", ErrNotFound
	}
	return row.ID, nil
}

// CancelA2APendingTask cancels the specific upstream task parked by an
// input-required A2A task and clears the conversation's resumable binding only
// when it still points at taskID. A newer task in the same conversation is
// never canceled, while an older task remains cancelable after a newer one
// has replaced the binding.
func (s *Service) CancelA2APendingTask(ctx context.Context, userID, agentID, conversationID, taskID string) error {
	userID = strings.TrimSpace(userID)
	agentID = strings.TrimSpace(agentID)
	conversationID = strings.TrimSpace(conversationID)
	taskID = strings.TrimSpace(taskID)
	if userID == "" || agentID == "" || conversationID == "" || taskID == "" {
		return apperr.Invalid("用户、Agent、会话和任务不能为空")
	}
	row, err := s.repo.getConversation(ctx, conversationID)
	if err != nil {
		return err
	}
	if row.UserID != userID || row.AgentID != agentID {
		return ErrNotFound
	}
	// Always cancel the specific upstream task: a newer task may have replaced
	// the conversation's resumable binding while this older input-required
	// task was still parked upstream. clearConversationTask only clears the
	// binding when it still points at this task.
	cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if _, err := s.CancelAgentTask(cancelCtx, agentID, taskID); err != nil {
		return err
	}
	if _, err := s.repo.clearConversationTask(cancelCtx, userID, agentID, conversationID, taskID, s.now()); err != nil {
		return apperr.Internal(err)
	}
	return nil
}

// ensureAgentAccess rejects a user without ACL access to the agent. A nil
// Access dependency keeps the historical behavior.
func (s *Service) ensureAgentAccess(ctx context.Context, userID, agentID string) error {
	if s.access == nil {
		return nil
	}
	allowed, err := s.access.CanUseAgent(ctx, userID, agentID)
	if err != nil {
		return apperr.Internal(err)
	}
	if !allowed {
		return apperr.Forbidden("无权使用该 Agent，请联系管理员授权")
	}
	return nil
}

func (s *Service) createConversation(ctx context.Context, p ConversationParams) (*domain.Conversation, error) {
	now := s.now()
	title := strings.TrimSpace(p.Title)
	if title == "" {
		title = DefaultTitle
	}
	conv := domain.Conversation{
		ID:           domain.NewID("cv"),
		UserID:       p.UserID,
		AgentID:      p.AgentID,
		Title:        title,
		Source:       string(p.Source),
		LarkAppID:    strings.TrimSpace(p.LarkAppID),
		LarkChatID:   strings.TrimSpace(p.LarkChatID),
		LarkThreadID: strings.TrimSpace(p.LarkThreadID),
		State:        "active",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.repo.createConversation(ctx, conv); err != nil {
		return nil, apperr.Internal(err)
	}
	return &conv, nil
}

// begin validates the input, resolves/creates the conversation and records the
// user message plus the running turn row.
func (s *Service) begin(ctx context.Context, in turn.Input) (*turnState, error) {
	in.UserID = strings.TrimSpace(in.UserID)
	if in.UserID == "" {
		return nil, apperr.Unauthorized("请先登录")
	}
	if in.Source == "" {
		in.Source = turn.SourceWeb
	}
	if in.Source != turn.SourceWeb && in.Source != turn.SourceLark && in.Source != turn.SourceMCP && in.Source != turn.SourceA2A {
		return nil, apperr.Invalid("不支持的会话来源：" + string(in.Source))
	}

	// A decision resumes the exact paused task; its request record owns the
	// task/context/agent ids and the canonical summary text. Claiming happened
	// before begin so a duplicate submission can never reach this point.
	var decisionRequest *turn.InputRequest
	if in.Decision != nil {
		if !in.Source.Interactive() {
			return nil, apperr.Invalid("该入口不支持提交确认决定")
		}
		requestID := strings.TrimSpace(in.InputRequestID)
		if requestID == "" {
			return nil, apperr.Invalid("缺少确认请求 id")
		}
		rec, err := s.repo.getInputRequest(ctx, requestID)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		if rec == nil || rec.UserID != in.UserID {
			return nil, ErrInputNotFound
		}
		if rec.Status != turn.InputStatusAnswered || rec.Decision == nil {
			return nil, ErrInputNotOpen
		}
		decision := *in.Decision
		turn.FillDecisionIDs(&rec.Request, &decision)
		if err := turn.ValidateInputDecision(&rec.Request, &decision); err != nil {
			return nil, apperr.Invalid(err.Error())
		}
		summary := turn.DecisionSummary(&rec.Request, &decision)
		if summary == "" {
			return nil, ErrInputNotOpen
		}
		in.Decision = &decision
		in.Text = summary
		in.ConversationID = rec.ConversationID
		in.AgentID = rec.AgentID
		in.TaskID = rec.TaskID
		in.ContextID = rec.ContextID
		decisionRequest = &rec.Request
	}

	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" {
		return nil, apperr.Invalid("消息内容不能为空")
	}
	s.mu.Lock()
	shuttingDown := s.shuttingDown
	s.mu.Unlock()
	if shuttingDown {
		return nil, apperr.Conflict("服务正在关闭，请稍后重试")
	}
	// Check the requested agent before resolveConversation so a denied user
	// never gets an empty conversation row created for them.
	if agentID := strings.TrimSpace(in.AgentID); agentID != "" {
		if err := s.ensureAgentAccess(ctx, in.UserID, agentID); err != nil {
			return nil, err
		}
	}

	conversation, err := s.resolveConversation(ctx, &in)
	if err != nil {
		return nil, err
	}
	agent, err := s.agents.Get(ctx, conversation.AgentID)
	if err != nil {
		return nil, err
	}
	// Re-check the conversation's own agent before any message or turn row is
	// written, covering existing conversations and concurrent ACL changes.
	if err := s.ensureAgentAccess(ctx, in.UserID, agent.ID); err != nil {
		return nil, err
	}
	auth, err := s.agents.Auth(ctx, agent)
	if err != nil {
		return nil, err
	}
	if in.Decision == nil {
		open, err := s.repo.openInputRequest(ctx, conversation.ID)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		if in.Source.Interactive() {
			if open != nil {
				return nil, apperr.Conflict("Agent 正在等待你在卡片或表单中提交决定，请先提交或取消该请求")
			}
		} else if open != nil {
			// A2A CLI / MCP callers do not take part in structured HITL; let
			// their plain-text continuation supersede the stale request.
			if err := s.repo.supersedeOpenInputRequests(ctx, conversation.ID, s.now()); err != nil {
				return nil, apperr.Internal(err)
			}
		}
	}

	now := s.now()
	turnCtx, cancel := context.WithCancel(ctx)
	otelCtx, span := s.tracer.Start(turnCtx, SpanChatTurn)
	traceID := newTraceID(httpx.TraceID(otelCtx))
	attrs := []attribute.KeyValue{
		attribute.String(telemetry.AttrUserID, in.UserID),
		attribute.String(telemetry.AttrAgentID, agent.ID),
		attribute.String(telemetry.AttrChatSource, string(in.Source)),
		attribute.String("conversation.id", conversation.ID),
		attribute.String("trace_id", traceID),
	}
	if in.LarkAppID != "" {
		attrs = append(attrs, attribute.String(telemetry.AttrLarkAppID, in.LarkAppID))
	}
	if in.LarkChatID != "" {
		attrs = append(attrs, attribute.String(telemetry.AttrLarkChatID, in.LarkChatID))
	}
	span.SetAttributes(attrs...)

	taskID, contextID := s.continuation(ctx, in)
	turnID := domain.NewID("tr")
	rt := &runningTurn{
		TurnID:         turnID,
		UserID:         in.UserID,
		AgentID:        agent.ID,
		ConversationID: conversation.ID,
		cancel:         cancel,
		taskID:         taskID,
		contextID:      contextID,
	}
	// Reserve the running slot before any writes so shutdown either rejects
	// this turn or sees and cancels it; the persistence writes themselves use
	// a non-cancelable context so a client disconnect cannot split the rows.
	if !s.register(rt) {
		abortErr := apperr.Conflict("服务正在关闭，请稍后重试")
		s.abortBegin(cancel, span, abortErr)
		return nil, abortErr
	}
	writeCtx, cancelWrites := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelWrites()
	userMsg := domain.Message{
		ID:             domain.NewID("msg"),
		ConversationID: conversation.ID,
		Role:           "user",
		Content:        in.Text,
		PartsJSON:      userMessagePartsJSON(in.Attachments),
		TraceID:        traceID,
		CreatedAt:      now,
	}
	if err := s.repo.insertMessage(writeCtx, userMsg); err != nil {
		s.unregister(turnID)
		s.abortBegin(cancel, span, err)
		return nil, apperr.Internal(err)
	}
	if s.attachments != nil && len(in.Attachments) > 0 {
		ids := make([]string, 0, len(in.Attachments))
		for _, att := range in.Attachments {
			if id := strings.TrimSpace(att.ID); id != "" {
				ids = append(ids, id)
			}
		}
		if err := s.attachments.AttachToMessage(writeCtx, in.UserID, ids, conversation.ID, userMsg.ID); err != nil {
			// The attachment bytes are already stored; a failed link only
			// loses the message association, so the turn proceeds.
			slog.Warn("chat: link attachments to message failed",
				"conversation_id", conversation.ID, "message_id", userMsg.ID, "error", err)
		}
	}

	record := domain.Turn{
		ID:             turnID,
		ConversationID: conversation.ID,
		UserID:         in.UserID,
		AgentID:        agent.ID,
		State:          domain.TurnRunning,
		TraceID:        traceID,
		TaskID:         taskID,
		ContextID:      contextID,
		StartedAt:      now,
	}
	if err := s.repo.insertTurn(writeCtx, record); err != nil {
		s.unregister(turnID)
		s.abortBegin(cancel, span, err)
		return nil, apperr.Internal(err)
	}
	if in.Decision != nil && in.InputRequestID != "" {
		if err := s.repo.setAnsweredTurn(writeCtx, in.InputRequestID, turnID); err != nil {
			slog.Warn("chat: link answered turn to input request",
				"turn_id", turnID, "request_id", in.InputRequestID, "error", err)
		}
	}

	st := &turnState{
		input:        in,
		conversation: conversation,
		agent:        agent,
		auth:         auth,
		request:      decisionRequest,
		turnID:       turnID,
		userMsgID:    userMsg.ID,
		traceID:      traceID,
		startedAt:    now,
		ctx:          turnCtx,
		otelCtx:      otelCtx,
		span:         span,
		cancel:       cancel,
		running:      rt,
	}
	return st, nil
}

// resolveConversation loads or prepares the conversation for a turn.
func (s *Service) resolveConversation(ctx context.Context, in *turn.Input) (*conversationRow, error) {
	if strings.TrimSpace(in.ConversationID) != "" {
		row, err := s.repo.getConversation(ctx, in.ConversationID)
		if err != nil {
			return nil, err
		}
		if row.UserID != in.UserID {
			// Lark group chats are shared by every member of the chat: the
			// conversation is owned by the first sender, but any member of the
			// same (app, chat) may continue it. The bot handler already
			// authorized membership through the event.
			sharedLark := in.Source == turn.SourceLark &&
				strings.TrimSpace(in.LarkAppID) != "" &&
				row.LarkAppID == in.LarkAppID &&
				row.LarkChatID == in.LarkChatID
			if !sharedLark {
				return nil, ErrNotFound
			}
		}
		if in.AgentID != "" && in.AgentID != row.AgentID {
			return nil, apperr.Invalid("Agent 与会话不匹配")
		}
		in.AgentID = row.AgentID
		in.ConversationID = row.ID
		return row, nil
	}

	switch in.Source {
	case turn.SourceLark:
		if strings.TrimSpace(in.LarkAppID) != "" && strings.TrimSpace(in.LarkChatID) != "" {
			row, err := s.repo.findLarkConversation(ctx, in.UserID, in.LarkAppID, in.LarkChatID, in.LarkThreadID)
			if err != nil {
				return nil, apperr.Internal(err)
			}
			if row != nil {
				if in.AgentID != "" && in.AgentID != row.AgentID {
					return nil, apperr.Invalid("Agent 与会话不匹配")
				}
				in.AgentID = row.AgentID
				in.ConversationID = row.ID
				return row, nil
			}
		}
	case turn.SourceMCP:
		if in.AgentID != "" {
			row, err := s.repo.findLatestBySource(ctx, in.UserID, in.AgentID, string(turn.SourceMCP))
			if err != nil {
				return nil, apperr.Internal(err)
			}
			if row != nil {
				if in.AgentID != "" && in.AgentID != row.AgentID {
					return nil, apperr.Invalid("Agent 与会话不匹配")
				}
				in.AgentID = row.AgentID
				in.ConversationID = row.ID
				return row, nil
			}
		}
	}

	if strings.TrimSpace(in.AgentID) == "" {
		return nil, apperr.Invalid("必须指定 Agent")
	}
	if _, err := s.agents.Get(ctx, in.AgentID); err != nil {
		return nil, err
	}
	conv, err := s.createConversation(ctx, ConversationParams{
		UserID:       in.UserID,
		AgentID:      in.AgentID,
		Source:       in.Source,
		LarkAppID:    in.LarkAppID,
		LarkChatID:   in.LarkChatID,
		LarkThreadID: in.LarkThreadID,
	})
	if err != nil {
		return nil, err
	}
	in.ConversationID = conv.ID
	return &conversationRow{Conversation: *conv}, nil
}

// continuation decides which A2A context/task to continue.
func (s *Service) continuation(ctx context.Context, in turn.Input) (taskID, contextID string) {
	contextID = strings.TrimSpace(in.ContextID)
	taskID = strings.TrimSpace(in.TaskID)
	if strings.TrimSpace(in.ConversationID) == "" {
		return taskID, contextID
	}
	row, err := s.repo.getConversation(ctx, in.ConversationID)
	if err != nil {
		return taskID, contextID
	}
	if contextID == "" {
		contextID = row.ContextID
	}
	if taskID == "" && row.TaskID != "" && !in.ForceNewTask {
		// Only resume a task that is waiting for input; completed tasks must
		// start a new one.
		if latest, err := s.latestTurn(ctx, in.ConversationID); err == nil && latest != nil &&
			latest.State == domain.TurnInputRequired {
			taskID = latest.TaskID
			if contextID == "" {
				contextID = latest.ContextID
			}
		}
	}
	return taskID, contextID
}

func (s *Service) latestTurn(ctx context.Context, conversationID string) (*domain.Turn, error) {
	turns, err := s.repo.listTurns(ctx, conversationID, 1)
	if err != nil || len(turns) == 0 {
		return nil, err
	}
	return &turns[0], nil
}

// Run implements turn.Runner for web, Lark and MCP entry points.
func (s *Service) Run(ctx context.Context, in turn.Input, sink turn.Sink) (turn.Result, error) {
	if sink == nil {
		sink = turn.NoopSink{}
	}
	// An empty AgentID with a conversation id is resolved from the conversation.
	if strings.TrimSpace(in.AgentID) == "" && strings.TrimSpace(in.ConversationID) == "" {
		return turn.Result{}, apperr.Invalid("必须指定 Agent")
	}
	st, err := s.begin(ctx, in)
	if err != nil {
		return turn.Result{}, err
	}
	if started, ok := turn.ResolveTurnStartSink(sink); ok {
		started.TurnStarted(st.turnID, st.conversation.ID)
	}
	return s.execute(st, sink)
}

// execute performs the A2A call and persists the result.
func (s *Service) execute(st *turnState, sink turn.Sink) (res turn.Result, err error) {
	defer s.unregister(st.turnID)
	defer st.cancel()
	// The turn span closes after the result is known so the final
	// task/context/usage attributes are attached.
	defer func() { s.endTurnSpan(st, res, err) }()

	// A turn follows the upstream agent until it completes, fails, or the
	// user/caller cancels the context. There is no hub-side turn timeout.
	execCtx := st.otelCtx

	if s.a2a == nil {
		return s.fail(st, sink, apperr.Internal(fmt.Errorf("A2A 客户端未初始化")))
	}
	caller, err := s.a2a.Acquire(execCtx, a2a.Target{
		AgentID:      st.agent.ID,
		URL:          st.agent.URL,
		CardJSON:     st.agent.CardJSON,
		InterfaceURL: st.agent.PinnedInterfaceURL(),
		Auth:         st.auth,
	})
	if err != nil {
		return s.fail(st, sink, err)
	}
	defer caller.Close()

	meta := a2a.CallMeta{
		UserID:      st.input.UserID,
		AgentID:     st.agent.ID,
		TurnID:      st.turnID,
		TraceID:     st.traceID,
		Traceparent: a2a.TraceparentFromContext(execCtx),
		Auth:        st.auth,
		HITL:        st.input.Source.Interactive(),
	}
	var msg *sdka2a.Message
	if st.input.Decision != nil && st.request != nil {
		msg, err = a2a.NewDecisionMessage(st.input.Text, st.request, st.input.Decision, meta)
		if err != nil {
			return s.fail(st, sink, apperr.Invalid(err.Error()))
		}
	} else {
		attachments := s.buildA2AAttachments(execCtx, st.input.UserID, st.input.Attachments)
		msg = a2a.NewUserMessageWithAttachments(st.input.Text, st.running.contextID, st.running.taskID, meta, attachments)
	}
	tracked := instrumentSink(sink, s.tracer, st.input.UserID, st.agent.ID, st.running.setTask)
	usageSink := newCumulativeUsageSink(tracked)

	sendCtx, sendSpan := s.tracer.Start(execCtx, SpanA2ASend, trace.WithSpanKind(trace.SpanKindClient))
	sendSpan.SetAttributes(
		attribute.String(telemetry.AttrAgentURL, st.agent.URL),
		attribute.String(telemetry.AttrA2ATransport, caller.Transport()),
	)
	res, runErr := caller.SendTurn(sendCtx, msg, meta, usageSink)
	sendSpan.SetAttributes(
		attribute.String(telemetry.AttrA2ATaskID, res.TaskID),
		attribute.String(telemetry.AttrA2AContextID, res.ContextID),
	)
	if runErr != nil {
		sendSpan.RecordError(runErr)
		sendSpan.SetStatus(codes.Error, runErr.Error())
	} else {
		sendSpan.SetStatus(codes.Ok, "")
	}
	sendSpan.End()

	res.ConversationID = st.conversation.ID
	if res.TaskID == "" {
		res.TaskID = st.running.task()
	}
	if res.ContextID == "" {
		res.ContextID = st.running.contextID
	}
	if res.TraceID == "" {
		res.TraceID = st.traceID
	}
	if res.State == "" {
		res.State = turn.StateFailed
	}
	if res.StartedAt.IsZero() {
		res.StartedAt = st.startedAt
	}
	if res.FinishedAt.IsZero() {
		res.FinishedAt = s.now()
	}

	// Tell the upstream agent to cancel when this hub turn stops locally
	// (user cancel, caller deadline, or client disconnect). Otherwise the task
	// keeps running and occupies the A2A context for the next message.
	if res.TaskID != "" && res.State != turn.StateCompleted &&
		(res.State == turn.StateCanceled || st.ctx.Err() != nil) {
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(st.ctx), 3*time.Second)
		_ = caller.CancelTask(cancelCtx, res.TaskID)
		cancel()
	}

	wasCumulative := res.Usage.Cumulative
	s.persist(st, &res, runErr)
	if wasCumulative && res.Usage.Source == domain.UsageSourceReported {
		// The agent's cumulative report was suppressed; publish the normalized
		// turn value so live sinks (web SSE, Lark card) see the same number as
		// the stored message and the done frame.
		_ = sink.Usage(context.WithoutCancel(st.ctx), res.Usage)
	}
	if runErr != nil {
		return res, asUpstream(runErr)
	}
	return res, nil
}

// abandon closes a turn whose client vanished before execution started.
func (s *Service) abandon(st *turnState) {
	s.unregister(st.turnID)
	st.cancel()
	now := s.now()
	res := turn.Result{
		ConversationID: st.conversation.ID,
		State:          turn.StateCanceled,
		TraceID:        st.traceID,
		StartedAt:      st.startedAt,
		FinishedAt:     now,
		Usage:          turn.Usage{Source: domain.UsageSourceUnknown},
	}
	s.persist(st, &res, nil)
	s.endTurnSpan(st, res, nil)
}

// fail records a turn that could not even reach the agent.
func (s *Service) fail(st *turnState, sink turn.Sink, err error) (turn.Result, error) {
	now := s.now()
	res := turn.Result{
		ConversationID: st.conversation.ID,
		TaskID:         st.running.task(),
		ContextID:      st.running.contextID,
		State:          turn.StateFailed,
		TraceID:        st.traceID,
		StartedAt:      st.startedAt,
		FinishedAt:     now,
		Usage:          turn.Usage{Source: domain.UsageSourceUnknown},
	}
	_ = sink.Status(context.WithoutCancel(st.ctx), turn.StateFailed, err.Error())
	s.persist(st, &res, err)
	return res, asUpstream(err)
}

// persist stores the assistant message, closes the turn row, updates the
// conversation and records usage/tool calls.
func (s *Service) persist(st *turnState, res *turn.Result, runErr error) {
	ctx := context.WithoutCancel(st.ctx)
	now := s.now()
	s.normalizeCumulativeUsage(ctx, st, res)

	errorCode, errorMessage := "", ""
	if runErr != nil || res.State == turn.StateFailed {
		code, message := failureDetails(runErr, res.State)
		errorCode = fmt.Sprintf("%d", code)
		errorMessage = message
	}

	assistant := domain.Message{
		ID:             domain.NewID("msg"),
		ConversationID: st.conversation.ID,
		Role:           "assistant",
		Content:        res.Text,
		PartsJSON:      "[]",
		A2ATaskID:      res.TaskID,
		TraceID:        traceIDOf(*res, st.traceID),
		UsageJSON:      marshalUsage(res.Usage),
		ToolsJSON:      marshalTools(res.Tools),
		ErrorCode:      errorCode,
		ErrorMessage:   errorMessage,
		CreatedAt:      now,
	}
	_ = s.repo.insertMessage(ctx, assistant)
	res.MessageID = assistant.ID

	ended := now
	turnRecord := domain.Turn{
		ID:             st.turnID,
		ConversationID: st.conversation.ID,
		UserID:         st.input.UserID,
		AgentID:        st.agent.ID,
		State:          turnStateToDB(res.State),
		TraceID:        traceIDOf(*res, st.traceID),
		TaskID:         res.TaskID,
		ContextID:      res.ContextID,
		StartedAt:      st.startedAt,
		EndedAt:        &ended,
	}
	_ = s.repo.finishTurn(ctx, turnRecord)

	// Persist the structured pause request so the Web page and a Lark card can
	// still answer it after a restart. A failure degrades to the legacy text
	// pause (no button), never to a half-wired record.
	if res.State == turn.StateInputRequired && res.Pending != nil {
		if res.TaskID == "" || res.ContextID == "" {
			res.Pending.TaskID = res.TaskID
			res.Pending.ContextID = res.ContextID
		}
		req := *res.Pending
		req.RecordID = ""
		req.TaskID = res.TaskID
		if req.ContextID == "" {
			req.ContextID = res.ContextID
		}
		rec := turn.InputRecord{
			ID:             domain.NewID("ir"),
			TurnID:         st.turnID,
			ConversationID: st.conversation.ID,
			UserID:         st.input.UserID,
			AgentID:        st.agent.ID,
			TaskID:         res.TaskID,
			ContextID:      res.ContextID,
			Request:        req,
			Status:         turn.InputStatusOpen,
			LarkAppID:      st.conversation.LarkAppID,
			LarkChatID:     st.conversation.LarkChatID,
			LarkThreadID:   st.conversation.LarkThreadID,
			CreatedAt:      now,
		}
		if err := s.repo.createInputRequest(ctx, rec); err != nil {
			slog.Warn("chat: persist input request failed, falling back to text pause",
				"turn_id", st.turnID, "conversation_id", st.conversation.ID, "error", err)
			res.Pending = nil
		} else {
			res.Pending.RecordID = rec.ID
		}
	}

	conv := st.conversation
	if strings.TrimSpace(res.ContextID) != "" {
		conv.ContextID = res.ContextID
	}
	// Only an interrupted task is resumable. Persisting a completed task id
	// would make the next turn send it as a continuation.
	if res.State == turn.StateInputRequired && strings.TrimSpace(res.TaskID) != "" {
		conv.TaskID = res.TaskID
	} else {
		conv.TaskID = ""
	}
	if conv.Title == "" || conv.Title == DefaultTitle {
		if title := titleFromText(st.input.Text); title != "" {
			conv.Title = title
		}
	}
	conv.UpdatedAt = now
	_ = s.repo.updateConversation(ctx, conv.Conversation)

	s.recordUsage(ctx, st, *res)
}

// normalizeCumulativeUsage converts a task-lifetime report into this turn's
// delta before the assistant message, usage row and OTLP export read it. A
// failed lookup degrades the turn to unknown rather than risking a double count
// on the next resume.
func (s *Service) normalizeCumulativeUsage(ctx context.Context, st *turnState, res *turn.Result) {
	if s.db == nil || st.agent == nil || !res.Usage.Cumulative || res.Usage.Source != domain.UsageSourceReported {
		return
	}
	prior, err := db.TaskUsagePrior(ctx, s.db, st.agent.ID, res.TaskID, st.turnID)
	if err != nil {
		slog.Warn("normalize cumulative usage",
			"turn_id", st.turnID, "task_id", res.TaskID, "error", err)
		// Storing the raw task-lifetime total would inflate this turn and make
		// the next resume subtract it again. Degrade to unknown instead.
		res.Usage = turn.Usage{Source: domain.UsageSourceUnknown}
		return
	}
	res.Usage.InputTokens = subtractTokens(res.Usage.InputTokens, prior.InputTokens)
	res.Usage.OutputTokens = subtractTokens(res.Usage.OutputTokens, prior.OutputTokens)
	res.Usage.TotalTokens = subtractTokens(res.Usage.TotalTokens, prior.TotalTokens)
	res.Usage.Cumulative = false
}

// subtractTokens converts a cumulative counter into this turn's delta. A
// counter that shrank or did not move contributes zero rather than a negative.
func subtractTokens(current int, prior int64) int {
	if prior <= 0 {
		return current
	}
	if int64(current) <= prior {
		return 0
	}
	return current - int(prior)
}

func (s *Service) recordUsage(ctx context.Context, st *turnState, res turn.Result) {
	if s.usage == nil {
		return
	}
	usageSource := res.Usage.Source
	if usageSource == "" {
		usageSource = domain.UsageSourceUnknown
	}
	toolsJSON := marshalTools(res.Tools)
	_ = s.usage.RecordTurn(ctx, usage.TurnUsage{
		UserID:         st.input.UserID,
		AgentID:        st.agent.ID,
		ConversationID: st.conversation.ID,
		TurnID:         st.turnID,
		Source:         string(st.input.Source),
		InputTokens:    res.Usage.InputTokens,
		OutputTokens:   res.Usage.OutputTokens,
		TotalTokens:    res.Usage.TotalTokens,
		UsageSource:    usageSource,
		ToolsJSON:      toolsJSON,
		TraceID:        traceIDOf(res, st.traceID),
	})
	now := s.now()
	for _, tool := range res.Tools {
		source := tool.Source
		if source == "" {
			source = domain.SourceAgent
		}
		status := tool.Status
		if status == "" {
			status = "ok"
		}
		_ = s.usage.RecordTool(ctx, domain.ToolCall{
			ID:             domain.NewID("tc"),
			UserID:         st.input.UserID,
			AgentID:        st.agent.ID,
			ConversationID: st.conversation.ID,
			TurnID:         st.turnID,
			Source:         source,
			ToolName:       tool.Name,
			Status:         status,
			DurationMS:     tool.DurationMS,
			TraceID:        traceIDOf(res, st.traceID),
			CreatedAt:      now,
		})
	}
}

func (s *Service) register(rt *runningTurn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shuttingDown {
		return false
	}
	s.running[rt.TurnID] = rt
	return true
}

func (s *Service) unregister(turnID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.running, turnID)
}

func (s *Service) lookup(turnID string) (*runningTurn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.running[turnID]
	return rt, ok
}

// RunningTurns lists the turn ids currently executing in this process.
func (s *Service) RunningTurns() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.running))
	for id := range s.running {
		out = append(out, id)
	}
	return out
}

// Shutdown rejects new turns, cancels every in-process turn, and waits until
// they have finished persisting and canceling their upstream A2A tasks.
// Graceful shutdown calls it so no upstream task outlives the hub process.
func (s *Service) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.shuttingDown = true
	s.mu.Unlock()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		s.mu.Lock()
		for _, rt := range s.running {
			if rt.cancel != nil {
				rt.cancel()
			}
		}
		remaining := len(s.running)
		s.mu.Unlock()
		if remaining == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// CancelTurn cancels a running turn owned by userID. It is idempotent: a turn
// that already finished reports canceled=false instead of an error, so a
// cancel racing the end of the answer does not surface as a failure.
func (s *Service) CancelTurn(ctx context.Context, userID, turnID string) (bool, error) {
	if strings.TrimSpace(turnID) == "" {
		return false, ErrNotFound
	}
	if rt, ok := s.lookup(turnID); ok {
		if rt.UserID != userID {
			return false, ErrNotFound
		}
		rt.cancel()
		return true, nil
	}
	record, err := s.repo.getTurn(ctx, turnID)
	if err != nil {
		return false, err
	}
	if record.UserID != userID {
		return false, ErrNotFound
	}
	if record.State != domain.TurnRunning {
		return false, nil
	}
	return false, apperr.Conflict("该回合不在当前实例运行，无法取消")
}

// TaskOwnedBy verifies that a task belongs to the user before an MCP caller
// can read or cancel it. Task ids are agent-scoped, but a leaked id must not
// let another token act on it.
func (s *Service) TaskOwnedBy(ctx context.Context, userID, agentID, taskID string) error {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(agentID) == "" || strings.TrimSpace(taskID) == "" {
		return ErrNotFound
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM turns
		WHERE user_id = ? AND agent_id = ? AND task_id = ? AND task_id <> '' LIMIT 1`,
		userID, agentID, taskID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// GetAgentTaskForUser is the MCP-facing task read with an ownership check.
func (s *Service) GetAgentTaskForUser(ctx context.Context, userID, agentID, taskID string) (*sdka2a.Task, error) {
	if err := s.TaskOwnedBy(ctx, userID, agentID, taskID); err != nil {
		return nil, err
	}
	return s.GetAgentTask(ctx, agentID, taskID)
}

// CancelAgentTaskForUser is the MCP-facing task cancel with an ownership check.
func (s *Service) CancelAgentTaskForUser(ctx context.Context, userID, agentID, taskID string) (*sdka2a.Task, error) {
	if err := s.TaskOwnedBy(ctx, userID, agentID, taskID); err != nil {
		return nil, err
	}
	return s.CancelAgentTask(ctx, agentID, taskID)
}

const agentTaskRPCTimeout = 30 * time.Second

// GetAgentTask fetches an upstream A2A task (used by the MCP gateway).
func (s *Service) GetAgentTask(ctx context.Context, agentID, taskID string) (*sdka2a.Task, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTaskRPCTimeout)
	defer cancel()
	agent, auth, err := s.agentForCall(ctx, agentID)
	if err != nil {
		return nil, err
	}
	caller, err := s.a2a.Acquire(ctx, a2a.Target{
		AgentID: agent.ID, URL: agent.URL, CardJSON: agent.CardJSON,
		InterfaceURL: agent.PinnedInterfaceURL(), Auth: auth,
	})
	if err != nil {
		return nil, asUpstream(err)
	}
	defer caller.Close()
	task, err := caller.GetTask(ctx, taskID)
	if err != nil {
		return nil, asUpstream(err)
	}
	return task, nil
}

// CancelAgentTask cancels an upstream A2A task and returns its resulting state
// (used by the MCP gateway).
func (s *Service) CancelAgentTask(ctx context.Context, agentID, taskID string) (*sdka2a.Task, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTaskRPCTimeout)
	defer cancel()
	agent, auth, err := s.agentForCall(ctx, agentID)
	if err != nil {
		return nil, err
	}
	caller, err := s.a2a.Acquire(ctx, a2a.Target{
		AgentID: agent.ID, URL: agent.URL, CardJSON: agent.CardJSON,
		InterfaceURL: agent.PinnedInterfaceURL(), Auth: auth,
	})
	if err != nil {
		return nil, asUpstream(err)
	}
	defer caller.Close()
	if err := caller.CancelTask(ctx, taskID); err != nil {
		return nil, asUpstream(err)
	}
	task, err := caller.GetTask(ctx, taskID)
	if err != nil {
		return nil, asUpstream(err)
	}
	return task, nil
}

func (s *Service) agentForCall(ctx context.Context, agentID string) (*domain.Agent, a2a.Auth, error) {
	agent, err := s.agents.Get(ctx, agentID)
	if err != nil {
		return nil, a2a.Auth{}, err
	}
	auth, err := s.agents.Auth(ctx, agent)
	if err != nil {
		return nil, a2a.Auth{}, err
	}
	return agent, auth, nil
}

// instrumentSink builds the production sink decoration chain: turn
// instrumentation for tool spans, then task tracking. Optional sink extensions
// resolve through the wrappers via Unwrap.
func instrumentSink(sink turn.Sink, tracer trace.Tracer, userID, agentID string, onTask func(taskID, contextID string)) turn.Sink {
	instrumented := &instrumentedSink{Sink: sink, tracer: tracer, userID: userID, agentID: agentID}
	return &trackingSink{Sink: instrumented, onTask: onTask}
}

// cumulativeUsageSink drops task-lifetime usage reports from the streaming
// path. The chat service converts them to a per-turn delta after the turn and
// emits that value, so a live badge never shows the whole task as one turn.
// It forwards task tracking and unwraps for optional sink extensions.
type cumulativeUsageSink struct {
	turn.Sink
	tracker a2a.TaskTracker
}

func newCumulativeUsageSink(sink turn.Sink) *cumulativeUsageSink {
	out := &cumulativeUsageSink{Sink: sink}
	if tracker, ok := sink.(a2a.TaskTracker); ok {
		out.tracker = tracker
	}
	return out
}

func (s *cumulativeUsageSink) Unwrap() turn.Sink { return s.Sink }

func (s *cumulativeUsageSink) OnTaskInfo(ctx context.Context, taskID, contextID string) {
	if s.tracker != nil {
		s.tracker.OnTaskInfo(ctx, taskID, contextID)
	}
}

func (s *cumulativeUsageSink) Usage(ctx context.Context, u turn.Usage) error {
	if u.Cumulative {
		return nil
	}
	return s.Sink.Usage(ctx, u)
}

// trackingSink forwards events and reports task ids as they appear.
type trackingSink struct {
	turn.Sink
	onTask func(taskID, contextID string)
}

// Unwrap exposes the wrapped sink so optional extensions (turn.ThoughtSink)
// resolve through the instrumentation chain.
func (t *trackingSink) Unwrap() turn.Sink { return t.Sink }

func (t *trackingSink) OnTaskInfo(ctx context.Context, taskID, contextID string) {
	if t.onTask != nil {
		t.onTask(taskID, contextID)
	}
}

func turnStateToDB(state turn.State) string {
	switch state {
	case turn.StateCompleted:
		return domain.TurnCompleted
	case turn.StateCanceled:
		return domain.TurnCanceled
	case turn.StateInputRequired:
		return domain.TurnInputRequired
	default:
		return domain.TurnFailed
	}
}

// newTraceID normalizes the caller trace id, generating one when the entry
// point runs outside an HTTP request (Lark worker, MCP call, tests).
func newTraceID(raw string) string {
	raw = strings.ReplaceAll(strings.TrimSpace(raw), "-", "")
	if raw != "" {
		return raw
	}
	return domain.NewID("trace")
}

func traceIDOf(res turn.Result, fallback string) string {
	if strings.TrimSpace(res.TraceID) != "" {
		return res.TraceID
	}
	return fallback
}

func asUpstream(err error) error {
	if err == nil {
		return nil
	}
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae
	}
	return apperr.Upstream(err)
}

const maxErrorMessageRunes = 600

// failureDetails returns the public error code and readable reason stored on
// a failed assistant message and sent in the SSE error frame. Upstream errors
// keep their underlying diagnostic so a reloaded conversation can explain why
// the turn failed.
func failureDetails(err error, state turn.State) (int, string) {
	if err == nil {
		if state != turn.StateFailed {
			return 0, ""
		}
		return int(apperr.CodeInternal), "Agent 执行失败"
	}
	public := apperr.From(asUpstream(err))
	message := strings.TrimSpace(public.Message)
	// Only task failures carry a user-facing detail from the agent. Transport,
	// DNS, card and internal errors keep their generic message so hostnames,
	// IPs and raw response bodies do not leak into chat history.
	if public.Code == apperr.CodeUpstream && public.Err != nil && errors.Is(err, a2a.ErrTaskFailed) {
		detail := strings.TrimSpace(public.Err.Error())
		if detail != "" && detail != message {
			if message != "" {
				message += "：" + detail
			} else {
				message = detail
			}
		}
	}
	if message == "" {
		message = "Agent 执行失败"
	}
	return int(public.Code), truncateErrorMessage(message)
}

func truncateErrorMessage(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	runes := []rune(message)
	if len(runes) <= maxErrorMessageRunes {
		return message
	}
	return string(runes[:maxErrorMessageRunes]) + "…"
}

// abortBegin ends a turn span whose turn could not be started.
func (s *Service) abortBegin(cancel context.CancelFunc, span trace.Span, err error) {
	cancel()
	if span == nil {
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
	span.End()
}

// endTurnSpan closes the chat.turn span with the final attributes and records
// the per-turn metrics. It is called exactly once per turn.
func (s *Service) endTurnSpan(st *turnState, res turn.Result, err error) {
	if st == nil {
		return
	}
	ctx := context.WithoutCancel(st.ctx)
	if st.span != nil {
		attrs := []attribute.KeyValue{
			attribute.String(telemetry.AttrA2ATaskID, res.TaskID),
			attribute.String(telemetry.AttrA2AContextID, res.ContextID),
			attribute.String("turn.id", st.turnID),
			attribute.String("turn.state", string(res.State)),
			attribute.String("trace_id", traceIDOf(res, st.traceID)),
		}
		attrs = append(attrs, telemetry.UsageAttrs(res.Usage.InputTokens, res.Usage.OutputTokens, res.Usage.TotalTokens, res.Usage.Source)...)
		if names := toolNames(res.Tools); names != "" {
			attrs = append(attrs, attribute.String("tool.names", names))
		}
		st.span.SetAttributes(attrs...)
		switch {
		case err != nil:
			st.span.RecordError(err)
			st.span.SetStatus(codes.Error, err.Error())
		case res.State == turn.StateFailed || res.State == turn.StateCanceled:
			st.span.SetStatus(codes.Error, string(res.State))
		default:
			st.span.SetStatus(codes.Ok, "")
		}
		st.span.End()
	}

	if s.metrics == nil || st.agent == nil {
		return
	}
	duration := s.now().Sub(st.startedAt)
	if st.startedAt.IsZero() {
		duration = 0
	}
	source := string(st.input.Source)
	status := turnStateToDB(res.State)
	s.metrics.ChatTurn(ctx, st.agent.ID, source, status, st.input.UserID, duration)
	if res.Usage.Source == domain.UsageSourceReported {
		s.metrics.Tokens(ctx, st.agent.ID, st.input.UserID,
			res.Usage.InputTokens, res.Usage.OutputTokens, res.Usage.TotalTokens)
	}
}

func toolNames(tools []turn.ToolCall) string {
	seen := make(map[string]struct{}, len(tools))
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool.Name == "" {
			continue
		}
		if _, ok := seen[tool.Name]; ok {
			continue
		}
		seen[tool.Name] = struct{}{}
		names = append(names, tool.Name)
	}
	return strings.Join(names, ",")
}

// instrumentedSink emits a short child span per agent-reported tool call so
// "which tools were used" is visible per turn in Tempo.
type instrumentedSink struct {
	turn.Sink
	tracer  trace.Tracer
	userID  string
	agentID string
}

// Unwrap exposes the wrapped sink so optional extensions (turn.ThoughtSink)
// resolve through the instrumentation chain.
func (s *instrumentedSink) Unwrap() turn.Sink { return s.Sink }

func (s *instrumentedSink) Tool(ctx context.Context, tool turn.ToolCall) error {
	if s.tracer != nil {
		_, span := s.tracer.Start(ctx, SpanAgentTool)
		source := tool.Source
		if source == "" {
			source = domain.SourceAgent
		}
		status := tool.Status
		if status == "" {
			status = "ok"
		}
		span.SetAttributes(telemetry.ToolAttrs(tool.Name, source, status)...)
		span.SetAttributes(
			telemetry.AttrUser(s.userID),
			telemetry.AttrAgent(s.agentID),
			attribute.Int("tool.duration_ms", tool.DurationMS),
		)
		if status == "error" {
			span.SetStatus(codes.Error, "工具调用失败")
		} else {
			span.SetStatus(codes.Ok, "")
		}
		span.End()
	}
	return s.Sink.Tool(ctx, tool)
}
