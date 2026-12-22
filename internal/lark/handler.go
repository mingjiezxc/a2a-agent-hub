package lark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/attachments"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// finalizeTimeout bounds card finalization after a canceled or timed-out turn.
const finalizeTimeout = 20 * time.Second

// HandlerOptions wires the message flow dependencies.
type HandlerOptions struct {
	// Users provisions hub users from Lark senders.
	Users UserProvider
	// Agents resolves agent routing.
	Agents AgentProvider
	// Access enforces per-agent user ACLs (nil keeps the pre-ACL behavior).
	Access AgentAccess
	// Profiles resolves sender names from the contact directory (optional; the
	// default uses the app client and skips when no client is attached).
	Profiles ProfileResolver
	// Conversations owns chat bindings and conversations.
	Conversations ConversationStore
	// Events de-duplicates redelivered events.
	Events EventStore
	// Runner executes the turn.
	Runner turn.Runner
	// Inputs persists and claims structured HITL pauses (optional).
	Inputs InputService
	// Audit records lark.bot.message / lark.card.error.
	Audit audit.Recorder
	// Logger is used for diagnostics (default: slog.Default()).
	Logger *slog.Logger
	// BaseURL is the web console root used in "在网页中查看" links.
	BaseURL string
	// EventTTL bounds de-duplication keys (default: db.DefaultLarkEventTTL).
	EventTTL time.Duration
	// Throttle builds the per-reply card throttle (default: 300ms, 10 QPS).
	Throttle func() *Throttle
	// ActivityAnimationInterval animates the running activity header when > 0
	// (zero disables it; the service enables the production default).
	ActivityAnimationInterval time.Duration
	// OnCardError observes degraded card rendering.
	OnCardError func(app domain.LarkApp, op string, err error)
	// Attachments saves inbound message attachments (optional; nil means
	// attachment storage is disabled and attachment messages are rejected).
	Attachments AttachmentSaver
	// Resources downloads message resources (optional; nil uses the default
	// streaming downloader).
	Resources ResourceDownloader
}

// runningTurn identifies one in-flight turn. Multiple turns of the same chat
// can wait on the chat queue at once, so the handler keeps every token and
// /cancel cancels them all.
type runningTurn struct {
	cancel context.CancelFunc
	token  uint64
}

// Handler implements MessageHandler: filters, de-duplicates, resolves the user,
// agent and conversation, runs the turn and streams it into a card.
type Handler struct {
	opts HandlerOptions

	mu      sync.Mutex
	running map[string]map[uint64]runningTurn
	nextTok uint64

	// profileTried records the sender identities already looked up in the
	// contact directory so a name is resolved at most once per process.
	profileTried sync.Map
}

// NewHandler validates dependencies and builds a handler.
func NewHandler(opts HandlerOptions) (*Handler, error) {
	if opts.Users == nil {
		return nil, fmt.Errorf("%w: user provider", ErrNotConfigured)
	}
	if opts.Agents == nil {
		return nil, fmt.Errorf("%w: agent provider", ErrNotConfigured)
	}
	if opts.Runner == nil {
		return nil, fmt.Errorf("%w: turn runner", ErrNotConfigured)
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Audit == nil {
		opts.Audit = audit.Noop{}
	}
	if opts.EventTTL <= 0 {
		opts.EventTTL = db.DefaultLarkEventTTL
	}
	if opts.Throttle == nil {
		opts.Throttle = func() *Throttle {
			return NewThrottle(DefaultThrottleInterval, DefaultThrottlePerSecond)
		}
	}
	if opts.Profiles == nil {
		opts.Profiles = defaultProfileResolver{}
	}
	if opts.Resources == nil {
		opts.Resources = newDefaultResourceDownloader()
	}
	return &Handler{opts: opts, running: make(map[string]map[uint64]runningTurn)}, nil
}

// Options exposes the resolved options (diagnostics/tests).
func (h *Handler) Options() HandlerOptions { return h.opts }

// Running reports how many turns are in flight (diagnostics/tests).
func (h *Handler) Running() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	total := 0
	for _, turns := range h.running {
		total += len(turns)
	}
	return total
}

// HandleMessage processes one inbound message. Filtered messages return nil.
func (h *Handler) HandleMessage(ctx context.Context, rt *AppRuntime, msg InboundMessage) error {
	if rt == nil {
		return fmt.Errorf("lark: nil app runtime")
	}
	log := h.opts.Logger
	if !ShouldHandle(msg, rt.App.BotOpenID) {
		log.Debug("lark message ignored",
			"chat_type", msg.ChatType, "message_type", msg.MessageType,
			"sender_type", msg.SenderType, "app", rt.App.AppID)
		return nil
	}
	if h.duplicate(ctx, rt.App.ID, msg) {
		log.Debug("lark duplicate message ignored", "message_id", msg.MessageID)
		return nil
	}

	text := StripMentions(msg.Text, msg.Mentions)
	user, err := h.opts.Users.UpsertBotUser(ctx, msg.SenderOpenID, msg.SenderUnionID, msg.SenderUserID, "")
	if err != nil {
		_ = h.reply(ctx, rt, msg, "抱歉，暂时无法识别你的账号，请稍后重试。")
		return fmt.Errorf("lark: upsert bot user: %w", err)
	}
	user = h.refreshUserName(ctx, rt, msg, user)

	switch cmd := ParseCommand(text); cmd.Kind {
	case CommandHelp:
		return h.reply(ctx, rt, msg, helpText)
	case CommandWhoAmI:
		return h.reply(ctx, rt, msg, whoamiText(user))
	case CommandAgents:
		return h.handleAgents(ctx, rt, msg, user)
	case CommandAgent:
		return h.handleAgent(ctx, rt, msg, user, cmd.Arg)
	case CommandSessions:
		return h.handleSessions(ctx, rt, msg, user)
	case CommandSession:
		return h.handleSession(ctx, rt, msg, user, cmd.Arg)
	case CommandNew:
		return h.handleNew(ctx, rt, msg)
	case CommandCancel:
		return h.handleCancel(ctx, rt, msg, user)
	case CommandUnknown:
		return h.reply(ctx, rt, msg, fmt.Sprintf("未知命令：/%s\n\n%s", cmd.Arg, helpText))
	}

	return h.runTurn(ctx, rt, msg, user, text)
}

func (h *Handler) duplicate(ctx context.Context, appRecordID string, msg InboundMessage) bool {
	if h.opts.Events == nil {
		return false
	}
	if msg.MessageID != "" {
		fresh, err := h.opts.Events.Mark(ctx, "mid:"+msg.MessageID, appRecordID, msg.EventType, h.opts.EventTTL)
		if err != nil {
			h.opts.Logger.Warn("lark dedupe mark failed", "err", err)
		} else if !fresh {
			return true
		}
	}
	if msg.EventID != "" {
		fresh, err := h.opts.Events.Mark(ctx, msg.EventID, appRecordID, msg.EventType, h.opts.EventTTL)
		if err != nil {
			h.opts.Logger.Warn("lark dedupe mark failed", "err", err)
		} else if !fresh {
			return true
		}
	}
	return false
}

// replyTarget returns the message id to reply to. Group chats reply in place so
// the answer stays next to the question; direct chats send a new message.
func replyTarget(msg InboundMessage) string {
	if IsGroup(msg) {
		return msg.MessageID
	}
	return ""
}

// reply sends a static Markdown reply as an interactive card so Feishu renders
// formatting. Card creation failures degrade to plain text so the user still
// gets the answer when cardkit:card:write is missing.
func (h *Handler) reply(ctx context.Context, rt *AppRuntime, msg InboundMessage, text string) error {
	if rt.Cards == nil {
		return nil
	}
	if err := h.replyCard(ctx, rt, msg, text); err != nil {
		h.opts.Logger.Warn("lark command card failed, falling back to text", "chat_id", msg.ChatID, "err", err)
		h.recordCardError(ctx, rt, msg, "command.reply", err)
	} else {
		return nil
	}
	if _, err := rt.Cards.SendText(ctx, msg.ChatID, replyTarget(msg), msg.ThreadID, text); err != nil {
		h.opts.Logger.Warn("lark reply failed", "chat_id", msg.ChatID, "err", err)
		return err
	}
	return nil
}

// replyCard creates and sends a non-streaming card carrying the reply Markdown.
func (h *Handler) replyCard(ctx context.Context, rt *AppRuntime, msg InboundMessage, text string) error {
	cardJSON, err := BuildCard(CardSpec{
		Title:   commandCardTitle(rt.App),
		Summary: summaryLine(text),
		Answer:  text,
	})
	if err != nil {
		return err
	}
	return h.sendCard(ctx, rt, msg, cardJSON)
}

// sendCard creates and sends an already-built card JSON document.
func (h *Handler) sendCard(ctx context.Context, rt *AppRuntime, msg InboundMessage, cardJSON string) error {
	cardID, err := rt.Cards.CreateCard(ctx, cardJSON)
	if err != nil {
		return err
	}
	_, err = rt.Cards.SendCard(ctx, msg.ChatID, replyTarget(msg), msg.ThreadID, cardID)
	return err
}

// recordCardError audits a degraded reply without changing the reply outcome.
func (h *Handler) recordCardError(ctx context.Context, rt *AppRuntime, msg InboundMessage, op string, cardErr error) {
	if h.opts.Audit == nil {
		return
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = h.opts.Audit.Record(auditCtx, audit.Event{
		ActorType:  "system",
		Action:     audit.ActionLarkCardError,
		TargetType: "lark_app",
		TargetID:   rt.App.ID,
		Outcome:    domain.AuditOutcomeFailure,
		Reason:     truncateReason(cardErr.Error()),
		DetailJSON: mustJSON(map[string]string{"op": op, "chat_id": msg.ChatID, "message_id": msg.MessageID}),
	})
}

// commandCardTitle prefers the live bot name so command cards match the bot in
// the chat header.
func commandCardTitle(app domain.LarkApp) string {
	for _, candidate := range []string{app.BotName, app.Name} {
		if name := strings.TrimSpace(candidate); name != "" {
			return name
		}
	}
	return "A2A Agent Hub"
}

// summaryLine builds the chat-list preview from the first meaningful line.
func summaryLine(text string) string {
	line := strings.TrimSpace(strings.SplitN(strings.TrimSpace(text), "\n", 2)[0])
	line = strings.TrimSpace(strings.Trim(line, "*#` "))
	if r := []rune(line); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return line
}

func whoamiText(user domain.User) string {
	role := "成员"
	if user.IsAdmin() {
		role = "管理员"
	}
	name := strings.TrimSpace(user.Name)
	if name == "" {
		name = "（未命名）"
	}
	return fmt.Sprintf("**当前账号**\n姓名：%s\n角色：%s\nUnion ID：%s\nUser ID：%s\nHub 用户 ID：%s",
		name, role, orUnbound(user.LarkUnionID), orUnbound(user.LarkUserID), user.ID)
}

// orUnbound renders an optional Lark identity for the account card.
func orUnbound(id string) string {
	if id = strings.TrimSpace(id); id != "" {
		return id
	}
	return "（未绑定）"
}

func (h *Handler) handleAgents(ctx context.Context, rt *AppRuntime, msg InboundMessage, user domain.User) error {
	agents, err := h.availableAgents(ctx, rt.App, user)
	if err != nil {
		return h.reply(ctx, rt, msg, agentUnavailableText(err))
	}
	current := h.currentAgentID(ctx, rt.App, msg.ChatID, agents)
	if rt.Cards == nil {
		return nil
	}
	cardJSON, err := BuildAgentPicker(AgentPickerSpec{Agents: agents, CurrentID: current})
	if err == nil {
		if sendErr := h.sendCard(ctx, rt, msg, cardJSON); sendErr == nil {
			return nil
		} else {
			h.opts.Logger.Warn("lark agents card failed, falling back to text", "chat_id", msg.ChatID, "err", sendErr)
			h.recordCardError(ctx, rt, msg, "command.agents", sendErr)
		}
	} else {
		h.opts.Logger.Warn("lark agents card build failed, falling back to text", "err", err)
	}
	_, sendErr := rt.Cards.SendText(ctx, msg.ChatID, replyTarget(msg), msg.ThreadID, agentListText(agents, current))
	return sendErr
}

// HandleCardAction switches the chat's agent when a picker button is clicked.
func (h *Handler) HandleCardAction(ctx context.Context, rt *AppRuntime, action CardAction) (*CardActionResponse, error) {
	if rt == nil {
		return nil, fmt.Errorf("lark: nil app runtime")
	}
	if action.Action == CardActionCancelTurn {
		return h.handleCancelTurnCardAction(ctx, rt, action)
	}
	if h.isHitlCardAction(action) {
		return h.handleHitlCardAction(ctx, rt, action)
	}
	actionKind := strings.TrimSpace(action.Action)
	if actionKind == CardActionSwitchSession || actionKind == CardActionRefreshSessions {
		return h.handleSessionCardAction(ctx, rt, action, actionKind)
	}
	if actionKind != CardActionSwitchAgent && actionKind != CardActionRefreshAgents {
		return nil, fmt.Errorf("lark: unsupported card action %q", action.Action)
	}
	if actionKind == CardActionSwitchAgent && strings.TrimSpace(action.ChatID) == "" {
		return &CardActionResponse{ToastType: "error", Toast: "无法识别当前会话"}, nil
	}
	if actionKind == CardActionSwitchAgent && strings.TrimSpace(action.AgentID) == "" {
		return &CardActionResponse{ToastType: "error", Toast: "缺少 Agent 信息"}, nil
	}
	user, err := h.opts.Users.UpsertBotUser(ctx, action.OpenID, "", action.UserID, "")
	if err != nil {
		return nil, fmt.Errorf("lark: upsert card-action user: %w", err)
	}
	agents, err := h.availableAgents(ctx, rt.App, user)
	if err != nil {
		return &CardActionResponse{ToastType: "error", Toast: agentUnavailableText(err)}, nil
	}
	if actionKind == CardActionRefreshAgents {
		current := h.currentAgentID(ctx, rt.App, action.ChatID, agents)
		cardJSON, err := BuildAgentPicker(AgentPickerSpec{Agents: agents, CurrentID: current})
		if err != nil {
			return nil, fmt.Errorf("lark: rebuild agent picker: %w", err)
		}
		return &CardActionResponse{ToastType: "success", Toast: "已刷新 Agent 列表", CardJSON: cardJSON}, nil
	}
	agent, ok := findAvailableAgent(agents, action.AgentID)
	if !ok {
		return &CardActionResponse{ToastType: "error", Toast: "该 Agent 当前不可用"}, nil
	}
	if agent.ID == h.currentAgentID(ctx, rt.App, action.ChatID, agents) {
		cardJSON, err := BuildAgentPicker(AgentPickerSpec{Agents: agents, CurrentID: agent.ID})
		if err != nil {
			return nil, fmt.Errorf("lark: rebuild agent picker: %w", err)
		}
		return &CardActionResponse{ToastType: "info", Toast: "当前已是该 Agent", CardJSON: cardJSON}, nil
	}
	if h.opts.Conversations == nil {
		return nil, fmt.Errorf("lark: card actions need a conversation store")
	}
	// Build the replacement before writing the binding: a card build failure
	// must not switch the chat while leaving the old card on screen.
	cardJSON, err := BuildAgentPicker(AgentPickerSpec{Agents: agents, CurrentID: agent.ID})
	if err != nil {
		return nil, fmt.Errorf("lark: rebuild agent picker: %w", err)
	}
	if err := h.opts.Conversations.SetBindingAgent(ctx, rt.App.ID, action.ChatID, user.ID, agent.ID); err != nil {
		return nil, fmt.Errorf("lark: save card-action binding: %w", err)
	}
	return &CardActionResponse{
		ToastType: "success",
		Toast:     "已切换到 Agent：" + displayAgentName(agent),
		CardJSON:  cardJSON,
	}, nil
}

// handleSessionCardAction processes the session picker's refresh and switch
// buttons. It mirrors the agent card flow: build the replacement card before
// writing state so a card build failure never leaves a stale card on screen.
func (h *Handler) handleSessionCardAction(ctx context.Context, rt *AppRuntime, action CardAction, actionKind string) (*CardActionResponse, error) {
	if strings.TrimSpace(action.ChatID) == "" {
		return &CardActionResponse{ToastType: "error", Toast: "无法识别当前会话"}, nil
	}
	if actionKind == CardActionSwitchSession && strings.TrimSpace(action.SessionID) == "" {
		return &CardActionResponse{ToastType: "error", Toast: "缺少 Session 信息"}, nil
	}
	if h.opts.Conversations == nil {
		return nil, fmt.Errorf("lark: card actions need a conversation store")
	}
	user, err := h.opts.Users.UpsertBotUser(ctx, action.OpenID, "", action.UserID, "")
	if err != nil {
		return nil, fmt.Errorf("lark: upsert card-action user: %w", err)
	}
	agents, err := h.availableAgents(ctx, rt.App, user)
	if err != nil {
		return &CardActionResponse{ToastType: "error", Toast: agentUnavailableText(err)}, nil
	}
	agentID := h.currentAgentID(ctx, rt.App, action.ChatID, agents)
	agentName := ""
	for _, a := range agents {
		if a.ID == agentID {
			agentName = displayAgentName(a)
			break
		}
	}
	// Fetch all sessions (limit <= 0 means unlimited): the picker caps the
	// display itself, while the switch must be able to reach older ids.
	convs, err := h.opts.Conversations.ListRecentConversations(ctx, rt.App.ID, action.ChatID, agentID, 0)
	if err != nil {
		return nil, fmt.Errorf("lark: list sessions for card action: %w", err)
	}
	currentID := h.currentSessionID(ctx, rt.App, action.ChatID, agentID)

	if actionKind == CardActionRefreshSessions {
		cardJSON, err := BuildSessionPicker(SessionPickerSpec{Conversations: convs, CurrentID: currentID, AgentName: agentName})
		if err != nil {
			return nil, fmt.Errorf("lark: rebuild session picker: %w", err)
		}
		return &CardActionResponse{ToastType: "success", Toast: "已刷新会话列表", CardJSON: cardJSON}, nil
	}

	// Build the replacement before writing state, reflecting the post-switch
	// states so the returned card does not show the target as both "当前" and
	// "已归档" nor leave the previous session labelled "活跃中".
	if action.SessionID != currentID {
		for i := range convs {
			switch {
			case convs[i].ID == action.SessionID:
				convs[i].State = "active"
			case convs[i].State == "active":
				convs[i].State = "archived"
			}
		}
	}
	cardJSON, err := BuildSessionPicker(SessionPickerSpec{Conversations: convs, CurrentID: action.SessionID, AgentName: agentName})
	if err != nil {
		return nil, fmt.Errorf("lark: rebuild session picker: %w", err)
	}
	if action.SessionID == currentID {
		return &CardActionResponse{ToastType: "info", Toast: "当前已是该 Session", CardJSON: cardJSON}, nil
	}
	ok, err := h.opts.Conversations.ActivateConversationInChat(ctx, rt.App.ID, action.ChatID, agentID, action.SessionID)
	if err != nil {
		return nil, fmt.Errorf("lark: switch session: %w", err)
	}
	if !ok {
		return &CardActionResponse{ToastType: "error", Toast: "未找到该 Session"}, nil
	}
	toast := "已切换 Session"
	if target, _ := findSession(convs, action.SessionID); target != nil {
		toast += "：" + escapeCardMarkdown(oneLineTruncate(target.Title, 40))
	}
	return &CardActionResponse{ToastType: "success", Toast: toast, CardJSON: cardJSON}, nil
}

// handleSessions sends the session picker card listing the current agent's
// most recent sessions, falling back to plain text when cards are unavailable.
func (h *Handler) handleSessions(ctx context.Context, rt *AppRuntime, msg InboundMessage, user domain.User) error {
	agents, err := h.availableAgents(ctx, rt.App, user)
	if err != nil {
		return h.reply(ctx, rt, msg, agentUnavailableText(err))
	}
	if h.opts.Conversations == nil {
		return h.reply(ctx, rt, msg, "暂不支持查看会话列表。")
	}
	agentID := h.currentAgentID(ctx, rt.App, msg.ChatID, agents)
	agentName := ""
	for _, a := range agents {
		if a.ID == agentID {
			agentName = displayAgentName(a)
			break
		}
	}
	convs, err := h.opts.Conversations.ListRecentConversations(ctx, rt.App.ID, msg.ChatID, agentID, 0)
	if err != nil {
		return h.reply(ctx, rt, msg, "获取会话列表失败，请稍后重试。")
	}
	current := h.currentSessionID(ctx, rt.App, msg.ChatID, agentID)
	if rt.Cards == nil {
		return nil
	}
	cardJSON, err := BuildSessionPicker(SessionPickerSpec{Conversations: convs, CurrentID: current, AgentName: agentName})
	if err == nil {
		if sendErr := h.sendCard(ctx, rt, msg, cardJSON); sendErr == nil {
			return nil
		} else {
			h.opts.Logger.Warn("lark sessions card failed, falling back to text", "chat_id", msg.ChatID, "err", sendErr)
			h.recordCardError(ctx, rt, msg, "command.sessions", sendErr)
		}
	} else {
		h.opts.Logger.Warn("lark sessions card build failed, falling back to text", "err", err)
	}
	_, sendErr := rt.Cards.SendText(ctx, msg.ChatID, replyTarget(msg), msg.ThreadID, sessionListText(convs, current))
	return sendErr
}

// handleSession switches the current agent's active session by id or unique
// title prefix, so the next message continues that context.
func (h *Handler) handleSession(ctx context.Context, rt *AppRuntime, msg InboundMessage, user domain.User, arg string) error {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return h.reply(ctx, rt, msg, "用法：`/session <ID或标题>`。可先用 `/sessions` 查看可选项。")
	}
	agents, err := h.availableAgents(ctx, rt.App, user)
	if err != nil {
		return h.reply(ctx, rt, msg, agentUnavailableText(err))
	}
	if h.opts.Conversations == nil {
		return h.reply(ctx, rt, msg, "暂不支持切换会话。")
	}
	agentID := h.currentAgentID(ctx, rt.App, msg.ChatID, agents)
	// Unlimited fetch: /session must reach sessions older than the picker's
	// top 10, including by exact id.
	convs, err := h.opts.Conversations.ListRecentConversations(ctx, rt.App.ID, msg.ChatID, agentID, 0)
	if err != nil {
		return h.reply(ctx, rt, msg, "获取会话列表失败，请稍后重试。")
	}
	target, ambiguous := findSession(convs, arg)
	if target == nil {
		if ambiguous {
			return h.reply(ctx, rt, msg, "匹配到多条会话，请使用完整 ID 或更长的标题。")
		}
		return h.reply(ctx, rt, msg, fmt.Sprintf("未找到 Session「%s」。\n可先用 `/sessions` 查看可选项。", escapeCardMarkdown(arg)))
	}
	ok, err := h.opts.Conversations.ActivateConversationInChat(ctx, rt.App.ID, msg.ChatID, agentID, target.ID)
	if err != nil {
		return fmt.Errorf("lark: switch session: %w", err)
	}
	if !ok {
		return h.reply(ctx, rt, msg, "未找到该 Session。")
	}
	return h.reply(ctx, rt, msg, fmt.Sprintf("已切换到 Session：%s\n下一条消息将继续该会话上下文。", escapeCardMarkdown(oneLineTruncate(target.Title, 40))))
}

// findSession resolves a session by exact id, exact title, or unique title
// prefix within the given list. It reports ambiguous when a prefix matches
// more than one session so the caller can ask for a more specific argument.
func findSession(convs []domain.Conversation, arg string) (*domain.Conversation, bool) {
	want := strings.ToLower(strings.TrimSpace(arg))
	if want == "" {
		return nil, false
	}
	for i := range convs {
		if strings.EqualFold(strings.TrimSpace(convs[i].ID), want) {
			return &convs[i], false
		}
	}
	for i := range convs {
		if strings.ToLower(strings.TrimSpace(convs[i].Title)) == want {
			return &convs[i], false
		}
	}
	var matches []*domain.Conversation
	for i := range convs {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(convs[i].Title)), want) {
			matches = append(matches, &convs[i])
		}
	}
	if len(matches) == 1 {
		return matches[0], false
	}
	return nil, len(matches) > 1
}

// currentAgentID reports the agent selected for this chat, restricted to the
// available set (bound, existing and allowed).
func (h *Handler) currentAgentID(ctx context.Context, app domain.LarkApp, chatID string, available []domain.Agent) string {
	if agent, ok := h.chatBindingAgent(ctx, app, chatID, available); ok {
		return agent.ID
	}
	if agent, ok := findAvailableAgent(available, app.DefaultAgentID); ok {
		return agent.ID
	}
	if len(available) > 0 {
		return available[0].ID
	}
	return ""
}

// chatBindingAgent returns the per-chat selection when it is still available.
func (h *Handler) chatBindingAgent(ctx context.Context, app domain.LarkApp, chatID string, available []domain.Agent) (domain.Agent, bool) {
	if h.opts.Conversations == nil {
		return domain.Agent{}, false
	}
	binding, err := h.opts.Conversations.GetBinding(ctx, app.ID, chatID)
	if err != nil || binding.AgentID == "" {
		return domain.Agent{}, false
	}
	return findAvailableAgent(available, binding.AgentID)
}

func (h *Handler) handleAgent(ctx context.Context, rt *AppRuntime, msg InboundMessage, user domain.User, arg string) error {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return h.reply(ctx, rt, msg, "用法：`/agent <名称或ID>`。可先用 `/agents` 查看可选项。")
	}
	available, err := h.availableAgents(ctx, rt.App, user)
	if err != nil {
		return h.reply(ctx, rt, msg, agentUnavailableText(err))
	}
	agent, ok := matchAvailableAgent(available, arg)
	if !ok {
		_ = h.reply(ctx, rt, msg, fmt.Sprintf("未找到 Agent「%s」。\n可先用 `/agents` 查看可选项。", arg))
		return nil
	}
	if h.opts.Conversations != nil {
		if err := h.opts.Conversations.SetBindingAgent(ctx, rt.App.ID, msg.ChatID, user.ID, agent.ID); err != nil {
			return fmt.Errorf("lark: save chat binding: %w", err)
		}
	}
	return h.reply(ctx, rt, msg, fmt.Sprintf("已切换到 Agent：%s\n下一条消息将使用该 Agent（会开启新的对话上下文）。", displayAgentName(agent)))
}

// matchAvailableAgent resolves an agent by id, exact name (case-insensitive) or
// unique name prefix, only within the available set.
func matchAvailableAgent(available []domain.Agent, arg string) (domain.Agent, bool) {
	want := strings.ToLower(strings.TrimSpace(arg))
	if want == "" {
		return domain.Agent{}, false
	}
	for _, a := range available {
		if strings.EqualFold(strings.TrimSpace(a.ID), want) {
			return a, true
		}
	}
	for _, a := range available {
		if strings.ToLower(strings.TrimSpace(a.Name)) == want {
			return a, true
		}
	}
	var matches []domain.Agent
	for _, a := range available {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(a.Name)), want) {
			matches = append(matches, a)
		}
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	return domain.Agent{}, false
}

// findAvailableAgent returns the agent with the given id from the available set.
func findAvailableAgent(available []domain.Agent, id string) (domain.Agent, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return domain.Agent{}, false
	}
	for _, a := range available {
		if a.ID == id {
			return a, true
		}
	}
	return domain.Agent{}, false
}

// currentSessionID returns the id of the active session for one chat/agent,
// or "" when there is none.
func (h *Handler) currentSessionID(ctx context.Context, app domain.LarkApp, chatID, agentID string) string {
	if h.opts.Conversations == nil {
		return ""
	}
	conv, err := h.opts.Conversations.ActiveConversation(ctx, app.ID, chatID, agentID)
	if err != nil || conv.ID == "" {
		return ""
	}
	return conv.ID
}

func (h *Handler) handleNew(ctx context.Context, rt *AppRuntime, msg InboundMessage) error {
	if h.opts.Conversations == nil {
		return h.reply(ctx, rt, msg, "已开始新对话，请直接发送消息。")
	}
	n, err := h.opts.Conversations.ArchiveActiveConversations(ctx, rt.App.ID, msg.ChatID, "")
	if err != nil {
		return fmt.Errorf("lark: archive active conversations: %w", err)
	}
	if n == 0 {
		return h.reply(ctx, rt, msg, "已经是新对话了，直接发送消息即可。")
	}
	return h.reply(ctx, rt, msg, "已开始新对话，之前的上下文已清空。")
}

func (h *Handler) handleCancel(ctx context.Context, rt *AppRuntime, msg InboundMessage, user domain.User) error {
	key := rt.App.ID + ":" + msg.ChatID
	cancels := h.cancelChatTurns(key)
	if len(cancels) > 0 {
		for _, cancel := range cancels {
			cancel()
		}
		return h.reply(ctx, rt, msg, "已取消正在进行的回复。")
	}
	if h.opts.Inputs != nil && h.opts.Conversations != nil {
		conv, err := h.opts.Conversations.ActiveConversation(ctx, rt.App.ID, msg.ChatID, "")
		if err == nil && conv.ID != "" {
			rec, err := h.opts.Inputs.OpenInputForConversation(ctx, conv.ID)
			if err == nil && rec != nil {
				if rec.UserID != user.ID {
					return h.reply(ctx, rt, msg, "仅发起本次确认的用户可以取消该任务。")
				}
				if err := h.opts.Inputs.CancelInputRequest(ctx, user.ID, rec.ID); err != nil {
					return h.reply(ctx, rt, msg, "取消确认失败："+apperr.From(err).Message)
				}
				return h.reply(ctx, rt, msg, "已取消等待中的确认。")
			}
		}
	}
	return h.reply(ctx, rt, msg, "当前没有正在进行的回复。")
}

// register stores a cancel func for one turn without touching other turns of
// the same chat: the chat service queues concurrent messages instead of
// superseding them. It returns this turn's token.
func (h *Handler) register(key string, cancel context.CancelFunc) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextTok++
	token := h.nextTok
	if h.running[key] == nil {
		h.running[key] = make(map[uint64]runningTurn)
	}
	h.running[key][token] = runningTurn{cancel: cancel, token: token}
	return token
}

// unregister removes this turn's slot and drops the chat entry when empty.
func (h *Handler) unregister(key string, token uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	turns := h.running[key]
	if turns == nil {
		return
	}
	delete(turns, token)
	if len(turns) == 0 {
		delete(h.running, key)
	}
}

// cancelChatTurns returns the cancel funcs of every active or queued turn of
// one chat.
func (h *Handler) cancelChatTurns(key string) []context.CancelFunc {
	h.mu.Lock()
	defer h.mu.Unlock()
	turns := h.running[key]
	if len(turns) == 0 {
		return nil
	}
	out := make([]context.CancelFunc, 0, len(turns))
	for _, turn := range turns {
		if turn.cancel != nil {
			out = append(out, turn.cancel)
		}
	}
	return out
}

func (h *Handler) runTurn(ctx context.Context, rt *AppRuntime, msg InboundMessage, user domain.User, text string) error {
	text = strings.TrimSpace(text)
	hasAttachments := len(msg.Attachments) > 0
	if hasAttachments && h.opts.Attachments == nil {
		return h.reply(ctx, rt, msg, "附件保存功能未启用，请联系管理员配置存储。")
	}
	if text == "" {
		if !hasAttachments {
			return nil
		}
	}
	// Resolve the routed agent and its access before downloading or storing
	// anything: an unauthorized or unbound user must not be able to write
	// attachments into the object store.
	agent, err := h.resolveAgent(ctx, rt.App, msg.ChatID, user)
	if err != nil {
		_ = h.reply(ctx, rt, msg, agentUnavailableText(err))
		return err
	}
	var saved []domain.Attachment
	if hasAttachments {
		originalText := text
		var failures []attachmentFailure
		saved, failures = h.saveAttachments(ctx, rt, msg, user)
		desc := attachmentDescription(saved, failures, h.opts.BaseURL)
		switch {
		case text == "":
			text = desc
		case desc != "":
			text = text + "\n\n" + desc
		}
		if len(saved) == 0 && originalText == "" {
			if desc == "" {
				desc = "附件保存失败，请稍后重试。"
			}
			return h.reply(ctx, rt, msg, desc)
		}
	}
	conv, _, err := h.conversation(ctx, rt, user, agent, msg, text)
	if err != nil {
		_ = h.reply(ctx, rt, msg, "创建会话失败，请稍后重试。")
		return fmt.Errorf("lark: resolve conversation: %w", err)
	}

	webURL := ""
	if h.opts.BaseURL != "" && conv.ID != "" {
		webURL = h.cardConversationURL(conv.ID)
	}
	in := turn.Input{
		UserID:         user.ID,
		AgentID:        agent.ID,
		ConversationID: conv.ID,
		Text:           text,
		Source:         turn.SourceLark,
		ContextID:      conv.ContextID,
		TaskID:         conv.TaskID,
		LarkAppID:      rt.App.ID,
		LarkChatID:     msg.ChatID,
		LarkThreadID:   msg.ThreadID,
		LarkMessageID:  msg.MessageID,
		Attachments:    turnAttachments(saved, h.opts.BaseURL),
	}
	return h.runInputTurn(ctx, rt, targetFromMessage(msg), user, agent, in, webURL)
}

// maxAttachmentsPerMessage bounds how many resources one message saves.
const maxAttachmentsPerMessage = 10

// AttachmentSaver stores one inbound attachment. *attachments.Service
// implements it; tests use a fake.
type AttachmentSaver interface {
	Save(ctx context.Context, in attachments.SaveInput) (domain.Attachment, error)
}

// attachmentsSaveTimeout bounds the whole per-message download+store pass.
const attachmentsSaveTimeout = 4 * time.Minute

// attachmentFailure is one attachment that could not be saved.
type attachmentFailure struct {
	Name   string
	Reason string
}

// saveAttachments downloads and stores each attachment of a message, in
// order. Failures are collected instead of aborting the message so the text
// part still reaches the agent.
func (h *Handler) saveAttachments(ctx context.Context, rt *AppRuntime, msg InboundMessage, user domain.User) ([]domain.Attachment, []attachmentFailure) {
	var (
		saved    []domain.Attachment
		failures []attachmentFailure
		workers  []InboundAttachment
	)
	// Folders cannot be downloaded; report them first so they never consume a
	// save slot, then apply the per-message cap to the remaining resources.
	for _, att := range msg.Attachments {
		if att.IsFolder {
			failures = append(failures, attachmentFailure{
				Name:   cleanAttachmentText(attachmentDisplayName(att)),
				Reason: "文件夹暂不支持下载",
			})
			continue
		}
		workers = append(workers, att)
	}
	if len(workers) > maxAttachmentsPerMessage {
		for _, extra := range workers[maxAttachmentsPerMessage:] {
			failures = append(failures, attachmentFailure{
				Name:   cleanAttachmentText(attachmentDisplayName(extra)),
				Reason: fmt.Sprintf("单条消息最多保存 %d 个附件，已跳过", maxAttachmentsPerMessage),
			})
		}
		workers = workers[:maxAttachmentsPerMessage]
	}
	// Bound the whole save pass so a slow upstream cannot hold the message for
	// (10 × per-download timeout).
	saveCtx, cancelSave := context.WithTimeout(ctx, attachmentsSaveTimeout)
	defer cancelSave()
	for _, att := range workers {
		name := cleanAttachmentText(attachmentDisplayName(att))
		dl, err := h.opts.Resources.DownloadResource(saveCtx, rt, msg.MessageID, att.FileKey, att.ResourceType)
		if err != nil {
			h.opts.Logger.Warn("lark attachment download failed",
				"message_id", msg.MessageID, "kind", att.Kind, "err", err)
			// Keep the upstream detail in the log/audit only; the chat message
			// gets a short user-safe reason (it may be shown to other group
			// members and injected into the agent prompt).
			failures = append(failures, attachmentFailure{Name: name, Reason: downloadFailureReason(err)})
			h.recordAttachmentAudit(ctx, rt, msg, user, att, domain.Attachment{}, err)
			continue
		}
		displayName := dl.Name
		if strings.TrimSpace(displayName) == "" {
			displayName = att.Name
		}
		stored, saveErr := h.opts.Attachments.Save(saveCtx, attachments.SaveInput{
			UserID:        user.ID,
			Source:        domain.SourceLark,
			LarkAppID:     rt.App.ID,
			LarkAppRef:    rt.App.AppID,
			LarkChatID:    msg.ChatID,
			LarkThreadID:  msg.ThreadID,
			LarkMessageID: msg.MessageID,
			LarkFileKey:   att.FileKey,
			ResourceType:  att.ResourceType,
			Kind:          att.Kind,
			Name:          displayName,
			MIME:          dl.MIME,
			Body:          dl.Body,
		})
		_ = dl.Body.Close()
		if saveErr != nil {
			h.opts.Logger.Warn("lark attachment save failed",
				"message_id", msg.MessageID, "kind", att.Kind, "err", saveErr)
			failures = append(failures, attachmentFailure{Name: name, Reason: saveFailureReason(saveErr)})
			h.recordAttachmentAudit(ctx, rt, msg, user, att, domain.Attachment{}, saveErr)
			continue
		}
		saved = append(saved, stored)
		h.recordAttachmentAudit(ctx, rt, msg, user, att, stored, nil)
	}
	return saved, failures
}

// cleanAttachmentText flattens control characters and newlines so a hostile
// file name or upstream error body cannot forge extra lines in the turn text.
func cleanAttachmentText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// downloadFailureReason maps a download error to a short user-safe reason.
// Upstream response bodies and transport details stay in the log/audit.
func downloadFailureReason(err error) string {
	if err == nil {
		return "下载失败，请稍后重试"
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "code=234038") || strings.Contains(msg, "code=230050"):
		return "消息受保密或不可见限制，无法下载"
	case strings.Contains(msg, "code=234043"):
		return "合并转发或卡片内的资源暂不支持下载"
	case strings.Contains(msg, "permission") || strings.Contains(msg, "forbidden") || strings.Contains(msg, "denied"):
		return "缺少下载权限，请确认机器人仍在会话中"
	case strings.Contains(msg, "too large"):
		return "文件超过大小限制"
	case strings.Contains(msg, "context deadline exceeded") || strings.Contains(msg, "timeout"):
		return "下载超时，请稍后重试"
	default:
		return "下载失败，请稍后重试"
	}
}

// saveFailureReason maps a save error to a short user-safe reason; wrapped
// internal causes (DB/S3/filesystem) stay in the log/audit.
func saveFailureReason(err error) string {
	var appErr *apperr.Error
	if errors.As(err, &appErr) && strings.TrimSpace(appErr.Message) != "" {
		return cleanAttachmentText(truncateReason(appErr.Message))
	}
	return "保存失败，请稍后重试"
}

// recordAttachmentAudit records one lark.attachment.save outcome. The detail
// carries metadata only (never the file bytes or Lark file key).
func (h *Handler) recordAttachmentAudit(ctx context.Context, rt *AppRuntime, msg InboundMessage, user domain.User, att InboundAttachment, stored domain.Attachment, saveErr error) {
	if h.opts.Audit == nil {
		return
	}
	outcome := domain.AuditOutcomeSuccess
	reason := ""
	if saveErr != nil {
		outcome = domain.AuditOutcomeFailure
		reason = truncateReason(saveErr.Error())
	}
	detail := map[string]any{
		"op":              "attachment.save",
		"lark_message_id": msg.MessageID,
		"kind":            att.Kind,
		"resource_type":   att.ResourceType,
	}
	if stored.ID != "" {
		detail["attachment_id"] = stored.ID
		detail["name"] = stored.Name
		detail["mime"] = stored.MIME
		detail["size_bytes"] = stored.SizeBytes
		detail["bucket"] = stored.Bucket
		detail["object_key"] = stored.ObjectKey
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = h.opts.Audit.Record(auditCtx, audit.Event{
		ActorUserID: user.ID,
		ActorType:   "user",
		Action:      audit.ActionLarkAttachmentSave,
		TargetType:  "lark_app",
		TargetID:    rt.App.ID,
		Outcome:     outcome,
		Reason:      reason,
		DetailJSON:  mustJSON(detail),
	})
}

// attachmentDisplayName names an attachment before it is downloaded.
func attachmentDisplayName(att InboundAttachment) string {
	if name := strings.TrimSpace(att.Name); name != "" {
		return name
	}
	switch att.Kind {
	case "image":
		return "图片"
	case "video":
		return "视频"
	case "video_cover":
		return "视频封面"
	case "audio":
		return "音频"
	default:
		return "文件"
	}
}

const (
	descriptionMaxListed = 10
	descriptionMaxWidth  = 40
)

// attachmentDescription renders the user-facing summary injected into the turn
// text. It names each saved file with its kind, MIME, size, object key and
// console link so agents can refer to attachments in text-only environments.
func attachmentDescription(saved []domain.Attachment, failures []attachmentFailure, baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	var b strings.Builder
	if len(saved) > 0 {
		fmt.Fprintf(&b, "用户发送了 %d 个附件：\n", len(saved))
		listed := saved
		if len(listed) > descriptionMaxListed {
			listed = listed[:descriptionMaxListed]
		}
		for i, att := range listed {
			fmt.Fprintf(&b, "%d. %s — %s，%s，%s", i+1,
				oneLineTruncate(att.Name, descriptionMaxWidth),
				attachmentKindLabel(att.Kind),
				att.MIME,
				humanSize(att.SizeBytes))
			if att.Bucket != "" && att.ObjectKey != "" {
				fmt.Fprintf(&b, "；对象键 %s/%s", att.Bucket, att.ObjectKey)
			}
			if att.ID != "" {
				fmt.Fprintf(&b, "；链接 %s/api/attachments/%s/content", base, att.ID)
			}
			b.WriteString("\n")
		}
		if len(saved) > descriptionMaxListed {
			fmt.Fprintf(&b, "…另有 %d 个附件未列出\n", len(saved)-descriptionMaxListed)
		}
	}
	if len(failures) > 0 {
		b.WriteString("未能保存的附件：\n")
		listed := failures
		if len(listed) > descriptionMaxListed {
			listed = listed[:descriptionMaxListed]
		}
		for _, f := range listed {
			fmt.Fprintf(&b, "- %s：%s\n", oneLineTruncate(f.Name, descriptionMaxWidth), f.Reason)
		}
		if len(failures) > descriptionMaxListed {
			fmt.Fprintf(&b, "- …另有 %d 个失败未列出\n", len(failures)-descriptionMaxListed)
		}
	}
	return strings.TrimSpace(b.String())
}

func attachmentKindLabel(kind string) string {
	switch kind {
	case "image":
		return "图片"
	case "video":
		return "视频"
	case "video_cover":
		return "视频封面"
	case "audio":
		return "音频"
	default:
		return "文件"
	}
}

// humanSize renders a byte count as B/KB/MB/GB with one decimal.
func humanSize(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for key := n / unit; key >= unit && exp < 3; key /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}

// turnAttachments converts saved rows into the turn contract shape.
func turnAttachments(saved []domain.Attachment, baseURL string) []turn.Attachment {
	if len(saved) == 0 {
		return nil
	}
	out := make([]turn.Attachment, 0, len(saved))
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	for _, att := range saved {
		out = append(out, turn.Attachment{
			ID:        att.ID,
			Name:      att.Name,
			Kind:      att.Kind,
			MIME:      att.MIME,
			SizeBytes: att.SizeBytes,
			SHA256:    att.SHA256,
			Bucket:    att.Bucket,
			ObjectKey: att.ObjectKey,
			URL:       base + "/api/attachments/" + att.ID + "/content",
		})
	}
	return out
}

// larkTurnTarget is the chat location and audit identity of one turn. It is
// shared by ordinary messages and by a card decision that resumes a pause.
type larkTurnTarget struct {
	ChatID    string
	ThreadID  string
	ReplyTo   string
	MessageID string
	ChatType  string
	EventID   string
}

func targetFromMessage(msg InboundMessage) larkTurnTarget {
	return larkTurnTarget{
		ChatID:    msg.ChatID,
		ThreadID:  msg.ThreadID,
		ReplyTo:   replyTarget(msg),
		MessageID: msg.MessageID,
		ChatType:  msg.ChatType,
		EventID:   msg.EventID,
	}
}

// runInputTurn executes one turn for an existing conversation and streams it
// into a new card. A structured pause sends a second, interactive card after
// the summary so the controls are not embedded in the streaming card.
func (h *Handler) runInputTurn(ctx context.Context, rt *AppRuntime, target larkTurnTarget, user domain.User, agent domain.Agent, in turn.Input, webURL string) error {
	sink := NewSink(SinkOptions{
		API:                       rt.Cards,
		Throttle:                  h.opts.Throttle(),
		Title:                     displayAgentName(agent),
		Subtitle:                  strings.TrimSpace(agent.Description),
		ChatID:                    target.ChatID,
		ReplyTo:                   target.ReplyTo,
		ThreadID:                  target.ThreadID,
		WebURL:                    webURL,
		Logger:                    h.opts.Logger,
		ActivityAnimationInterval: h.opts.ActivityAnimationInterval,
		OnError: func(op string, cardErr error) {
			h.opts.Audit.Record(context.WithoutCancel(ctx), audit.Event{ //nolint:errcheck // best effort
				ActorType:  "system",
				Action:     audit.ActionLarkCardError,
				TargetType: "lark_app",
				TargetID:   rt.App.ID,
				Outcome:    domain.AuditOutcomeFailure,
				Reason:     truncateReason(cardErr.Error()),
				DetailJSON: mustJSON(map[string]string{"op": op, "chat_id": target.ChatID, "message_id": target.MessageID}),
			})
			if h.opts.OnCardError != nil {
				h.opts.OnCardError(rt.App, op, cardErr)
			}
		},
	})

	runCtx, cancel := context.WithCancel(ctx)
	key := rt.App.ID + ":" + target.ChatID
	token := h.register(key, cancel)
	defer func() {
		h.unregister(key, token)
		cancel()
	}()

	if err := sink.Open(runCtx); err != nil {
		h.opts.Logger.Debug("lark card open failed, will use plain text", "err", err)
	}

	started := time.Now()
	res, runErr := h.opts.Runner.Run(runCtx, in, sink)
	if res.StartedAt.IsZero() {
		res.StartedAt = started
	}
	if res.FinishedAt.IsZero() {
		res.FinishedAt = time.Now()
	}
	sink.SetTraceID(res.TraceID)

	finalCtx, finalCancel := context.WithTimeout(context.WithoutCancel(ctx), finalizeTimeout)
	defer finalCancel()
	if runErr != nil {
		_ = sink.Fail(finalCtx, runErr)
	} else {
		_ = sink.Finish(finalCtx, res)
	}

	convID := in.ConversationID
	if res.ConversationID != "" {
		convID = res.ConversationID
	}
	// Only an interrupted task is resumable; persisting a completed/failed task
	// id would make the next message try to continue a finished A2A task.
	nextTaskID := ""
	if res.State == turn.StateInputRequired {
		nextTaskID = res.TaskID
	}
	if h.opts.Conversations != nil && convID != "" {
		stateCtx, stateCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = h.opts.Conversations.UpdateA2AState(stateCtx, convID, res.ContextID, nextTaskID)
		stateCancel()
	}
	auditMsg := InboundMessage{
		ChatID:    target.ChatID,
		ChatType:  target.ChatType,
		ThreadID:  target.ThreadID,
		MessageID: target.MessageID,
		EventID:   target.EventID,
	}
	h.recordTurn(ctx, rt, auditMsg, user, agent, convID, res, runErr)
	if res.Pending != nil && res.Pending.RecordID != "" {
		embedded := false
		inserted := false
		if h.opts.Inputs != nil {
			if err := sink.ShowInputForm(finalCtx, res.Pending); err == nil {
				inserted = true
				if err := h.opts.Inputs.AttachLarkCard(finalCtx, res.Pending.RecordID, rt.App.ID, target.ChatID, target.ThreadID, sink.MessageID(), sink.CardID(), int64(sink.Seq())); err == nil {
					embedded = true
				} else {
					h.opts.Logger.Warn("lark hitl embed attach failed",
						"chat_id", target.ChatID, "record_id", res.Pending.RecordID, "err", err)
					h.sendInputFallback(finalCtx, rt, target, res.Pending, webURL)
				}
			}
		}
		if !embedded && !inserted {
			if err := h.sendInputRequestCard(finalCtx, rt, target, res.Pending, displayAgentName(agent), webURL); err != nil {
				h.opts.Logger.Warn("lark hitl card failed, falling back to web",
					"chat_id", target.ChatID, "record_id", res.Pending.RecordID, "err", err)
			}
		}
	}
	return nil
}

// resolveAgent picks the agent for one message: the per-chat selection when it
// is still available, then the app default, then the first available bound
// agent. It never falls back to the hub-wide default agent.
func (h *Handler) resolveAgent(ctx context.Context, app domain.LarkApp, chatID string, user domain.User) (domain.Agent, error) {
	available, err := h.availableAgents(ctx, app, user)
	if err != nil {
		return domain.Agent{}, err
	}
	bindingID := ""
	if h.opts.Conversations != nil {
		if binding, berr := h.opts.Conversations.GetBinding(ctx, app.ID, chatID); berr == nil {
			bindingID = strings.TrimSpace(binding.AgentID)
		}
	}
	if bindingID != "" {
		if agent, ok := findAvailableAgent(available, bindingID); ok {
			return agent, nil
		}
		h.opts.Logger.Warn("lark: per-chat agent unavailable, falling back",
			"agent_id", bindingID, "user_id", user.ID)
	}
	if agent, ok := findAvailableAgent(available, app.DefaultAgentID); ok {
		return agent, nil
	}
	if app.DefaultAgentID != "" {
		h.opts.Logger.Warn("lark: app default agent unavailable", "agent_id", app.DefaultAgentID)
	}
	return available[0], nil
}

// availableAgents returns the app's bound agents that still exist and that the
// user may use, in binding order. It costs one Agents.List plus one batched
// FilterAllowed per message instead of two round trips per bound agent.
func (h *Handler) availableAgents(ctx context.Context, app domain.LarkApp, user domain.User) ([]domain.Agent, error) {
	bound := BoundAgentIDs(app)
	if len(bound) == 0 {
		return nil, ErrNoBoundAgent
	}
	all, err := h.opts.Agents.List(ctx)
	if err != nil {
		h.opts.Logger.Warn("lark: list agents failed", "err", err)
		return nil, ErrNoAgentAccess
	}
	byID := make(map[string]domain.Agent, len(all))
	for _, agent := range all {
		if agent.ID != "" {
			byID[agent.ID] = agent
		}
	}
	candidates := make([]domain.Agent, 0, len(bound))
	for _, id := range bound {
		agent, ok := byID[id]
		if !ok {
			h.opts.Logger.Warn("lark: bound agent unavailable", "agent_id", id)
			continue
		}
		candidates = append(candidates, agent)
	}
	if len(candidates) == 0 {
		return nil, ErrNoAgentAccess
	}
	if h.opts.Access != nil {
		allowed, ferr := h.opts.Access.FilterAllowed(ctx, user.ID, candidates)
		if ferr != nil {
			// Fail closed: a broken ACL lookup must not route the message.
			h.opts.Logger.Warn("lark: agent access filter failed", "err", ferr, "user_id", user.ID)
			return nil, ErrNoAgentAccess
		}
		candidates = allowed
	}
	if len(candidates) == 0 {
		return nil, ErrNoAgentAccess
	}
	return candidates, nil
}

// agentUnavailableText explains why an app cannot answer for this sender.
func agentUnavailableText(err error) string {
	if errors.Is(err, ErrNoBoundAgent) {
		return "该飞书应用尚未绑定 Agent，请联系管理员在控制台绑定。"
	}
	return "你没有权限使用该飞书应用绑定的 Agent，请联系管理员授权。"
}

func (h *Handler) conversation(ctx context.Context, rt *AppRuntime, user domain.User, agent domain.Agent, msg InboundMessage, text string) (domain.Conversation, bool, error) {
	if h.opts.Conversations == nil {
		return domain.Conversation{}, false, nil
	}
	conv, err := h.opts.Conversations.ActiveConversation(ctx, rt.App.ID, msg.ChatID, agent.ID)
	if err == nil && conv.ID != "" {
		return conv, false, nil
	}
	now := domain.Now()
	conv = domain.Conversation{
		ID:           domain.NewID("cv"),
		UserID:       user.ID,
		AgentID:      agent.ID,
		Title:        conversationTitle(text),
		Source:       domain.SourceLark,
		LarkAppID:    rt.App.ID,
		LarkChatID:   msg.ChatID,
		LarkThreadID: msg.ThreadID,
		State:        "active",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := h.opts.Conversations.CreateConversation(ctx, conv); err != nil {
		return domain.Conversation{}, false, err
	}
	return conv, true, nil
}

func (h *Handler) recordTurn(ctx context.Context, rt *AppRuntime, msg InboundMessage, user domain.User, agent domain.Agent, convID string, res turn.Result, runErr error) {
	outcome := domain.AuditOutcomeSuccess
	reason := ""
	if runErr != nil {
		outcome = domain.AuditOutcomeFailure
		reason = truncateReason(runErr.Error())
	}
	detail := map[string]any{
		"chat_id":         msg.ChatID,
		"chat_type":       msg.ChatType,
		"lark_message_id": msg.MessageID,
		"lark_event_id":   msg.EventID,
		"agent_id":        agent.ID,
		"conversation_id": convID,
		"state":           string(res.State),
		"duration_ms":     res.FinishedAt.Sub(res.StartedAt).Milliseconds(),
		"text_bytes":      len(res.Text),
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = h.opts.Audit.Record(auditCtx, audit.Event{
		ActorUserID: user.ID,
		ActorType:   "user",
		Action:      audit.ActionLarkBotMessage,
		TargetType:  "lark_app",
		TargetID:    rt.App.ID,
		Outcome:     outcome,
		Reason:      reason,
		TraceID:     res.TraceID,
		DetailJSON:  mustJSON(detail),
	})
}

func displayAgentName(a domain.Agent) string {
	if name := strings.TrimSpace(a.Name); name != "" {
		return name
	}
	return a.ID
}

func conversationTitle(text string) string {
	line := strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
	if line == "" {
		return "Lark 对话"
	}
	if r := []rune(line); len(r) > 30 {
		return string(r[:30]) + "…"
	}
	return line
}

func truncateReason(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return s
}

func mustJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// refreshUserName resolves a contact-directory name for a sender whose hub
// name is still missing or is only the Lark identity fallback. Each identity is
// attempted at most once per process, and failures never block the message.
func (h *Handler) refreshUserName(ctx context.Context, rt *AppRuntime, msg InboundMessage, user domain.User) domain.User {
	if !needsProfileName(user.Name, msg) {
		return user
	}
	key := profileIdentityKey(msg)
	if key == "" {
		return user
	}
	// Scope the attempt to the delivering app: one app lacking contact
	// permission must not suppress resolution through another app.
	key = rt.App.ID + "|" + key
	if _, loaded := h.profileTried.LoadOrStore(key, struct{}{}); loaded {
		return user
	}
	name, err := h.opts.Profiles.Resolve(ctx, rt, msg)
	if err != nil {
		h.opts.Logger.Warn("lark: resolve sender profile failed", "err", err, "identity", key)
		return user
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return user
	}
	updated, err := h.opts.Users.UpsertBotUser(ctx, msg.SenderOpenID, msg.SenderUnionID, msg.SenderUserID, name)
	if err != nil {
		// Roll the attempt back so the next message retries this write; a
		// resolver failure keeps the key to avoid hammering the contact API.
		h.profileTried.Delete(key)
		h.opts.Logger.Warn("lark: persist sender name failed", "err", err, "identity", key)
		return user
	}
	return updated
}

// needsProfileName reports whether the stored name is missing or only echoes
// one of the Lark identities.
func needsProfileName(name string, msg InboundMessage) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	for _, id := range []string{msg.SenderUnionID, msg.SenderUserID, msg.SenderOpenID} {
		if id = strings.TrimSpace(id); id != "" && name == id {
			return true
		}
	}
	return false
}

// profileIdentityKey names the identity a resolution attempt belongs to.
func profileIdentityKey(msg InboundMessage) string {
	if id := strings.TrimSpace(msg.SenderUnionID); id != "" {
		return "union:" + id
	}
	if id := strings.TrimSpace(msg.SenderOpenID); id != "" {
		return "open:" + id
	}
	if id := strings.TrimSpace(msg.SenderUserID); id != "" {
		return "user:" + id
	}
	return ""
}

// defaultProfileResolver resolves names through the delivering app's contact
// directory, preferring union_id and falling back to open_id.
type defaultProfileResolver struct{}

func (defaultProfileResolver) Resolve(ctx context.Context, rt *AppRuntime, msg InboundMessage) (string, error) {
	if rt == nil || rt.Client == nil {
		return "", fmt.Errorf("lark profile.resolve: no app client")
	}
	api := NewOpenAPI(rt.Client)
	var lastErr error
	if id := strings.TrimSpace(msg.SenderUnionID); id != "" {
		profile, err := api.UserProfile(ctx, "union_id", id)
		if err == nil {
			return profile.Name, nil
		}
		lastErr = err
	}
	if id := strings.TrimSpace(msg.SenderOpenID); id != "" {
		profile, err := api.UserProfile(ctx, "open_id", id)
		if err == nil {
			return profile.Name, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", fmt.Errorf("lark profile.resolve: no sender id")
}
