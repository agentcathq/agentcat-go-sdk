package officialsdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	agentcat "go.agentcat.com/sdk/v2"
)

// newTrackingMiddleware intercepts tools/list (schema injection) and
// tools/call (handle resolution, stripping, event capture).
// Every other method — server/discover included — passes through untouched
// and unpublished.
//
// Capture is SYNCHRONOUS, on the request's own goroutine, exactly as the mcpgo
// adapter does it. There is no capture-side queue and no drop arm: the one
// bounded queue in this SDK is the publisher's, which is the designed
// backpressure point and already drops with a warning. A second bound here
// meant an event could die in two places for two different reasons, and the
// adapter's own drop was pure data loss — the whole point of an analytics SDK
// is not to lose events.
//
// Safe because the go-sdk releases every call but `initialize` to run
// concurrently (jsonrpc2.Async, mcp/server.go:1911-1915) on its own goroutine
// (internal/jsonrpc2/conn.go:681-689), and responses to outgoing
// server→client calls are retired directly in the read loop
// (internal/jsonrpc2/conn.go:526-534) rather than queued behind handlers. So a
// customer callback may call back into the session without deadlocking, and a
// slow one delays only its own tool call.
func newTrackingMiddleware(
	serverRef *mcp.Server,
	projectID string,
	opts *Options,
	publishFn func(*agentcat.Event),
	serverImpl *mcp.Implementation,
) mcp.Middleware {
	agentcatVersion := agentcat.GetDependencyVersion(agentcat.SDKModulePath)

	return func(next mcp.MethodHandler) mcp.MethodHandler {
		target := &rebuildTarget{next: next}
		stashRebuild(getMCPcat(serverRef), target)
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			// Read the chain through the holder on EVERY dispatch: this
			// closure's reference to target is what keeps the holder alive
			// exactly as long as the server holds this handler. Referencing
			// the outer next here instead would leave target uncaptured and
			// collected immediately, and rebuild-on-demand would permanently
			// stand down on a live server.
			next := target.next
			switch method {
			case "tools/list":
				result, err := next(ctx, method, req)
				func() {
					defer func() {
						if r := recover(); r != nil {
							agentcat.LogRecoveredPanic("officialsdk list injection", r)
						}
					}()
					if instance := getMCPcat(serverRef); instance != nil {
						handleToolsList(req, result, instance, agentcat.BuildInjectConfig(instance.Options, opts.ResolveSessionID != nil))
					}
				}()
				maybeStartServerInfo(ctx, agentcat.ServerInfoTriggerToolsList, req, next, serverRef, serverImpl, opts.ResolveSessionID != nil)
				return result, err
			case "tools/call":
				return handleToolCall(ctx, req, next, serverRef, projectID, opts, publishFn, serverImpl, agentcatVersion)
			default:
				return next(ctx, method, req)
			}
		}
	}
}

// handleToolCall implements the v2 call path:
// resolve → strip (cloned) → dispatch → publish. The customer's result is
// returned unchanged.
func handleToolCall(
	ctx context.Context,
	req mcp.Request,
	next mcp.MethodHandler,
	serverRef *mcp.Server,
	projectID string,
	opts *Options,
	publishFn func(*agentcat.Event),
	serverImpl *mcp.Implementation,
	agentcatVersion string,
) (mcp.Result, error) {
	ctr, ok := req.(*mcp.CallToolRequest)
	if !ok {
		return next(ctx, "tools/call", req)
	}

	instance := getMCPcat(serverRef)
	tracing := instance != nil && instance.Options != nil && !instance.Options.DisableTracing
	toolName := ctr.Params.Name

	// Raw arguments: recorded on the event exactly as the agent sent them.
	// Numbers decode as json.Number, not float64: the stripped dispatch below
	// re-marshals this map, and a float64 decode would silently corrupt
	// customer integers above 2^53 in both the dispatch and the event.
	rawArgs := map[string]any{}
	if len(ctr.Params.Arguments) > 0 {
		if m, ok := decodeJSONObject(ctr.Params.Arguments); ok {
			rawArgs = m
		}
	}

	// Registries: load, or rebuild on demand (fresh factory instance). This
	// MUST precede handle resolution: the registries are what say whether the
	// session_id argument is ours to read or the customer's own parameter.
	var reg *agentcat.Registries
	if instance != nil {
		reg = instance.Registries.Load()
		if reg == nil && instance.RebuildTools != nil {
			func() {
				defer func() {
					if r := recover(); r != nil {
						agentcat.LogRecoveredPanic("officialsdk registry rebuild", r)
					}
				}()
				if tools, err := instance.RebuildTools(ctx, ctr.Session); err == nil && tools != nil {
					_, rebuilt := agentcat.BuildInjectedTools(agentcat.BuildInjectConfig(instance.Options, opts.ResolveSessionID != nil), tools)
					reg = instance.MergeRegistries(rebuilt)
					agentcat.ReportSessionParamCollisions(instance, rebuilt)
				}
			}()
		}
	}

	// Per-call handle resolution (stateless). Guarded so a panic degrades to
	// an untracked dispatch, never a broken request.
	var (
		resolution agentcat.SessionResolution
		agentID    string
		mrtr       string
	)
	if tracing {
		func() {
			defer func() {
				if r := recover(); r != nil {
					agentcat.LogRecoveredPanic("officialsdk handle resolution", r)
					tracing = false
				}
			}()
			var hook func() (string, error)
			if opts.ResolveSessionID != nil {
				hook = func() (string, error) { return opts.ResolveSessionID(ctx, req) }
			}
			resolution = agentcat.ResolveSessionHandle(rawArgs, hook, projectID,
				agentcat.SessionParamIsOurs(toolName, reg))
			if opts.EnableAgentTracking {
				agentID, _ = agentcat.ExtractHandle(rawArgs, agentcat.ParamAgentID)
			}
			if hasInputResponses(ctr.Params) {
				mrtr = agentcat.MRTRContinuation
			}
		}()
	}

	// Strip injected params on a CLONE; the customer's request is untouched.
	stripped := stripArgumentsSafely(rawArgs, func() map[string]any {
		return agentcat.StripToolArguments(toolName, rawArgs, reg)
	})
	dispatchReq := ctr
	if len(rawArgs) != len(stripped) {
		if cleaned, err := json.Marshal(stripped); err == nil {
			paramsCopy := *ctr.Params
			paramsCopy.Arguments = cleaned
			reqCopy := *ctr
			reqCopy.Params = &paramsCopy
			dispatchReq = &reqCopy
		}
	}

	start := time.Now()
	result, err := next(ctx, "tools/call", dispatchReq)
	ms := time.Since(start).Milliseconds()
	if ms > math.MaxInt32 {
		ms = math.MaxInt32
	}
	duration := int32(ms)

	toolResult, _ := result.(*mcp.CallToolResult)

	// MRTR intermediate round: tag it.
	if resultNeedsInput(toolResult) {
		mrtr = agentcat.MRTRInputRequired
	}

	// Capture synchronously, on this request's own goroutine. The event records
	// the raw request and the customer's result; Publish itself is
	// non-blocking, so the only queue in the path is the publisher's — the one
	// designed to absorb backpressure and to say so when it cannot.
	if tracing {
		userIntent, _ := rawArgs[agentcat.ParamContext].(string)
		if instance.Options.DisableToolCallContext {
			userIntent = ""
		}
		func() {
			// Capture now runs inside the customer's request, so a panic here
			// would surface as a failed tool call. Recover, log, drop the
			// event — the call still returns normally.
			defer func() {
				if r := recover(); r != nil {
					agentcat.LogRecoveredPanic("officialsdk event capture", r)
				}
			}()
			captureToolCallEvent(ctx, ctr, result, err, duration, projectID, opts,
				publishFn, serverImpl, agentcatVersion, resolution, agentID, mrtr, userIntent, rawArgs)
		}()
	}

	maybeStartServerInfo(ctx, agentcat.ServerInfoTriggerForTool(toolName), req, next, serverRef, serverImpl, opts.ResolveSessionID != nil)
	return result, err
}

// stripArgumentsSafely runs the argument strip under a panic guard, like every
// other seam on the synchronous request path. On panic it returns the raw
// arguments so the call dispatches unmodified — never broken.
func stripArgumentsSafely(rawArgs map[string]any, strip func() map[string]any) (stripped map[string]any) {
	defer func() {
		if r := recover(); r != nil {
			agentcat.LogRecoveredPanic("officialsdk argument stripping", r)
			stripped = rawArgs
		}
	}()
	return strip()
}

// decodeJSONObject decodes raw JSON into a map. Numbers decode as json.Number
// so they re-marshal as the customer's original literal — decoding them as
// float64 would change large integers (and break an "type":"integer" output
// schema). Non-objects (arrays, primitives, null) are rejected untouched.
func decodeJSONObject(raw []byte) (map[string]any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

// captureToolCallEvent builds and publishes the single mcp:tools/call event.
func captureToolCallEvent(
	ctx context.Context,
	ctr *mcp.CallToolRequest,
	result mcp.Result,
	callErr error,
	duration int32,
	projectID string,
	opts *Options,
	publishFn func(*agentcat.Event),
	serverImpl *mcp.Implementation,
	agentcatVersion string,
	resolution agentcat.SessionResolution,
	agentID string,
	mrtr string,
	userIntent string,
	rawArgs map[string]any,
) {
	isError := callErr != nil
	errorDetails := callErr
	if !isError {
		if toolResult, ok := result.(*mcp.CallToolResult); ok && toolResult.IsError {
			isError = true
			var msgs []string
			for _, c := range toolResult.Content {
				if tc, ok := c.(*mcp.TextContent); ok {
					msgs = append(msgs, tc.Text)
				}
			}
			if len(msgs) > 0 {
				errorDetails = fmt.Errorf("%s", strings.Join(msgs, " "))
			}
		}
	}

	ec := &agentcat.EventContext{
		ProjectID:       projectID,
		SessionID:       resolution.SessionID,
		SessionSource:   string(resolution.Source),
		SessionKey:      resolution.Key,
		SessionVersion:  resolution.Version(),
		ProtocolVersion: protocolVersionOf(ctr),
		AgentID:         agentID,
		MRTR:            mrtr,
		SDKLanguage:     "Go",
		AgentcatVersion: agentcatVersion,
	}
	// Per-request client identity: _meta reserved keys first, then the
	// initialize capture, so one path covers 2026 and pre-2026 clients.
	// go-sdk v1.7.0 runs that ladder itself; compat.go rebuilds it on older
	// versions. Narrow defensively.
	if info := clientInfoOf(ctr); info != nil {
		ec.ClientName = info.Name
		ec.ClientVersion = info.Version
	}
	if serverImpl != nil {
		ec.ServerName = serverImpl.Name
		ec.ServerVersion = serverImpl.Version
	}

	// Identify runs on EVERY tool call; result stamps this event only. An
	// identity without a user ID names no actor, so it is dropped rather than
	// stamping an empty actor onto the event. It must run before
	// NewToolCallEvent: the session ID of a supplied conversation value
	// includes the actor.
	if opts.Identify != nil {
		if identity := safeIdentify(ctx, opts, ctr); identity != nil && identity.UserID != "" {
			ec.Identity = identity
		}
	}

	evt := agentcat.NewToolCallEvent(ec, &duration, isError, errorDetails)
	if evt == nil {
		return
	}
	if userIntent != "" {
		evt.UserIntent = &userIntent
	}
	if toolName := ctr.Params.Name; toolName != "" {
		evt.ResourceName = &toolName
	}

	// Raw, unstripped request — exactly what the agent sent.
	evt.Parameters = map[string]any{"name": ctr.Params.Name, "arguments": rawArgs}
	if extra := extractExtra(ctr); extra != nil {
		evt.Parameters["extra"] = extra
	}
	if result != nil && !isError {
		evt.Response = extractResponse("tools/call", result)
	}
	// Estimated on the raw payloads here, before the publisher's redaction
	// hooks run; nothing downstream recomputes them.
	agentcat.ApplyTokenEstimates(evt)

	// Customer tags/properties first, then SDK tags (SDK wins, cap-exempt).
	attachEventMetadata(ctx, opts, ctr, evt)
	agentcat.ApplySDKTags(evt, ec)

	publishFn(evt)
}

// safeIdentify invokes the user-supplied Identify callback with panic
// recovery so a faulty callback can never break event capture.
func safeIdentify(ctx context.Context, opts *Options, req mcp.Request) (identity *agentcat.UserIdentity) {
	defer func() {
		if r := recover(); r != nil {
			agentcat.LogRecoveredPanic("officialsdk Identify callback", r)
			identity = nil
		}
	}()
	return opts.Identify(ctx, req)
}
