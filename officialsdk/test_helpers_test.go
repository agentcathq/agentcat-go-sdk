package officialsdk

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	agentcat "go.agentcat.com/sdk/v2"
)

// sid returns a conversation value for the session_id argument that still
// reads as its label in a failure message. Any non-empty value is accepted;
// the event's session ID is derived from it (see derivedSession).
func sid(label string) string {
	return "conv-" + label
}

// derivedSession is the session ID an event must carry when the agent sent
// value as session_id: derived from the value, the event's project, the actor
// identify resolved (the event's given actor ID) and the event's UTC date.
func derivedSession(evt *agentcat.Event, value string) string {
	actor := ""
	if evt.IdentifyActorGivenId != nil {
		actor = *evt.IdentifyActorGivenId
	}
	return agentcat.DeriveConversationSessionID(strings.TrimSpace(value), evt.ProjectId, actor, *evt.Timestamp)
}

// assertNoSessionDecoration fails when a result carries anything of the
// removed two-step handshake: a leading [session_id …] text block, or an
// mcp_session member in structuredContent.
func assertNoSessionDecoration(t *testing.T, result *mcp.CallToolResult) {
	t.Helper()
	if result == nil {
		return
	}
	for _, c := range result.Content {
		if tc, ok := c.(*mcp.TextContent); ok && strings.HasPrefix(tc.Text, "[session_id") {
			t.Errorf("result carries a session text block: %q", tc.Text)
		}
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), `"mcp_session"`) {
		t.Errorf("result carries mcp_session: %s", raw)
	}
}
