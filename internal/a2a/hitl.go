package a2a

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// kagentHITLExtensionKey is the versioned A2A message extension kagent uses to
// pause a task for tool approval or a user question. The client must request
// it per call (A2A-Extensions header) and the response message must declare it
// in Extensions as well as in Metadata; without either, kagent treats the
// answer as ordinary text.
const kagentHITLExtensionKey = "https://kagent.dev/extensions/hitl/v1"

const (
	hitlTypeToolApprovalRequest = "tool_approval_request"
	hitlTypeAskUserRequest      = "ask_user_request"
)

// SupportsHITL reports whether the agent card advertises the kagent HITL
// extension. Only cards that declare it receive the activation header.
func SupportsHITL(card *a2a.AgentCard) bool {
	return hasAgentExtension(card, kagentHITLExtensionKey)
}

func hasAgentExtension(card *a2a.AgentCard, uri string) bool {
	if card == nil {
		return false
	}
	for _, ext := range card.Capabilities.Extensions {
		if ext.URI == uri {
			return true
		}
	}
	return false
}

// ParseHITLRequest reads the structured pause payload of a status message.
//
// found is false when the message does not carry a HITL payload at all (a
// legacy text-only input-required pause). A payload that is present but
// malformed, or whose type this build does not understand, is returned as an
// unknown request so the UI can still show the pause and offer cancellation
// instead of silently dropping it. The kagent runtime ignores metadata that
// the message does not declare in Extensions, so a missing declaration is
// treated the same way: no usable payload.
func ParseHITLRequest(msg *a2a.Message) (*turn.InputRequest, bool) {
	if msg == nil || !declaresHITL(msg.Extensions) {
		return nil, false
	}
	rawValue, ok := msg.Metadata[kagentHITLExtensionKey]
	if !ok || rawValue == nil {
		return nil, false
	}
	raw, err := json.Marshal(rawValue)
	if err != nil {
		return unknownHITL("", msg), true
	}
	payload := asMap(rawValue)
	if payload == nil {
		return unknownHITL("", msg), true
	}
	req := &turn.InputRequest{
		Text: statusMessageText(msg),
		Raw:  raw,
	}
	if hint := strings.TrimSpace(strFromAny(payload["hint"])); hint != "" {
		req.Hint = hint
	}
	req.AskedBy = nestedSubagent(payload["nested"])

	switch strings.TrimSpace(strFromAny(payload["type"])) {
	case hitlTypeToolApprovalRequest:
		nestedTools, ok := nestedToolList(payload["nested"])
		toolsValue := payload["tools"]
		if ok && len(nestedTools) > 0 {
			toolsValue = nestedTools
		}
		tools, ok := parseHITLTools(toolsValue)
		if !ok || len(tools) == 0 {
			return hitlUnknownWith(req, hitlTypeToolApprovalRequest), true
		}
		req.Kind = turn.InputRequestToolApproval
		req.Tools = tools
		return req, true

	case hitlTypeAskUserRequest:
		questions, ok := parseHITLQuestions(payload["questions"])
		if !ok || len(questions) == 0 {
			return hitlUnknownWith(req, hitlTypeAskUserRequest), true
		}
		id := strings.TrimSpace(strFromAny(payload["id"]))
		if id == "" {
			// A nested ask_user is correlated by its coupling tool id.
			if nestedTools, ok := nestedToolList(payload["nested"]); ok && len(nestedTools) > 0 {
				if tool, ok := parseHITLTool(asMap(nestedTools[0])); ok {
					id = tool.ID
				}
			}
		}
		if id == "" {
			return hitlUnknownWith(req, hitlTypeAskUserRequest), true
		}
		req.Kind = turn.InputRequestAskUser
		req.ID = id
		req.Questions = questions
		return req, true

	default:
		return hitlUnknownWith(req, strings.TrimSpace(strFromAny(payload["type"]))), true
	}
}

func unknownHITL(kind string, msg *a2a.Message) *turn.InputRequest {
	return hitlUnknownWith(&turn.InputRequest{Text: statusMessageText(msg)}, kind)
}

func hitlUnknownWith(req *turn.InputRequest, kind string) *turn.InputRequest {
	req.Kind = turn.InputRequestUnknown
	req.UnknownType = kind
	req.Tools = nil
	req.Questions = nil
	return req
}

func declaresHITL(extensions []string) bool {
	for _, uri := range extensions {
		if uri == kagentHITLExtensionKey {
			return true
		}
	}
	return false
}

func nestedSubagent(v any) string {
	nested := asMap(v)
	if nested == nil {
		return ""
	}
	return strings.TrimSpace(strFromAny(nested["subagent_name"]))
}

func nestedToolList(v any) ([]any, bool) {
	nested := asMap(v)
	if nested == nil {
		return nil, false
	}
	list := listFromAny(nested["tools"])
	if len(list) == 0 {
		return nil, false
	}
	return list, true
}

func parseHITLTools(v any) ([]turn.ToolApprovalRequest, bool) {
	list := listFromAny(v)
	if len(list) == 0 {
		return nil, false
	}
	out := make([]turn.ToolApprovalRequest, 0, len(list))
	for _, entry := range list {
		tool, ok := parseHITLTool(asMap(entry))
		if !ok {
			return nil, false
		}
		out = append(out, tool)
	}
	return out, true
}

func parseHITLTool(m map[string]any) (turn.ToolApprovalRequest, bool) {
	if m == nil {
		return turn.ToolApprovalRequest{}, false
	}
	tool := turn.ToolApprovalRequest{
		ID:     strings.TrimSpace(strFromAny(m["id"])),
		CallID: strings.TrimSpace(strFromAny(m["call_id"])),
		Name:   strings.TrimSpace(strFromAny(m["name"])),
	}
	if tool.ID == "" || tool.Name == "" {
		return turn.ToolApprovalRequest{}, false
	}
	if args, ok := m["args"]; ok && args != nil {
		raw, err := json.Marshal(args)
		if err != nil {
			return turn.ToolApprovalRequest{}, false
		}
		tool.Args = raw
	}
	return tool, true
}

func parseHITLQuestions(v any) ([]turn.AskUserQuestion, bool) {
	list := listFromAny(v)
	if len(list) == 0 {
		return nil, false
	}
	out := make([]turn.AskUserQuestion, 0, len(list))
	for _, entry := range list {
		m := asMap(entry)
		if m == nil {
			// Preserve positional pairing: an unreadable entry still needs a
			// slot so later answers are not shifted onto the wrong question.
			out = append(out, turn.AskUserQuestion{})
			continue
		}
		question := turn.AskUserQuestion{
			Question: strings.TrimSpace(strFromAny(m["question"])),
			Multiple: truthy(m["multiple"]),
		}
		if choices := listFromAny(m["choices"]); len(choices) > 0 {
			for _, choice := range choices {
				value := strFromAny(choice)
				if value == "" {
					continue
				}
				question.Choices = append(question.Choices, value)
			}
		}
		out = append(out, question)
	}
	return out, true
}

func statusMessageText(msg *a2a.Message) string {
	if msg == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range msg.Parts {
		if part == nil {
			continue
		}
		if IsThoughtPart(part) {
			continue
		}
		if text := part.Text(); text != "" {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteString("\n")
			}
			b.WriteString(text)
		}
	}
	return strings.TrimSpace(b.String())
}

// HITLPayload builds the structured response payload for a claimed decision.
// The caller should have validated it with turn.ValidateInputDecision first;
// this function validates again so a direct caller cannot emit a malformed
// approval.
func HITLPayload(req *turn.InputRequest, decision *turn.InputDecision) (map[string]any, error) {
	if req == nil || decision == nil {
		return nil, fmt.Errorf("缺少请求或决定")
	}
	turn.FillDecisionIDs(req, decision)
	if err := turn.ValidateInputDecision(req, decision); err != nil {
		return nil, err
	}
	switch req.Kind {
	case turn.InputRequestToolApproval:
		byID := make(map[string]turn.ToolApprovalDecision, len(decision.Approvals))
		for _, approval := range decision.Approvals {
			byID[approval.ID] = approval
		}
		approvals := make([]map[string]any, 0, len(req.Tools))
		note := strings.TrimSpace(decision.Note)
		// kagent HITL v1 has no free-form note field. A rejected call already
		// carries a reason to the model, so attach the note there. When every
		// call is approved, the note travels as an automatic follow-up turn
		// created by the chat service; this payload stays unchanged so the
		// runtime never receives an unknown field.
		noteAttached := false
		for _, tool := range req.Tools {
			approval := byID[tool.ID]
			entry := map[string]any{
				"id":       tool.ID,
				"approved": approval.Approved,
			}
			if reason := strings.TrimSpace(approval.RejectionReason); !approval.Approved && reason != "" {
				entry["rejection_reason"] = reason
			}
			if note != "" && !approval.Approved && !noteAttached {
				existing, _ := entry["rejection_reason"].(string)
				if existing == "" {
					entry["rejection_reason"] = "备注：" + note
				} else {
					entry["rejection_reason"] = existing + "\n备注：" + note
				}
				noteAttached = true
			}
			approvals = append(approvals, entry)
		}
		return map[string]any{
			"type":      "tool_approval_response",
			"approvals": approvals,
		}, nil
	case turn.InputRequestAskUser:
		note := strings.TrimSpace(decision.Note)
		answers := make([]map[string]any, 0, len(decision.Answers))
		for index, answer := range decision.Answers {
			values := append([]string(nil), answer...)
			// kagent reads ask_user only through answers[]; attach the note to
			// the first answer so the resumed turn sees it. The Hub keeps the
			// selected choices and the note apart in its own stored decision.
			if note != "" && index == 0 && len(values) > 0 {
				values[0] = values[0] + "\n备注：" + note
			}
			answers = append(answers, map[string]any{"answer": values})
		}
		return map[string]any{
			"type":    "ask_user_response",
			"id":      req.ID,
			"answers": answers,
		}, nil
	default:
		return nil, fmt.Errorf("该请求类型暂不支持提交决定")
	}
}

// NewDecisionMessage builds the user message that resumes a paused task. The
// HITL URI must appear both in the request header (CallMeta.HITL, handled by
// serviceParams) and in the message's Extensions array; kagent ignores the
// metadata without the latter.
func NewDecisionMessage(text string, req *turn.InputRequest, decision *turn.InputDecision, meta CallMeta) (*a2a.Message, error) {
	if req == nil || decision == nil {
		return nil, fmt.Errorf("缺少请求或决定")
	}
	if strings.TrimSpace(req.TaskID) == "" {
		return nil, fmt.Errorf("暂停任务缺少 task id")
	}
	payload, err := HITLPayload(req, decision)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		text = turn.DecisionSummary(req, decision)
		if strings.TrimSpace(text) == "" {
			text = "已提交决定"
		}
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))
	msg.TaskID = a2a.TaskID(req.TaskID)
	msg.ContextID = req.ContextID
	msg.Extensions = []string{kagentHITLExtensionKey}
	metadata := HubMetadata(meta.UserID, meta.AgentID, meta.TraceID, meta.Traceparent)
	if metadata == nil {
		metadata = make(map[string]any, 1)
	}
	metadata[kagentHITLExtensionKey] = payload
	msg.Metadata = metadata
	return msg, nil
}
