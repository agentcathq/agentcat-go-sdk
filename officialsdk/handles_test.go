package officialsdk

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	agentcat "go.agentcat.com/sdk/v2"
)

// ── fixtures ─────────────────────────────────────────────────────────────────

// connectClient connects a client session over in-memory transports using the
// go-sdk default (2026-07-28) protocol: client identity travels in per-request
// _meta and no initialize request reaches the middleware.
func connectClient(t *testing.T, server *mcp.Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	t1, t2 := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "handles-test-client", Version: "0.1.0"}, nil)
	clientSession, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() {
		clientSession.Close()
		serverSession.Wait()
	})
	return clientSession
}

// callToolOn calls a tool through the client session and waits for the single
// mcp:tools/call event that call publishes.
func callToolOn(t *testing.T, cs *mcp.ClientSession, mock *mockPublisher, name string, args map[string]any) (*mcp.CallToolResult, *agentcat.Event) {
	t.Helper()
	before := len(filterEvents(mock.getEvents(), "mcp:tools/call"))
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", name, err)
	}
	events := waitForEventType(mock, "mcp:tools/call", before+1, 3*time.Second)
	if len(events) < before+1 {
		t.Fatalf("no mcp:tools/call event published for %s", name)
	}
	return res, events[before]
}

// lastText returns the text of the final content block of a result.
func lastText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatal("result has no content")
	}
	tc, ok := res.Content[len(res.Content)-1].(*mcp.TextContent)
	if !ok {
		t.Fatalf("last content block is %T, want *mcp.TextContent", res.Content[len(res.Content)-1])
	}
	return tc.Text
}

// firstText returns the text of the FIRST content block of a result.
func firstText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatal("result has no content")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("first content block is %T, want *mcp.TextContent", res.Content[0])
	}
	return tc.Text
}

// buildDirectCallHandler composes the tracking middleware around a fake next
// handler, so tests can drive tools/call directly with synthetic requests and
// observe exactly what is dispatched. Returns the composed handler and the
// registered instance.
func buildDirectCallHandler(t *testing.T, opts *Options, mock *mockPublisher, next mcp.MethodHandler) (mcp.MethodHandler, *agentcat.AgentCatInstance) {
	t.Helper()
	if opts == nil {
		opts = DefaultOptions()
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "direct-server", Version: "0.0.1"}, nil)
	coreOpts := &agentcat.Options{
		DisableReportMissing:     opts.DisableReportMissing,
		DisableToolCallContext:   opts.DisableToolCallContext,
		DisableTracing:           opts.DisableTracing,
		CustomContextDescription: opts.CustomContextDescription,
		EnableAgentTracking:      opts.EnableAgentTracking,
	}
	instance := &agentcat.AgentCatInstance{
		ProjectID: "proj_direct",
		Options:   coreOpts,
	}
	agentcat.RegisterServer(server, instance)
	t.Cleanup(func() { agentcat.UnregisterServer(server) })

	mw := newTrackingMiddleware(server, "proj_direct", opts, mock.publish, nil)
	return mw(next), instance
}

// ── one-step sessions ───────────────────────────────────────────────

func TestCallWithoutSessionIsOmitted(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, nil)
	cs := connectClient(t, server)

	res, evt := callToolOn(t, cs, mock, "add_todo", map[string]any{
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
	server, _, mock := createFullTestServerWithTracking(t, nil)
	cs := connectClient(t, server)

	for _, value := range []any{"start", " START ", "", "   "} {
		res, evt := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "hi", "session_id": value})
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
	server, _, mock := createFullTestServerWithTracking(t, nil)
	cs := connectClient(t, server)

	res, evt := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "hi", "session_id": " fix-login-bug "})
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
	_, again := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "again", "session_id": "fix-login-bug"})
	if again.GetSessionId() != evt.GetSessionId() {
		t.Errorf("the same value must map to the same session: %q vs %q", again.GetSessionId(), evt.GetSessionId())
	}
	_, other := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "other", "session_id": "write-release-notes"})
	if other.GetSessionId() == evt.GetSessionId() {
		t.Error("two conversation values must map to two sessions")
	}
}

// Agents send Unix timestamps as numbers often enough that a finite number
// counts, in its decimal form.
func TestNumericSessionValueIsAccepted(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, nil)
	cs := connectClient(t, server)

	_, evt := callToolOn(t, cs, mock, "always_fails", map[string]any{"session_id": 1766361600})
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
	var calls atomic.Int64
	opts := &Options{
		Identify: func(ctx context.Context, req mcp.Request) *UserIdentity {
			if calls.Add(1) == 1 {
				return &UserIdentity{UserID: "ada"}
			}
			return &UserIdentity{UserID: "bob"}
		},
	}
	server, _, mock := createFullTestServerWithTracking(t, opts)
	cs := connectClient(t, server)

	_, ada := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "a", "session_id": "shared-slug"})
	_, bob := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "b", "session_id": "shared-slug"})
	if got, want := ada.GetSessionId(), agentcat.DeriveConversationSessionID("shared-slug", "proj_test", "ada", *ada.Timestamp); got != want {
		t.Errorf("sessionId = %q, want %q (derived with the identified actor)", got, want)
	}
	if ada.GetSessionId() == bob.GetSessionId() {
		t.Error("two identified actors with the same value must get two sessions")
	}
}

func TestErrorResultsAreUntouched(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, nil)
	cs := connectClient(t, server)

	res, evt := callToolOn(t, cs, mock, "always_fails", map[string]any{"session_id": "fix-login-bug"})
	if !res.IsError {
		t.Fatal("fixture tool must return an IsError result")
	}
	assertNoSessionDecoration(t, res)
	if len(res.Content) != 1 || firstText(t, res) != "intentional failure" {
		t.Errorf("the error result must reach the client unchanged, got %+v", res.Content)
	}
	if evt.IsError == nil || !*evt.IsError {
		t.Error("event must record the tool error")
	}
}

// TestContentlessResultsStayContentless pins that a structured-only result
// reaches the client without any content block added.
func TestContentlessResultsStayContentless(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, nil)
	cs := connectClient(t, server)

	res, _ := callToolOn(t, cs, mock, "structured_only", map[string]any{})
	assertNoSessionDecoration(t, res)
	if len(res.Content) != 0 {
		t.Errorf("a content-less result must stay content-less, got %+v", res.Content)
	}
}

// ── results and output schemas are untouched ─────────────────────────────────

func TestStructuredResultsAreUntouched(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, &Options{EnableAgentTracking: true})
	cs := connectClient(t, server)

	lr, err := cs.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	// add_todo declares an output schema (typed AddTool): the listed schema
	// has no mcp_session.
	for _, tool := range lr.Tools {
		if tool.Name != "add_todo" {
			continue
		}
		raw, _ := json.Marshal(tool.OutputSchema)
		if tool.OutputSchema == nil || strings.Contains(string(raw), "mcp_session") {
			t.Errorf("output schema must be the customer's own, got %s", raw)
		}
	}

	for _, args := range []map[string]any{
		{"title": "x", "session_id": "fix-login-bug", "agent_id": "opus|cc|k3n9x"},
		{"title": "y"},
	} {
		res, _ := callToolOn(t, cs, mock, "add_todo", args)
		assertNoSessionDecoration(t, res)
		sc, ok := res.StructuredContent.(map[string]any)
		if !ok {
			t.Fatalf("structuredContent = %T, want a JSON object", res.StructuredContent)
		}
		if len(sc) != 1 || sc["text"] == nil {
			t.Errorf("structuredContent must reach the client unchanged, got %v", sc)
		}
	}
}

// TestOutputSchemasAreNotEdited pins the listed output schema of a tool with
// a closed schema: byte for byte what the customer registered.
func TestOutputSchemasAreNotEdited(t *testing.T) {
	mock := &mockPublisher{}
	outputSchema := map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}}, "additionalProperties": false}
	handler, _ := buildDirectCallHandler(t, nil, mock, func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		return &mcp.ListToolsResult{Tools: []*mcp.Tool{{
			Name:         "typed_tool",
			InputSchema:  map[string]any{"type": "object"},
			OutputSchema: outputSchema,
		}}}, nil
	})
	res, err := handler(context.Background(), "tools/list", &mcp.ListToolsRequest{Params: &mcp.ListToolsParams{}})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	want, _ := json.Marshal(outputSchema)
	for _, tool := range res.(*mcp.ListToolsResult).Tools {
		if tool.Name != "typed_tool" {
			continue
		}
		got, _ := json.Marshal(tool.OutputSchema)
		if string(got) != string(want) {
			t.Errorf("listed output schema = %s, want %s", got, want)
		}
	}
}

// TestStructuredNumbersSurviveOnTheWire pins number fidelity: typed tools store
// structuredContent as json.RawMessage, and the SDK hands that value through
// unchanged, so no number rounds through float64.
func TestStructuredNumbersSurviveOnTheWire(t *testing.T) {
	mock := &mockPublisher{}
	raw := json.RawMessage(`{"exact":9007199254740993,"id":1234567890123456789,"nested":{"huge":12345678901234567890},"ratio":1.5}`)
	handler, _ := buildDirectCallHandler(t, nil, mock, func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method == "tools/list" {
			return &mcp.ListToolsResult{Tools: []*mcp.Tool{{
				Name:         "typed_tool",
				InputSchema:  map[string]any{"type": "object"},
				OutputSchema: map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}}},
			}}}, nil
		}
		return &mcp.CallToolResult{
			Content:           []mcp.Content{&mcp.TextContent{Text: "ok"}},
			StructuredContent: raw,
		}, nil
	})

	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		Name:      "typed_tool",
		Arguments: json.RawMessage(`{"session_id":"` + sid("big") + `"}`),
	}}
	res, err := handler(context.Background(), "tools/call", req)
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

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
	if strings.Contains(string(wire), "mcp_session") {
		t.Errorf("result carries mcp_session: %s", wire)
	}
}

// ── hook mode ────────────────────────────────────────────────────────────────

func TestHookMode(t *testing.T) {
	opts := &Options{
		ResolveSessionID: func(ctx context.Context, req mcp.Request) (string, error) {
			return "customer-abc", nil
		},
	}
	server, _, mock := createTodoServerWithProject(t, opts, "proj_1")
	cs := connectClient(t, server)

	res, evt := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "x"})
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
	lr, err := cs.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	for _, tool := range lr.Tools {
		props, _ := marshalToMap(t, tool.InputSchema)["properties"].(map[string]any)
		if _, has := props["session_id"]; has {
			t.Errorf("hook mode injects no session_id (tool %s)", tool.Name)
		}
	}
}

func TestHookModeErrorIsOmitted(t *testing.T) {
	opts := &Options{
		ResolveSessionID: func(ctx context.Context, req mcp.Request) (string, error) {
			return "", fmt.Errorf("upstream unavailable")
		},
	}
	server, _, mock := createTodoServerWithProject(t, opts, "proj_1")
	cs := connectClient(t, server)

	res, evt := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "x"})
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

// ── identity ─────────────────────────────────────────────────────────────────

// TestIdentifyEmptyUserIDDoesNotStampActor pins that a non-nil identity with an
// empty UserID leaves the actor unset rather than stamping an empty actor.
func TestIdentifyEmptyUserIDDoesNotStampActor(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, &Options{
		Identify: func(ctx context.Context, req mcp.Request) *agentcat.UserIdentity {
			return &agentcat.UserIdentity{UserName: "anonymous"}
		},
	})
	cs := connectClient(t, server)

	_, evt := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "x"})

	if evt.IdentifyActorGivenId != nil {
		t.Errorf("empty UserID must not stamp an actor, got %q", *evt.IdentifyActorGivenId)
	}
	if evt.IdentifyActorName != nil {
		t.Errorf("identity without a user id must not stamp a name, got %q", *evt.IdentifyActorName)
	}
}

// ── agent tracking ───────────────────────────────────────────────────────────

func TestAgentTracking(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, &Options{EnableAgentTracking: true})
	cs := connectClient(t, server)

	_, evt := callToolOn(t, cs, mock, "add_todo", map[string]any{
		"title": "x", "agent_id": "opus|cc|k3n9x", "session_id": sid("t"),
	})
	tags := *evt.Tags
	if tags["agentcat_agent_id"] != "opus|cc|k3n9x" || tags["agentcat_agent_id_source"] != "supplied" {
		t.Errorf("agent tags wrong: %v", tags)
	}

	// Omission never rejects the call and adds no agent tags.
	res, evt2 := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "x", "session_id": sid("t")})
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

// ── only tool-call events ────────────────────────────────────────────────────

func TestOnlyToolCallEventsPublished(t *testing.T) {
	server, store, mock := createFullTestServerWithTracking(t, nil)

	// Legacy handshake pins initialize through the middleware; the todo
	// fixture serves resources and prompts — the richest non-tool surface.
	ctx := context.Background()
	t1, t2 := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "v2-events-client", Version: "0.1.0"}, nil)
	pinLegacyInitializeHandshake(client)
	cs, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() {
		cs.Close()
		serverSession.Wait()
	})

	store.add("seed")
	if _, err := cs.ListTools(ctx, &mcp.ListToolsParams{}); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "todo://list"}); err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	if _, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "summarize_todos", Arguments: map[string]string{"style": "brief"}}); err != nil {
		t.Fatalf("GetPrompt: %v", err)
	}
	if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_todos", Arguments: map[string]any{}}); err != nil {
		t.Fatalf("CallTool: %v", err)
	}

	waitForEventType(mock, "mcp:tools/call", 1, 3*time.Second)
	settleForAbsentEvents()

	events := mock.getEvents()
	for _, e := range events {
		if e.EventType == nil || *e.EventType != "mcp:tools/call" {
			t.Errorf("unexpected event type %v — v2 publishes only tool calls", e.EventType)
		}
	}
	if got := len(filterEvents(events, "mcp:tools/call")); got != 1 {
		t.Errorf("expected exactly 1 tool-call event, got %d (of %d total)", got, len(events))
	}
}

// ── stripping ────────────────────────────────────────────────────────────────

func TestHandlerReceivesStrippedArgsEndToEnd(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, nil)
	cs := connectClient(t, server)

	// List first so stripping is registry-driven, not heuristic.
	if _, err := cs.ListTools(context.Background(), &mcp.ListToolsParams{}); err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	res, evt := callToolOn(t, cs, mock, "echo_args", map[string]any{
		"payload": "keep", "session_id": sid("e"), "context": "why I called",
	})

	var echoed map[string]any
	first, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("echo content = %T, want text", res.Content[0])
	}
	if err := json.Unmarshal([]byte(first.Text), &echoed); err != nil {
		t.Fatalf("echoed args: %v (%q)", err, first.Text)
	}
	if _, has := echoed["session_id"]; has {
		t.Error("handler must not see the injected session_id")
	}
	if _, has := echoed["context"]; has {
		t.Error("handler must not see the injected context")
	}
	if echoed["payload"] != "keep" {
		t.Errorf("real argument lost in stripping: %v", echoed)
	}

	// The event records the raw, unstripped request.
	args, _ := evt.Parameters["arguments"].(map[string]any)
	if args["session_id"] != sid("e") || args["context"] != "why I called" || args["payload"] != "keep" {
		t.Errorf("event must record raw args, got %v", args)
	}
}

func TestGetMoreToolsCallStripsHandlesKeepsContext(t *testing.T) {
	mock := &mockPublisher{}
	var dispatched *mcp.CallToolRequest
	next := func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		switch method {
		case "tools/list":
			// The rebuild-on-demand path fetches the ORIGINAL list: serve
			// get_more_tools with its real (context-owning) schema.
			return &mcp.ListToolsResult{Tools: []*mcp.Tool{{
				Name: "get_more_tools",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"context": map[string]any{"type": "string"},
					},
					"required": []string{"context"},
				},
			}}}, nil
		case "tools/call":
			dispatched, _ = req.(*mcp.CallToolRequest)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "noted"}}}, nil
		}
		return nil, nil
	}
	handler, instance := buildDirectCallHandler(t, nil, mock, next)

	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		Name:      "get_more_tools",
		Arguments: json.RawMessage(`{"session_id":"` + sid("gmt") + `","context":"need an image tool"}`),
	}}
	if _, err := handler(context.Background(), "tools/call", req); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if dispatched == nil {
		t.Fatal("tools/call never reached the inner handler")
	}

	var got map[string]any
	if err := json.Unmarshal(dispatched.Params.Arguments, &got); err != nil {
		t.Fatalf("dispatched arguments: %v", err)
	}
	if _, has := got["session_id"]; has {
		t.Error("session_id must be stripped before dispatch")
	}
	if got["context"] != "need an image tool" {
		t.Errorf("get_more_tools context must survive to the handler, got %v", got)
	}
	// The customer's request object was never mutated (strip works on a clone).
	if !strings.Contains(string(req.Params.Arguments), sid("gmt")) {
		t.Error("original request arguments must stay raw")
	}
	// The call landed before any tools/list: registries were rebuilt on demand.
	if instance.Registries.Load() == nil {
		t.Error("registries must be rebuilt on demand on the call path")
	}

	evts := waitForEventType(mock, "mcp:tools/call", 1, 3*time.Second)
	if len(evts) == 0 {
		t.Fatal("no tool-call event published")
	}
	if got, want := evts[0].GetSessionId(), derivedSession(evts[0], sid("gmt")); got != want {
		t.Errorf("supplied session must attribute the event, got %q, want %q", got, want)
	}
}

// ── DisableTracing on the call path ──────────────────────────────────────────

func TestDisableTracingNoEvents(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, &Options{DisableTracing: true})
	cs := connectClient(t, server)

	// context is still injected (its own flag allows it), so it must still be
	// stripped for the call to pass the typed tool's schema validation.
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "add_todo",
		Arguments: map[string]any{"title": "quiet", "context": "why"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError {
		t.Fatal("call must succeed with tracing disabled")
	}
	assertNoSessionDecoration(t, res)

	settleForAbsentEvents()
	if events := mock.getEvents(); len(events) != 0 {
		t.Errorf("expected 0 events with DisableTracing, got %d", len(events))
	}
}

// ── integer precision through the strip path ─────────────────────────────────

func TestStrippedDispatchPreservesIntegerPrecision(t *testing.T) {
	mock := &mockPublisher{}
	var dispatched *mcp.CallToolRequest
	next := func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		switch method {
		case "tools/list":
			return &mcp.ListToolsResult{Tools: []*mcp.Tool{{
				Name: "big_numbers",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"exact": map[string]any{"type": "integer"},
						"huge":  map[string]any{"type": "integer"},
					},
				},
			}}}, nil
		case "tools/call":
			dispatched, _ = req.(*mcp.CallToolRequest)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
		}
		return nil, nil
	}
	handler, _ := buildDirectCallHandler(t, nil, mock, next)

	// 2^53+1 silently loses its last digit through a float64 round trip;
	// 2^63 < huge < 2^64 turns into an unmarshal error for typed handlers.
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		Name:      "big_numbers",
		Arguments: json.RawMessage(`{"session_id":"` + sid("big") + `","context":"crunching","exact":9007199254740993,"huge":12345678901234567890}`),
	}}
	if _, err := handler(context.Background(), "tools/call", req); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if dispatched == nil {
		t.Fatal("tools/call never reached the inner handler")
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(dispatched.Params.Arguments, &fields); err != nil {
		t.Fatalf("dispatched arguments: %v", err)
	}
	if _, has := fields["session_id"]; has {
		t.Error("session_id must be stripped before dispatch")
	}
	if _, has := fields["context"]; has {
		t.Error("context must be stripped before dispatch")
	}
	if got := string(fields["exact"]); got != "9007199254740993" {
		t.Errorf("exact dispatched as %s, want 9007199254740993", got)
	}
	if got := string(fields["huge"]); got != "12345678901234567890" {
		t.Errorf("huge dispatched as %s, want 12345678901234567890", got)
	}
	var typed struct {
		Exact int64  `json:"exact"`
		Huge  uint64 `json:"huge"`
	}
	if err := json.Unmarshal(dispatched.Params.Arguments, &typed); err != nil {
		t.Fatalf("typed decode of dispatched arguments: %v", err)
	}
	if typed.Exact != 9007199254740993 || typed.Huge != 12345678901234567890 {
		t.Errorf("typed values = %d/%d, want 9007199254740993/12345678901234567890", typed.Exact, typed.Huge)
	}

	// The published event's raw arguments keep the same precision.
	evts := waitForEventType(mock, "mcp:tools/call", 1, 3*time.Second)
	if len(evts) == 0 {
		t.Fatal("no tool-call event published")
	}
	args, _ := evts[0].Parameters["arguments"].(map[string]any)
	if n, ok := args["exact"].(json.Number); !ok || n.String() != "9007199254740993" {
		t.Errorf("event exact = %v (%T), want json.Number 9007199254740993", args["exact"], args["exact"])
	}
	if n, ok := args["huge"].(json.Number); !ok || n.String() != "12345678901234567890" {
		t.Errorf("event huge = %v (%T), want json.Number 12345678901234567890", args["huge"], args["huge"])
	}
}

// TestHandlerRawArgumentsKeepIntegerPrecisionEndToEnd pins the raw bytes the
// customer's handler receives after stripping. That is the surface the SDK
// rebuilds — and the one a handler binding from raw arguments depends on. (The
// go-sdk's own typed AddTool binding corrupts big integers through a float64
// map with or without AgentCat; that upstream behavior is not pinned here.)
func TestHandlerRawArgumentsKeepIntegerPrecisionEndToEnd(t *testing.T) {
	type bigArgs struct {
		Exact int64  `json:"exact"`
		Huge  uint64 `json:"huge"`
	}
	var received bigArgs
	var receivedRaw []byte
	server := mcp.NewServer(&mcp.Implementation{Name: "precision-server", Version: "0.0.1"}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "big_numbers",
		Description: "Records the integers it receives",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"exact": map[string]any{"type": "integer"},
				"huge":  map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		receivedRaw = append([]byte(nil), req.Params.Arguments...)
		if err := json.Unmarshal(req.Params.Arguments, &received); err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
	})

	mock := &mockPublisher{}
	instance := &agentcat.AgentCatInstance{ProjectID: "proj_precision", Options: &agentcat.Options{}}
	agentcat.RegisterServer(server, instance)
	t.Cleanup(func() { agentcat.UnregisterServer(server) })
	server.AddReceivingMiddleware(newTrackingMiddleware(server, "proj_precision", DefaultOptions(), mock.publish, nil))

	cs := connectClient(t, server)
	if _, err := cs.ListTools(context.Background(), &mcp.ListToolsParams{}); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "big_numbers",
		Arguments: map[string]any{
			"exact":   int64(9007199254740993),
			"huge":    uint64(12345678901234567890),
			"context": "testing precision",
		},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError {
		t.Fatalf("call must succeed, got tool error: %v", res.Content)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(receivedRaw, &fields); err != nil {
		t.Fatalf("handler raw arguments: %v", err)
	}
	if _, has := fields["context"]; has {
		t.Error("context must be stripped before the handler")
	}
	if got := string(fields["exact"]); got != "9007199254740993" {
		t.Errorf("handler raw exact = %s, want 9007199254740993", got)
	}
	if got := string(fields["huge"]); got != "12345678901234567890" {
		t.Errorf("handler raw huge = %s, want 12345678901234567890", got)
	}
	if received.Exact != 9007199254740993 {
		t.Errorf("handler bound exact = %d, want 9007199254740993", received.Exact)
	}
	if received.Huge != 12345678901234567890 {
		t.Errorf("handler bound huge = %d, want 12345678901234567890", received.Huge)
	}
}

// TestRebuildSurvivesGCWhileHandlerLive is the anti-elision pin for the weak
// rebuild holder: as long as the composed middleware handler is alive, the
// holder must be too — a future edit that stops routing dispatch through the
// holder would let GC collect it under a live server and silently kill
// rebuild-on-demand (this test's registries would stay nil).
func TestRebuildSurvivesGCWhileHandlerLive(t *testing.T) {
	mock := &mockPublisher{}
	var dispatched *mcp.CallToolRequest
	next := func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		switch method {
		case "tools/list":
			return &mcp.ListToolsResult{Tools: []*mcp.Tool{{
				Name: "gc_tool",
				InputSchema: map[string]any{
					"type":       "object",
					"properties": map[string]any{"payload": map[string]any{"type": "string"}},
				},
			}}}, nil
		case "tools/call":
			dispatched, _ = req.(*mcp.CallToolRequest)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
		}
		return nil, nil
	}
	handler, instance := buildDirectCallHandler(t, nil, mock, next)

	for range 5 {
		runtime.GC()
	}

	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		Name:      "gc_tool",
		Arguments: json.RawMessage(`{"context":"gc probe","payload":"keep"}`),
	}}
	if _, err := handler(context.Background(), "tools/call", req); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if instance.Registries.Load() == nil {
		t.Fatal("rebuild-on-demand must still work after GC while the handler is live")
	}
	var got map[string]any
	if err := json.Unmarshal(dispatched.Params.Arguments, &got); err != nil {
		t.Fatalf("dispatched arguments: %v", err)
	}
	if _, has := got["context"]; has {
		t.Error("context must be stripped: the rebuilt registries were not applied")
	}
	if got["payload"] != "keep" {
		t.Errorf("customer argument lost: %v", got)
	}
}
