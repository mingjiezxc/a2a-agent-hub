// Package domain holds the core entities shared by all services.
package domain

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

// Time helpers. All timestamps are stored as UTC milliseconds.
func Now() time.Time { return time.Now().UTC() }

func MS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UTC().UnixMilli()
}

func Time(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// NewID returns a prefixed UUIDv7 identifier, e.g. "ag_0190...".
func NewID(prefix string) string {
	id, err := uuid.NewV7()
	if err != nil {
		// UUIDv7 only fails if the system entropy source is broken.
		panic(err)
	}
	return prefix + "_" + strings.ReplaceAll(id.String(), "-", "")
}

const (
	RoleAdmin  = "admin"
	RoleMember = "member"

	// UserSourceVirtual marks a hidden service identity owned by a virtual
	// token. These identities own conversations/tasks but never log in.
	UserSourceVirtual = "virtual"

	SourceWeb   = "web"
	SourceLark  = "lark"
	SourceMCP   = "mcp"
	SourceA2A   = "a2a"
	SourceDev   = "dev"
	SourceAgent = "agent"

	AgentStatusOnline  = "online"
	AgentStatusOffline = "offline"
	AgentStatusError   = "error"
	AgentStatusUnknown = "unknown"

	AuthTypeNone   = "none"
	AuthTypeBearer = "bearer"
	AuthTypeHeader = "header"

	// AgentAccessOpen lets every active user use an agent; a deny entry still
	// wins. AgentAccessRestricted only lets users with an allow entry in.
	AgentAccessOpen       = "open"
	AgentAccessRestricted = "restricted"
	// AgentAccessAllow / AgentAccessDeny are the two effects of an ACL entry.
	AgentAccessAllow = "allow"
	AgentAccessDeny  = "deny"
	// AccessSubjectUser / AccessSubjectGroup are the two kinds of ACL rule: a
	// direct user entry or a group entry expanded to its members.
	AccessSubjectUser  = "user"
	AccessSubjectGroup = "group"

	LarkAppModeWS      = "ws"
	LarkAppModeWebhook = "webhook"

	LarkAppStatusInactive   = "inactive"
	LarkAppStatusConnecting = "connecting"
	LarkAppStatusActive     = "active"
	LarkAppStatusError      = "error"

	TurnQueued        = "queued"
	TurnRunning       = "running"
	TurnCompleted     = "completed"
	TurnFailed        = "failed"
	TurnCanceled      = "canceled"
	TurnInputRequired = "input_required"

	UsageSourceReported = "reported"
	UsageSourceUnknown  = "unknown"

	AuditOutcomeSuccess = "success"
	AuditOutcomeFailure = "failure"

	ScopeAgentsRead = "agents:read"
	ScopeChatWrite  = "chat:write"
	ScopeTasksRead  = "tasks:read"
	ScopeMCPTools   = "mcp:tools"
)

// User is a hub identity, created by Lark OAuth or by a Lark bot message.
type User struct {
	ID          string     `json:"id"`
	LarkOpenID  string     `json:"open_id"`
	LarkUnionID string     `json:"union_id,omitempty"`
	LarkUserID  string     `json:"user_id,omitempty"`
	Name        string     `json:"name"`
	AvatarURL   string     `json:"avatar_url"`
	Email       string     `json:"email"`
	TenantKey   string     `json:"tenant_key,omitempty"`
	Role        string     `json:"role"`
	Source      string     `json:"source"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
}

func (u User) IsAdmin() bool { return u.Role == RoleAdmin }

// IsServiceIdentity reports whether the row is a hidden virtual-token actor
// rather than a human user.
func (u User) IsServiceIdentity() bool { return u.Source == UserSourceVirtual }

// UserBrief is the compact user projection used by ACL lists and the admin user
// picker: enough to render a chip and label admins/members and Lark accounts,
// without leaking tenant keys or union ids.
type UserBrief struct {
	ID          string     `json:"id"`
	LarkOpenID  string     `json:"open_id"`
	LarkUnionID string     `json:"union_id"`
	LarkUserID  string     `json:"lark_user_id"`
	Name        string     `json:"name"`
	Email       string     `json:"email"`
	AvatarURL   string     `json:"avatar_url"`
	Role        string     `json:"role"`
	Source      string     `json:"source"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
}

// Brief projects a full user onto the compact ACL/admin representation.
func Brief(u User) UserBrief {
	return UserBrief{
		ID:          u.ID,
		LarkOpenID:  u.LarkOpenID,
		LarkUnionID: u.LarkUnionID,
		LarkUserID:  u.LarkUserID,
		Name:        u.Name,
		Email:       u.Email,
		AvatarURL:   u.AvatarURL,
		Role:        u.Role,
		Source:      u.Source,
		Status:      u.Status,
		CreatedAt:   u.CreatedAt,
		LastLoginAt: u.LastLoginAt,
	}
}

// Session is a browser session. TokenHash and CSRFHash are never serialized.
type Session struct {
	ID         string    `json:"id"`
	UserID     string    `json:"user_id"`
	TokenHash  string    `json:"-"`
	CSRFHash   string    `json:"-"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	RevokedAt  time.Time `json:"revoked_at,omitempty"`
}

// OAuthState is a one-time OAuth state record.
type OAuthState struct {
	ID        string    `json:"id"`
	StateHash string    `json:"-"`
	ReturnTo  string    `json:"return_to"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Consumed  time.Time `json:"consumed_at,omitempty"`
}

// Agent is a registered A2A agent.
type Agent struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	URL             string `json:"url"`
	CardURL         string `json:"card_url"`
	CardJSON        string `json:"card_json,omitempty"`
	ProtocolVersion string `json:"protocol_version"`
	Transport       string `json:"transport"`
	Status          string `json:"status"`
	StatusDetail    string `json:"status_detail"`
	AccessMode      string `json:"access_mode"`
	AuthType        string `json:"auth_type"`
	AuthHeaderName  string `json:"auth_header_name"`
	AuthSecretEnc   string `json:"-"`
	// A2ACLIEnabled controls the inbound a2a CLI endpoint; it defaults to true.
	A2ACLIEnabled bool `json:"a2a_cli_enabled"`
	// SourceID/source_ref link an agent to a discovered directory (kagent).
	// SourceName/SourceKind are populated by the repository join for display.
	SourceID        string     `json:"source_id,omitempty"`
	SourceRef       string     `json:"source_ref,omitempty"`
	SourceState     string     `json:"source_state,omitempty"`
	SourceMeta      string     `json:"-"`
	SourceName      string     `json:"source_name,omitempty"`
	SourceKind      string     `json:"source_kind,omitempty"`
	SourceClusterID string     `json:"source_cluster_id,omitempty"`
	CreatedBy       string     `json:"created_by,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	LastCheckedAt   *time.Time `json:"last_checked_at,omitempty"`
}

// PinnedInterfaceURL returns the JSON-RPC endpoint the A2A client must dial when
// the agent comes from a discovered source. kagent cards advertise the public
// gateway URL even when the hub talks to the controller directly, so a linked
// agent pins the interface to its own URL.
func (a Agent) PinnedInterfaceURL() string {
	if a.SourceID == "" {
		return ""
	}
	return a.URL
}

// AgentAccessEntry is one user rule of an agent ACL. Effect is
// AgentAccessAllow or AgentAccessDeny; a deny entry always wins over an allow
// entry and over the open mode. User is resolved on read.
type AgentAccessEntry struct {
	AgentID   string    `json:"agent_id"`
	UserID    string    `json:"user_id"`
	Effect    string    `json:"effect"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	User      UserBrief `json:"user"`
}

// UserGroup is an admin-managed set of hub users used by agent ACLs. A group
// flagged IsDefault receives every newly created user automatically, which is
// how a fresh Feishu user gets access to the agents that already allow the
// group.
type UserGroup struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	IsDefault   bool      `json:"is_default"`
	MemberCount int       `json:"member_count"`
	AgentCount  int       `json:"agent_count"`
	CreatedBy   string    `json:"created_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// UserGroupBrief is the compact group projection embedded in ACL responses.
type UserGroupBrief struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	MemberCount int    `json:"member_count"`
}

// AgentGroupAccessEntry is one group rule of an agent ACL. A deny entry always
// wins over an allow entry and over the open mode. Group is resolved on read.
type AgentGroupAccessEntry struct {
	AgentID   string         `json:"agent_id"`
	GroupID   string         `json:"group_id"`
	Effect    string         `json:"effect"`
	CreatedBy string         `json:"created_by,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
	Group     UserGroupBrief `json:"group"`
}

// LarkApp is a registered Lark/Feishu app bot. Secrets are never serialized.
type LarkApp struct {
	ID                   string    `json:"id"`
	Name                 string    `json:"name"`
	AppID                string    `json:"app_id"`
	AppSecretEnc         string    `json:"-"`
	VerificationTokenEnc string    `json:"-"`
	EncryptKeyEnc        string    `json:"-"`
	Mode                 string    `json:"mode"`
	Brand                string    `json:"brand"`
	UseForLogin          bool      `json:"use_for_login"`
	DefaultAgentID       string    `json:"default_agent_id,omitempty"`
	AgentIDsJSON         string    `json:"-"`
	BotOpenID            string    `json:"bot_open_id"`
	BotName              string    `json:"bot_name"`
	Status               string    `json:"status"`
	StatusDetail         string    `json:"status_detail"`
	Enabled              bool      `json:"enabled"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// Conversation groups turns between one user and one agent.
type Conversation struct {
	ID           string    `json:"id"`
	UserID       string    `json:"user_id"`
	AgentID      string    `json:"agent_id"`
	Title        string    `json:"title"`
	Source       string    `json:"source"`
	LarkAppID    string    `json:"lark_app_id,omitempty"`
	LarkChatID   string    `json:"lark_chat_id,omitempty"`
	LarkThreadID string    `json:"lark_thread_id,omitempty"`
	ContextID    string    `json:"context_id,omitempty"`
	TaskID       string    `json:"task_id,omitempty"`
	State        string    `json:"state"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	// RunningTurn and QueuedTurnCount are display-only activity derived from
	// the turns table; they are not columns of conversations.
	RunningTurn     bool `json:"-"`
	QueuedTurnCount int  `json:"-"`
}

// Message is one stored chat message.
type Message struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	Role           string    `json:"role"`
	Content        string    `json:"content"`
	PartsJSON      string    `json:"parts,omitempty"`
	A2ATaskID      string    `json:"a2a_task_id,omitempty"`
	TraceID        string    `json:"trace_id,omitempty"`
	UsageJSON      string    `json:"usage,omitempty"`
	ToolsJSON      string    `json:"tools,omitempty"`
	ThoughtsJSON   string    `json:"thoughts,omitempty"`
	ErrorCode      string    `json:"error_code,omitempty"`
	ErrorMessage   string    `json:"error_message,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// Turn is a single in-flight or finished turn.
type Turn struct {
	ID             string     `json:"id"`
	ConversationID string     `json:"conversation_id"`
	UserID         string     `json:"user_id"`
	AgentID        string     `json:"agent_id"`
	State          string     `json:"state"`
	TraceID        string     `json:"trace_id"`
	TaskID         string     `json:"task_id"`
	ContextID      string     `json:"context_id"`
	UserMessageID  string     `json:"-"`
	StartedAt      time.Time  `json:"started_at"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
}

// APIToken is a personal access token used for the MCP gateway.
type APIToken struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	TokenHash  string     `json:"-"`
	ScopesJSON string     `json:"scopes"`
	AgentIDs   string     `json:"agent_ids"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// VirtualToken is an admin-managed, locally verified token for machine
// integrations. It belongs to a hidden service identity and grants only the
// explicitly listed agents.
type VirtualToken struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Prefix      string     `json:"prefix"`
	TokenHash   string     `json:"-"`
	ActorUserID string     `json:"-"`
	CreatedBy   string     `json:"-"`
	AgentIDs    []string   `json:"agent_ids"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

// LarkChatBinding optionally overrides the agent for a Lark chat.
type LarkChatBinding struct {
	ID        string    `json:"id"`
	LarkAppID string    `json:"lark_app_id"`
	ChatID    string    `json:"chat_id"`
	UserID    string    `json:"user_id,omitempty"`
	AgentID   string    `json:"agent_id,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// LarkEvent de-duplicates inbound Lark events.
type LarkEvent struct {
	EventID    string    `json:"event_id"`
	AppID      string    `json:"app_id"`
	EventType  string    `json:"event_type"`
	ReceivedAt time.Time `json:"received_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// Attachment is one inbound Lark file saved to object storage. The bytes live
// under Bucket/ObjectKey; this row is the ownership and lookup record.
type Attachment struct {
	ID             string    `json:"id"`
	UserID         string    `json:"user_id"`
	ConversationID string    `json:"conversation_id,omitempty"`
	MessageID      string    `json:"message_id,omitempty"`
	Source         string    `json:"source"`
	LarkAppID      string    `json:"-"`
	LarkChatID     string    `json:"-"`
	LarkThreadID   string    `json:"-"`
	LarkMessageID  string    `json:"-"`
	LarkFileKey    string    `json:"-"`
	ResourceType   string    `json:"resource_type"`
	Kind           string    `json:"kind"`
	Name           string    `json:"name"`
	MIME           string    `json:"mime"`
	SizeBytes      int64     `json:"size_bytes"`
	SHA256         string    `json:"sha256"`
	Bucket         string    `json:"-"`
	ObjectKey      string    `json:"object_key"`
	CreatedAt      time.Time `json:"created_at"`
}

// MCPServer is an upstream MCP server linked to an agent.
type MCPServer struct {
	ID               string     `json:"id"`
	AgentID          string     `json:"agent_id"`
	Name             string     `json:"name"`
	URL              string     `json:"url"`
	HeadersEnc       string     `json:"-"`
	Enabled          bool       `json:"enabled"`
	ToolsJSON        string     `json:"tools,omitempty"`
	ToolsRefreshedAt *time.Time `json:"tools_refreshed_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// ToolCall records one observed tool invocation.
type ToolCall struct {
	ID             string    `json:"id"`
	UserID         string    `json:"user_id,omitempty"`
	AgentID        string    `json:"agent_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	TurnID         string    `json:"turn_id,omitempty"`
	Source         string    `json:"source"`
	ToolName       string    `json:"tool_name"`
	Status         string    `json:"status"`
	DurationMS     int       `json:"duration_ms"`
	TraceID        string    `json:"trace_id,omitempty"`
	DetailJSON     string    `json:"detail,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// UsageEvent records token usage for one turn.
type UsageEvent struct {
	ID             string    `json:"id"`
	UserID         string    `json:"user_id,omitempty"`
	AgentID        string    `json:"agent_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	TurnID         string    `json:"turn_id,omitempty"`
	Source         string    `json:"source"`
	InputTokens    int       `json:"input_tokens"`
	OutputTokens   int       `json:"output_tokens"`
	TotalTokens    int       `json:"total_tokens"`
	UsageSource    string    `json:"usage_source"`
	ToolsJSON      string    `json:"tools,omitempty"`
	TraceID        string    `json:"trace_id,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// AuditLog is an append-only auth/management audit record.
type AuditLog struct {
	ID          string    `json:"id"`
	ActorUserID string    `json:"actor_user_id,omitempty"`
	ActorType   string    `json:"actor_type"`
	Action      string    `json:"action"`
	TargetType  string    `json:"target_type,omitempty"`
	TargetID    string    `json:"target_id,omitempty"`
	Outcome     string    `json:"outcome"`
	Reason      string    `json:"reason,omitempty"`
	IP          string    `json:"ip,omitempty"`
	UserAgent   string    `json:"user_agent,omitempty"`
	DetailJSON  string    `json:"detail,omitempty"`
	TraceID     string    `json:"trace_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}
