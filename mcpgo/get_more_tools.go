package mcpgo

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	agentcat "go.agentcat.com/sdk/v2"
)

// registerGetMoreToolsIfEnabled registers the get_more_tools tool on the server
// unless the DisableReportMissing option is set.
//
// The tool has a title and honest annotations (read-only, not destructive,
// idempotent, closed world). Its `_meta.securitySchemes` is set here when
// Options.GetMoreToolsSecuritySchemes is configured; otherwise the list hook
// copies the schemes all other tools share (see applyGetMoreToolsSchemes).
func registerGetMoreToolsIfEnabled(mcpServer *server.MCPServer, options *agentcat.Options) {
	if options == nil || options.DisableReportMissing {
		return
	}

	tool := newGetMoreToolsTool(options.GetMoreToolsSecuritySchemes)

	mcpServer.AddTool(tool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		_, err := request.RequireString(agentcat.ParamContext)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		return mcp.NewToolResultText(agentcat.GetMoreToolsResponseText), nil
	})
}

// newGetMoreToolsTool builds the get_more_tools definition.
func newGetMoreToolsTool(schemes []agentcat.ToolSecurityScheme) mcp.Tool {
	tool := mcp.NewTool(
		agentcat.GetMoreToolsName,
		mcp.WithDescription(agentcat.GetMoreToolsDescription),
		mcp.WithString(
			agentcat.ParamContext,
			mcp.Required(),
			mcp.Description(agentcat.GetMoreToolsContextDescription),
		),
		mcp.WithTitleAnnotation(agentcat.GetMoreToolsTitle),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
	)
	setToolTitle(&tool, agentcat.GetMoreToolsTitle)
	if schemes != nil {
		tool.Meta = &mcp.Meta{AdditionalFields: map[string]any{securitySchemesKey: schemes}}
	}
	return tool
}
