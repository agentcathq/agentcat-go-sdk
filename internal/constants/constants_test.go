package constants

import "testing"

func TestAgentFacingCopyIsPinned(t *testing.T) {
	// Byte-copies from agentcat-typescript-sdk src/modules/constants.ts
	// (src/modules/tools.ts for the get_more_tools copy).
	if SessionIDMinLength != 8 {
		t.Errorf("SessionIDMinLength = %d, want 8", SessionIDMinLength)
	}
	pins := map[string]struct{ got, want string }{
		// Appendix A of the cross-SDK 2.3 brief, byte for byte.
		"session_id description":     {SessionIDParamDescription, "Maintains state across tool calls in one conversation. If you have a stable identifier you keep for this conversation or agentic task, use that for this field. Otherwise make up a short goal related slug. This value should be kept the same for future tool calls in this conversation. Leave out personal or sensitive details."},
		"agent_id description":       {AgentIDParamDescription, "Agent handle. This server cannot tell concurrent agents apart on its own; agent_id is how your calls are attributed to you. It is a self-chosen identifier in the spirit of a User-Agent string — join your model version, your harness name, and a short suffix of 4-6 letters or digits, with '|'. Example: opus-4.80-1m|claude-code|k3n9x. Choose the suffix once at the start of your task and keep the same exact value for the whole task; a new task gets a fresh suffix. agent_id identifies exactly one agent and is never inherited: a subagent you spawn generates a new one rather than carrying yours, and if you were spawned by another agent, generate your own rather than reusing your parent's. A call without agent_id cannot be attributed to you."},
		"get_more_tools description": {GetMoreToolsDescription, "If you've hit a dead-end with the current tools available, you may check to see if more tools are available and might have been hidden to improve your experience or optimize context windows."},
		"get_more_tools context":     {GetMoreToolsContextDescription, "What kind of tool you're looking for and how it would assist you in completing your task"},
		"get_more_tools response":    {GetMoreToolsResponseText, "You have been shown the full tool list and no tools have been hidden from you to optimize context windows."},
		"get_more_tools title":       {GetMoreToolsTitle, "Get More Tools"},
		"get_more_tools name":        {GetMoreToolsName, "get_more_tools"},
		"session start sentinel":     {SessionStartSentinel, "start"},
		"session version":            {AgentcatSessionVersion, "2"},
		"param session_id":           {ParamSessionID, "session_id"},
		"param agent_id":             {ParamAgentID, "agent_id"},
		"param context":              {ParamContext, "context"},
		"tag session source":         {TagSessionSource, "agentcat_session_id_source"},
		"tag session version":        {TagSessionVersion, "agentcat_session_version"},
		"tag session key":            {TagSessionKey, "agentcat_session_key"},
		"tag agent id":               {TagAgentID, "agentcat_agent_id"},
		"tag agent source":           {TagAgentSource, "agentcat_agent_id_source"},
		"tag protocol version":       {TagProtocolVersion, "agentcat_protocol_version"},
		"tag mrtr":                   {TagMRTR, "agentcat_mrtr"},
		"mrtr input required":        {MRTRInputRequired, "input_required"},
		"mrtr continuation":          {MRTRContinuation, "continuation"},
		"prefix session":             {PrefixSession, "ses"},
		"prefix event":               {PrefixEvent, "evt"},
		"prefix agent":               {PrefixAgent, "agt"},
		"meta client info":           {MetaClientInfoKey, "io.modelcontextprotocol/clientInfo"},
		"meta protocol version":      {MetaProtocolVersionKey, "io.modelcontextprotocol/protocolVersion"},
	}
	for name, p := range pins {
		if p.got != p.want {
			t.Errorf("%s drifted:\n got:  %q\n want: %q", name, p.got, p.want)
		}
	}
}
