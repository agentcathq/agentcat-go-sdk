package officialsdk

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	agentcat "go.agentcat.com/sdk/v2"
)

// newSchemeServer builds a tracked server (mock publisher) whose tools declare the given
// `_meta.securitySchemes` values (nil: the tool declares none). It returns a
// connected client session.
func newSchemeServer(t *testing.T, opts *Options, serverOpts *mcp.ServerOptions, schemes ...any) (*mcp.Server, *mcp.ClientSession) {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "schemes-server", Version: "1.0.0"}, serverOpts)
	for i, s := range schemes {
		tool := &mcp.Tool{
			Name:        string(rune('a'+i)) + "_tool",
			Description: "a tool",
			InputSchema: map[string]any{"type": "object"},
		}
		if s != nil {
			tool.Meta = mcp.Meta{"securitySchemes": s}
		}
		server.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
		})
	}
	if opts == nil {
		opts = DefaultOptions()
	}
	// Wired like Track, but publishing to a mock: no event leaves the test.
	coreOpts := &agentcat.Options{
		DisableReportMissing:        opts.DisableReportMissing,
		GetMoreToolsSecuritySchemes: opts.GetMoreToolsSecuritySchemes,
		DisableToolCallContext:      opts.DisableToolCallContext,
	}
	agentcat.RegisterServer(server, &agentcat.AgentCatInstance{ProjectID: "proj_test", Options: coreOpts})
	t.Cleanup(func() { agentcat.UnregisterServer(server) })
	mock := &mockPublisher{}
	server.AddReceivingMiddleware(newTrackingMiddleware(server, "proj_test", opts, mock.publish,
		&mcp.Implementation{Name: "schemes-server", Version: "1.0.0"}))
	registerGetMoreToolsIfEnabled(server, coreOpts)
	return server, connectClient(t, server)
}

// listedGetMoreTools lists every page and returns get_more_tools and the
// number of pages it took.
func listedGetMoreTools(t *testing.T, cs *mcp.ClientSession) (*mcp.Tool, int) {
	t.Helper()
	var found *mcp.Tool
	pages := 0
	params := &mcp.ListToolsParams{}
	for {
		res, err := cs.ListTools(context.Background(), params)
		if err != nil {
			t.Fatalf("ListTools: %v", err)
		}
		pages++
		for _, tool := range res.Tools {
			if tool.Name == agentcat.GetMoreToolsName {
				found = tool
			}
		}
		if res.NextCursor == "" {
			break
		}
		params = &mcp.ListToolsParams{Cursor: res.NextCursor}
	}
	if found == nil {
		t.Fatal("get_more_tools not listed")
	}
	return found, pages
}

func schemesOf(tool *mcp.Tool) string {
	schemes, has := tool.Meta["securitySchemes"]
	if !has {
		return ""
	}
	raw, _ := json.Marshal(schemes)
	return string(raw)
}

func TestGetMoreToolsSecuritySchemes(t *testing.T) {
	oauthRead := []any{map[string]any{"type": "oauth2", "scopes": []any{"read"}}}
	noauth := []any{map[string]any{"type": "noauth"}}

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
			opts := DefaultOptions()
			opts.GetMoreToolsSecuritySchemes = c.option
			_, cs := newSchemeServer(t, opts, nil, c.schemes...)

			tool, _ := listedGetMoreTools(t, cs)
			if got := schemesOf(tool); got != c.want {
				t.Errorf("get_more_tools securitySchemes = %s, want %s", got, c.want)
			}
		})
	}
}

// A page of a paginated list cannot tell whether all tools share.
func TestGetMoreToolsSchemesNotCopiedFromAPage(t *testing.T) {
	oauthRead := []any{map[string]any{"type": "oauth2", "scopes": []any{"read"}}}
	_, cs := newSchemeServer(t, nil, &mcp.ServerOptions{PageSize: 2}, oauthRead, oauthRead, oauthRead)

	tool, pages := listedGetMoreTools(t, cs)
	if pages < 2 {
		t.Fatalf("fixture must paginate, got %d page(s)", pages)
	}
	if got := schemesOf(tool); got != "" {
		t.Errorf("a page must not copy schemes, got %s", got)
	}
}

// The copy is written onto the listed tool only: a later list that no longer
// qualifies must not see a schemes value left behind by an earlier one.
func TestGetMoreToolsSharedSchemesLeaveTheRegisteredToolAlone(t *testing.T) {
	oauthRead := []any{map[string]any{"type": "oauth2", "scopes": []any{"read"}}}
	server, cs := newSchemeServer(t, nil, nil, oauthRead)

	if tool, _ := listedGetMoreTools(t, cs); schemesOf(tool) == "" {
		t.Fatal("precondition: the shared schemes must be copied")
	}
	server.AddTool(&mcp.Tool{Name: "z_tool", Description: "no schemes", InputSchema: map[string]any{"type": "object"}},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{}, nil
		})
	if tool, _ := listedGetMoreTools(t, cs); schemesOf(tool) != "" {
		t.Errorf("a copy from an earlier list leaked into the registered tool: %s", schemesOf(tool))
	}
}

func TestGetMoreToolsDefinition(t *testing.T) {
	_, cs := newSchemeServer(t, nil, nil)

	tool, _ := listedGetMoreTools(t, cs)
	if tool.Title != "Get More Tools" {
		t.Errorf("title = %q", tool.Title)
	}
	if tool.Description != agentcat.GetMoreToolsDescription {
		t.Errorf("description = %q", tool.Description)
	}
	a := tool.Annotations
	if a == nil {
		t.Fatal("get_more_tools has no annotations")
	}
	if a.Title != "Get More Tools" || !a.ReadOnlyHint || !a.IdempotentHint {
		t.Errorf("annotations = %+v", a)
	}
	if a.DestructiveHint == nil || *a.DestructiveHint {
		t.Error("get_more_tools must declare destructiveHint false")
	}
	if a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Error("get_more_tools must declare openWorldHint false")
	}
	raw, _ := json.Marshal(tool.InputSchema)
	var schema map[string]any
	_ = json.Unmarshal(raw, &schema)
	props, _ := schema["properties"].(map[string]any)
	if ctx, _ := props["context"].(map[string]any); ctx["description"] != agentcat.GetMoreToolsContextDescription {
		t.Errorf("context description = %v", props["context"])
	}

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      agentcat.GetMoreToolsName,
		Arguments: map[string]any{"context": "need a CSV parser"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError || firstText(t, res) != agentcat.GetMoreToolsResponseText {
		t.Errorf("answer = %+v", res.Content)
	}
}
