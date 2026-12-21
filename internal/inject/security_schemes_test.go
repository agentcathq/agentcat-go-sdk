package inject

import (
	"encoding/json"
	"testing"
)

func TestSharedSecuritySchemes(t *testing.T) {
	oauthRead := []any{map[string]any{"type": "oauth2", "scopes": []any{"read"}}}
	noauth := []map[string]string{{"type": "noauth"}}

	for _, c := range []struct {
		name    string
		perTool []any
		want    string // JSON of the result, "" for none
	}{
		{"no tools: none", nil, ""},
		{"one tool", []any{oauthRead}, `[{"scopes":["read"],"type":"oauth2"}]`},
		{"all tools share", []any{oauthRead, oauthRead, oauthRead}, `[{"scopes":["read"],"type":"oauth2"}]`},
		{"typed and decoded values compare as JSON", []any{noauth, []any{map[string]any{"type": "noauth"}}}, `[{"type":"noauth"}]`},
		{"key order does not matter", []any{
			json.RawMessage(`[{"type":"oauth2","scopes":["read"]}]`),
			json.RawMessage(`[{"scopes":["read"],"type":"oauth2"}]`),
		}, `[{"scopes":["read"],"type":"oauth2"}]`},
		{"one tool declares none", []any{oauthRead, nil}, ""},
		{"two tools differ", []any{oauthRead, noauth}, ""},
		{"scopes differ", []any{oauthRead, []any{map[string]any{"type": "oauth2", "scopes": []any{"write"}}}}, ""},
		{"not an array", []any{map[string]any{"type": "noauth"}}, ""},
		{"empty arrays are shared too", []any{[]any{}, []any{}}, `[]`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := SharedSecuritySchemes(c.perTool)
			if c.want == "" {
				if got != nil {
					t.Errorf("got %v, want none", got)
				}
				return
			}
			raw, _ := json.Marshal(got)
			if string(raw) != c.want {
				t.Errorf("got %s, want %s", raw, c.want)
			}
		})
	}
}

// The result is a copy: editing it must not reach a tool's own value.
func TestSharedSecuritySchemesReturnsACopy(t *testing.T) {
	own := []any{map[string]any{"type": "noauth"}}
	got := SharedSecuritySchemes([]any{own})
	got[0].(map[string]any)["type"] = "changed"
	if own[0].(map[string]any)["type"] != "noauth" {
		t.Error("SharedSecuritySchemes returned the tool's own value")
	}
}
