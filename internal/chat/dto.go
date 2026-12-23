package chat

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// DefaultTitle is the placeholder conversation title from docs/api-contract.md.
const DefaultTitle = "新对话"

// ConversationDTO is the public conversation object.
type ConversationDTO struct {
	ID          string    `json:"id"`
	AgentID     string    `json:"agent_id"`
	AgentName   string    `json:"agent_name"`
	Title       string    `json:"title"`
	Source      string    `json:"source"`
	ContextID   *string   `json:"context_id"`
	TaskID      *string   `json:"task_id"`
	LastMessage string    `json:"last_message"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`

	// ActiveTurn is the running turn (if any) and QueuedTurns lists waiting
	// turns in execution order with a 1-based queue_position.
	ActiveTurn  *turnSummary  `json:"active_turn,omitempty"`
	QueuedTurns []turnSummary `json:"queued_turns,omitempty"`

	// PendingInput is the open structured HITL request for this conversation.
	// WaitingForInput is true for any paused last turn, including a legacy
	// input-required pause without a structured payload.
	PendingInput    *turn.InputRecordDTO `json:"pending_input,omitempty"`
	WaitingForInput bool                 `json:"waiting_for_input,omitempty"`

	// Lark fields pass through for bot-managed conversations.
	LarkAppID    string `json:"lark_app_id,omitempty"`
	LarkChatID   string `json:"lark_chat_id,omitempty"`
	LarkThreadID string `json:"lark_thread_id,omitempty"`
}

// turnSummary is one queued/running turn shown in conversation listings.
type turnSummary struct {
	TurnID        string    `json:"turn_id"`
	State         string    `json:"state"`
	Text          string    `json:"text"`
	QueuePosition int       `json:"queue_position,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// MessageDTO is the public message object.
type MessageDTO struct {
	ID             string          `json:"id"`
	ConversationID string          `json:"conversation_id"`
	Role           string          `json:"role"`
	Content        string          `json:"content"`
	Parts          []any           `json:"parts"`
	Usage          turn.Usage      `json:"usage"`
	Tools          []turn.ToolCall `json:"tools"`
	// Thoughts is the reasoning stream captured when the agent marked one.
	Thoughts     string    `json:"thoughts,omitempty"`
	TaskID       string    `json:"task_id,omitempty"`
	TraceID      string    `json:"trace_id"`
	ErrorCode    string    `json:"error_code,omitempty"`
	ErrorMessage string    `json:"error_message,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// ConversationOf converts a joined conversation row to its DTO.
func ConversationOf(c conversationRow) ConversationDTO {
	dto := ConversationDTO{
		ID:           c.ID,
		AgentID:      c.AgentID,
		AgentName:    c.AgentName,
		Title:        c.Title,
		Source:       c.Source,
		LastMessage:  c.LastMessage,
		CreatedAt:    c.CreatedAt,
		UpdatedAt:    c.UpdatedAt,
		LarkAppID:    c.LarkAppID,
		LarkChatID:   c.LarkChatID,
		LarkThreadID: c.LarkThreadID,
	}
	if strings.TrimSpace(c.ContextID) != "" {
		ctxID := c.ContextID
		dto.ContextID = &ctxID
	}
	if strings.TrimSpace(c.TaskID) != "" {
		taskID := c.TaskID
		dto.TaskID = &taskID
	}
	return dto
}

// MessageOf converts a stored message to its DTO.
func MessageOf(m domain.Message) MessageDTO {
	dto := MessageDTO{
		ID:             m.ID,
		ConversationID: m.ConversationID,
		Role:           m.Role,
		Content:        m.Content,
		Parts:          []any{},
		Usage:          turn.Usage{Source: domain.UsageSourceUnknown},
		Tools:          []turn.ToolCall{},
		Thoughts:       m.ThoughtsJSON,
		TaskID:         m.A2ATaskID,
		TraceID:        m.TraceID,
		ErrorCode:      m.ErrorCode,
		ErrorMessage:   m.ErrorMessage,
		CreatedAt:      m.CreatedAt,
	}
	if strings.TrimSpace(m.PartsJSON) != "" {
		var parts []any
		if err := json.Unmarshal([]byte(m.PartsJSON), &parts); err == nil && parts != nil {
			dto.Parts = parts
		}
	}
	if strings.TrimSpace(m.UsageJSON) != "" {
		var u turn.Usage
		if err := json.Unmarshal([]byte(m.UsageJSON), &u); err == nil {
			if u.Source == "" {
				u.Source = domain.UsageSourceUnknown
			}
			dto.Usage = u
		}
	}
	if strings.TrimSpace(m.ToolsJSON) != "" {
		var tools []turn.ToolCall
		if err := json.Unmarshal([]byte(m.ToolsJSON), &tools); err == nil && tools != nil {
			dto.Tools = tools
		}
	}
	return dto
}

func marshalJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}

func marshalUsage(u turn.Usage) string {
	if u.Source == "" {
		u.Source = domain.UsageSourceUnknown
	}
	return marshalJSON(u)
}

func marshalTools(tools []turn.ToolCall) string {
	if tools == nil {
		return "[]"
	}
	return marshalJSON(tools)
}

// marshalToolDetail builds the bounded audit payload for one tool invocation.
func marshalToolDetail(tool turn.ToolCall) string {
	out := make(map[string]any, 3)
	if len(tool.Args) > 0 {
		out["args"] = tool.Args
	}
	if len(tool.Result) > 0 {
		out["result"] = tool.Result
	}
	if tool.Error != "" {
		out["error"] = tool.Error
	}
	if len(out) == 0 {
		return ""
	}
	return marshalJSON(out)
}

// titleFromText derives a short conversation title from the first user message.
func titleFromText(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\n", " "))
	runes := []rune(text)
	if len(runes) > 30 {
		return string(runes[:30]) + "…"
	}
	return text
}

// attachmentPart is the message part persisted for an inbound attachment so
// the console can render and link it without another lookup.
type attachmentPart struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	MIME      string `json:"mime"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256,omitempty"`
	URL       string `json:"url"`
}

// hitlPart is the persisted record of a structured HITL question and the
// user's decision, stored on the decision's user message. The Web transcript
// renders it so the question and selected result stay visible later.
type hitlPart struct {
	Type       string               `json:"type"`
	Status     string               `json:"status"`
	Request    *turn.InputRecordDTO `json:"request"`
	Decision   *turn.InputDecision  `json:"decision,omitempty"`
	AnsweredAt *time.Time           `json:"answered_at,omitempty"`
}

// userMessagePartsJSON renders the stored user-message parts for inbound
// attachments and a HITL decision record. Turns without either keep the
// historical "[]".
func userMessagePartsJSON(atts []turn.Attachment, hitl *hitlPart) string {
	if len(atts) == 0 && hitl == nil {
		return "[]"
	}
	parts := make([]any, 0, len(atts)+1)
	for _, att := range atts {
		url := att.URL
		if url == "" && att.ID != "" {
			url = "/api/attachments/" + att.ID + "/content"
		}
		parts = append(parts, attachmentPart{
			Type:      "attachment",
			ID:        att.ID,
			Name:      att.Name,
			Kind:      att.Kind,
			MIME:      att.MIME,
			SizeBytes: att.SizeBytes,
			SHA256:    att.SHA256,
			URL:       url,
		})
	}
	if hitl != nil {
		parts = append(parts, hitl)
	}
	return marshalJSON(parts)
}
