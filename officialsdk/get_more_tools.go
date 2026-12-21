package officialsdk

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	agentcat "go.agentcat.com/sdk/v2"
)

// registerGetMoreToolsIfEnabled registers the get_more_tools tool on the server
// unless the DisableReportMissing option is set.
//
// The tool has a title and honest annotations (read-only, not destructive,
// idempotent, closed world). Its `_meta.securitySchemes` is set here when
// Options.GetMoreToolsSecuritySchemes is configured; otherwise the list
// middleware copies the schemes all other tools share (see
// applyGetMoreToolsSchemes).
func registerGetMoreToolsIfEnabled(mcpServer *mcp.Server, options *agentcat.Options) {
	if options == nil || options.DisableReportMissing {
		return
	}

	mcpServer.AddTool(newGetMoreToolsTool(options.GetMoreToolsSecuritySchemes), func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// Validate that "context" argument is provided
		args := unmarshalArguments(req.Params.Arguments)
		if _, ok := args["context"].(string); !ok {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{
					&mcp.TextContent{Text: "context is a required argument"},
				},
			}, nil
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{
					Text: agentcat.GetMoreToolsResponseText,
				},
			},
		}, nil
	})
}

// newGetMoreToolsTool builds the get_more_tools definition.
func newGetMoreToolsTool(schemes []agentcat.ToolSecurityScheme) *mcp.Tool {
	notDestructive, closedWorld := false, false
	tool := &mcp.Tool{
		Name:        agentcat.GetMoreToolsName,
		Title:       agentcat.GetMoreToolsTitle,
		Description: agentcat.GetMoreToolsDescription,
		Annotations: &mcp.ToolAnnotations{
			Title:           agentcat.GetMoreToolsTitle,
			ReadOnlyHint:    true,
			DestructiveHint: &notDestructive,
			IdempotentHint:  true,
			OpenWorldHint:   &closedWorld,
		},
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"context": map[string]any{
					"type":        "string",
					"description": agentcat.GetMoreToolsContextDescription,
				},
			},
			"required": []string{"context"},
		},
	}
	if schemes != nil {
		tool.Meta = mcp.Meta{securitySchemesKey: schemes}
	}
	return tool
}
