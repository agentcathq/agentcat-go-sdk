package agentcat

import (
	"encoding/json"
	"testing"
)

// TestDefaultContextDescriptionIsPinned pins the default context description
// to Appendix A.3 of the cross-SDK 2.3 spec, byte for byte.
func TestDefaultContextDescriptionIsPinned(t *testing.T) {
	const want = `Explain why you are calling this tool and how it fits into the user's overall goal. This parameter is used to improve responses and provide guided error messages when possible. Provide 15-25 words and never use first person ('I', 'we', 'you') - maintain third-person perspective. NEVER include sensitive information such as credentials, passwords, or personal data. Example (20 words): "Searching across the organization's repositories to find all open issues related to performance complaints and latency issues for team prioritization."`
	if DefaultContextDescription != want {
		t.Errorf("DefaultContextDescription drifted:\n got: %q\nwant: %q", DefaultContextDescription, want)
	}
	if got := ResolveContextDescription(""); got != want {
		t.Errorf("empty custom description must resolve to the default, got %q", got)
	}
}

func TestGetMoreToolsSecuritySchemes(t *testing.T) {
	oauth := []any{map[string]any{"type": "oauth2", "scopes": []any{"read"}}}
	oauthReordered := []any{map[string]any{"scopes": []any{"read"}, "type": "oauth2"}}
	noauth := []any{map[string]any{"type": "noauth"}}
	configured := []ToolSecurityScheme{{Type: SecuritySchemeOAuth2, Scopes: []string{"search"}}}

	for _, c := range []struct {
		name       string
		configured []ToolSecurityScheme
		perTool    []any
		complete   bool
		want       string
	}{
		{"configured wins over shared", configured, []any{oauth, oauth}, true, `[{"type":"oauth2","scopes":["search"]}]`},
		{"configured wins on a page", configured, nil, false, `[{"type":"oauth2","scopes":["search"]}]`},
		{"configured noauth", []ToolSecurityScheme{{Type: SecuritySchemeNoAuth}}, nil, true, `[{"type":"noauth"}]`},
		{"all share", nil, []any{oauth, oauth}, true, `[{"scopes":["read"],"type":"oauth2"}]`},
		{"key order does not matter", nil, []any{oauth, oauthReordered}, true, `[{"scopes":["read"],"type":"oauth2"}]`},
		{"one declares none", nil, []any{oauth, nil}, true, "null"},
		{"two differ", nil, []any{oauth, noauth}, true, "null"},
		{"no other tools", nil, nil, true, "null"},
		{"a page never copies", nil, []any{oauth, oauth}, false, "null"},
	} {
		t.Run(c.name, func(t *testing.T) {
			raw, _ := json.Marshal(GetMoreToolsSecuritySchemes(c.configured, c.perTool, c.complete))
			if string(raw) != c.want {
				t.Errorf("got %s, want %s", raw, c.want)
			}
		})
	}
}
