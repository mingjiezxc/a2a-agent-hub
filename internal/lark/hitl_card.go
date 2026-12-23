package lark

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

const (
	hitlCardActionSubmit = "hitl_submit"
	hitlCardActionCancel = "hitl_cancel"
	hitlFormName         = "hitl_form"
	hitlFormElementID    = "hitl_form"
	// hitlInputMaxLength is the largest max_length CardKit accepts for an
	// input element. Sending 2000 makes cardkit.create fail with code 11310
	// ("max_length exceed the default maximum 1000"), which breaks the whole
	// confirmation card. The Web form still allows 2000 characters.
	hitlInputMaxLength = 1000
)

// InputCardSpec renders one structured pause request as an interactive card.
type InputCardSpec struct {
	Request   *turn.InputRequest
	AgentName string
	WebURL    string
}

type cardForm struct {
	Tag       string `json:"tag"`
	ElementID string `json:"element_id,omitempty"`
	Name      string `json:"name"`
	Elements  []any  `json:"elements"`
}

type cardSelectOption struct {
	Text  cardText `json:"text"`
	Value string   `json:"value"`
}

type cardSelect struct {
	Tag         string             `json:"tag"`
	Name        string             `json:"name"`
	Placeholder *cardText          `json:"placeholder,omitempty"`
	Options     []cardSelectOption `json:"options"`
	Required    bool               `json:"required,omitempty"`
	Width       string             `json:"width,omitempty"`
}

type cardInputField struct {
	Tag         string    `json:"tag"`
	Name        string    `json:"name"`
	Placeholder *cardText `json:"placeholder,omitempty"`
	Label       *cardText `json:"label,omitempty"`
	Required    bool      `json:"required,omitempty"`
	InputType   string    `json:"input_type,omitempty"`
	MaxLength   int       `json:"max_length,omitempty"`
	Width       string    `json:"width,omitempty"`
}

type cardFormSubmitButton struct {
	Tag            string   `json:"tag"`
	Name           string   `json:"name"`
	Text           cardText `json:"text"`
	Type           string   `json:"type,omitempty"`
	FormActionType string   `json:"form_action_type"`
}

// BuildInputRequestCard renders a tool approval or ask_user pause as a Card
// 2.0 form. The form is placed at the body root because Feishu does not allow
// a form inside collapsible_panel/interactive_container. If the complete
// request does not fit the 30 KB card limit, the fallback has NO approve/reject
// controls: approving arguments the reader cannot see is not acceptable.
func BuildInputRequestCard(spec InputCardSpec) (string, error) {
	if spec.Request == nil {
		return "", fmt.Errorf("build input card: nil request")
	}
	request := spec.Request
	if request.Kind == turn.InputRequestUnknown {
		return marshalInputCard(spec, nil, true)
	}
	form, err := buildInputForm(request, "")
	if err != nil {
		return marshalInputCard(spec, nil, true)
	}
	raw, err := marshalInputCard(spec, form, false)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxCardJSONBytes {
		return marshalInputCard(spec, nil, true)
	}
	return raw, nil
}

func marshalInputCard(spec InputCardSpec, form *cardForm, fallback bool) (string, error) {
	request := spec.Request
	agent := strings.TrimSpace(spec.AgentName)
	if agent == "" {
		agent = "Agent"
	}
	title := "需要你确认"
	summary := "需要你确认"
	var intro strings.Builder
	if fallback {
		if request.Kind == turn.InputRequestUnknown {
			intro.WriteString("**Agent 正在等待一种当前 Hub 无法识别的确认。**")
			intro.WriteString("\n请取消任务，或升级 Hub 后重新发起。")
		} else {
			intro.WriteString("**确认内容较长，未在卡片中展示完整参数。**")
			intro.WriteString("\n为避免在看不到完整内容的情况下批准，请到网页控制台查看并提交决定。")
		}
		if request.AskedBy != "" {
			intro.WriteString("\n\n来自子 Agent：" + escapeCardMarkdown(request.AskedBy))
		}
		if spec.WebURL != "" {
			intro.WriteString("\n\n[在网页控制台查看完整内容](" + spec.WebURL + ")")
		}
		summary = "内容过长，请在网页控制台确认"
	} else if request.Kind == turn.InputRequestToolApproval {
		title = "需要你确认后执行"
		summary = "工具执行需要你的批准"
		if request.AskedBy != "" {
			intro.WriteString("来自子 Agent：" + escapeCardMarkdown(request.AskedBy))
		}
	} else {
		title = "Agent 需要你的补充信息"
		summary = "请回答 Agent 的问题"
		if request.AskedBy != "" {
			intro.WriteString("来自子 Agent：" + escapeCardMarkdown(request.AskedBy))
		}
	}
	elements := make([]any, 0, 3)
	if strings.TrimSpace(intro.String()) != "" {
		elements = append(elements, cardMarkdown{Tag: "markdown", Content: intro.String()})
	}
	if form != nil {
		elements = append(elements, *form)
	}
	cancel := cardButton{
		Tag:  "button",
		Text: cardText{Tag: "plain_text", Content: "取消任务"},
		Type: "default",
		Behaviors: []cardBehavior{{
			Type:  "callback",
			Value: map[string]any{"action": hitlCardActionCancel},
		}},
	}
	elements = append(elements, cancel)
	header := &cardHeader{
		Title:    cardText{Tag: "plain_text", Content: title},
		Subtitle: &cardText{Tag: "plain_text", Content: trimToRuneBoundary(agent, cardHeaderMaxBytes)},
		Template: "orange",
	}
	doc := cardDoc{
		Schema: "2.0",
		Config: cardConfig{
			UpdateMulti:   true,
			StreamingMode: false,
			Summary:       &cardSummary{Content: summary},
		},
		Header: header,
	}
	doc.Body.Elements = elements
	raw, err := marshalCard(doc)
	if err != nil {
		return "", err
	}
	if spec.WebURL != "" && !fallback {
		// The web console stays reachable for details and for users who cannot
		// operate the card; keep the link in a compact footer.
		doc.Body.Elements = append(elements, cardMarkdown{
			Tag:      "markdown",
			Content:  "<font color='grey'>也可在 [网页控制台](" + spec.WebURL + ") 处理</font>",
			TextSize: "notation",
		})
		raw, err = marshalCard(doc)
		if err != nil {
			return "", err
		}
	}
	return string(raw), nil
}

// inputHistoryMaxBytes bounds one persistent question/decision record on a
// card so repeated pauses do not grow the card past the platform limit.
const inputHistoryMaxBytes = 3 * 1024

// BuildInputHistoryMarkdown renders the persistent record of a paused request
// and the user's choice. It is inserted above the resumed answer so the
// question and selected result remain visible later on the card. canceled is
// true for a request closed without a decision.
func BuildInputHistoryMarkdown(req *turn.InputRequest, decision *turn.InputDecision, canceled bool) string {
	if req == nil {
		return ""
	}
	title := "需要你确认"
	switch req.Kind {
	case turn.InputRequestToolApproval:
		title = "需要你确认后执行"
	case turn.InputRequestAskUser:
		title = "Agent 需要你的补充信息"
	}
	var b strings.Builder
	b.WriteString("**确认记录 · " + title + "**")
	if askedBy := strings.TrimSpace(req.AskedBy); askedBy != "" {
		b.WriteString("\n\n来自子 Agent：" + escapeCardMarkdown(askedBy))
	}
	prompt := strings.TrimSpace(req.Hint)
	if prompt == "" {
		prompt = strings.TrimSpace(req.Text)
	}
	if prompt != "" {
		duplicate := false
		for _, question := range req.Questions {
			if normalizeCardText(question.Question) == normalizeCardText(prompt) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			b.WriteString("\n\n" + escapeCardMarkdownLines(prompt))
		}
	}
	switch req.Kind {
	case turn.InputRequestToolApproval:
		byID := make(map[string]turn.ToolApprovalDecision, len(req.Tools))
		if decision != nil {
			for _, approval := range decision.Approvals {
				byID[approval.ID] = approval
			}
		}
		for _, tool := range req.Tools {
			name := tool.Name
			if name == "" {
				name = tool.ID
			}
			verdict := "未决定"
			if canceled {
				verdict = "已取消"
			} else if approval, ok := byID[tool.ID]; ok {
				if approval.Approved {
					verdict = "已批准"
				} else {
					verdict = "已拒绝"
					if reason := strings.TrimSpace(approval.RejectionReason); reason != "" {
						verdict += "（原因：" + escapeCardMarkdown(reason) + "）"
					}
				}
			}
			b.WriteString("\n\n**" + escapeCardMarkdown(name) + "** · " + verdict)
			b.WriteString("\n```json\n" + formatInputArgs(tool.Args) + "\n```")
		}
	case turn.InputRequestAskUser:
		for i, question := range req.Questions {
			text := strings.TrimSpace(question.Question)
			if text == "" {
				text = fmt.Sprintf("问题 %d", i+1)
			}
			answer := "（未回答）"
			if canceled {
				answer = "（已取消）"
			} else if decision != nil && i < len(decision.Answers) && len(decision.Answers[i]) > 0 {
				answer = strings.Join(decision.Answers[i], "、")
			}
			b.WriteString("\n\n**" + escapeCardMarkdownLines(text) + "**")
			b.WriteString("\n你的选择：" + escapeCardMarkdownLines(answer))
		}
	}
	if decision != nil {
		if note := strings.TrimSpace(decision.Note); note != "" {
			b.WriteString("\n\n备注：" + escapeCardMarkdownLines(note))
		}
	}
	if canceled {
		b.WriteString("\n\n**已取消等待**")
	}
	return TruncateText(strings.TrimSpace(b.String()), inputHistoryMaxBytes)
}

// buildInputForm renders the CardKit form. bodyText is the markdown already
// shown in the card body above the form; an ask_user question equal to it is
// omitted from the form so the long confirmation prompt appears only once.
func buildInputForm(request *turn.InputRequest, bodyText string) (*cardForm, error) {
	form := &cardForm{Tag: "form", ElementID: hitlFormElementID, Name: hitlFormName}
	switch request.Kind {
	case turn.InputRequestToolApproval:
		if len(request.Tools) == 0 {
			return nil, fmt.Errorf("no tools")
		}
		form.Elements = append(form.Elements, cardMarkdown{
			Tag:     "markdown",
			Content: "**以下操作尚未执行，请批准或拒绝：**",
		})
		for i, tool := range request.Tools {
			name := tool.Name
			if name == "" {
				name = tool.ID
			}
			args := formatInputArgs(tool.Args)
			form.Elements = append(form.Elements,
				cardMarkdown{
					Tag:     "markdown",
					Content: fmt.Sprintf("**%s**\n```json\n%s\n```", escapeCardMarkdown(name), args),
				},
				cardSelect{
					Tag:  "select_static",
					Name: fmt.Sprintf("t%d", i),
					Placeholder: &cardText{
						Tag:     "plain_text",
						Content: "请选择批准或拒绝",
					},
					Options: []cardSelectOption{
						{Text: cardText{Tag: "plain_text", Content: "批准"}, Value: "approve"},
						{Text: cardText{Tag: "plain_text", Content: "拒绝"}, Value: "reject"},
					},
					Required: true,
					Width:    "fill",
				},
				cardInputField{
					Tag:  "input",
					Name: fmt.Sprintf("t%d_reason", i),
					Label: &cardText{
						Tag:     "plain_text",
						Content: "拒绝原因（可选）",
					},
					Placeholder: &cardText{Tag: "plain_text", Content: "告诉 Agent 为什么拒绝"},
					MaxLength:   hitlInputMaxLength,
					Width:       "fill",
				},
			)
		}
	case turn.InputRequestAskUser:
		if len(request.Questions) == 0 {
			return nil, fmt.Errorf("no questions")
		}
		form.Elements = append(form.Elements, cardMarkdown{
			Tag:     "markdown",
			Content: "**请回答问题：**",
		})
		for i, question := range request.Questions {
			text := question.Question
			if strings.TrimSpace(text) == "" {
				text = fmt.Sprintf("问题 %d", i+1)
			}
			if !questionRepeatedInBody(bodyText, text) {
				form.Elements = append(form.Elements, cardMarkdown{
					Tag:     "markdown",
					Content: "**" + escapeCardMarkdownLines(text) + "**",
				})
			}
			if len(question.Choices) == 0 {
				form.Elements = append(form.Elements, cardInputField{
					Tag:         "input",
					Name:        fmt.Sprintf("q%d", i),
					Label:       &cardText{Tag: "plain_text", Content: "回答"},
					Placeholder: &cardText{Tag: "plain_text", Content: "请填写回答"},
					Required:    true,
					InputType:   "multiline_text",
					MaxLength:   hitlInputMaxLength,
					Width:       "fill",
				})
				continue
			}
			options := make([]cardSelectOption, 0, len(question.Choices))
			for choiceIndex, choice := range question.Choices {
				options = append(options, cardSelectOption{
					Text:  cardText{Tag: "plain_text", Content: choice},
					Value: strconv.Itoa(choiceIndex),
				})
			}
			tag := "select_static"
			if question.Multiple {
				tag = "multi_select_static"
			}
			form.Elements = append(form.Elements, cardSelect{
				Tag:  tag,
				Name: fmt.Sprintf("q%d", i),
				Placeholder: &cardText{
					Tag:     "plain_text",
					Content: "请选择",
				},
				Options:  options,
				Required: true,
				Width:    "fill",
			})
		}
	default:
		return nil, fmt.Errorf("unsupported request kind")
	}
	form.Elements = append(form.Elements, cardInputField{
		Tag:         "input",
		Name:        "note",
		Label:       &cardText{Tag: "plain_text", Content: "备注（可选）"},
		Placeholder: &cardText{Tag: "plain_text", Content: "补充说明，会随确认一起发送给 Agent"},
		InputType:   "multiline_text",
		MaxLength:   hitlInputMaxLength,
		Width:       "fill",
	})
	form.Elements = append(form.Elements, cardFormSubmitButton{
		Tag:            "button",
		Name:           hitlCardActionSubmit,
		Text:           cardText{Tag: "plain_text", Content: "提交决定"},
		Type:           "primary",
		FormActionType: "submit",
	})
	return form, nil
}

func formatInputArgs(raw json.RawMessage) string {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return "{}"
	}
	var value any
	if err := json.Unmarshal(raw, &value); err == nil {
		if pretty, err := json.MarshalIndent(value, "", "  "); err == nil {
			text = string(pretty)
		}
	}
	// A fenced block must stay closed even when an argument contains
	// backticks; the zero-width space keeps the fence from ending early.
	return strings.ReplaceAll(text, "```", "`\u200b``")
}

// DecisionFromCardForm converts one form submission into the same decision
// type Web uses. Only the stored request authorizes ids and option positions;
// values from the form are mapped through it and then validated again.
func DecisionFromCardForm(req *turn.InputRequest, form map[string]any) (turn.InputDecision, error) {
	if req == nil {
		return turn.InputDecision{}, fmt.Errorf("确认请求不存在")
	}
	decision := turn.InputDecision{Kind: req.Kind}
	if note := strings.TrimSpace(formString(form, "note")); note != "" {
		if len([]rune(note)) > 2000 {
			return turn.InputDecision{}, fmt.Errorf("备注过长")
		}
		decision.Note = note
	}
	switch req.Kind {
	case turn.InputRequestToolApproval:
		if len(req.Tools) == 0 {
			return turn.InputDecision{}, fmt.Errorf("审批请求缺少工具")
		}
		for i, tool := range req.Tools {
			value := strings.TrimSpace(formString(form, fmt.Sprintf("t%d", i)))
			var approved bool
			switch value {
			case "approve":
				approved = true
			case "reject":
				approved = false
			default:
				return turn.InputDecision{}, fmt.Errorf("请为每个工具选择批准或拒绝")
			}
			reason := strings.TrimSpace(formString(form, fmt.Sprintf("t%d_reason", i)))
			if len([]rune(reason)) > 2000 {
				return turn.InputDecision{}, fmt.Errorf("拒绝原因过长")
			}
			decision.Approvals = append(decision.Approvals, turn.ToolApprovalDecision{
				ID:              tool.ID,
				Approved:        approved,
				RejectionReason: reason,
			})
		}
	case turn.InputRequestAskUser:
		if len(req.Questions) == 0 {
			return turn.InputDecision{}, fmt.Errorf("提问请求缺少问题")
		}
		answers := make([][]string, len(req.Questions))
		for i, question := range req.Questions {
			key := fmt.Sprintf("q%d", i)
			if len(question.Choices) == 0 {
				text := strings.TrimSpace(formString(form, key))
				if text == "" {
					return turn.InputDecision{}, fmt.Errorf("第 %d 个问题尚未填写", i+1)
				}
				if len([]rune(text)) > 4000 {
					return turn.InputDecision{}, fmt.Errorf("第 %d 个问题的回答过长", i+1)
				}
				answers[i] = []string{text}
				continue
			}
			var rawValues []string
			if question.Multiple {
				rawValues = formStrings(form, key)
			} else {
				if value := strings.TrimSpace(formString(form, key)); value != "" {
					rawValues = []string{value}
				}
			}
			if len(rawValues) == 0 {
				return turn.InputDecision{}, fmt.Errorf("请回答第 %d 个问题", i+1)
			}
			seen := make(map[string]struct{}, len(rawValues))
			for _, raw := range rawValues {
				choice, ok := choiceFromFormValue(question.Choices, raw)
				if !ok {
					return turn.InputDecision{}, fmt.Errorf("第 %d 个问题的选项无效", i+1)
				}
				if _, dup := seen[choice]; dup {
					continue
				}
				seen[choice] = struct{}{}
				answers[i] = append(answers[i], choice)
			}
		}
		decision.Answers = answers
	default:
		return turn.InputDecision{}, fmt.Errorf("该请求类型暂不支持提交决定")
	}
	turn.FillDecisionIDs(req, &decision)
	if err := turn.ValidateInputDecision(req, &decision); err != nil {
		return turn.InputDecision{}, err
	}
	return decision, nil
}

func choiceFromFormValue(choices []string, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if index, err := strconv.Atoi(raw); err == nil {
		if index >= 0 && index < len(choices) {
			return choices[index], true
		}
	}
	for _, choice := range choices {
		if choice == raw {
			return choice, true
		}
	}
	return "", false
}

func formString(form map[string]any, key string) string {
	value, ok := form[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case []any:
		if len(typed) > 0 {
			return formStringValue(typed[0])
		}
		return ""
	case []string:
		if len(typed) > 0 {
			return typed[0]
		}
		return ""
	default:
		return formStringValue(typed)
	}
}

func formStrings(form map[string]any, key string) []string {
	value, ok := form[key]
	if !ok || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if strings.TrimSpace(item) != "" {
				out = append(out, strings.TrimSpace(item))
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if value := strings.TrimSpace(formStringValue(item)); value != "" {
				out = append(out, value)
			}
		}
		return out
	case string:
		out := make([]string, 0, 2)
		for _, item := range strings.Split(typed, ",") {
			if value := strings.TrimSpace(item); value != "" {
				out = append(out, value)
			}
		}
		return out
	default:
		if value := strings.TrimSpace(formStringValue(typed)); value != "" {
			return []string{value}
		}
		return nil
	}
}

func formStringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return fmt.Sprint(typed)
	}
}
