package mcpgo

import (
	"context"
	"encoding/json"
	"weak"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	agentcat "go.agentcat.com/sdk/v2"
)

// Config derivation is shared: agentcat.BuildInjectConfig(instance.Options,
// hookMode). Do not duplicate it here.

// normalizeMCPGoTools converts listed tools to the engine's neutral form.
// mcp-go tools carry either a structured InputSchema or RawInputSchema;
// marshaling the whole tool's schema handles both.
//
// A schema this SDK cannot read is marked OPAQUE rather than dropped to nil:
// nil would read as "declares no schema", and the pipeline would then be free
// to write one — replacing a contract the customer really did declare (a
// legal `true` schema, say, which accepts anything) with AgentCat's guess.
// Opaque tools are advertised exactly as the customer wrote them.
func normalizeMCPGoTools(tools []mcp.Tool) []agentcat.NormalizedTool {
	out := make([]agentcat.NormalizedTool, 0, len(tools))
	for _, t := range tools {
		nt := agentcat.NormalizedTool{Name: t.Name}
		inRaw := t.RawInputSchema
		if inRaw == nil {
			b, err := json.Marshal(t.InputSchema)
			if err != nil {
				nt.InputSchemaOpaque = true
			} else {
				inRaw = b
			}
		}
		if inRaw != nil {
			if so, err := agentcat.ParseSchemaObject(inRaw); err == nil {
				nt.InputSchema = so
			} else {
				agentcat.LogWarn("mcpgo: tool %q has an input schema this SDK cannot parse; advertising it untouched: %v", t.Name, err)
				nt.InputSchemaOpaque = true
			}
		}
		out = append(out, nt)
	}
	return out
}

// applyInjectedToolsMCPGo writes mutated input schemas back as RawInputSchema
// on the listed tools. Output schemas are never edited. mcp-go hands the hook value copies, so
// the server's registered tools are never touched — but their Properties maps
// are shared, so the structured fields are replaced wholesale rather than
// edited (mcp-go also forbids mixing structured and raw schemas on one tool).
//
// A tool whose schema the engine could not read is skipped entirely: writing
// anything back over it would destroy the customer's declared contract.
func applyInjectedToolsMCPGo(result *mcp.ListToolsResult, injected []agentcat.NormalizedTool) {
	byName := make(map[string]agentcat.NormalizedTool, len(injected))
	for _, nt := range injected {
		byName[nt.Name] = nt
	}
	for i := range result.Tools {
		nt, ok := byName[result.Tools[i].Name]
		if !ok {
			continue
		}
		if nt.InputSchema != nil && !nt.InputSchemaOpaque {
			if raw, err := json.Marshal(nt.InputSchema); err == nil {
				result.Tools[i].InputSchema = mcp.ToolInputSchema{}
				result.Tools[i].RawInputSchema = raw
			}
		}
	}
}

// stashRebuild wires the instance's rebuild function so a tools/call landing
// on an instance that never served tools/list can still get registries: it
// drives a synthetic tools/list through the server, and the list hook above
// stores the registries as a side effect (hence the nil tool list return).
//
// mcp-go exposes no inner list handler to call directly — unlike the official
// SDK's middleware chain. MCPServer.ListTools() would return the registered
// tools, but only the server's own message entry point honours tool filters
// and session-scoped tools, which is what the advertised list depends on. It
// runs once per instance until a real tools/list arrives; the customer's own
// hooks observe that one synthetic request.
func stashRebuild(instance *agentcat.AgentCatInstance, mcpServer *server.MCPServer) {
	if instance == nil || mcpServer == nil {
		return
	}
	weakServer := weak.Make(mcpServer)
	instance.RebuildTools = func(ctx context.Context, _ any) ([]agentcat.NormalizedTool, error) {
		live := weakServer.Value()
		if live == nil {
			return nil, nil
		}
		raw := json.RawMessage(`{"jsonrpc":"2.0","id":"agentcat-rebuild","method":"tools/list","params":{}}`)
		_ = live.HandleMessage(context.WithValue(ctx, registryRebuildKey{}, true), raw)
		return nil, nil
	}
}

// registryRebuildKey marks the context of the synthetic tools/list a rebuild
// drives. That list serves a tool call, so it is not a list request a client
// made, and it never runs the server info check of one.
type registryRebuildKey struct{}

func isRegistryRebuild(ctx context.Context) bool {
	marked, _ := ctx.Value(registryRebuildKey{}).(bool)
	return marked
}

// registerListInjection wires the AfterListTools hook that runs the pure
// pipeline and stores the registries on the instance. Registered once per
// Hooks value: the closure captures no server — the live server comes from
// the request context and its configuration from the registry, so the same
// closure serves every tracked server sharing these Hooks and stands down
// for untracked ones.
func registerListInjection(hooks *server.Hooks) {
	hooks.AddAfterListTools(func(ctx context.Context, id any, message *mcp.ListToolsRequest, result *mcp.ListToolsResult) {
		// Hooks run synchronously inside mcp-go's request handling, which has
		// no panic recovery of its own: recover, log, and advertise the
		// untouched list rather than crashing the customer's server.
		defer func() {
			if r := recover(); r != nil {
				agentcat.LogRecoveredPanic("mcpgo list injection", r)
			}
		}()
		srv := server.ServerFromContext(ctx)
		if srv == nil {
			return
		}
		instance := agentcat.GetInstance(srv)
		if instance == nil || instance.Options == nil || result == nil {
			return
		}
		cfg := agentcat.BuildInjectConfig(instance.Options, instance.HookMode)
		normalized := normalizeMCPGoTools(result.Tools)
		injected, reg := agentcat.BuildInjectedTools(cfg, normalized)
		applyInjectedToolsMCPGo(result, injected)
		applyGetMoreToolsSchemes(result, instance.Options, message)
		// MERGE, never replace: this list may be one page of a paginated
		// result, or a filtered or session-scoped subset. Tools it does not
		// name must keep the entries an earlier list recorded for them, or
		// their injected arguments stop being stripped.
		instance.MergeRegistries(reg)
		// Report any session_id the customer declared themselves: this list
		// is where the collision becomes known, and it costs them correlation.
		agentcat.ReportSessionParamCollisions(instance, reg)
		// Tools registered after Track get AgentCat's properties declared on
		// their registered schemas here, before any call can arrive: an agent
		// can only call a tool it has listed. Session-scoped tools are only
		// reachable from here, where the session is in context.
		declareRegisteredSchemas(srv, cfg)
		declareSessionSchemas(ctx, srv, cfg)
		if !isRegistryRebuild(ctx) {
			maybeStartServerInfo(ctx, agentcat.ServerInfoTriggerToolsList, capturerFor(srv))
		}
	})
}

// applyGetMoreToolsSchemes sets the `_meta.securitySchemes` of AgentCat's own
// get_more_tools entry in a tools/list result: the configured
// Options.GetMoreToolsSecuritySchemes, or else the schemes every other listed
// tool shares. A paginated list shows only some tools, so it copies nothing.
//
// Only AgentCat's own registration is touched (matched by its description): a
// customer tool that replaced it keeps whatever it declares. The listed tool
// is a copy, but its *Meta is shared with the registered tool, so a fresh
// Meta is written rather than the shared one edited.
func applyGetMoreToolsSchemes(result *mcp.ListToolsResult, opts *agentcat.Options, message *mcp.ListToolsRequest) {
	if result == nil || opts == nil || opts.DisableReportMissing {
		return
	}
	target := -1
	perTool := make([]any, 0, len(result.Tools))
	for i, tool := range result.Tools {
		if tool.Name == agentcat.GetMoreToolsName {
			if tool.Description == agentcat.GetMoreToolsDescription {
				target = i
			}
			continue
		}
		perTool = append(perTool, securitySchemesOf(tool.Meta))
	}
	if target < 0 {
		return
	}
	complete := result.NextCursor == "" && (message == nil || message.Params.Cursor == "")
	schemes := agentcat.GetMoreToolsSecuritySchemes(opts.GetMoreToolsSecuritySchemes, perTool, complete)

	tool := &result.Tools[target]
	fields := map[string]any{}
	var progressToken mcp.ProgressToken
	if tool.Meta != nil {
		progressToken = tool.Meta.ProgressToken
		for k, v := range tool.Meta.AdditionalFields {
			fields[k] = v
		}
	}
	if schemes == nil {
		if _, had := fields[securitySchemesKey]; !had {
			return
		}
		delete(fields, securitySchemesKey)
	} else {
		fields[securitySchemesKey] = schemes
	}
	if len(fields) == 0 && progressToken == nil {
		tool.Meta = nil
		return
	}
	tool.Meta = &mcp.Meta{ProgressToken: progressToken, AdditionalFields: fields}
}

// securitySchemesKey is the `_meta` key that carries a tool's security schemes.
const securitySchemesKey = "securitySchemes"

// securitySchemesOf returns a tool's `_meta.securitySchemes`, or nil.
func securitySchemesOf(meta *mcp.Meta) any {
	if meta == nil {
		return nil
	}
	return meta.AdditionalFields[securitySchemesKey]
}
