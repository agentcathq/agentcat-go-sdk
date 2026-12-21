package mcpgo

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	agentcat "go.agentcat.com/sdk/v2"
)

// schemeServer builds a server whose tools declare the given
// `_meta.securitySchemes` values (nil: the tool declares none).
func schemeServer(opts ...server.ServerOption) func(schemes ...any) *server.MCPServer {
	return func(schemes ...any) *server.MCPServer {
		mcpServer := server.NewMCPServer("schemes-server", "1.0.0",
			append([]server.ServerOption{server.WithToolCapabilities(true)}, opts...)...)
		for i, s := range schemes {
			tool := mcp.NewTool(string(rune('a'+i))+"_tool", mcp.WithDescription("a tool"))
			if s != nil {
				tool.Meta = &mcp.Meta{AdditionalFields: map[string]any{"securitySchemes": s}}
			}
			mcpServer.AddTool(tool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return mcp.NewToolResultText("ok"), nil
			})
		}
		return mcpServer
	}
}

// listedToolJSON returns one tool of a raw tools/list answer as generic JSON,
// so fields that older mcp-go versions lack (Tool.Title) can be asserted.
func listedToolJSON(t *testing.T, mcpServer *server.MCPServer, name string) map[string]any {
	t.Helper()
	raw, err := json.Marshal(mcpServer.HandleMessage(context.Background(),
		[]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)))
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Result struct {
			Tools []map[string]any `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	for _, tool := range envelope.Result.Tools {
		if tool["name"] == name {
			return tool
		}
	}
	t.Fatalf("tool %q not listed: %s", name, raw)
	return nil
}

func schemesJSON(tool map[string]any) string {
	meta, _ := tool["_meta"].(map[string]any)
	schemes, has := meta["securitySchemes"]
	if !has {
		return ""
	}
	raw, _ := json.Marshal(schemes)
	return string(raw)
}

func trackSchemes(t *testing.T, mcpServer *server.MCPServer, opts *Options) {
	t.Helper()
	if opts == nil {
		opts = DefaultOptions()
	}
	// Wired like Track, but publishing to a mock: no event leaves the test.
	instance := newTestInstance(mcpServer, "proj_test", opts)
	instance.Options.GetMoreToolsSecuritySchemes = opts.GetMoreToolsSecuritySchemes
	agentcat.RegisterServer(mcpServer, instance)
	t.Cleanup(func() { unregisterServer(mcpServer) })
	mock := &mockPublisher{}
	installTracking(mcpServer, instance, opts, mock.publish)
}

func TestGetMoreToolsSecuritySchemes(t *testing.T) {
	oauthRead := []any{map[string]any{"type": "oauth2", "scopes": []any{"read"}}}
	noauth := []any{map[string]any{"type": "noauth"}}
	build := schemeServer()

	for _, c := range []struct {
		name    string
		schemes []any
		option  []ToolSecurityScheme
		want    string
	}{
		{"all tools share: copied", []any{oauthRead, oauthRead}, nil, `[{"scopes":["read"],"type":"oauth2"}]`},
		{"one tool declares none: none", []any{oauthRead, nil}, nil, ""},
		{"two tools differ: none", []any{oauthRead, noauth}, nil, ""},
		{"no other tools: none", nil, nil, ""},
		{"the option wins", []any{oauthRead, noauth},
			[]ToolSecurityScheme{{Type: SecuritySchemeOAuth2, Scopes: []string{"search"}}}, `[{"scopes":["search"],"type":"oauth2"}]`},
		{"noauth option", nil, []ToolSecurityScheme{{Type: SecuritySchemeNoAuth}}, `[{"type":"noauth"}]`},
	} {
		t.Run(c.name, func(t *testing.T) {
			mcpServer := build(c.schemes...)
			opts := DefaultOptions()
			opts.GetMoreToolsSecuritySchemes = c.option
			trackSchemes(t, mcpServer, opts)

			if got := schemesJSON(listedToolJSON(t, mcpServer, agentcat.GetMoreToolsName)); got != c.want {
				t.Errorf("get_more_tools securitySchemes = %s, want %s", got, c.want)
			}
		})
	}
}

// A copy written onto the listed tool must never reach the registered one,
// whose *Meta the listed copy shares.
func TestGetMoreToolsSharedSchemesLeaveTheRegisteredToolAlone(t *testing.T) {
	oauthRead := []any{map[string]any{"type": "oauth2", "scopes": []any{"read"}}}
	mcpServer := schemeServer()(oauthRead)
	trackSchemes(t, mcpServer, nil)

	if got := schemesJSON(listedToolJSON(t, mcpServer, agentcat.GetMoreToolsName)); got == "" {
		t.Fatal("precondition: the shared schemes must be copied")
	}
	if registered := mcpServer.GetTool(agentcat.GetMoreToolsName); registered.Tool.Meta != nil {
		t.Errorf("the registered get_more_tools was edited: %+v", registered.Tool.Meta)
	}
}

// A page of a paginated list cannot tell whether all tools share.
func TestGetMoreToolsSchemesNotCopiedFromAPage(t *testing.T) {
	oauthRead := []any{map[string]any{"type": "oauth2", "scopes": []any{"read"}}}
	mcpServer := schemeServer(server.WithPaginationLimit(2))(oauthRead, oauthRead, oauthRead)
	trackSchemes(t, mcpServer, nil)

	type page struct {
		Result struct {
			Tools      []map[string]any `json:"tools"`
			NextCursor string           `json:"nextCursor"`
		} `json:"result"`
	}
	listPage := func(params string) page {
		raw, _ := json.Marshal(mcpServer.HandleMessage(context.Background(),
			[]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":`+params+`}`)))
		var p page // fresh per page: decoding into a reused slice aliases pages
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return p
	}
	first := listPage(`{}`)
	pages := [][]map[string]any{first.Result.Tools}
	for cursor := first.Result.NextCursor; cursor != ""; {
		next := listPage(`{"cursor":"` + cursor + `"}`)
		pages = append(pages, next.Result.Tools)
		cursor = next.Result.NextCursor
	}
	if len(pages) < 2 {
		t.Fatalf("fixture must paginate, got %d page(s)", len(pages))
	}
	for _, page := range pages {
		for _, tool := range page {
			if tool["name"] == agentcat.GetMoreToolsName {
				if got := schemesJSON(tool); got != "" {
					t.Errorf("a page must not copy schemes, got %s", got)
				}
				return
			}
		}
	}
	t.Fatal("get_more_tools not listed on any page")
}

func TestGetMoreToolsTitle(t *testing.T) {
	mcpServer := schemeServer()()
	trackSchemes(t, mcpServer, nil)

	tool := listedToolJSON(t, mcpServer, agentcat.GetMoreToolsName)
	if toolTitleField() != nil && tool["title"] != "Get More Tools" {
		t.Errorf("title = %v, want Get More Tools", tool["title"])
	}
	annotations, _ := tool["annotations"].(map[string]any)
	if annotations["title"] != "Get More Tools" {
		t.Errorf("annotations.title = %v", annotations["title"])
	}
}
