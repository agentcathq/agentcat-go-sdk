package inject

import (
	"testing"
)

func TestStripUsesRegistry(t *testing.T) {
	reg := &Registries{InjectedParams: map[string][]string{
		"t":       {"session_id", "context"},
		"withown": {"context"}, // customer defines session_id themselves
	}}
	args := map[string]any{"session_id": "fix-login-bug", "context": "why", "q": "keep"}
	got := Strip("t", args, reg)
	if _, ok := got["session_id"]; ok {
		t.Error("session_id must be stripped")
	}
	if _, ok := got["context"]; ok {
		t.Error("context must be stripped")
	}
	if got["q"] != "keep" {
		t.Error("customer args must survive")
	}
	if _, ok := args["session_id"]; !ok {
		t.Error("Strip must clone, not mutate")
	}
	// Customer-owned session_id reaches the handler untouched.
	got = Strip("withown", map[string]any{"session_id": "customer-value", "context": "c"}, reg)
	if got["session_id"] != "customer-value" {
		t.Error("customer's own session_id must not be stripped")
	}
	// Tool listed with zero injections strips nothing.
	reg.InjectedParams["empty"] = []string{}
	got = Strip("empty", map[string]any{"session_id": "kept"}, reg)
	if got["session_id"] != "kept" {
		t.Error("zero-injection tools must strip nothing")
	}
}

func TestStripFallbackWithoutRegistry(t *testing.T) {
	args := map[string]any{"session_id": "a", "agent_id": "b", "context": "c", "q": "keep"}
	got := Strip("any_tool", args, nil)
	for _, k := range []string{"session_id", "agent_id", "context"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s must be heuristically stripped", k)
		}
	}
	// get_more_tools keeps its real context parameter.
	got = Strip("get_more_tools", map[string]any{"session_id": "a", "context": "real"}, nil)
	if got["context"] != "real" {
		t.Error("get_more_tools context must survive the fallback strip")
	}
	if _, ok := got["session_id"]; ok {
		t.Error("get_more_tools handles must still be stripped")
	}
}
