package a2a

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// hubMetadataKey is the metadata namespace defined in docs/api-contract.md.
const hubMetadataKey = "a2a_hub"

// kagent reports token usage under two metadata keys: the versioned
// token-usage extension URI on the status update that ends a task, and a
// best-effort per-response key. Both use camelCase counts instead of the hub's
// snake_case convention.
const (
	kagentUsageExtensionKey = "https://kagent.dev/extensions/usage/v1"
	kagentUsageMetadataKey  = "kagent.dev/a2a/usage"
)

// Agent process metadata. kagent marks reasoning text parts with
// kagent.dev/a2a/thought and gives data parts a semantic type through
// kagent.dev/a2a/part-type. Older ADK adopters used the adk_/kagent_ prefixes.
const (
	kagentThoughtKey    = "kagent.dev/a2a/thought"
	adkThoughtKey       = "adk_thought"
	kagentPartTypeKey   = "kagent.dev/a2a/part-type"
	adkPartTypeKey      = "adk_type"
	kagentPartTypeAlias = "kagent_type"
	genericPartTypeKey  = "type"

	partTypeFunctionCall     = "function_call"
	partTypeFunctionResponse = "function_response"
)

// reasoningArtifactNames lists artifact names that carry reasoning rather than
// the answer (ACP executors, for example, emit an artifact named "thoughts").
var reasoningArtifactNames = map[string]struct{}{
	"thought":   {},
	"thoughts":  {},
	"thinking":  {},
	"reasoning": {},
}

// IsThoughtPart reports whether a text part carries model reasoning instead of
// answer text. It accepts the canonical kagent key and the legacy ADK flag.
func IsThoughtPart(part *a2a.Part) bool {
	if part == nil {
		return false
	}
	return truthy(part.Metadata[kagentThoughtKey]) || truthy(part.Metadata[adkThoughtKey])
}

// IsReasoningArtifact reports whether an artifact name marks reasoning output.
func IsReasoningArtifact(name string) bool {
	_, ok := reasoningArtifactNames[strings.ToLower(strings.TrimSpace(name))]
	return ok
}

// toolDetailMaxBytes bounds one tool argument or result payload. It is a
// per-field safety cap for unusually large outputs (for example a file read),
// not a budget on the whole reasoning stream or tool count: the web console
// renders every tool invocation without truncating the timeline.
const toolDetailMaxBytes = 64 * 1024

// toolDetailJSON serializes one tool payload as compact JSON, bounded by
// toolDetailMaxBytes without splitting a UTF-8 rune.
func toolDetailJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if len(raw) <= toolDetailMaxBytes {
		return json.RawMessage(raw)
	}
	return json.RawMessage(`{"truncated":true,"note":"工具参数或结果超过 64KB，已截断","preview":` +
		string(trimJSONRawUTF8(raw, toolDetailMaxBytes-len(`{"truncated":true,"note":"工具参数或结果超过 64KB，已截断","preview":}`))) + `}`)
}

func trimJSONRawUTF8(raw []byte, max int) []byte {
	if max <= 0 {
		return []byte(`""`)
	}
	if len(raw) <= max {
		return raw
	}
	end := 0
	for end < max && end < len(raw) {
		_, size := utf8.DecodeRune(raw[end:])
		if end+size > max {
			break
		}
		end += size
	}
	// Close any open string/object/array so the truncated preview stays valid JSON.
	out := append([]byte(nil), raw[:end]...)
	inString, escaped := false, false
	depth := 0
	for _, b := range out {
		if escaped {
			escaped = false
			continue
		}
		if b == '\\' && inString {
			escaped = true
			continue
		}
		switch b {
		case '"':
			inString = !inString
		case '{', '[':
			if !inString {
				depth++
			}
		case '}', ']':
			if !inString {
				depth--
			}
		}
	}
	if inString {
		out = append(out, '"')
	}
	for i := 0; i < depth; i++ {
		out = append(out, '}')
	}
	return out
}

// PartFunctionCall reports the function call carried by a data part, following
// the kagent/ADK part-type metadata convention.
func PartFunctionCall(part *a2a.Part) (id, name string, args json.RawMessage, ok bool) {
	if partType(part) != partTypeFunctionCall {
		return "", "", nil, false
	}
	data := partDataMap(part)
	name = firstString(data, "name", "tool", "tool_name")
	if name == "" {
		return "", "", nil, false
	}
	rawArgs := firstNonNil(data["args"], data["arguments"], data["params"])
	return firstString(data, "id", "call_id"), name, toolDetailJSON(rawArgs), true
}

// PartFunctionResponse reports the function response carried by a data part.
// Responses may carry only the call id; the accumulator correlates it with the
// pending call to recover the display name.
func PartFunctionResponse(part *a2a.Part) (id, name string, result json.RawMessage, errText string, ok bool) {
	if partType(part) != partTypeFunctionResponse {
		return "", "", nil, "", false
	}
	data := partDataMap(part)
	id = firstString(data, "id", "call_id")
	name = firstString(data, "name", "tool", "tool_name")
	if id == "" && name == "" {
		return "", "", nil, "", false
	}
	rawResult := firstNonNil(data["response"], data["result"], data["output"])
	if errText = firstString(data, "error", "error_message"); errText == "" {
		if errValue := firstNonNil(data["error"]); errValue != nil {
			if s := strFromAny(errValue); s != "" {
				errText = s
			} else {
				errText = string(toolDetailJSON(errValue))
			}
		}
	}
	return id, name, toolDetailJSON(rawResult), truncateToolError(errText), true
}

func truncateToolError(s string) string {
	const max = 4096
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max]) + "…"
}

// partType reads the semantic data-part type from metadata.
func partType(part *a2a.Part) string {
	if part == nil {
		return ""
	}
	for _, key := range []string{kagentPartTypeKey, kagentPartTypeAlias, adkPartTypeKey, genericPartTypeKey} {
		if value := strFromAny(part.Metadata[key]); value != "" {
			return strings.ToLower(strings.TrimSpace(value))
		}
	}
	return ""
}

// partDataMap returns the JSON object carried by a data part.
func partDataMap(part *a2a.Part) map[string]any {
	if part == nil {
		return nil
	}
	switch data := part.Data().(type) {
	case map[string]any:
		return data
	case json.RawMessage:
		var out map[string]any
		if err := json.Unmarshal(data, &out); err == nil {
			return out
		}
	}
	return nil
}

func firstString(data map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(strFromAny(data[key])); value != "" {
			return value
		}
	}
	return ""
}

// truthy accepts the JSON representations metadata commonly uses for flags.
func truthy(v any) bool {
	switch value := v.(type) {
	case bool:
		return value
	case string:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "1", "yes":
			return true
		}
	case float64:
		return value != 0
	case int:
		return value != 0
	case int64:
		return value != 0
	}
	return false
}

// ExtractUsage finds reported token usage in event/message/task metadata.
//
// Precedence follows docs/otlp-conventions.md: a2a_hub.usage, then the kagent
// usage extension and per-response key, then usage/token_usage/tokens maps,
// then flat prompt_tokens/completion_tokens/total_tokens, then dotted
// gen_ai.usage.* keys. When nothing is present the usage is reported as unknown
// with zero tokens; the hub never estimates.
func ExtractUsage(metas ...map[string]any) (turn.Usage, bool) {
	// Resolve one priority tier across every carrier before falling through to
	// the next, so a lower-priority format on the event cannot shadow the
	// kagent extension on the status message.
	for _, meta := range metas {
		if hub := asMap(meta[hubMetadataKey]); hub != nil {
			if u, ok := usageFromMap(asMap(hub["usage"])); ok {
				return u, true
			}
		}
	}
	for _, meta := range metas {
		if u, ok := kagentUsageFromMap(asMap(meta[kagentUsageExtensionKey]), true); ok {
			return u, true
		}
	}
	for _, meta := range metas {
		if u, ok := kagentUsageFromMap(asMap(meta[kagentUsageMetadataKey]), false); ok {
			return u, true
		}
	}
	for _, meta := range metas {
		for _, key := range []string{"usage", "token_usage", "tokens"} {
			if u, ok := usageFromMap(asMap(meta[key])); ok {
				return u, true
			}
		}
	}
	for _, meta := range metas {
		if u, ok := flatUsage(meta); ok {
			return u, true
		}
	}
	for _, meta := range metas {
		if u, ok := dottedUsage(meta); ok {
			return u, true
		}
	}
	return turn.Usage{Source: "unknown"}, false
}

// kagentUsageFromMap reads one kagent payload. cumulative marks the
// task-lifetime extension; the per-response key is not cumulative. kagent
// defines outputTokens as generated tokens excluding reasoning and totalTokens
// as input+output+reasoning (or the provider total); the per-response
// candidates/thoughts counts follow the same split. Reasoning is part of model
// output and the hub's Usage has no separate bucket, so folding it into
// OutputTokens is not a double count. An all-zero payload is treated as absent
// so a later carrier can still report.
func kagentUsageFromMap(m map[string]any, cumulative bool) (turn.Usage, bool) {
	if len(m) == 0 {
		return turn.Usage{}, false
	}
	in, hasIn := firstTokenCount(m["inputTokens"], m["promptTokenCount"])
	out, hasOut := firstTokenCount(m["outputTokens"], m["candidatesTokenCount"])
	reasoning, hasReasoning := firstTokenCount(m["reasoningTokens"], m["thoughtsTokenCount"])
	total, hasTotal := firstTokenCount(m["totalTokens"], m["totalTokenCount"])
	if !hasIn && !hasOut && !hasReasoning && !hasTotal {
		return turn.Usage{}, false
	}
	out += reasoning
	if in == 0 && out == 0 && total == 0 {
		return turn.Usage{}, false
	}
	usage := normalizeUsage(in, out, total)
	usage.Cumulative = cumulative
	return usage, true
}

// firstTokenCount returns the first value that parses to a count, preferring a
// positive value over an explicit zero so a zero primary key cannot mask a
// populated fallback. Negative or unparseable values are skipped.
func firstTokenCount(values ...any) (int, bool) {
	zero, hasZero := 0, false
	for _, value := range values {
		n, ok := intFromAny(value)
		if !ok || n < 0 {
			continue
		}
		if n > 0 {
			return n, true
		}
		if !hasZero {
			zero, hasZero = n, true
		}
	}
	return zero, hasZero
}

func usageFromMap(m map[string]any) (turn.Usage, bool) {
	if len(m) == 0 {
		return turn.Usage{}, false
	}
	in, hasIn := intFromAny(firstNonNil(m["input_tokens"], m["prompt_tokens"], m["input"]))
	out, hasOut := intFromAny(firstNonNil(m["output_tokens"], m["completion_tokens"], m["output"]))
	total, hasTotal := intFromAny(firstNonNil(m["total_tokens"], m["total"]))
	if !hasIn && !hasOut && !hasTotal {
		return turn.Usage{}, false
	}
	return normalizeUsage(in, out, total), true
}

func flatUsage(meta map[string]any) (turn.Usage, bool) {
	in, hasIn := intFromAny(meta["prompt_tokens"])
	out, hasOut := intFromAny(meta["completion_tokens"])
	total, hasTotal := intFromAny(meta["total_tokens"])
	if !hasIn && !hasOut && !hasTotal {
		return turn.Usage{}, false
	}
	return normalizeUsage(in, out, total), true
}

func dottedUsage(meta map[string]any) (turn.Usage, bool) {
	in, hasIn := intFromAny(meta["gen_ai.usage.input_tokens"])
	out, hasOut := intFromAny(meta["gen_ai.usage.output_tokens"])
	total, hasTotal := intFromAny(meta["gen_ai.usage.total_tokens"])
	if !hasIn && !hasOut && !hasTotal {
		return turn.Usage{}, false
	}
	return normalizeUsage(in, out, total), true
}

func normalizeUsage(in, out, total int) turn.Usage {
	if total == 0 && (in > 0 || out > 0) {
		total = in + out
	}
	return turn.Usage{
		InputTokens:  in,
		OutputTokens: out,
		TotalTokens:  total,
		Source:       "reported",
	}
}

// ExtractTools finds agent-reported tool calls in metadata.
func ExtractTools(metas ...map[string]any) []turn.ToolCall {
	var out []turn.ToolCall
	seen := make(map[string]struct{})
	appendTool := func(m map[string]any, defaultSource string) {
		name := strings.TrimSpace(strFromAny(m["name"]))
		if name == "" {
			name = strings.TrimSpace(strFromAny(m["tool"]))
		}
		if name == "" {
			name = strings.TrimSpace(strFromAny(m["tool_name"]))
		}
		if name == "" {
			return
		}
		source := strings.TrimSpace(strFromAny(m["source"]))
		if source == "" {
			source = defaultSource
		}
		status := strings.TrimSpace(strFromAny(m["status"]))
		if status == "" {
			status = "ok"
		}
		duration, _ := intFromAny(firstNonNil(m["duration_ms"], m["durationMs"], m["duration"]))
		errText := firstString(m, "error", "error_message")
		if errText == "" {
			if errValue := firstNonNil(m["error"]); errValue != nil {
				errText = truncateToolError(strFromAny(errValue))
			}
		}
		tool := turn.ToolCall{
			Name:       name,
			Status:     status,
			Source:     source,
			DurationMS: duration,
			Args:       toolDetailJSON(firstNonNil(m["args"], m["arguments"], m["params"])),
			Result:     toolDetailJSON(firstNonNil(m["result"], m["response"], m["output"])),
			Error:      truncateToolError(errText),
		}
		key := tool.Name + "|" + tool.Status + "|" + strconv.Itoa(tool.DurationMS)
		if args := string(tool.Args); args != "" {
			key += "|" + args
		}
		if result := string(tool.Result); result != "" {
			key += "|" + result
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, tool)
	}
	for _, meta := range metas {
		if len(meta) == 0 {
			continue
		}
		if hub := asMap(meta[hubMetadataKey]); hub != nil {
			for _, raw := range listFromAny(hub["tools"]) {
				if m := asMap(raw); m != nil {
					appendTool(m, "agent")
				}
			}
		}
		for _, key := range []string{"tools", "tool_calls"} {
			for _, raw := range listFromAny(meta[key]) {
				if m := asMap(raw); m != nil {
					appendTool(m, "agent")
				}
			}
		}
	}
	return out
}

// HubMetadata builds the outbound a2a_hub metadata block documented in
// docs/api-contract.md.
func HubMetadata(userID, agentID string, traceID, traceparent string) map[string]any {
	block := make(map[string]any, 4)
	if userID != "" {
		block["user_id"] = userID
	}
	if agentID != "" {
		block["agent_id"] = agentID
	}
	if traceID != "" {
		block["trace_id"] = traceID
	}
	if traceparent != "" {
		block["traceparent"] = traceparent
	}
	if len(block) == 0 {
		return nil
	}
	return map[string]any{hubMetadataKey: block}
}

// hubMetadataWithAttachments extends HubMetadata with the a2a_hub.attachments
// list. With no attachments it returns exactly HubMetadata's result so turns
// without files keep their existing wire shape.
func hubMetadataWithAttachments(meta CallMeta, attachments []MessageAttachment) map[string]any {
	out := HubMetadata(meta.UserID, meta.AgentID, meta.TraceID, meta.Traceparent)
	if len(attachments) == 0 {
		return out
	}
	if out == nil {
		out = map[string]any{hubMetadataKey: map[string]any{}}
	}
	block := out[hubMetadataKey].(map[string]any)
	items := make([]map[string]any, 0, len(attachments))
	for _, att := range attachments {
		item := map[string]any{}
		if att.ID != "" {
			item["id"] = att.ID
		}
		if att.Name != "" {
			item["name"] = att.Name
		}
		if att.Kind != "" {
			item["kind"] = att.Kind
		}
		if att.MIME != "" {
			item["mime"] = att.MIME
		}
		if att.SizeBytes > 0 {
			item["size_bytes"] = att.SizeBytes
		}
		if att.SHA256 != "" {
			item["sha256"] = att.SHA256
		}
		if att.Bucket != "" {
			item["bucket"] = att.Bucket
		}
		if att.ObjectKey != "" {
			item["key"] = att.ObjectKey
		}
		if att.URL != "" {
			item["url"] = att.URL
		}
		items = append(items, item)
	}
	block["attachments"] = items
	return out
}

func firstNonNil(values ...any) any {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}

func asMap(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		return m
	case json.RawMessage:
		var out map[string]any
		if err := json.Unmarshal(m, &out); err == nil {
			return out
		}
	}
	return nil
}

func listFromAny(v any) []any {
	switch list := v.(type) {
	case []any:
		return list
	case []map[string]any:
		out := make([]any, len(list))
		for i, m := range list {
			out[i] = m
		}
		return out
	}
	return nil
}

func intFromAny(v any) (int, bool) {
	switch n := v.(type) {
	case nil:
		return 0, false
	case int:
		return n, true
	case int8:
		return int(n), true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case uint:
		return int(n), true
	case uint32:
		return int(n), true
	case uint64:
		return int(n), true
	case float32:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
		if f, err := n.Float64(); err == nil {
			return int(f), true
		}
		return 0, false
	case string:
		n = strings.TrimSpace(n)
		if n == "" {
			return 0, false
		}
		if i, err := strconv.Atoi(n); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(n, 64); err == nil {
			return int(f), true
		}
	}
	return 0, false
}

func strFromAny(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case json.Number:
		return s.String()
	case float64:
		return strconv.FormatFloat(s, 'f', -1, 64)
	case int:
		return strconv.Itoa(s)
	case int64:
		return strconv.FormatInt(s, 10)
	case bool:
		return strconv.FormatBool(s)
	default:
		return ""
	}
}
