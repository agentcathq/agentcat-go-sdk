package mcpgo

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	agentcat "go.agentcat.com/sdk/v2"
)

// ── one-step sessions ───────────────────────────────────────────────

func TestCallWithoutSessionIsOmitted(t *testing.T) {
	h := newSpyHarness(t, nil)

	res, evt := h.call("add_todo", map[string]any{
		"title":   "hi",
		"context": "adding my first todo",
	})

	// Nothing is added to the result.
	assertNoSessionDecoration(t, res)

	// The event has no session ID: the AgentCat backend assigns the session.
	if evt.SessionId.Get() != nil {
		t.Errorf("sessionId = %q, want none", evt.GetSessionId())
	}
	tags := *evt.Tags
	if tags["agentcat_session_id_source"] != "omitted" {
		t.Errorf("session source tag = %q, want omitted", tags["agentcat_session_id_source"])
	}
	if tags["agentcat_session_version"] != "2" {
		t.Errorf("session version tag = %q, want 2", tags["agentcat_session_version"])
	}
	if _, has := tags["agentcat_session_key"]; has {
		t.Error("no session key tag without a supplied value")
	}

	// The event records the RAW request (context included) and user intent.
	args, _ := evt.Parameters["arguments"].(map[string]any)
	if args["title"] != "hi" {
		t.Errorf("raw request must be recorded, got parameters %v", evt.Parameters)
	}
	if args["context"] != "adding my first todo" {
		t.Errorf("raw request must include context verbatim, got %v", args)
	}
	if evt.UserIntent == nil || *evt.UserIntent != "adding my first todo" {
		t.Errorf("user intent = %v, want the context value", evt.UserIntent)
	}
}

// TestStartWordCountsAsAbsent pins the start word of the earlier two-step
// handshake: a client with a cached schema can still send it, and it resolves
// exactly like an omitted session_id.
func TestStartWordCountsAsAbsent(t *testing.T) {
	h := newSpyHarness(t, nil)

	for _, value := range []any{"start", " START ", "", "   "} {
		res, evt := h.call("add_todo", map[string]any{"title": "hi", "session_id": value})
		assertNoSessionDecoration(t, res)
		if evt.SessionId.Get() != nil {
			t.Errorf("%q: sessionId = %q, want none", value, evt.GetSessionId())
		}
		if got := (*evt.Tags)["agentcat_session_id_source"]; got != "omitted" {
			t.Errorf("%q: session source tag = %q, want omitted", value, got)
		}
		args, _ := evt.Parameters["arguments"].(map[string]any)
		if args["session_id"] != value {
			t.Errorf("raw arguments must record the value verbatim, got %v", args)
		}
	}
}

func TestSuppliedConversationValueIsDerived(t *testing.T) {
	h := newSpyHarness(t, nil)

	res, evt := h.call("add_todo", map[string]any{"title": "hi", "session_id": " fix-login-bug "})
	assertNoSessionDecoration(t, res)
	if got, want := evt.GetSessionId(), derivedSession(evt, "fix-login-bug"); got != want {
		t.Errorf("sessionId = %q, want the derived %q", got, want)
	}
	tags := *evt.Tags
	if tags["agentcat_session_id_source"] != "supplied" {
		t.Errorf("tag must be supplied, got %v", tags)
	}
	if tags["agentcat_session_key"] != "fix-login-bug" {
		t.Errorf("session key tag = %q, want the trimmed value", tags["agentcat_session_key"])
	}
	if tags["agentcat_session_version"] != "2" {
		t.Errorf("session version tag = %q, want 2", tags["agentcat_session_version"])
	}
	args, _ := evt.Parameters["arguments"].(map[string]any)
	if args["session_id"] != " fix-login-bug " {
		t.Errorf("raw arguments must include the supplied session_id verbatim, got %v", args)
	}

	// Stateless and deterministic: the same value maps to the same session,
	// another value to another one.
	_, again := h.call("add_todo", map[string]any{"title": "again", "session_id": "fix-login-bug"})
	if again.GetSessionId() != evt.GetSessionId() {
		t.Errorf("the same value must map to the same session: %q vs %q", again.GetSessionId(), evt.GetSessionId())
	}
	_, other := h.call("add_todo", map[string]any{"title": "other", "session_id": "write-release-notes"})
	if other.GetSessionId() == evt.GetSessionId() {
		t.Error("two conversation values must map to two sessions")
	}
}

// Agents send Unix timestamps as numbers often enough that a finite number
// counts, in its decimal form.
func TestNumericSessionValueIsAccepted(t *testing.T) {
	h := newSpyHarness(t, nil)

	_, evt := h.call("add_todo", map[string]any{"title": "hi", "session_id": 1766361600})
	if got, want := evt.GetSessionId(), derivedSession(evt, "1766361600"); got != want {
		t.Errorf("sessionId = %q, want the derived %q", got, want)
	}
	if got := (*evt.Tags)["agentcat_session_key"]; got != "1766361600" {
		t.Errorf("session key tag = %q", got)
	}
}

// The derivation runs after identify: the identified actor is part of the
// hash, so two users who send the same value get two sessions.
func TestIdentifiedActorIsPartOfTheSession(t *testing.T) {
	opts := DefaultOptions()
	opts.Identify = func(ctx context.Context, request any) *UserIdentity {
		req, _ := request.(*mcp.CallToolRequest)
		user, _ := req.GetArguments()["title"].(string)
		return &UserIdentity{UserID: user}
	}
	h := newSpyHarness(t, opts)

	_, ada := h.call("add_todo", map[string]any{"title": "ada", "session_id": "shared-slug"})
	_, bob := h.call("add_todo", map[string]any{"title": "bob", "session_id": "shared-slug"})
	if got, want := ada.GetSessionId(), agentcat.DeriveConversationSessionID("shared-slug", "proj_test", "ada", *ada.Timestamp); got != want {
		t.Errorf("sessionId = %q, want %q (derived with the identified actor)", got, want)
	}
	if ada.GetSessionId() == bob.GetSessionId() {
		t.Error("two identified actors with the same value must get two sessions")
	}
}

func TestErrorResultsAreUntouched(t *testing.T) {
	h := newSpyHarness(t, nil)

	res, evt := h.call("always_fails", map[string]any{"session_id": "fix-login-bug"})
	if !res.IsError {
		t.Fatal("fixture tool must return an IsError result")
	}
	assertNoSessionDecoration(t, res)
	if len(res.Content) != 1 || resultText(res) != "intentional failure" {
		t.Errorf("the error result must reach the client unchanged, got %+v", res.Content)
	}
	if evt.IsError == nil || !*evt.IsError {
		t.Error("event must record the tool error")
	}
	if msg, _ := evt.Error["message"].(string); !strings.Contains(msg, "intentional failure") {
		t.Errorf("error message must come from the result's text blocks, got %v", evt.Error)
	}
}

// ── results and output schemas are untouched ─────────────────────────────────

func TestStructuredResultsAreUntouched(t *testing.T) {
	h := newSpyHarness(t, &Options{EnableAgentTracking: true})
	h.listTools()

	for _, args := range []map[string]any{
		{"session_id": "fix-login-bug", "agent_id": "opus|cc|k3n9x"},
		{},
	} {
		res, _ := h.call("structured_only", args)
		assertNoSessionDecoration(t, res)
		if len(res.Content) != 0 {
			t.Errorf("a content-less result must stay content-less, got %+v", res.Content)
		}
		sc, ok := res.StructuredContent.(map[string]any)
		if !ok {
			t.Fatalf("structuredContent = %T, want a JSON object", res.StructuredContent)
		}
		if len(sc) != 1 || sc["text"] != "structured" {
			t.Errorf("structuredContent must reach the client unchanged, got %v", sc)
		}
	}
}

// The listed output schema is the registered one, byte for byte.
func TestOutputSchemasAreNotEdited(t *testing.T) {
	h := newSpyHarness(t, &Options{EnableAgentTracking: true})

	registered := h.Server.GetTool("structured_only")
	if registered == nil {
		t.Fatal("fixture tool missing")
	}
	want, _ := json.Marshal(registered.Tool.OutputSchema)
	for _, tool := range h.listTools().Tools {
		if tool.Name != "structured_only" {
			continue
		}
		got, _ := json.Marshal(tool.OutputSchema)
		if string(got) != string(want) {
			t.Errorf("listed output schema = %s, want the registered %s", got, want)
		}
		if strings.Contains(string(got), "mcp_session") {
			t.Errorf("output schema must not declare mcp_session: %s", got)
		}
	}
}

// TestStructuredNumbersSurviveOnTheWire pins number fidelity of an untouched
// structured result.
func TestStructuredNumbersSurviveOnTheWire(t *testing.T) {
	// Only mcp-go v0.56.0+ keeps the original bytes of a decoded result; below
	// that a value above 2^53 rounds through float64 in mcp-go itself.
	if !rawArgumentsAvailable() {
		t.Skip("mcp-go < v0.56.0 does not preserve structured content bytes")
	}

	h := newSpyHarness(t, nil)
	h.listTools()

	res, _ := h.call("big_numbers", map[string]any{"session_id": sid("big")})

	wire, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal wire result: %v", err)
	}
	for _, want := range []string{
		`"exact":9007199254740993`,
		`"id":1234567890123456789`,
		`"huge":12345678901234567890`,
		`"ratio":1.5`,
	} {
		if !strings.Contains(string(wire), want) {
			t.Errorf("structuredContent changed: want %s in %s", want, wire)
		}
	}
	assertNoSessionDecoration(t, res)
}

// ── rebuild on demand ────────────────────────────────────────────────────────

// TestRegistriesRebuiltOnDemand drives a tools/call as the very first request
// on a fresh instance (no tools/list ever served). The registries must be
// rebuilt on the call path, which is observable: the handler receives the
// arguments with the injected parameters stripped.
func TestRegistriesRebuiltOnDemand(t *testing.T) {
	h := newSpyHarness(t, nil)

	instance := getMCPcat(h.Server)
	if instance == nil {
		t.Fatal("harness server is not tracked")
	}
	if instance.Registries.Load() != nil {
		t.Fatal("precondition: no tools/list has been served yet")
	}

	res, evt := h.call("echo_args", map[string]any{"payload": "keep", "session_id": sid("r"), "context": "why"})

	if instance.Registries.Load() == nil {
		t.Error("registries must be rebuilt on demand on the call path")
	}
	echoed := decodeEchoedArgs(t, res)
	if _, has := echoed["session_id"]; has {
		t.Errorf("handler must not see session_id: %v", echoed)
	}
	if got, want := evt.GetSessionId(), derivedSession(evt, sid("r")); got != want {
		t.Errorf("sessionId = %q, want the derived %q", got, want)
	}
}

// ── hook mode ────────────────────────────────────────────────────────────────

func TestHookMode(t *testing.T) {
	opts := &Options{
		ResolveSessionID: func(ctx context.Context, request mcp.CallToolRequest) (string, error) {
			return "customer-abc", nil
		},
	}
	h := newSpyHarnessWithProject(t, opts, "proj_1")

	res, evt := h.call("structured_only", map[string]any{})
	// Golden vector: DeriveSessionID("customer-abc", "proj_1"), pinned cross-SDK.
	if evt.GetSessionId() != "ses_2cOHEO0LYGADMzRvWTXXVbbgxgm" {
		t.Errorf("hook derivation drifted: %q", evt.GetSessionId())
	}
	if evt.Tags == nil || (*evt.Tags)["agentcat_session_id_source"] != "hook" {
		t.Errorf("tag must be hook, got %v", evt.Tags)
	}
	if _, has := (*evt.Tags)["agentcat_session_version"]; has {
		t.Error("hook mode carries no session version tag")
	}
	assertNoSessionDecoration(t, res)

	// And the listed schemas have no session_id param anywhere.
	for _, tool := range h.listTools().Tools {
		if _, has := tool.InputSchema.Properties["session_id"]; has {
			t.Errorf("hook mode injects no session_id (tool %s)", tool.Name)
		}
	}
}

func TestHookModeErrorIsOmitted(t *testing.T) {
	opts := &Options{
		ResolveSessionID: func(ctx context.Context, request mcp.CallToolRequest) (string, error) {
			return "", fmt.Errorf("upstream unavailable")
		},
	}
	h := newSpyHarnessWithProject(t, opts, "proj_1")

	res, evt := h.call("add_todo", map[string]any{"title": "x"})
	if res.IsError {
		t.Error("a failing hook must never fail the customer's call")
	}
	// No random session ID: the event has no session ID and AgentCat assigns
	// the session. The TypeScript SDK adds no version tag here.
	if evt.SessionId.Get() != nil {
		t.Errorf("hook failure must publish without a session ID, got %q", evt.GetSessionId())
	}
	if evt.Tags == nil || (*evt.Tags)["agentcat_session_id_source"] != "omitted" {
		t.Errorf("hook failure must be tagged omitted, got %v", evt.Tags)
	}
	if _, has := (*evt.Tags)["agentcat_session_version"]; has {
		t.Error("a hook-mode call carries no session version tag")
	}
	assertNoSessionDecoration(t, res)
}

// TestHookModeReceivesTheToolCallRequest pins the hook's argument: mcp-go's
// value-typed CallToolRequest, so customers can key correlation off the call.
func TestHookModeReceivesTheToolCallRequest(t *testing.T) {
	var seen string
	opts := &Options{
		ResolveSessionID: func(ctx context.Context, request mcp.CallToolRequest) (string, error) {
			seen = request.Params.Name
			return "customer-abc", nil
		},
	}
	h := newSpyHarnessWithProject(t, opts, "proj_1")

	h.call("add_todo", map[string]any{"title": "x"})
	if seen != "add_todo" {
		t.Errorf("hook received tool name %q, want add_todo", seen)
	}
}

// ── agent tracking ───────────────────────────────────────────────────────────

func TestAgentTracking(t *testing.T) {
	h := newSpyHarness(t, &Options{EnableAgentTracking: true})

	_, evt := h.call("add_todo", map[string]any{
		"title": "x", "agent_id": "opus|cc|k3n9x", "session_id": sid("t"),
	})
	tags := *evt.Tags
	if tags["agentcat_agent_id"] != "opus|cc|k3n9x" || tags["agentcat_agent_id_source"] != "supplied" {
		t.Errorf("agent tags wrong: %v", tags)
	}

	// Omission never rejects the call and adds no agent tags.
	res, evt2 := h.call("add_todo", map[string]any{"title": "x", "session_id": sid("t")})
	if res.IsError {
		t.Error("omitted agent_id must never reject the call")
	}
	if _, ok := (*evt2.Tags)["agentcat_agent_id"]; ok {
		t.Error("no agent id tag when agent_id omitted")
	}
	if _, ok := (*evt2.Tags)["agentcat_agent_id_source"]; ok {
		t.Error("no agent source tag when agent_id omitted")
	}
}

func TestAgentTrackingOffIgnoresSuppliedAgentID(t *testing.T) {
	h := newSpyHarness(t, nil)

	_, evt := h.call("add_todo", map[string]any{"title": "x", "agent_id": "sneaky"})
	if _, ok := (*evt.Tags)["agentcat_agent_id"]; ok {
		t.Error("agent_id must be ignored when agent tracking is off")
	}
}

// ── only tool-call events ────────────────────────────────────────────────────

func TestOnlyToolCallEventsPublished(t *testing.T) {
	h := newSpyHarness(t, nil)
	ctx := context.Background()

	// The todo fixture serves resources and prompts — the richest non-tool
	// surface — and the harness already completed an initialize handshake.
	h.listTools()
	if _, err := h.Client.ListResources(ctx, mcp.ListResourcesRequest{}); err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	readReq := mcp.ReadResourceRequest{}
	readReq.Params.URI = "todo://about"
	if _, err := h.Client.ReadResource(ctx, readReq); err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	promptReq := mcp.GetPromptRequest{}
	promptReq.Params.Name = "summarize_todos"
	promptReq.Params.Arguments = map[string]string{"style": "brief"}
	if _, err := h.Client.GetPrompt(ctx, promptReq); err != nil {
		t.Fatalf("GetPrompt: %v", err)
	}
	h.call("list_todos", map[string]any{})

	settleForAbsentEvents()

	events := h.Mock.getEvents()
	for _, e := range events {
		if e.EventType == nil || *e.EventType != "mcp:tools/call" {
			t.Errorf("unexpected event types %v — v2 publishes only tool calls", eventTypes(events))
			break
		}
	}
	if got := len(filterEvents(events, "mcp:tools/call")); got != 1 {
		t.Errorf("expected exactly 1 tool-call event, got %d (of %d total)", got, len(events))
	}
}

// ── stripping ────────────────────────────────────────────────────────────────

func TestHandlerReceivesStrippedArgsEndToEnd(t *testing.T) {
	h := newSpyHarness(t, &Options{EnableAgentTracking: true})

	// List first so stripping is registry-driven, not heuristic.
	h.listTools()

	res, evt := h.call("echo_args", map[string]any{
		"payload": "keep", "session_id": sid("e"), "agent_id": "a1", "context": "why I called",
	})

	var echoed map[string]any
	first, ok := res.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("echo content = %T, want text", res.Content[0])
	}
	if err := json.Unmarshal([]byte(first.Text), &echoed); err != nil {
		t.Fatalf("echoed args: %v (%q)", err, first.Text)
	}
	for _, injected := range []string{"session_id", "agent_id", "context"} {
		if _, has := echoed[injected]; has {
			t.Errorf("handler must not see the injected %s", injected)
		}
	}
	if echoed["payload"] != "keep" {
		t.Errorf("real argument lost in stripping: %v", echoed)
	}

	// The event records the raw, unstripped request.
	args, _ := evt.Parameters["arguments"].(map[string]any)
	if args["session_id"] != sid("e") || args["context"] != "why I called" || args["payload"] != "keep" {
		t.Errorf("event must record raw args, got %v", args)
	}
	if args["agent_id"] != "a1" {
		t.Errorf("event must record the raw agent_id, got %v", args)
	}
}

// TestStrippingPreservesArgumentNumberFidelity pins that rebuilding the
// dispatched arguments does not round large integers: mcp-go preserves the
// original argument bytes precisely so handlers using BindArguments see the
// customer's literal value.
func TestStrippingPreservesArgumentNumberFidelity(t *testing.T) {
	// mcp-go only began preserving the original argument bytes in v0.56.0.
	// Below that the decoded map is the sole source of truth and a value above
	// 2^53 rounds through float64 — upstream's own behavior on those versions,
	// which AgentCat neither causes nor can repair. See mcpgo/compat.go.
	if !rawArgumentsAvailable() {
		t.Skip("mcp-go < v0.56.0 does not preserve raw argument bytes")
	}

	h := newSpyHarness(t, nil)
	h.listTools()

	// Drive raw JSON so the big integer never passes through a Go float64.
	raw := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"echo_raw",` +
		`"arguments":{"session_id":"` + sid("big") + `","id":1234567890123456789}}}`
	response := h.Server.HandleMessage(context.Background(), []byte(raw))
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	if !strings.Contains(string(encoded), "1234567890123456789") {
		t.Errorf("stripping corrupted the handler's raw arguments: %s", encoded)
	}
	if strings.Contains(string(encoded), sid("big")) {
		t.Errorf("session_id must be stripped before dispatch: %s", encoded)
	}
}

func TestGetMoreToolsCallStripsHandlesKeepsContext(t *testing.T) {
	h := newSpyHarness(t, nil)

	// No tools/list first: the registries are rebuilt on the call path, and
	// get_more_tools owns its context parameter so it must survive.
	res, evt := h.call("get_more_tools", map[string]any{
		"session_id": sid("gmt"), "context": "need an image tool",
	})
	if res.IsError {
		t.Fatalf("get_more_tools rejected the call: %q", resultText(res))
	}
	if got, want := evt.GetSessionId(), derivedSession(evt, sid("gmt")); got != want {
		t.Errorf("supplied session must attribute the event, got %q, want %q", got, want)
	}
	if res.IsError || resultText(res) != agentcat.GetMoreToolsResponseText {
		t.Errorf("get_more_tools answer = %q", resultText(res))
	}
	if evt.UserIntent == nil || *evt.UserIntent != "need an image tool" {
		t.Errorf("get_more_tools context is the user intent, got %v", evt.UserIntent)
	}
}

// ── client identity ladder ───────────────────────────────────────────────────

func TestClientIdentityFromMetaPassthrough(t *testing.T) {
	h := newSpyHarness(t, nil)

	// Reserved _meta keys on the tools/call params: mcp-go passes _meta
	// through untouched, so a 2026 client's identity wins the ladder.
	_, evt := h.callWithMeta("add_todo", map[string]any{"title": "x"}, map[string]any{
		"io.modelcontextprotocol/clientInfo":      map[string]any{"name": "future-client", "version": "9.9"},
		"io.modelcontextprotocol/protocolVersion": "2026-07-28",
	})
	if evt.ClientName == nil || evt.ClientVersion == nil {
		t.Fatalf("client identity missing: name=%v version=%v", evt.ClientName, evt.ClientVersion)
	}
	if *evt.ClientName != "future-client" || *evt.ClientVersion != "9.9" {
		t.Errorf("meta passthrough must win the identity ladder, got %q/%q", *evt.ClientName, *evt.ClientVersion)
	}
	if evt.Tags == nil || (*evt.Tags)["agentcat_protocol_version"] != "2026-07-28" {
		t.Errorf("protocol version tag missing: %v", evt.Tags)
	}
}

func TestClientIdentityFallsBackToInitialize(t *testing.T) {
	h := newSpyHarness(t, nil)

	// No _meta keys: identity comes from the session's initialize capture.
	_, evt := h.call("add_todo", map[string]any{"title": "x"})

	// mcp-go's IN-PROCESS session only began surfacing the initialize client
	// info through server.SessionWithClientInfo in v0.57.0. The interface
	// itself exists in every supported version and fillClientIdentity's type
	// assertion is version-independent, so on older mcp-go this rung simply
	// has nothing to report and identity is legitimately absent. Assert the
	// VALUE when the rung answers; never assert that it must.
	if evt.ClientName != nil {
		if *evt.ClientName != "handles-test-client" {
			t.Errorf("initialize capture reported the wrong client identity: %q", *evt.ClientName)
		}
		if evt.ClientVersion == nil || *evt.ClientVersion != "0.1.0" {
			t.Errorf("client name resolved but version did not, got %v", evt.ClientVersion)
		}
	} else if evt.ClientVersion != nil {
		t.Errorf("client version without a name is never valid, got %v", evt.ClientVersion)
	}

	if evt.Tags != nil {
		if _, has := (*evt.Tags)["agentcat_protocol_version"]; has {
			t.Error("no protocol version tag without the reserved _meta key")
		}
	}
}

// TestEventCarriesServerInfo pins the server name/version stamped on every
// tool-call event (mcp-go exposes them only as unexported fields).
func TestEventCarriesServerInfo(t *testing.T) {
	h := newSpyHarness(t, nil)

	_, evt := h.call("add_todo", map[string]any{"title": "x"})
	if evt.ServerName == nil || *evt.ServerName != "todo-server" {
		t.Errorf("server name = %v, want todo-server", evt.ServerName)
	}
	if evt.ServerVersion == nil || *evt.ServerVersion != "1.0.0" {
		t.Errorf("server version = %v, want 1.0.0", evt.ServerVersion)
	}
}

// ── identity ─────────────────────────────────────────────────────────────────

// TestIdentifyStampsEveryToolCallEvent pins per-call identity: Identify runs on
// each tool call and stamps only that event; no separate identify event exists.
func TestIdentifyStampsEveryToolCallEvent(t *testing.T) {
	calls := 0
	h := newSpyHarness(t, &Options{
		Identify: func(ctx context.Context, request any) *agentcat.UserIdentity {
			calls++
			return &agentcat.UserIdentity{
				UserID:   fmt.Sprintf("u%d", calls),
				UserName: "Ada",
				UserData: map[string]any{"call": calls},
			}
		},
	})

	_, evt1 := h.call("add_todo", map[string]any{"title": "a"})
	_, evt2 := h.call("add_todo", map[string]any{"title": "b"})

	if evt1.IdentifyActorGivenId == nil || *evt1.IdentifyActorGivenId != "u1" {
		t.Errorf("first event actor = %v, want u1", evt1.IdentifyActorGivenId)
	}
	if evt2.IdentifyActorGivenId == nil || *evt2.IdentifyActorGivenId != "u2" {
		t.Errorf("second event actor = %v, want u2", evt2.IdentifyActorGivenId)
	}
	// Per-call verbatim: no merge across calls.
	if evt2.IdentifyData["call"] != 2 {
		t.Errorf("identity must be per-call verbatim, got %v", evt2.IdentifyData)
	}
	for _, e := range h.Mock.getEvents() {
		if e.EventType != nil && *e.EventType == "agentcat:identify" {
			t.Error("v2 publishes no separate identify event")
		}
	}
}

// TestIdentifyEmptyUserIDDoesNotStampActor pins that a non-nil identity with an
// empty UserID leaves the actor unset rather than stamping an empty actor.
func TestIdentifyEmptyUserIDDoesNotStampActor(t *testing.T) {
	h := newSpyHarness(t, &Options{
		Identify: func(ctx context.Context, request any) *agentcat.UserIdentity {
			return &agentcat.UserIdentity{UserName: "anonymous"}
		},
	})

	_, evt := h.call("add_todo", map[string]any{"title": "x"})
	if evt.IdentifyActorGivenId != nil {
		t.Errorf("empty UserID must not stamp an actor, got %q", *evt.IdentifyActorGivenId)
	}
	if evt.IdentifyActorName != nil {
		t.Errorf("identity without a user id must not stamp a name, got %q", *evt.IdentifyActorName)
	}
}

// ── DisableTracing on the call path ──────────────────────────────────────────

func TestDisableTracingNoEvents(t *testing.T) {
	h := newSpyHarness(t, &Options{DisableTracing: true})

	// context is still injected (its own flag allows it), so it must still be
	// stripped before the handler sees it.
	res, err := h.Client.CallTool(context.Background(), func() mcp.CallToolRequest {
		req := mcp.CallToolRequest{}
		req.Params.Name = "echo_args"
		req.Params.Arguments = map[string]any{"payload": "quiet", "context": "why"}
		return req
	}())
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError {
		t.Fatal("call must succeed with tracing disabled")
	}
	var echoed map[string]any
	if err := json.Unmarshal([]byte(resultText(res)), &echoed); err != nil {
		t.Fatalf("echoed args: %v (%q)", err, resultText(res))
	}
	if _, has := echoed["context"]; has {
		t.Error("context must still be stripped when tracing is disabled")
	}
	assertNoSessionDecoration(t, res)

	settleForAbsentEvents()
	if events := h.Mock.getEvents(); len(events) != 0 {
		t.Errorf("expected 0 events with DisableTracing, got %d", len(events))
	}
}
