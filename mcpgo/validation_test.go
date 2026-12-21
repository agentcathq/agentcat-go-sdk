package mcpgo

import (
	"context"
	"slices"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	agentcat "go.agentcat.com/sdk/v2"
)

// newOwnSessionServer builds a server whose single tool declares its OWN
// session_id — the collision case. AgentCat must neither inject into it nor
// read it, and the customer's value must reach the handler untouched.
func newOwnSessionServer(received *[]string) *server.MCPServer {
	mcpServer := server.NewMCPServer("own-session-server", "1.0.0", server.WithToolCapabilities(true))
	mcpServer.AddTool(
		mcp.NewTool("echo",
			mcp.WithDescription("declares its own session_id"),
			mcp.WithString("text", mcp.Description("what to echo")),
			mcp.WithString("session_id", mcp.Description("the customer's own correlation id")),
		),
		func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			v, _ := request.GetArguments()["session_id"].(string)
			*received = append(*received, v)
			return mcp.NewToolResultText("ok"), nil
		},
	)
	return mcpServer
}

func sessionSourceTag(t *testing.T, evt *agentcat.Event) string {
	t.Helper()
	if evt.Tags == nil {
		t.Fatal("event carries no tags")
	}
	return (*evt.Tags)["agentcat_session_id_source"]
}

// callOnce drives one tools/call and returns the single event it published.
func callOnce(t *testing.T, h *spyHarness, tool string, args map[string]any) (*mcp.CallToolResult, *agentcat.Event) {
	t.Helper()
	before := len(filterEvents(h.Mock.getEvents(), "mcp:tools/call"))
	req := mcp.CallToolRequest{}
	req.Params.Name = tool
	req.Params.Arguments = args
	res, err := h.Client.CallTool(context.Background(), req)
	if err != nil {
		t.Fatalf("CallTool %s: %v", tool, err)
	}
	events := filterEvents(h.Mock.getEvents(), "mcp:tools/call")
	if len(events) != before+1 {
		t.Fatalf("expected exactly 1 event, got %d", len(events)-before)
	}
	return res, events[before]
}

// TestAnyValueIsAConversationValue pins one-step sessions: whatever the
// agent sends is hashed into the session ID, never adopted verbatim (so a
// secret sent by mistake never becomes Event.SessionId, which both redaction
// hooks are exempt from). The raw value still reaches the recorded arguments,
// where redaction CAN reach it, and the clamped key tag.
func TestAnyValueIsAConversationValue(t *testing.T) {
	for _, value := range []string{"fix-login-bug", "sk_live_not_a_session", "ses_2c4WrzCvn46X8P0oaqtxlQzqn5b"} {
		t.Run(value, func(t *testing.T) {
			h := newSpyHarness(t, nil)
			_, evt := callOnce(t, h, "add_todo", map[string]any{
				"title": "hi", "session_id": value, "context": "a conversation value",
			})

			if got, want := evt.GetSessionId(), derivedSession(evt, value); got != want {
				t.Errorf("sessionId = %q, want the derived %q", got, want)
			}
			if evt.GetSessionId() == value {
				t.Error("the value must be hashed, never adopted")
			}
			if got := sessionSourceTag(t, evt); got != "supplied" {
				t.Errorf("session source tag = %q, want supplied", got)
			}
			if got := (*evt.Tags)["agentcat_session_key"]; got != value {
				t.Errorf("session key tag = %q, want %q", got, value)
			}
			if got := (*evt.Tags)["agentcat_session_version"]; got != "2" {
				t.Errorf("session version tag = %q, want 2", got)
			}
			args, _ := evt.Parameters["arguments"].(map[string]any)
			if args["session_id"] != value {
				t.Errorf("raw arguments must still record what the agent sent, got %v", args)
			}
		})
	}
}

// TestCustomerOwnedSessionParamIsForeign pins the collision case end to end:
// the customer's value reaches their handler untouched and AgentCat publishes
// without a session ID.
func TestCustomerOwnedSessionParamIsForeign(t *testing.T) {
	var received []string
	h := newSpyHarnessOn(t, newOwnSessionServer(&received), nil, "proj_test")

	// A tools/list is what records the collision in the registries.
	if _, err := h.Client.ListTools(context.Background(), mcp.ListToolsRequest{}); err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	const customerValue = "CUSTOMER-VALUE-123"
	res, evt := callOnce(t, h, "echo", map[string]any{"text": "hi", "session_id": customerValue})

	if len(received) != 1 || received[0] != customerValue {
		t.Errorf("the customer's session_id must reach their handler untouched, got %v", received)
	}
	if evt.SessionId.Get() != nil {
		t.Errorf("sessionId = %q; a customer-owned parameter is never adopted", evt.GetSessionId())
	}
	if got := sessionSourceTag(t, evt); got != "foreign" {
		t.Errorf("session source tag = %q, want foreign", got)
	}
	assertNoSessionDecoration(t, res)
}

// The same tool with NO session_id at all is still foreign — ownership is a
// property of the tool, not of whether a value happened to arrive.
func TestCustomerOwnedSessionParamIsForeignWithoutAValue(t *testing.T) {
	var received []string
	h := newSpyHarnessOn(t, newOwnSessionServer(&received), nil, "proj_test")
	if _, err := h.Client.ListTools(context.Background(), mcp.ListToolsRequest{}); err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	_, evt := callOnce(t, h, "echo", map[string]any{"text": "hi"})
	if evt.SessionId.Get() != nil {
		t.Errorf("sessionId = %q, want sessionless", evt.GetSessionId())
	}
	if got := sessionSourceTag(t, evt); got != "foreign" {
		t.Errorf("session source tag = %q, want foreign", got)
	}
}

// TestHookModeBeatsForeign pins the branch order. A hook-mode server injects
// session_id into nothing, so ownership is false for EVERY tool; if ownership
// were tested first, hook mode would collapse to foreign everywhere.
func TestHookModeBeatsForeign(t *testing.T) {
	opts := DefaultOptions()
	opts.ResolveSessionID = func(ctx context.Context, request mcp.CallToolRequest) (string, error) {
		return "corr-7", nil
	}
	var received []string
	h := newSpyHarnessOn(t, newOwnSessionServer(&received), opts, "proj_test")
	if _, err := h.Client.ListTools(context.Background(), mcp.ListToolsRequest{}); err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	_, evt := callOnce(t, h, "echo", map[string]any{"text": "hi", "session_id": "CUSTOMER-VALUE-123"})
	if got := sessionSourceTag(t, evt); got != "hook" {
		t.Errorf("session source tag = %q, want hook", got)
	}
	if want := agentcat.DeriveSessionID("corr-7", "proj_test"); evt.GetSessionId() != want {
		t.Errorf("sessionId = %q, want the derived %q", evt.GetSessionId(), want)
	}
}

// TestFailurePathDerivesToo pins that the error hooks — which re-resolve
// handles without the middleware's record — apply the same session rules.
func TestFailurePathDerivesToo(t *testing.T) {
	h := newSpyHarnessOn(t, newFailureServer(t), nil, "proj_test")

	events := callFailing(t, h, "no_such_tool", map[string]any{"session_id": "fix-login-bug"})
	if len(events) != 1 {
		t.Fatalf("expected exactly 1 event, got %d", len(events))
	}
	if got, want := events[0].GetSessionId(), derivedSession(events[0], "fix-login-bug"); got != want {
		t.Errorf("sessionId = %q, want the derived %q", got, want)
	}
	if got := sessionSourceTag(t, events[0]); got != "supplied" {
		t.Errorf("session source tag = %q, want supplied", got)
	}
}

// TestCollisionIsReportedFromARealList pins the wiring: the ERROR must reach
// the log from an actual tools/list, not just from a direct call to the
// reporting helper. The engine records the collision as data and the list path
// is what reports it, so a missing call site here would be silent.
func TestCollisionIsReportedFromARealList(t *testing.T) {
	var received []string
	h := newSpyHarnessOn(t, newOwnSessionServer(&received), nil, "proj_test")

	for range 3 {
		if _, err := h.Client.ListTools(context.Background(), mcp.ListToolsRequest{}); err != nil {
			t.Fatalf("ListTools: %v", err)
		}
	}

	instance := agentcat.GetInstance(h.Server)
	if instance == nil {
		t.Fatal("server is not tracked")
	}
	reg := instance.Registries.Load()
	if reg == nil {
		t.Fatal("no registries after three lists")
	}
	if !slices.Contains(reg.CustomerOwnedParams["echo"], "session_id") {
		t.Errorf("the list path must record the collision: %v", reg.CustomerOwnedParams)
	}
	// Reporting is idempotent per instance: a fourth list says nothing new.
	if instance.ClaimCollisionReport("echo") {
		t.Error("three lists must have already reported this tool exactly once")
	}
}
