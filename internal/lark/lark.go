// Package lark integrates Lark/Feishu bots with the hub: admin app management,
// long-connection or webhook event intake, just-in-time user provisioning, and
// streaming CardKit replies.
//
// The root wires every collaborator (users, agents, conversations, the turn
// runner, the audit log) through a narrow interface so tests can use fakes.
package lark

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// sdkClient is the Lark OpenAPI client. It is an alias so the exported API can
// name it without hiding the SDK type.
type sdkClient = lark.Client

// Errors returned by this package.
var (
	// ErrAppNotFound reports an unknown Lark app record id or app_id.
	ErrAppNotFound = errors.New("lark: app not found")
	// ErrAppDisabled reports an app whose bot is not running.
	ErrAppDisabled = errors.New("lark: app disabled")
	// ErrManagerUnavailable reports that no bot manager is wired.
	ErrManagerUnavailable = errors.New("lark: bot manager unavailable")
	// ErrNoAgent reports that no agent could be resolved for a message.
	ErrNoAgent = errors.New("lark: no agent available")
	// ErrNoBoundAgent reports that an app has no bound agent and must not run.
	ErrNoBoundAgent = errors.New("lark: no bound agent")
	// ErrBotDisabled reports that this instance is configured without bot
	// clients (LARK_BOT_ENABLED=false), e.g. during a staged cutover.
	ErrBotDisabled = errors.New("机器人已在配置中停用（LARK_BOT_ENABLED=false）")
	// ErrNoAgentAccess reports that none of an app's bound agents is available
	// to the sender (missing, unbound or not allowed by the agent ACL).
	ErrNoAgentAccess = errors.New("lark: no agent accessible")
	// ErrNotConfigured reports a missing dependency during construction.
	ErrNotConfigured = errors.New("lark: service not configured")
)

// RequiredScopes are the app-console permissions a fully featured bot needs.
var RequiredScopes = []string{
	"contact:user.base:readonly",
	"im:message",
	"im:message:send_as_bot",
	"cardkit:card:write",
}

// EventKeys are the event subscriptions the bot needs for v0.1.
var EventKeys = []string{"im.message.receive_v1"}

// UserProvider resolves a Lark sender to a hub user, creating one on first
// contact (just-in-time provisioning).
type UserProvider interface {
	UpsertBotUser(ctx context.Context, openID, unionID, userID, name string) (domain.User, error)
}

// ProfileResolver resolves the contact-directory display name of a bot sender.
// The default implementation uses the delivering app's OpenAPI client.
type ProfileResolver interface {
	Resolve(ctx context.Context, rt *AppRuntime, msg InboundMessage) (name string, err error)
}

// AgentProvider resolves the A2A agents a Lark message may be routed to.
type AgentProvider interface {
	Get(ctx context.Context, id string) (domain.Agent, error)
	List(ctx context.Context) ([]domain.Agent, error)
	DefaultAgent(ctx context.Context) (domain.Agent, error)
}

// AgentAccess enforces the per-agent ACL from internal/agents. FilterAllowed is
// the per-message batch path (one user + ACL lookup for a whole agent list);
// CanUseAgent stays available for single-agent checks. A nil implementation
// keeps the pre-ACL behavior (every user may use every bound agent).
type AgentAccess interface {
	CanUseAgent(ctx context.Context, userID, agentID string) (bool, error)
	FilterAllowed(ctx context.Context, userID string, agents []domain.Agent) ([]domain.Agent, error)
}

// ConversationStore owns Lark chat bindings and conversations. The default
// implementation is the PostgreSQL repository from internal/db; tests use fakes.
type ConversationStore interface {
	// ActiveConversation returns the newest active conversation for one chat
	// and agent.
	ActiveConversation(ctx context.Context, appRecordID, chatID, agentID string) (domain.Conversation, error)
	// ListRecentConversations returns the newest conversations for one chat,
	// optionally restricted to one agent, including archived ones. Returned
	// conversations carry RunningTurn/QueuedTurnCount for display (e.g. the
	// /sessions picker); other lookups leave those activity fields zero.
	ListRecentConversations(ctx context.Context, appRecordID, chatID, agentID string, limit int) ([]domain.Conversation, error)
	// CreateConversation inserts a Lark-sourced conversation.
	CreateConversation(ctx context.Context, conv domain.Conversation) error
	// ArchiveConversation ends the current conversation by id.
	ArchiveConversation(ctx context.Context, conversationID string) error
	// ArchiveActiveConversations archives every active conversation of one
	// chat (empty agentID matches all agents) and returns the changed count.
	ArchiveActiveConversations(ctx context.Context, appRecordID, chatID, agentID string) (int, error)
	// ActivateConversationInChat atomically switches the active conversation
	// for one chat and agent, reporting false when the target does not match.
	ActivateConversationInChat(ctx context.Context, appRecordID, chatID, agentID, conversationID string) (bool, error)
	// UpdateA2AState persists the A2A context/task ids reported by a turn.
	UpdateA2AState(ctx context.Context, conversationID, contextID, taskID string) error
	// GetBinding returns the per-chat agent override.
	GetBinding(ctx context.Context, appRecordID, chatID string) (domain.LarkChatBinding, error)
	// SetBindingAgent stores the per-chat agent override ("" clears it).
	SetBindingAgent(ctx context.Context, appRecordID, chatID, userID, agentID string) error
	// DeleteBinding removes the per-chat agent override.
	DeleteBinding(ctx context.Context, appRecordID, chatID string) error
}

// EventStore de-duplicates inbound Lark events.
type EventStore interface {
	// Mark records key once and reports whether this call inserted it.
	Mark(ctx context.Context, key, appID, eventType string, ttl time.Duration) (bool, error)
	// Prune deletes expired keys.
	Prune(ctx context.Context) (int64, error)
}

// AppStore persists Lark app records.
type AppStore interface {
	List(ctx context.Context) ([]domain.LarkApp, error)
	Get(ctx context.Context, id string) (domain.LarkApp, error)
	GetByAppID(ctx context.Context, appID string) (domain.LarkApp, error)
	// LoginApp returns the single app marked use_for_login.
	LoginApp(ctx context.Context) (domain.LarkApp, error)
	Create(ctx context.Context, app domain.LarkApp) (domain.LarkApp, error)
	Update(ctx context.Context, app domain.LarkApp) (domain.LarkApp, error)
	Delete(ctx context.Context, id string) error
	SetEnabled(ctx context.Context, id string, enabled bool) error
	SetStatus(ctx context.Context, id, status, detail string) error
	SetBotInfo(ctx context.Context, id, botName, botOpenID string) error
}

// MessageHandler processes one normalized inbound Lark message.
type MessageHandler interface {
	HandleMessage(ctx context.Context, rt *AppRuntime, msg InboundMessage) error
}

// CardAction is one card button callback normalized for the handler.
type CardAction struct {
	OpenID    string
	UserID    string
	ChatID    string
	MessageID string
	Action    string
	AgentID   string
	SessionID string
	Tag       string
	Name      string
	FormValue map[string]any
}

// CardActionResponse is the handler's answer to a card callback: an optional
// toast and an optional replacement card document.
type CardActionResponse struct {
	ToastType string
	Toast     string
	CardJSON  string
}

// CardActionHandler is implemented by handlers that can answer card callbacks.
// It is optional so tests and embedders that only handle messages keep working.
type CardActionHandler interface {
	HandleCardAction(ctx context.Context, rt *AppRuntime, action CardAction) (*CardActionResponse, error)
}

// InputService persists and claims structured HITL pauses for Lark cards. It
// is implemented by the chat service and optional so tests and deployments
// without structured input keep working.
type InputService interface {
	PendingInputByLarkMessage(ctx context.Context, appID, chatID, messageID string) (*turn.InputRecord, error)
	ClaimInputRequest(ctx context.Context, userID string, source turn.Source, recordID string, decision turn.InputDecision) (turn.Input, error)
	AttachLarkCard(ctx context.Context, recordID, appID, chatID, threadID, messageID, cardID string, seq int64) error
	CancelInputRequest(ctx context.Context, userID, recordID string) error
	OpenInputForConversation(ctx context.Context, conversationID string) (*turn.InputRecord, error)
}

// TurnFollower attaches a sink to an already running turn and replays its
// buffered events before following it live. It must not cancel the turn when
// the sink fails; Web-originated HITL decisions use it to mirror the resumed
// turn into the original Lark card.
type TurnFollower interface {
	FollowTurn(ctx context.Context, turnID string, sink turn.Sink) (turn.Result, error)
}

// TurnCanceler cancels a running/queued turn by id. Web-originated HITL
// decisions use it so the original card's stop button can stop that turn.
type TurnCanceler interface {
	CancelTurn(ctx context.Context, userID, turnID string) (bool, error)
}

// BotController runs the long-connection clients. *Manager implements it.
type BotController interface {
	Start(ctx context.Context) error
	Close(ctx context.Context) error
	Enable(ctx context.Context, appRecordID string) error
	Disable(ctx context.Context, appRecordID string) error
	Restart(ctx context.Context, appRecordID string) error
	Status(appRecordID string) (status, detail string)
	DispatchWebhook(ctx context.Context, appRef string, req *larkevent.EventReq) (*larkevent.EventResp, error)
}

// AppRuntime is one app's live bot context handed to a message handler.
type AppRuntime struct {
	// App is the stored app record (record id plus cli_* app id).
	App domain.LarkApp
	// Cards sends and updates chat messages for this app.
	Cards CardAPI
	// Client is the raw SDK client, nil in tests.
	Client *sdkClient
	// Secret is the decrypted app secret, used only to mint a tenant token for
	// streaming resource downloads. Never logged or serialized.
	Secret string
	// OpenBaseURL overrides the OpenAPI base URL for direct requests (tests).
	OpenBaseURL string
}

// CardAPI is the subset of the Lark API used to render answers.
type CardAPI interface {
	// CreateCard creates a CardKit entity from card JSON 2.0 and returns its id.
	CreateCard(ctx context.Context, cardJSON string) (string, error)
	// SendCard sends the card entity; a non-empty replyTo replies in place.
	SendCard(ctx context.Context, chatID, replyTo, threadID, cardID string) (string, error)
	// UpdateElement replaces one element's content with a new sequence.
	UpdateElement(ctx context.Context, cardID, elementID, content string, seq int) error
	// UpdateCardElement replaces a whole element (for example a collapsible
	// panel) with new JSON.
	UpdateCardElement(ctx context.Context, cardID, elementID, elementJSON string, seq int) error
	// BatchUpdateCard applies component add/delete/update actions to one card
	// entity in a single sequenced request.
	BatchUpdateCard(ctx context.Context, cardID, actionsJSON string, seq int) error
	// UpdateSettings patches card settings (streaming_mode, summary) with a new
	// sequence.
	UpdateSettings(ctx context.Context, cardID, settings string, seq int) error
	// SendText sends or replies with a plain text message.
	SendText(ctx context.Context, chatID, replyTo, threadID, text string) (string, error)
}

// ClientFactory builds an SDK client for one app. Tests point OpenBaseURL at an
// httptest server.
type ClientFactory interface {
	New(appID, appSecret string) (*sdkClient, error)
}

// SDKClientFactory builds real Lark SDK clients.
type SDKClientFactory struct {
	// OpenBaseURL overrides the OpenAPI base URL (https://open.feishu.cn).
	OpenBaseURL string
	// LogLevel controls SDK logging (default: errors only).
	LogLevel larkcore.LogLevel
}

// New builds a client for one app.
func (f SDKClientFactory) New(appID, appSecret string) (*sdkClient, error) {
	return newSDKClient(appID, appSecret, f.OpenBaseURL, f.LogLevel)
}

// wsConn is the subset of the SDK long-connect client the manager drives.
type wsConn interface {
	Start(ctx context.Context) error
	Close()
	SetOnReady(func())
	SetOnError(func(error))
	SetOnDisconnected(func())
	SetOnReconnecting(func())
	SetOnReconnected(func())
}

// wsFactory builds a long-connect client. Tests inject a fake.
type wsFactory interface {
	New(appID, appSecret string, d *dispatcher.EventDispatcher) wsConn
}

// Mention is one user or bot @-mentioned in a message.
type Mention struct {
	Key           string
	OpenID        string
	Name          string
	MentionedType string
}

// InboundAttachment is one downloadable resource referenced by a Lark
// message. FileKey is the image_key (resource type image) or file_key
// (resource type file) that GetMessageResource takes.
type InboundAttachment struct {
	FileKey      string
	ResourceType string // image | file
	Kind         string // image | file | audio | video | video_cover
	Name         string // optional file_name from the event
	IsFolder     bool
}

// InboundMessage is a normalized im.message.receive_v1 event.
type InboundMessage struct {
	AppID        string // Lark app id (cli_*) from the event header
	EventID      string
	EventType    string
	MessageID    string
	ChatID       string
	ChatType     string // p2p | group
	ThreadID     string
	SenderOpenID string
	// SenderUnionID / SenderUserID are the tenant-scoped identities that the
	// contact directory and auth flows use when open_id is not enough.
	SenderUnionID string
	SenderUserID  string
	SenderType    string // user | bot
	MessageType   string // text | post | image | ...
	Text          string // extracted plain text (mentions still embedded)
	Attachments   []InboundAttachment
	Mentions      []Mention
	CreateTime    int64 // milliseconds
}

// LoginApp is the credential view consumed by the OAuth login flow.
type LoginApp struct {
	ID          string
	Name        string
	AppID       string
	AppSecret   string
	Brand       string
	UseForLogin bool
}

// BoundAgentIDs returns the agents a Lark app may route to, in binding order.
//
// agent_ids_json is the source of truth. Rows written before multi-agent
// bindings existed store an empty array, so they fall back to the single
// default_agent_id; a new record that intentionally cleared its bindings also
// clears the default, which keeps that fallback empty.
func BoundAgentIDs(app domain.LarkApp) []string {
	var ids []string
	if raw := strings.TrimSpace(app.AgentIDsJSON); raw != "" {
		var parsed []string
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
			ids = parsed
		}
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) > 0 {
		return out
	}
	if def := strings.TrimSpace(app.DefaultAgentID); def != "" {
		return []string{def}
	}
	return nil
}

// SetBoundAgentIDs stores ids as the app's agent_ids_json, trimming blanks and
// duplicates. An empty list is stored as [] so it never looks like legacy data.
func SetBoundAgentIDs(app *domain.LarkApp, ids []string) {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	app.AgentIDsJSON = mustJSON(out)
}
