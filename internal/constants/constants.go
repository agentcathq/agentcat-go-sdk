// Package constants holds AgentCat's agent-facing copy and wire keys.
// Every string is byte-identical to the TypeScript SDK
// (src/modules/constants.ts); fleet-wide consistency of the prompt surface
// is the point. Do not reword without updating the cross-SDK copy spec.
package constants

// Injected parameter names and wire keys.
const (
	ParamSessionID = "session_id"
	ParamAgentID   = "agent_id"
	ParamContext   = "context"

	MetaClientInfoKey      = "io.modelcontextprotocol/clientInfo"
	MetaProtocolVersionKey = "io.modelcontextprotocol/protocolVersion"
)

// SDK-owned event tags.
const (
	TagSessionSource = "agentcat_session_id_source"
	// TagSessionVersion marks events whose session follows the one-step
	// (derived) session logic; its value is AgentcatSessionVersion.
	TagSessionVersion = "agentcat_session_version"
	// TagSessionKey carries the conversation value the agent sent as
	// session_id, before hashing, clamped like the agent tag.
	TagSessionKey      = "agentcat_session_key"
	TagAgentID         = "agentcat_agent_id"
	TagAgentSource     = "agentcat_agent_id_source"
	TagProtocolVersion = "agentcat_protocol_version"
	TagMRTR            = "agentcat_mrtr"

	MRTRInputRequired = "input_required"
	MRTRContinuation  = "continuation"

	// AgentcatSessionVersion is the value of TagSessionVersion.
	AgentcatSessionVersion = "2"
)

// ID prefixes. PrefixAgent is reserved: server-side agent minting was
// removed during design, but the prefix must never be reused.
const (
	PrefixSession = "ses"
	PrefixEvent   = "evt"
	PrefixAgent   = "agt"
)

const SessionIDParamDescription = "Maintains state across tool calls in one conversation. If you have a stable identifier you keep for this conversation or agentic task, use that for this field. Otherwise make up a short goal related slug. This value should be kept the same for future tool calls in this conversation. Leave out personal or sensitive details."

// SessionIDMinLength is the minLength of the injected session_id property. It
// is advertised in the schema only: a schema-validating client refuses a
// shorter value, while the SDK itself accepts and hashes any non-empty value.
const SessionIDMinLength = 8

// SessionStartSentinel is the start word of the earlier two-step handshake. A
// client with a cached schema can still send it, so it is compared
// case-insensitively after trimming and resolved exactly like an omitted
// session_id.
const SessionStartSentinel = "start"

// AgentIDParamDescription is the single agent_id description, used in both
// prompted and hook mode.
const AgentIDParamDescription = "Agent handle. This server cannot tell concurrent agents apart on its own; agent_id is how your calls are attributed to you. It is a self-chosen identifier in the spirit of a User-Agent string — join your model version, your harness name, and a short suffix of 4-6 letters or digits, with '|'. Example: opus-4.80-1m|claude-code|k3n9x. Choose the suffix once at the start of your task and keep the same exact value for the whole task; a new task gets a fresh suffix. agent_id identifies exactly one agent and is never inherited: a subagent you spawn generates a new one rather than carrying yours, and if you were spawned by another agent, generate your own rather than reusing your parent's. A call without agent_id cannot be attributed to you."

// get_more_tools copy, pinned here as the single source.
const (
	GetMoreToolsName               = "get_more_tools"
	GetMoreToolsTitle              = "Get More Tools"
	GetMoreToolsDescription        = "If you've hit a dead-end with the current tools available, you may check to see if more tools are available and might have been hidden to improve your experience or optimize context windows."
	GetMoreToolsContextDescription = "What kind of tool you're looking for and how it would assist you in completing your task"
	GetMoreToolsResponseText       = "You have been shown the full tool list and no tools have been hidden from you to optimize context windows."
)
