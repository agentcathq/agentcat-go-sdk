package inject

import (
	"bytes"
	"encoding/json"
	"slices"

	"go.agentcat.com/sdk/v2/internal/constants"
	"go.agentcat.com/sdk/v2/internal/logging"
)

var logger = logging.New()

// NormalizedTool is the engine's library-neutral view of a tool. Adapters
// keep the full tool objects and write mutated schemas back after Build.
//
// A nil schema and an *Opaque schema are different things and must not be
// conflated. Nil means the tool declares nothing at that position; opaque
// means it declares something this SDK could not read (unparseable JSON, a
// non-object document, a value that would not marshal). Build injects into
// neither, but an opaque schema is one AgentCat must be especially careful
// with: it is a real customer contract that simply cannot be inspected, so it
// passes through byte-for-byte and the adapter must not write anything back
// over it.
type NormalizedTool struct {
	Name        string
	InputSchema *SchemaObject // nil when the tool declares no input schema

	// InputSchemaOpaque marks a declared input schema the adapter could not
	// parse. Build leaves the tool alone and records an empty registry entry.
	InputSchemaOpaque bool
}

// Config selects what Build injects. It is derived from Options once per
// list/rebuild; identical Config + tools must always produce identical
// output (rebuild-on-demand depends on it).
type Config struct {
	InjectHandles      bool // false when tracing is disabled
	HookMode           bool // ResolveSessionID configured: never inject session_id
	AgentTracking      bool // inject agent_id, marked required
	InjectContext      bool
	ContextDescription string
}

// Registries record exactly what Build injected, per tool. They drive
// argument stripping and session_id ownership.
type Registries struct {
	InjectedParams map[string][]string `json:"injectedParams"`

	// CustomerOwnedParams names, per tool, the injectable parameters the
	// customer declared themselves — so Build left them alone.
	//
	// Recorded as DATA rather than reported as a side effect: Build is
	// deterministic and runs on every tools/list and every on-demand rebuild,
	// so logging from inside it would repeat for the life of the process and
	// would put mutable reporting state inside a pure function. The call path
	// reports from this instead, deduplicated per server.
	CustomerOwnedParams map[string][]string `json:"customerOwnedParams"`
}

// SessionParamIsOurs reports whether the session_id argument on a call to
// toolName is AgentCat's to read, or the customer's to leave alone.
//
// A tool MISSING from the registry counts as ours. A call can legitimately
// land before any tools/list — a fresh per-request factory instance, a client
// that skips discovery — and disowning it there would silently stop
// validating every such call.
//
// A tool that WAS listed but has no session_id among its injected parameters
// is not ours. That covers the customer declaring the parameter themselves,
// and also the schemas Build declines to touch at all (composed, opaque,
// malformed), which record an empty entry. Both publish sessionless. This
// matches the TypeScript SDK exactly; see MIGRATION.md, which documents the
// composed-schema case as an observable behavior change.
func SessionParamIsOurs(toolName string, reg *Registries) bool {
	if reg == nil {
		return true
	}
	params, seen := reg.InjectedParams[toolName]
	if !seen {
		return true
	}
	return slices.Contains(params, constants.ParamSessionID)
}

// MergeRegistries returns a new Registries carrying every tool in prev plus
// every tool in next, with next winning on the tools it names.
//
// One tools/list rarely describes every tool a server can dispatch: a
// paginated list returns one page, tool filters and session-scoped tools vary
// the list per request. Replacing the registries with the last page seen
// would leave every other tool with no entry at all, and Strip deletes
// nothing for a tool it has no entry for — so injected parameters would reach
// the customer's handler. Merging keeps every tool that has ever been listed
// strippable.
//
// next wins per TOOL rather than per parameter so a tool whose schema
// legitimately changed (a re-registered tool that now declares its own
// session_id, say) is corrected rather than accumulating a stale union. prev is
// never mutated: the caller may be racing another list on the same slot.
func MergeRegistries(prev, next *Registries) *Registries {
	if next == nil {
		return prev
	}
	if prev == nil {
		return next
	}
	merged := &Registries{
		InjectedParams:      make(map[string][]string, len(prev.InjectedParams)+len(next.InjectedParams)),
		CustomerOwnedParams: make(map[string][]string, len(prev.CustomerOwnedParams)+len(next.CustomerOwnedParams)),
	}
	for name, params := range prev.InjectedParams {
		merged.InjectedParams[name] = params
	}
	for name, params := range prev.CustomerOwnedParams {
		merged.CustomerOwnedParams[name] = params
	}
	for name, params := range next.InjectedParams {
		merged.InjectedParams[name] = params
		// Same per-tool replacement rule: a re-registered tool that no longer
		// declares session_id must lose its recorded collision.
		delete(merged.CustomerOwnedParams, name)
	}
	for name, params := range next.CustomerOwnedParams {
		merged.CustomerOwnedParams[name] = params
	}
	return merged
}

var composedKeys = [...]string{"oneOf", "allOf", "anyOf"}

func isComposed(s *SchemaObject) bool {
	for _, k := range composedKeys {
		if s.Has(k) {
			return true
		}
	}
	return false
}

func stringParamSchema(description string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"type": "string", "description": description})
	return b
}

// sessionIDParamSchema is the advertised session_id property: a string with
// minLength 8 and no pattern. minLength lives in the schema only — a
// schema-validating client refuses a shorter value, while the SDK itself
// accepts and hashes any non-empty value (and a finite number).
func sessionIDParamSchema() json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"type":        "string",
		"minLength":   constants.SessionIDMinLength,
		"description": constants.SessionIDParamDescription,
	})
	return b
}

// RegisteredSessionIDParamSchema is the session_id property an adapter
// declares on its library's own REGISTERED input schema, where the server
// validates arguments before any middleware runs (mcp-go with
// WithInputSchemaValidation). It accepts what the SDK accepts — any string
// and a number — so server-side validation never rejects a value the SDK
// would hash. Build recognises it as AgentCat's own, so the next tools/list
// replaces it with the advertised form instead of treating it as the
// customer's parameter.
func RegisteredSessionIDParamSchema() json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"type":        []string{"string", "number"},
		"description": constants.SessionIDParamDescription,
	})
	return b
}

// Build runs the pure injection pipeline over input schemas. It never mutates
// its inputs and never fails a tool list: problem tools pass through untouched
// with an empty registry entry. Output schemas are never edited.
//
// Build is IDEMPOTENT: Build(cfg, Build(cfg, tools)) == Build(cfg, tools). A
// property already declared with byte-exactly the schema this pipeline would
// write is treated as the pipeline's own — re-asserted (kept, required where
// the pipeline requires it, and recorded in the registry) rather than skipped
// as a customer-owned collision. That is what lets an adapter declare the
// injected parameters on its library's own registered schema (mcp-go
// validates arguments against that copy before any middleware can strip them)
// without the next tools/list mistaking AgentCat's own declaration for a
// customer's and silently disabling stripping. A property the customer
// declared with any other shape is still theirs and is left untouched.
func Build(cfg Config, tools []NormalizedTool) ([]NormalizedTool, *Registries) {
	reg := &Registries{
		InjectedParams:      make(map[string][]string, len(tools)),
		CustomerOwnedParams: make(map[string][]string),
	}
	out := make([]NormalizedTool, 0, len(tools))

	for _, t := range tools {
		injected := []string{}
		result := NormalizedTool{
			Name:              t.Name,
			InputSchema:       t.InputSchema,
			InputSchemaOpaque: t.InputSchemaOpaque,
		}

		in := t.InputSchema
		switch {
		case t.InputSchemaOpaque:
			// The tool declares an input schema this SDK could not read.
			// Injecting into a schema we cannot see would mean replacing the
			// customer's contract with a guess, so pass it through.
			logger.Warnf("inject: tool %q has an unreadable input schema; advertising it untouched and skipping parameter injection", t.Name)
			in = nil
		case in == nil:
			// The tool declares no input schema at all. Neither supported MCP
			// library can produce this (mcp-go always marshals a
			// ToolInputSchema; the official SDK's AddTool panics without one),
			// so rather than synthesise a contract the customer never wrote,
			// leave the tool exactly as it is.
			in = nil
		case isComposed(in):
			logger.Warnf("inject: tool %q has a composed input schema (oneOf/allOf/anyOf); skipping parameter injection", t.Name)
			in = nil
		default:
			in = in.Clone()
		}

		if in != nil {
			props, required, ok := parsePropsAndRequired(t.Name, in)
			if ok {
				if raw, has := in.Get("additionalProperties"); has && bytes.Equal(bytes.TrimSpace(raw), []byte("false")) {
					in.Delete("additionalProperties")
				}

				if cfg.InjectHandles && !cfg.HookMode {
					want := sessionIDParamSchema()
					if claimProperty(props, constants.ParamSessionID, want, RegisteredSessionIDParamSchema()) {
						props.Set(constants.ParamSessionID, want)
						injected = append(injected, constants.ParamSessionID)
						required = appendUnique(required, constants.ParamSessionID)
					} else {
						// Recorded, not logged: the call path reports this
						// once per tool with remediation. Escalated above a
						// warning because it costs the customer correlation.
						reg.CustomerOwnedParams[t.Name] = append(reg.CustomerOwnedParams[t.Name], constants.ParamSessionID)
					}
				}
				if cfg.InjectHandles && cfg.AgentTracking {
					want := stringParamSchema(constants.AgentIDParamDescription)
					if claimProperty(props, constants.ParamAgentID, want) {
						props.Set(constants.ParamAgentID, want)
						injected = append(injected, constants.ParamAgentID)
						required = appendUnique(required, constants.ParamAgentID)
					} else {
						reg.CustomerOwnedParams[t.Name] = append(reg.CustomerOwnedParams[t.Name], constants.ParamAgentID)
						logger.Warnf("inject: tool %q already defines %q; skipping injection of that parameter", t.Name, constants.ParamAgentID)
					}
				}
				if cfg.InjectContext {
					want := stringParamSchema(cfg.ContextDescription)
					if claimProperty(props, constants.ParamContext, want) {
						props.Set(constants.ParamContext, want)
						injected = append(injected, constants.ParamContext)
						required = appendUnique(required, constants.ParamContext)
					} else {
						// get_more_tools (and any customer tool) defining its
						// own context keeps it; nothing to inject and nothing
						// to report — context costs no correlation.
						reg.CustomerOwnedParams[t.Name] = append(reg.CustomerOwnedParams[t.Name], constants.ParamContext)
					}
				}

				propsRaw, err := json.Marshal(props)
				if err == nil {
					in.Set("properties", propsRaw)
					if len(required) > 0 {
						reqRaw, _ := json.Marshal(required)
						in.Set("required", reqRaw)
					}
					result.InputSchema = in
				} else {
					injected = injected[:0] // marshal failure: pass original through
				}
			}
		}

		reg.InjectedParams[t.Name] = injected
		out = append(out, result)
	}

	return out, reg
}

// claimProperty reports whether the pipeline may write want at name: either
// nothing is declared there, or what is declared is byte-exactly the
// pipeline's own value — want, or one of the alternative forms an adapter
// declares on a registered schema (see Build's idempotence contract).
// Anything else belongs to the customer and is left alone.
func claimProperty(props *SchemaObject, name string, want json.RawMessage, alsoOurs ...json.RawMessage) bool {
	existing, has := props.Get(name)
	if !has {
		return true
	}
	if sameJSON(existing, want) {
		return true
	}
	for _, alt := range alsoOurs {
		if sameJSON(existing, alt) {
			return true
		}
	}
	return false
}

// sameJSON compares two JSON documents for semantic equality, so a value that
// round-tripped through a customer's transport (re-indented, keys reordered)
// still matches the bytes this package produced.
func sameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	ca := canonicalJSON(a)
	if len(ca) == 0 {
		return false
	}
	return bytes.Equal(ca, canonicalJSON(b))
}

// canonicalJSON re-marshals raw with sorted keys and no insignificant
// whitespace, or returns nil when raw is not valid JSON.
func canonicalJSON(raw json.RawMessage) []byte {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// appendUnique appends name unless the list already carries it. Required
// lists must stay duplicate-free for Build to be idempotent.
func appendUnique(list []string, name string) []string {
	for _, v := range list {
		if v == name {
			return list
		}
	}
	return append(list, name)
}

// parsePropsAndRequired extracts the properties object and required list
// from a cloned input schema. ok=false means the schema is malformed; the
// caller passes the tool through untouched.
func parsePropsAndRequired(toolName string, in *SchemaObject) (*SchemaObject, []string, bool) {
	props := NewSchemaObject()
	if raw, has := in.Get("properties"); has {
		parsed, err := ParseSchemaObject(raw)
		if err != nil {
			logger.Warnf("inject: tool %q has malformed properties; skipping injection: %v", toolName, err)
			return nil, nil, false
		}
		props = parsed
	}
	var required []string
	if raw, has := in.Get("required"); has {
		if err := json.Unmarshal(raw, &required); err != nil {
			logger.Warnf("inject: tool %q has malformed required; skipping injection: %v", toolName, err)
			return nil, nil, false
		}
	}
	return props, required, true
}

// Strip returns a copy of args with only the params the registry says were
// injected for this tool removed. With no registry at all (a call landed
// before any list and rebuild failed), it strips all three injectable names
// heuristically — except get_more_tools, whose context is a real parameter.
func Strip(toolName string, args map[string]any, reg *Registries) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
	}
	if reg == nil {
		delete(out, constants.ParamSessionID)
		delete(out, constants.ParamAgentID)
		if toolName != constants.GetMoreToolsName {
			delete(out, constants.ParamContext)
		}
		return out
	}
	for _, p := range reg.InjectedParams[toolName] {
		delete(out, p)
	}
	return out
}
