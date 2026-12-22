package a2a

import (
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func TestIsThoughtPart(t *testing.T) {
	plain := a2a.NewTextPart("answer")
	if IsThoughtPart(plain) {
		t.Error("a plain text part is not a thought")
	}
	if IsThoughtPart(nil) {
		t.Error("nil part must not be a thought")
	}

	canonical := a2a.NewTextPart("reasoning")
	canonical.SetMeta(kagentThoughtKey, true)
	if !IsThoughtPart(canonical) {
		t.Error("canonical thought metadata must be recognised")
	}

	legacy := a2a.NewTextPart("reasoning")
	legacy.SetMeta(adkThoughtKey, true)
	if !IsThoughtPart(legacy) {
		t.Error("legacy adk_thought metadata must be recognised")
	}

	// Some producers serialize the flag as a string.
	asString := a2a.NewTextPart("reasoning")
	asString.SetMeta(kagentThoughtKey, "true")
	if !IsThoughtPart(asString) {
		t.Error("string true must be recognised")
	}

	off := a2a.NewTextPart("answer")
	off.SetMeta(kagentThoughtKey, false)
	if IsThoughtPart(off) {
		t.Error("false metadata must not mark a thought")
	}
}

func TestPartFunctionCall(t *testing.T) {
	part := a2a.NewDataPart(map[string]any{"id": "call-1", "name": "lookup", "args": map[string]any{"q": "x"}})
	part.SetMeta(kagentPartTypeKey, partTypeFunctionCall)
	id, name, args, ok := PartFunctionCall(part)
	if !ok || id != "call-1" || name != "lookup" || string(args) != `{"q":"x"}` {
		t.Fatalf("PartFunctionCall = %q/%q/%s/%v", id, name, args, ok)
	}

	// Older adapters use adk_type/kagent_type/type.
	for _, key := range []string{adkPartTypeKey, kagentPartTypeAlias, genericPartTypeKey} {
		p := a2a.NewDataPart(map[string]any{"name": "search"})
		p.SetMeta(key, partTypeFunctionCall)
		if _, got, _, ok := PartFunctionCall(p); !ok || got != "search" {
			t.Errorf("part type key %q not recognised: %q/%v", key, got, ok)
		}
	}

	// Tool name aliases.
	alias := a2a.NewDataPart(map[string]any{"tool": "fetch"})
	alias.SetMeta(kagentPartTypeKey, partTypeFunctionCall)
	if _, got, _, ok := PartFunctionCall(alias); !ok || got != "fetch" {
		t.Errorf("tool alias name = %q/%v", got, ok)
	}

	cases := []struct {
		name string
		part *a2a.Part
	}{
		{"text part", a2a.NewTextPart("function_call")},
		{"wrong type", a2a.NewDataPart(map[string]any{"name": "x"})},
		{"missing name", a2a.NewDataPart(map[string]any{"id": "call-2"})},
		{"nil", nil},
	}
	for _, tc := range cases {
		if _, _, _, ok := PartFunctionCall(tc.part); ok {
			t.Errorf("%s must not be a function call", tc.name)
		}
	}

	if _, _, _, ok := PartFunctionCall(withType("unrelated")); ok {
		t.Error("unrelated data part type must be ignored")
	}

	// Large args are bounded per field rather than dropped.
	big := a2a.NewDataPart(map[string]any{"name": "read", "args": map[string]any{"data": strings.Repeat("a", toolDetailMaxBytes+100)}})
	big.SetMeta(kagentPartTypeKey, partTypeFunctionCall)
	_, _, bounded, ok := PartFunctionCall(big)
	if !ok || len(bounded) > toolDetailMaxBytes+256 || !strings.Contains(string(bounded), `"truncated":true`) {
		t.Errorf("large args not bounded: len=%d, preview=%s", len(bounded), string(bounded[:min(len(bounded), 100)]))
	}
}

func TestPartFunctionResponse(t *testing.T) {
	part := a2a.NewDataPart(map[string]any{"id": "call-1", "name": "lookup", "response": map[string]any{"ok": true}})
	part.SetMeta(kagentPartTypeKey, partTypeFunctionResponse)
	id, name, result, errText, ok := PartFunctionResponse(part)
	if !ok || id != "call-1" || name != "lookup" || string(result) != `{"ok":true}` || errText != "" {
		t.Fatalf("PartFunctionResponse = %q/%q/%s/%q/%v", id, name, result, errText, ok)
	}
	if _, _, _, ok := PartFunctionCall(part); ok {
		t.Error("a response must not be reported as a call")
	}

	failed := a2a.NewDataPart(map[string]any{"id": "call-2", "error": "permission denied"})
	failed.SetMeta(kagentPartTypeKey, partTypeFunctionResponse)
	_, _, _, errText, ok = PartFunctionResponse(failed)
	if !ok || errText != "permission denied" {
		t.Fatalf("PartFunctionResponse error = %q/%v", errText, ok)
	}
}

func TestIsReasoningArtifact(t *testing.T) {
	for _, name := range []string{"thoughts", "Thought", " thinking ", "reasoning"} {
		if !IsReasoningArtifact(name) {
			t.Errorf("%q must be a reasoning artifact", name)
		}
	}
	for _, name := range []string{"", "answer", "report", "response"} {
		if IsReasoningArtifact(name) {
			t.Errorf("%q must not be a reasoning artifact", name)
		}
	}
}

func TestExtractUsage(t *testing.T) {
	tests := []struct {
		name  string
		metas []map[string]any
		want  turn.Usage
		ok    bool
	}{
		{
			name: "hub namespace",
			metas: []map[string]any{{
				"a2a_hub": map[string]any{
					"usage": map[string]any{
						"input_tokens":  128,
						"output_tokens": 64,
						"total_tokens":  192,
					},
				},
			}},
			want: turn.Usage{InputTokens: 128, OutputTokens: 64, TotalTokens: 192, Source: "reported"},
			ok:   true,
		},
		{
			name: "kagent token usage extension",
			metas: []map[string]any{{
				kagentUsageExtensionKey: map[string]any{
					"inputTokens":       float64(1300),
					"outputTokens":      float64(210),
					"reasoningTokens":   float64(40),
					"cachedInputTokens": float64(800),
					"totalTokens":       float64(1550),
				},
			}},
			// Reasoning tokens are output tokens the hub's three-field Usage
			// cannot store separately, so they are folded into output.
			want: turn.Usage{InputTokens: 1300, OutputTokens: 250, TotalTokens: 1550, Source: "reported", Cumulative: true},
			ok:   true,
		},
		{
			name: "kagent per-response metadata",
			metas: []map[string]any{{
				kagentUsageMetadataKey: map[string]any{
					"promptTokenCount":        float64(1300),
					"candidatesTokenCount":    float64(210),
					"thoughtsTokenCount":      float64(40),
					"cachedContentTokenCount": float64(800),
					"totalTokenCount":         float64(1550),
				},
			}},
			want: turn.Usage{InputTokens: 1300, OutputTokens: 250, TotalTokens: 1550, Source: "reported"},
			ok:   true,
		},
		{
			name: "kagent extension without a provider total",
			metas: []map[string]any{{
				kagentUsageExtensionKey: map[string]any{
					"inputTokens":  100,
					"outputTokens": 20,
				},
			}},
			want: turn.Usage{InputTokens: 100, OutputTokens: 20, TotalTokens: 120, Source: "reported", Cumulative: true},
			ok:   true,
		},
		{
			name: "kagent extension wins over per-response counts",
			metas: []map[string]any{{
				kagentUsageExtensionKey: map[string]any{
					"inputTokens":  10,
					"outputTokens": 5,
					"totalTokens":  15,
				},
				kagentUsageMetadataKey: map[string]any{
					"promptTokenCount":     100,
					"candidatesTokenCount": 50,
					"totalTokenCount":      150,
				},
			}},
			want: turn.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15, Source: "reported", Cumulative: true},
			ok:   true,
		},
		{
			name: "kagent numbers encoded as strings",
			metas: []map[string]any{{
				kagentUsageExtensionKey: map[string]any{
					"inputTokens":  "128",
					"outputTokens": "64",
					"totalTokens":  "192",
				},
			}},
			want: turn.Usage{InputTokens: 128, OutputTokens: 64, TotalTokens: 192, Source: "reported", Cumulative: true},
			ok:   true,
		},
		{
			name: "a zero primary count does not mask the fallback",
			metas: []map[string]any{{
				kagentUsageExtensionKey: map[string]any{
					"inputTokens":          0,
					"promptTokenCount":     1300,
					"outputTokens":         0,
					"candidatesTokenCount": 210,
					"totalTokens":          0,
					"totalTokenCount":      1550,
				},
			}},
			want: turn.Usage{InputTokens: 1300, OutputTokens: 210, TotalTokens: 1550, Source: "reported", Cumulative: true},
			ok:   true,
		},
		{
			name: "an unparseable primary count does not mask the fallback",
			metas: []map[string]any{{
				kagentUsageExtensionKey: map[string]any{
					"inputTokens":          "",
					"promptTokenCount":     1300,
					"outputTokens":         "n/a",
					"candidatesTokenCount": 210,
				},
			}},
			want: turn.Usage{InputTokens: 1300, OutputTokens: 210, TotalTokens: 1510, Source: "reported", Cumulative: true},
			ok:   true,
		},
		{
			name: "cache-only kagent payload is not usage",
			metas: []map[string]any{{
				kagentUsageMetadataKey: map[string]any{"cachedContentTokenCount": 800},
			}},
			ok: false,
		},
		{
			name: "all-zero kagent payload falls through",
			metas: []map[string]any{{
				kagentUsageExtensionKey: map[string]any{
					"inputTokens":  0,
					"outputTokens": 0,
					"totalTokens":  0,
				},
				"usage": map[string]any{
					"input_tokens":  4,
					"output_tokens": 6,
				},
			}},
			want: turn.Usage{InputTokens: 4, OutputTokens: 6, TotalTokens: 10, Source: "reported"},
			ok:   true,
		},
		{
			name: "kagent extension wins across carriers",
			metas: []map[string]any{
				{"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}},
				{kagentUsageExtensionKey: map[string]any{
					"inputTokens":  10,
					"outputTokens": 5,
					"totalTokens":  15,
				}},
			},
			want: turn.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15, Source: "reported", Cumulative: true},
			ok:   true,
		},
		{
			name: "empty kagent payload falls through to the next format",
			metas: []map[string]any{{
				kagentUsageExtensionKey: map[string]any{},
				"usage": map[string]any{
					"input_tokens":  4,
					"output_tokens": 6,
				},
			}},
			want: turn.Usage{InputTokens: 4, OutputTokens: 6, TotalTokens: 10, Source: "reported"},
			ok:   true,
		},
		{
			name: "top-level usage map",
			metas: []map[string]any{{
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
			}},
			want: turn.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15, Source: "reported"},
			ok:   true,
		},
		{
			name: "flat snake_case",
			metas: []map[string]any{{
				"prompt_tokens":     20,
				"completion_tokens": 10,
				"total_tokens":      30,
			}},
			want: turn.Usage{InputTokens: 20, OutputTokens: 10, TotalTokens: 30, Source: "reported"},
			ok:   true,
		},
		{
			name: "dotted gen_ai keys",
			metas: []map[string]any{{
				"gen_ai.usage.input_tokens":  7,
				"gen_ai.usage.output_tokens": 3,
			}},
			want: turn.Usage{InputTokens: 7, OutputTokens: 3, TotalTokens: 10, Source: "reported"},
			ok:   true,
		},
		{
			name:  "nothing reported",
			metas: []map[string]any{{"other": "value"}},
			ok:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ExtractUsage(tc.metas...)
			if ok != tc.ok {
				t.Fatalf("ok = %v; want %v (usage %+v)", ok, tc.ok, got)
			}
			if !tc.ok {
				if got.Source != "unknown" || got.TotalTokens != 0 {
					t.Fatalf("unreported usage = %+v; want unknown with zero tokens", got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("usage = %+v; want %+v", got, tc.want)
			}
		})
	}
}

func withType(value string) *a2a.Part {
	part := a2a.NewDataPart(map[string]any{"name": "x"})
	part.SetMeta(kagentPartTypeKey, value)
	return part
}

func TestNewUserMessageWithAttachments(t *testing.T) {
	meta := CallMeta{UserID: "u1", AgentID: "a1", TurnID: "t1", TraceID: "trace"}
	atts := []MessageAttachment{{
		ID: "att_1", Name: "report.pdf", Kind: "file", MIME: "application/pdf",
		SizeBytes: 12, SHA256: "abc", Bucket: "a2a-hub-attachments",
		ObjectKey: "lark/app/2026/12/att_1/report.pdf", URL: "/api/attachments/att_1/content",
		Data: []byte("hello world!"),
	}}
	msg := NewUserMessageWithAttachments("see attached", "", "", meta, atts)
	if len(msg.Parts) != 2 {
		t.Fatalf("parts = %d, want text + raw file", len(msg.Parts))
	}
	if msg.Parts[0].Text() != "see attached" {
		t.Fatalf("first part text = %q", msg.Parts[0].Text())
	}
	filePart := msg.Parts[1]
	if string(filePart.Raw()) != "hello world!" {
		t.Fatalf("raw = %q", filePart.Raw())
	}
	if filePart.Filename != "report.pdf" || filePart.MediaType != "application/pdf" {
		t.Fatalf("filename=%q mediatype=%q", filePart.Filename, filePart.MediaType)
	}
	if filePart.Metadata["a2a_hub/attachment_id"] != "att_1" || filePart.Metadata["a2a_hub/attachment_kind"] != "file" {
		t.Fatalf("part metadata = %+v", filePart.Metadata)
	}
	hub, ok := msg.Metadata["a2a_hub"].(map[string]any)
	if !ok {
		t.Fatalf("metadata = %+v", msg.Metadata)
	}
	list, ok := hub["attachments"].([]map[string]any)
	if !ok || len(list) != 1 {
		t.Fatalf("attachments metadata = %+v", hub["attachments"])
	}
	item := list[0]
	if item["id"] != "att_1" || item["key"] != "lark/app/2026/12/att_1/report.pdf" || item["url"] != "/api/attachments/att_1/content" {
		t.Fatalf("attachment item = %+v", item)
	}
	// A metadata-only attachment (no bytes) produces the text part and metadata.
	metaOnlyAtt := atts[0]
	metaOnlyAtt.Data = nil
	metaOnly := NewUserMessageWithAttachments("big file", "", "", meta, []MessageAttachment{metaOnlyAtt})
	if len(metaOnly.Parts) != 1 {
		t.Fatalf("metadata-only parts = %d, want 1", len(metaOnly.Parts))
	}
	if list, _ := metaOnly.Metadata["a2a_hub"].(map[string]any)["attachments"].([]map[string]any); len(list) != 1 {
		t.Fatalf("metadata-only attachments = %+v", metaOnly.Metadata)
	}
	// Without attachments the wire shape matches NewUserMessage.
	plain := NewUserMessage("hi", "", "", meta)
	if len(plain.Parts) != 1 || plain.Parts[0].Text() != "hi" {
		t.Fatalf("plain parts = %+v", plain.Parts)
	}
	if _, has := plain.Metadata["a2a_hub"].(map[string]any)["attachments"]; has {
		t.Fatalf("plain metadata unexpectedly has attachments: %+v", plain.Metadata)
	}
}
