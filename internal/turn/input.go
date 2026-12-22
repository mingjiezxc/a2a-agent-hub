package turn

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// InputRequestKind identifies a structured pause request from an A2A agent.
type InputRequestKind string

const (
	InputRequestToolApproval InputRequestKind = "tool_approval"
	InputRequestAskUser      InputRequestKind = "ask_user"
	// InputRequestUnknown covers request types this build cannot answer (for
	// example a newer extension version or a malformed payload). The UI only
	// offers cancellation for it.
	InputRequestUnknown InputRequestKind = "unknown"
)

// ToolApprovalRequest is one tool call waiting for a human decision.
type ToolApprovalRequest struct {
	ID     string          `json:"id"`
	CallID string          `json:"call_id,omitempty"`
	Name   string          `json:"name"`
	Args   json.RawMessage `json:"args,omitempty"`
}

// AskUserQuestion is one question of an ask_user request. Choices empty means
// a free-text answer; Multiple only applies when Choices is non-empty.
type AskUserQuestion struct {
	Question string   `json:"question"`
	Choices  []string `json:"choices,omitempty"`
	Multiple bool     `json:"multiple,omitempty"`
}

// InputRequest is a protocol-independent description of what a paused A2A
// task is waiting for. RecordID is the Hub-owned row id and is never part of
// the protocol payload.
type InputRequest struct {
	RecordID    string                `json:"record_id,omitempty"`
	Kind        InputRequestKind      `json:"kind"`
	ID          string                `json:"id,omitempty"`
	Hint        string                `json:"hint,omitempty"`
	Text        string                `json:"text,omitempty"`
	TaskID      string                `json:"task_id"`
	ContextID   string                `json:"context_id,omitempty"`
	AskedBy     string                `json:"asked_by,omitempty"`
	Tools       []ToolApprovalRequest `json:"tools,omitempty"`
	Questions   []AskUserQuestion     `json:"questions,omitempty"`
	UnknownType string                `json:"unknown_type,omitempty"`
	// Raw keeps the original extension payload for diagnostics and for
	// preserving fields this build does not understand. It is not rendered.
	Raw json.RawMessage `json:"raw,omitempty"`
}

// ToolApprovalDecision is one decision for a ToolApprovalRequest.
type ToolApprovalDecision struct {
	ID              string `json:"id"`
	Approved        bool   `json:"approved"`
	RejectionReason string `json:"rejection_reason,omitempty"`
}

// InputDecision is a user's answer to an InputRequest.
type InputDecision struct {
	Kind      InputRequestKind       `json:"kind"`
	RequestID string                 `json:"request_id,omitempty"`
	Approvals []ToolApprovalDecision `json:"approvals,omitempty"`
	Answers   [][]string             `json:"answers,omitempty"`
	// Note is an optional free-form remark submitted with the decision. It is
	// kept out of the structured kagent HITL payload (which has no note field)
	// and delivered to the agent by the compatibility rules in internal/a2a.
	Note   string `json:"note,omitempty"`
	Action string `json:"action,omitempty"`
}

// InputRecord is one persisted waiting request. It is intentionally separate
// from InputRequest: the record carries Hub routing/ownership fields and the
// lifecycle status that the protocol does not know about.
type InputRecord struct {
	ID             string
	TurnID         string
	ConversationID string
	UserID         string
	AgentID        string
	TaskID         string
	ContextID      string
	Request        InputRequest
	Status         string
	LarkAppID      string
	LarkChatID     string
	LarkThreadID   string
	LarkMessageID  string
	// LarkCardID/LarkCardSeq locate the CardKit card entity and its last used
	// sequence so a callback can update the original streaming card in place.
	LarkCardID     string
	LarkCardSeq    int64
	AnsweredTurnID string
	Decision       *InputDecision
	CreatedAt      time.Time
	AnsweredAt     *time.Time
}

// Input record lifecycle statuses.
const (
	InputStatusOpen       = "open"
	InputStatusAnswered   = "answered"
	InputStatusCanceled   = "canceled"
	InputStatusSuperseded = "superseded"
)

// Interactive reports whether a source has a UI that can render a structured
// pause request. Inbound A2A CLI and MCP calls are deliberately excluded so
// their existing plain-text continuation keeps working.
func (s Source) Interactive() bool {
	return s == SourceWeb || s == SourceLark
}

const (
	maxRejectionReasonChars = 2000
	maxFreeTextChars        = 4000
	maxChoiceChars          = 200
	maxDecisionNoteChars    = 2000
)

// ValidateInputDecision checks a decision against the stored request. The
// check is deliberately strict: an omitted tool would otherwise read as
// approval (the runtime refuses it, but failing here gives the user a clear
// error), and ask_user answers are paired to questions positionally.
func ValidateInputDecision(req *InputRequest, decision *InputDecision) error {
	if req == nil {
		return fmt.Errorf("缺少待处理的输入请求")
	}
	if decision == nil {
		return fmt.Errorf("缺少用户决定")
	}
	if decision.Kind != "" && decision.Kind != req.Kind {
		return fmt.Errorf("决定类型与请求不一致")
	}
	if utf8.RuneCountInString(strings.TrimSpace(decision.Note)) > maxDecisionNoteChars {
		return fmt.Errorf("备注过长")
	}
	switch req.Kind {
	case InputRequestToolApproval:
		return validateToolApproval(req, decision)
	case InputRequestAskUser:
		return validateAskUser(req, decision)
	default:
		return fmt.Errorf("该请求类型暂不支持提交决定")
	}
}

func validateToolApproval(req *InputRequest, decision *InputDecision) error {
	if len(req.Tools) == 0 {
		return fmt.Errorf("工具审批请求缺少工具")
	}
	want := make(map[string]struct{}, len(req.Tools))
	for _, tool := range req.Tools {
		if strings.TrimSpace(tool.ID) == "" {
			return fmt.Errorf("工具审批请求缺少工具 id")
		}
		want[tool.ID] = struct{}{}
	}
	if len(decision.Approvals) != len(req.Tools) {
		return fmt.Errorf("必须对每个工具给出且仅给出一个决定")
	}
	seen := make(map[string]struct{}, len(decision.Approvals))
	for _, approval := range decision.Approvals {
		if strings.TrimSpace(approval.ID) == "" {
			return fmt.Errorf("工具决定缺少 id")
		}
		if _, ok := want[approval.ID]; !ok {
			return fmt.Errorf("工具决定包含未知工具")
		}
		if _, dup := seen[approval.ID]; dup {
			return fmt.Errorf("工具决定重复")
		}
		seen[approval.ID] = struct{}{}
		if !approval.Approved && utf8.RuneCountInString(approval.RejectionReason) > maxRejectionReasonChars {
			return fmt.Errorf("拒绝原因过长")
		}
	}
	return nil
}

func validateAskUser(req *InputRequest, decision *InputDecision) error {
	if len(req.Questions) == 0 {
		return fmt.Errorf("提问请求缺少问题")
	}
	if req.ID == "" {
		return fmt.Errorf("提问请求缺少关联 id")
	}
	if decision.RequestID != req.ID {
		return fmt.Errorf("提问回答与请求不匹配")
	}
	if len(decision.Answers) != len(req.Questions) {
		return fmt.Errorf("必须回答全部问题")
	}
	for i, answer := range decision.Answers {
		question := req.Questions[i]
		if len(answer) == 0 {
			return fmt.Errorf("第 %d 个问题尚未回答", i+1)
		}
		seen := make(map[string]struct{}, len(answer))
		for _, value := range answer {
			if utf8.RuneCountInString(value) > maxFreeTextChars {
				return fmt.Errorf("第 %d 个问题的回答过长", i+1)
			}
			if _, dup := seen[value]; dup {
				return fmt.Errorf("第 %d 个问题的回答重复", i+1)
			}
			seen[value] = struct{}{}
		}
		if question.Multiple {
			// A multi-select question still cannot be answered with an empty
			// array; the check above covers that.
			if len(question.Choices) == 0 {
				// Free text with multiple=true has no defined meaning; only
				// the first value is accepted to keep the answer unambiguous.
				if len(answer) > 1 {
					return fmt.Errorf("第 %d 个问题只能填写一个回答", i+1)
				}
				continue
			}
		} else if len(answer) > 1 {
			return fmt.Errorf("第 %d 个问题只能选择一项", i+1)
		}
		if len(question.Choices) == 0 {
			if strings.TrimSpace(answer[0]) == "" {
				return fmt.Errorf("第 %d 个问题尚未填写", i+1)
			}
			continue
		}
		allowed := make(map[string]struct{}, len(question.Choices))
		for _, choice := range question.Choices {
			allowed[choice] = struct{}{}
		}
		for _, value := range answer {
			if _, ok := allowed[value]; !ok {
				return fmt.Errorf("第 %d 个问题的选项无效", i+1)
			}
		}
	}
	return nil
}

// DecisionSummary renders the human-readable message that is stored as the
// user's message and sent beside the structured payload.
func DecisionSummary(req *InputRequest, decision *InputDecision) string {
	if req == nil || decision == nil {
		return ""
	}
	switch req.Kind {
	case InputRequestToolApproval:
		names := make(map[string]string, len(req.Tools))
		for _, tool := range req.Tools {
			names[tool.ID] = tool.Name
		}
		var b strings.Builder
		for _, approval := range decision.Approvals {
			name := names[approval.ID]
			if name == "" {
				name = approval.ID
			}
			if approval.Approved {
				fmt.Fprintf(&b, "已批准工具：%s\n", name)
				continue
			}
			fmt.Fprintf(&b, "已拒绝工具：%s", name)
			if reason := strings.TrimSpace(approval.RejectionReason); reason != "" {
				fmt.Fprintf(&b, "（原因：%s）", oneLineText(reason))
			}
			b.WriteString("\n")
		}
		return appendDecisionNote(strings.TrimSpace(b.String()), decision.Note)
	case InputRequestAskUser:
		var b strings.Builder
		for i, answers := range decision.Answers {
			if i > 0 {
				b.WriteString("\n")
			}
			question := ""
			if i < len(req.Questions) {
				question = strings.TrimSpace(req.Questions[i].Question)
			}
			if question == "" {
				question = fmt.Sprintf("问题 %d", i+1)
			}
			fmt.Fprintf(&b, "%s：%s", oneLineText(question), oneLineText(strings.Join(answers, "、")))
		}
		return appendDecisionNote(strings.TrimSpace(b.String()), decision.Note)
	default:
		return ""
	}
}

// appendDecisionNote adds the optional remark to a decision summary so the
// stored user message and the accompanying A2A text carry it.
func appendDecisionNote(summary, note string) string {
	note = strings.TrimSpace(note)
	if note == "" {
		return summary
	}
	if summary == "" {
		return "备注：" + note
	}
	return summary + "\n备注：" + note
}

func oneLineText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// FillDecisionIDs copies correlation fields from the stored request into a
// decision when the transport did not set them. It never overwrites a value
// that conflicts with the request, so validation can reject mismatches.
func FillDecisionIDs(req *InputRequest, decision *InputDecision) {
	if req == nil || decision == nil {
		return
	}
	if decision.Kind == "" {
		decision.Kind = req.Kind
	}
	if req.Kind == InputRequestAskUser && decision.RequestID == "" {
		decision.RequestID = req.ID
	}
}

// InputRecordDTO is the public shape of a pending request used by the Web API
// and the Lark handler. Waiting marks a legacy input_required turn that has no
// structured request; it is filled by the chat service.
type InputRecordDTO struct {
	ID             string                `json:"id"`
	TurnID         string                `json:"turn_id"`
	ConversationID string                `json:"conversation_id"`
	Kind           string                `json:"kind"`
	Hint           string                `json:"hint,omitempty"`
	Text           string                `json:"text,omitempty"`
	AskedBy        string                `json:"asked_by,omitempty"`
	Tools          []ToolApprovalRequest `json:"tools,omitempty"`
	Questions      []AskUserQuestion     `json:"questions,omitempty"`
	CreatedAt      time.Time             `json:"created_at"`
}

// DTO converts a record to the browser/handler shape.
func (r *InputRecord) DTO() *InputRecordDTO {
	if r == nil {
		return nil
	}
	dto := r.Request.DTO()
	if dto == nil {
		dto = &InputRecordDTO{}
	}
	dto.ID = r.ID
	dto.TurnID = r.TurnID
	dto.ConversationID = r.ConversationID
	dto.CreatedAt = r.CreatedAt
	return dto
}

// DTO converts a request to the browser/handler shape. RecordID is the Hub
// row id used to answer the request; the protocol correlation id is not
// exposed to the UI.
func (r *InputRequest) DTO() *InputRecordDTO {
	if r == nil {
		return nil
	}
	return &InputRecordDTO{
		ID:        r.RecordID,
		Kind:      string(r.Kind),
		Hint:      r.Hint,
		Text:      r.Text,
		AskedBy:   r.AskedBy,
		Tools:     r.Tools,
		Questions: r.Questions,
	}
}
