package a2a

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// hubMetadataKey is the metadata namespace defined in docs/api-contract.md.
const hubMetadataKey = "a2a_hub"

// ExtractUsage finds reported token usage in event/message/task metadata.
//
// Precedence follows docs/otlp-conventions.md: a2a_hub.usage, then
// usage/token_usage/tokens maps, then flat prompt_tokens/completion_tokens/
// total_tokens, then dotted gen_ai.usage.* keys. When nothing is present the
// usage is reported as unknown with zero tokens; the hub never estimates.
func ExtractUsage(metas ...map[string]any) (turn.Usage, bool) {
	unknown := turn.Usage{Source: "unknown"}
	for _, meta := range metas {
		if len(meta) == 0 {
			continue
		}
		if hub := asMap(meta[hubMetadataKey]); hub != nil {
			if u, ok := usageFromMap(asMap(hub["usage"])); ok {
				return u, true
			}
		}
		for _, key := range []string{"usage", "token_usage", "tokens"} {
			if u, ok := usageFromMap(asMap(meta[key])); ok {
				return u, true
			}
		}
		if u, ok := flatUsage(meta); ok {
			return u, true
		}
		if u, ok := dottedUsage(meta); ok {
			return u, true
		}
	}
	return unknown, false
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
		tool := turn.ToolCall{Name: name, Status: status, Source: source, DurationMS: duration}
		key := tool.Name + "|" + tool.Status + "|" + strconv.Itoa(tool.DurationMS)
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
