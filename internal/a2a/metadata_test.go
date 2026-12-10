package a2a

import (
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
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
	id, name, ok := PartFunctionCall(part)
	if !ok || id != "call-1" || name != "lookup" {
		t.Fatalf("PartFunctionCall = %q/%q/%v", id, name, ok)
	}

	// Older adapters use adk_type/kagent_type/type.
	for _, key := range []string{adkPartTypeKey, kagentPartTypeAlias, genericPartTypeKey} {
		p := a2a.NewDataPart(map[string]any{"name": "search"})
		p.SetMeta(key, partTypeFunctionCall)
		if _, got, ok := PartFunctionCall(p); !ok || got != "search" {
			t.Errorf("part type key %q not recognised: %q/%v", key, got, ok)
		}
	}

	// Tool name aliases.
	alias := a2a.NewDataPart(map[string]any{"tool": "fetch"})
	alias.SetMeta(kagentPartTypeKey, partTypeFunctionCall)
	if _, got, ok := PartFunctionCall(alias); !ok || got != "fetch" {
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
		if _, _, ok := PartFunctionCall(tc.part); ok {
			t.Errorf("%s must not be a function call", tc.name)
		}
	}

	if _, _, ok := PartFunctionCall(withType("unrelated")); ok {
		t.Error("unrelated data part type must be ignored")
	}
}

func TestPartFunctionResponse(t *testing.T) {
	part := a2a.NewDataPart(map[string]any{"id": "call-1", "name": "lookup", "response": map[string]any{"ok": true}})
	part.SetMeta(kagentPartTypeKey, partTypeFunctionResponse)
	id, name, ok := PartFunctionResponse(part)
	if !ok || id != "call-1" || name != "lookup" {
		t.Fatalf("PartFunctionResponse = %q/%q/%v", id, name, ok)
	}
	if _, _, ok := PartFunctionCall(part); ok {
		t.Error("a response must not be reported as a call")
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

func withType(value string) *a2a.Part {
	part := a2a.NewDataPart(map[string]any{"name": "x"})
	part.SetMeta(kagentPartTypeKey, value)
	return part
}
