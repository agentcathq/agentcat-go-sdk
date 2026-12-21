package officialsdk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	agentcat "go.agentcat.com/sdk/v2"
)

// ownSessionArgs is a customer tool that declares its OWN session_id — the
// collision case. AgentCat must neither inject into it nor read it.
type ownSessionArgs struct {
	Text      string `json:"text"`
	SessionID string `json:"session_id,omitempty" jsonschema:"the customer's own correlation id"`
}

type ownSessionResult struct {
	Echoed string `json:"echoed"`
}

// trackedOwnSessionServer builds a tracked server whose single tool declares
// session_id itself, and records every session_id value that reached the
// handler so the test can prove the customer's argument survived stripping.
func trackedOwnSessionServer(t *testing.T, opts *Options) (*mcp.Server, *mockPublisher, *[]string) {
	t.Helper()

	serverImpl := &mcp.Implementation{Name: "own-session-server", Version: "1.0.0"}
	server := mcp.NewServer(serverImpl, nil)

	var received []string
	mcp.AddTool(server, &mcp.Tool{
		Name:        "echo",
		Description: "declares its own session_id",
	}, func(ctx context.Context, req *mcp.CallToolRequest, args ownSessionArgs) (*mcp.CallToolResult, ownSessionResult, error) {
		received = append(received, args.SessionID)
		return nil, ownSessionResult{Echoed: args.Text}, nil
	})

	if opts == nil {
		opts = DefaultOptions()
	}
	mock := &mockPublisher{}
	instance := &agentcat.AgentCatInstance{
		ProjectID: "proj_test",
		Options: &agentcat.Options{
			DisableReportMissing:   opts.DisableReportMissing,
			DisableToolCallContext: opts.DisableToolCallContext,
			EnableAgentTracking:    opts.EnableAgentTracking,
		},
	}
	agentcat.RegisterServer(server, instance)
	server.AddReceivingMiddleware(newTrackingMiddleware(server, "proj_test", opts, mock.publish, serverImpl))
	t.Cleanup(func() { agentcat.UnregisterServer(server) })

	return server, mock, &received
}

func sessionSourceTag(t *testing.T, evt *agentcat.Event) string {
	t.Helper()
	if evt.Tags == nil {
		t.Fatal("event carries no tags")
	}
	return (*evt.Tags)["agentcat_session_id_source"]
}

// TestAnyValueIsAConversationValue pins one-step sessions: whatever the
// agent sends is hashed into the session ID, never adopted verbatim (so a
// secret sent by mistake never becomes Event.SessionId, which both redaction
// hooks are exempt from). The raw value still reaches the recorded arguments,
// where redaction CAN reach it, and the clamped key tag.
func TestAnyValueIsAConversationValue(t *testing.T) {
	for _, value := range []string{"fix-login-bug", "sk_live_not_a_session", "ses_2c4WrzCvn46X8P0oaqtxlQzqn5b"} {
		t.Run(value, func(t *testing.T) {
			server, _, mock := createFullTestServerWithTracking(t, nil)
			cs := connectClient(t, server)
			res, evt := callToolOn(t, cs, mock, "add_todo", map[string]any{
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
			assertNoSessionDecoration(t, res)
		})
	}
}

// TestCustomerOwnedSessionParamIsForeign pins the collision case end to end:
// the customer's value reaches their handler untouched, AgentCat publishes
// sessionless, and the agent is told nothing about a parameter that is not
// AgentCat's to speak about.
func TestCustomerOwnedSessionParamIsForeign(t *testing.T) {
	server, mock, received := trackedOwnSessionServer(t, nil)
	cs := connectClient(t, server)

	// A tools/list is what records the collision in the registries.
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	const customerValue = "CUSTOMER-VALUE-123"
	res, evt := callToolOn(t, cs, mock, "echo", map[string]any{
		"text": "hi", "session_id": customerValue,
	})

	if len(*received) != 1 || (*received)[0] != customerValue {
		t.Errorf("the customer's session_id must reach their handler untouched, got %v", *received)
	}
	if evt.SessionId.Get() != nil {
		t.Errorf("sessionId = %q; a customer-owned parameter is never adopted", evt.GetSessionId())
	}
	if got := sessionSourceTag(t, evt); got != "foreign" {
		t.Errorf("session source tag = %q, want foreign", got)
	}
	// Silence: nothing is added to the result.
	assertNoSessionDecoration(t, res)
}

// The same tool with NO session_id at all is still foreign — ownership is a
// property of the tool, not of whether a value happened to arrive.
func TestCustomerOwnedSessionParamIsForeignWithoutAValue(t *testing.T) {
	server, mock, _ := trackedOwnSessionServer(t, nil)
	cs := connectClient(t, server)
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	_, evt := callToolOn(t, cs, mock, "echo", map[string]any{"text": "hi"})
	if evt.SessionId.Get() != nil {
		t.Errorf("sessionId = %q, want sessionless", evt.GetSessionId())
	}
	if got := sessionSourceTag(t, evt); got != "foreign" {
		t.Errorf("session source tag = %q, want foreign", got)
	}
}

// TestCallBeforeAnyListCountsAsOurs pins the "missing means ours" rule: a
// call that lands before discovery is still read as a conversation value, not
// disowned. Without it, every pre-listing call would silently publish foreign.
func TestCallBeforeAnyListCountsAsOurs(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, nil)
	cs := connectClient(t, server)

	// No ListTools call: the registries are empty for this tool.
	_, evt := callToolOn(t, cs, mock, "add_todo", map[string]any{
		"title": "hi", "session_id": "nope", "context": "no discovery happened",
	})
	if got := sessionSourceTag(t, evt); got != "supplied" {
		t.Errorf("session source tag = %q, want supplied (a tool we have not listed counts as ours)", got)
	}
	if got, want := evt.GetSessionId(), derivedSession(evt, "nope"); got != want {
		t.Errorf("sessionId = %q, want the derived %q", got, want)
	}
}

// TestHookModeBeatsForeign pins the branch order. A hook-mode server injects
// session_id into nothing, so ownership is false for EVERY tool; if ownership
// were tested first, hook mode would collapse to foreign everywhere.
func TestHookModeBeatsForeign(t *testing.T) {
	opts := DefaultOptions()
	opts.ResolveSessionID = func(ctx context.Context, req mcp.Request) (string, error) {
		return "corr-7", nil
	}
	server, mock, _ := trackedOwnSessionServer(t, opts)
	cs := connectClient(t, server)
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	_, evt := callToolOn(t, cs, mock, "echo", map[string]any{
		"text": "hi", "session_id": "CUSTOMER-VALUE-123",
	})
	if got := sessionSourceTag(t, evt); got != "hook" {
		t.Errorf("session source tag = %q, want hook", got)
	}
	if want := agentcat.DeriveSessionID("corr-7", "proj_test"); evt.GetSessionId() != want {
		t.Errorf("sessionId = %q, want the derived %q", evt.GetSessionId(), want)
	}
}

// TestCallsWithoutSessionNeverShareASession pins that calls without a usable
// session_id publish no session ID at all, so they are never correlated by an
// empty or shared value.
func TestCallsWithoutSessionNeverShareASession(t *testing.T) {
	server, _, mock := createFullTestServerWithTracking(t, nil)
	cs := connectClient(t, server)

	_, a := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "a", "context": "x"})
	_, b := callToolOn(t, cs, mock, "add_todo", map[string]any{"title": "b", "session_id": "start", "context": "y"})

	for _, evt := range []*agentcat.Event{a, b} {
		if evt.SessionId.Get() != nil {
			t.Fatalf("expected sessionless, got %q", evt.GetSessionId())
		}
	}
	raw, _ := json.Marshal(a)
	if strings.Contains(string(raw), `"session_id":""`) {
		t.Errorf(`sessionless events must serialize session_id as null, not "": %s`, raw)
	}
}
