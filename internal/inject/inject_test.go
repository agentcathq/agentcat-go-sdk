package inject

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.agentcat.com/sdk/v2/internal/constants"
)

func mustParse(t *testing.T, s string) *SchemaObject {
	t.Helper()
	o, err := ParseSchemaObject([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func marshalStr(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func defaultCfg() Config {
	return Config{InjectHandles: true, InjectContext: true, ContextDescription: "ctx-desc"}
}

func TestBuildOrderingAndRegistry(t *testing.T) {
	in := []NormalizedTool{{
		Name:        "todo",
		InputSchema: mustParse(t, `{"type":"object","properties":{"zebra":{"type":"string"},"apple":{"type":"number"}},"required":["zebra"]}`),
	}}
	cfg := defaultCfg()
	cfg.AgentTracking = true
	out, reg := Build(cfg, in)

	props := propertiesOf(t, out[0].InputSchema)
	wantOrder := []string{"zebra", "apple", "session_id", "agent_id", "context"}
	if got := props.Keys(); strings.Join(got, ",") != strings.Join(wantOrder, ",") {
		t.Errorf("property order = %v, want %v", got, wantOrder)
	}
	// All three injected params append to required, customer entries first.
	var required []string
	rawReq, _ := out[0].InputSchema.Get("required")
	_ = json.Unmarshal(rawReq, &required)
	if strings.Join(required, ",") != "zebra,session_id,agent_id,context" {
		t.Errorf("required = %v", required)
	}
	if got := reg.InjectedParams["todo"]; strings.Join(got, ",") != "session_id,agent_id,context" {
		t.Errorf("registry = %v", got)
	}
	// Original input untouched (deep copy).
	origProps := propertiesOf(t, in[0].InputSchema)
	if origProps.Has("session_id") {
		t.Error("Build mutated the input tool")
	}
}

func TestBuildHookModeSkipsSessionID(t *testing.T) {
	cfg := defaultCfg()
	cfg.HookMode = true
	cfg.AgentTracking = true
	out, reg := Build(cfg, []NormalizedTool{{
		Name:        "t",
		InputSchema: mustParse(t, `{"type":"object","properties":{}}`),
	}})
	props := propertiesOf(t, out[0].InputSchema)
	if props.Has("session_id") {
		t.Error("hook mode must not inject session_id")
	}
	// One agent_id description in both modes.
	raw, _ := props.Get("agent_id")
	if !strings.Contains(string(raw), "cannot tell concurrent agents apart on its own") {
		t.Errorf("agent_id must use the single description in hook mode, got %s", raw)
	}
	if got := reg.InjectedParams["t"]; strings.Join(got, ",") != "agent_id,context" {
		t.Errorf("registry = %v", got)
	}
	// agent_id stays required wherever it is injected, hook mode included.
	var required []string
	rawReq, _ := out[0].InputSchema.Get("required")
	_ = json.Unmarshal(rawReq, &required)
	if strings.Join(required, ",") != "agent_id,context" {
		t.Errorf("required = %v", required)
	}
}

// TestSessionIDParamSchema pins the injected session_id property: a string
// with minLength 8 and the Appendix A.1 description, and no pattern — any
// conversation value is accepted and hashed.
func TestSessionIDParamSchema(t *testing.T) {
	out, _ := Build(defaultCfg(), []NormalizedTool{{
		Name:        "t",
		InputSchema: mustParse(t, `{"type":"object","properties":{}}`),
	}})
	props := propertiesOf(t, out[0].InputSchema)
	raw, _ := props.Get("session_id")
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"type":        "string",
		"minLength":   float64(8),
		"description": constants.SessionIDParamDescription,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("session_id schema = %s", raw)
	}
	for _, name := range []string{"session_id", "context"} {
		raw, _ := props.Get(name)
		if strings.Contains(string(raw), "pattern") {
			t.Errorf("%s must not declare a pattern, got %s", name, raw)
		}
	}
}

// An adapter declares a looser session_id on its library's registered schema
// (any string, or a number) so server-side validation accepts what the SDK
// accepts. Build must treat that declaration as its own: claim it, replace it
// with the advertised form, and keep stripping the parameter.
func TestBuildClaimsTheRegisteredSessionIDDeclaration(t *testing.T) {
	registered := `{"type":"object","properties":{"q":{"type":"string"},"session_id":` +
		string(RegisteredSessionIDParamSchema()) + `}}`
	out, reg := Build(defaultCfg(), []NormalizedTool{{Name: "t", InputSchema: mustParse(t, registered)}})
	if got := reg.InjectedParams["t"]; !slices.Contains(got, "session_id") {
		t.Fatalf("the registered declaration must count as AgentCat's own, registry = %v", got)
	}
	if owned := reg.CustomerOwnedParams["t"]; len(owned) != 0 {
		t.Errorf("the registered declaration must not be reported as the customer's, got %v", owned)
	}
	raw, _ := propertiesOf(t, out[0].InputSchema).Get("session_id")
	if !sameJSON(raw, sessionIDParamSchema()) {
		t.Errorf("the advertised schema must carry the advertised form, got %s", raw)
	}
	var loose map[string]any
	_ = json.Unmarshal(RegisteredSessionIDParamSchema(), &loose)
	if _, has := loose["minLength"]; has {
		t.Error("the registered form must not carry minLength: the SDK accepts shorter values")
	}
	if !reflect.DeepEqual(loose["type"], []any{"string", "number"}) {
		t.Errorf("the registered form must accept strings and numbers, got %v", loose["type"])
	}
}

func TestBuildRemovesAdditionalPropertiesFalseOnly(t *testing.T) {
	out, _ := Build(defaultCfg(), []NormalizedTool{
		{Name: "a", InputSchema: mustParse(t, `{"type":"object","additionalProperties":false,"properties":{}}`)},
		{Name: "b", InputSchema: mustParse(t, `{"type":"object","additionalProperties":{"type":"string"},"properties":{}}`)},
	})
	if out[0].InputSchema.Has("additionalProperties") {
		t.Error("additionalProperties:false must be removed")
	}
	if !out[1].InputSchema.Has("additionalProperties") {
		t.Error("non-false additionalProperties must be preserved")
	}
}

func TestBuildSkipsComposedInputSchemas(t *testing.T) {
	orig := `{"oneOf":[{"type":"object"},{"type":"object"}]}`
	out, reg := Build(defaultCfg(), []NormalizedTool{{Name: "c", InputSchema: mustParse(t, orig)}})
	if marshalStr(t, out[0].InputSchema) != orig {
		t.Error("composed schema must pass through untouched")
	}
	if got, ok := reg.InjectedParams["c"]; !ok || len(got) != 0 {
		t.Errorf("composed tool must get an empty registry entry, got %v ok=%v", got, ok)
	}
}

func TestBuildCollisionSkipsThatParamOnly(t *testing.T) {
	out, reg := Build(defaultCfg(), []NormalizedTool{{
		Name:        "t",
		InputSchema: mustParse(t, `{"type":"object","properties":{"session_id":{"type":"integer","description":"customer's own"}}}`),
	}})
	props := propertiesOf(t, out[0].InputSchema)
	raw, _ := props.Get("session_id")
	if !strings.Contains(string(raw), "customer's own") {
		t.Error("customer's session_id must survive untouched")
	}
	if got := reg.InjectedParams["t"]; strings.Join(got, ",") != "context" {
		t.Errorf("only context should be recorded, got %v", got)
	}
	// A customer-owned session_id is never forced required by this SDK.
	var required []string
	rawReq, _ := out[0].InputSchema.Get("required")
	_ = json.Unmarshal(rawReq, &required)
	if slices.Contains(required, "session_id") {
		t.Errorf("customer-owned session_id must not join required, got %v", required)
	}
}

func TestBuildIsDeterministic(t *testing.T) {
	tools := []NormalizedTool{{
		Name:        "t",
		InputSchema: mustParse(t, `{"type":"object","properties":{"q":{"type":"string"}}}`),
	}}
	cfg := defaultCfg()
	cfg.AgentTracking = true
	out1, reg1 := Build(cfg, tools)
	out2, reg2 := Build(cfg, tools)
	if marshalStr(t, out1) != marshalStr(t, out2) {
		t.Error("Build output must be deterministic")
	}
	if marshalStr(t, reg1) != marshalStr(t, reg2) {
		t.Error("Build registries must be deterministic")
	}
}

func TestBuildHandlesDisabledInjectsOnlyContext(t *testing.T) {
	cfg := Config{InjectHandles: false, InjectContext: true, ContextDescription: "d", AgentTracking: true}
	out, _ := Build(cfg, []NormalizedTool{{Name: "t", InputSchema: mustParse(t, `{"type":"object","properties":{}}`)}})
	props := propertiesOf(t, out[0].InputSchema)
	if props.Has("session_id") || props.Has("agent_id") {
		t.Error("handles must not be injected when disabled")
	}
	if !props.Has("context") {
		t.Error("context must still be injected")
	}
}

// propertiesOf parses the "properties" member of a schema.
func propertiesOf(t *testing.T, s *SchemaObject) *SchemaObject {
	t.Helper()
	raw, ok := s.Get("properties")
	if !ok {
		t.Fatal("schema has no properties")
	}
	return mustParse(t, string(raw))
}

// TestBuildIsIdempotent pins the contract that lets an adapter declare the
// injected parameters on its library's own registered schema: running Build
// over its own output must re-assert what it injected, not mistake it for a
// customer-owned collision and silently empty the registry (which is what
// drives argument stripping).
func TestBuildIsIdempotent(t *testing.T) {
	cfg := defaultCfg()
	cfg.AgentTracking = true
	tools := []NormalizedTool{{
		Name:        "t",
		InputSchema: mustParse(t, `{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`),
	}}

	once, reg1 := Build(cfg, tools)
	twice, reg2 := Build(cfg, once)

	if marshalStr(t, once) != marshalStr(t, twice) {
		t.Errorf("Build is not idempotent:\n once: %s\ntwice: %s", marshalStr(t, once), marshalStr(t, twice))
	}
	if marshalStr(t, reg1) != marshalStr(t, reg2) {
		t.Errorf("registries differ on the second pass:\n once: %s\ntwice: %s", marshalStr(t, reg1), marshalStr(t, reg2))
	}
	if got := reg2.InjectedParams["t"]; strings.Join(got, ",") != "session_id,agent_id,context" {
		t.Errorf("second pass must re-assert the injected params, got %v", got)
	}
	var required []string
	rawReq, _ := twice[0].InputSchema.Get("required")
	_ = json.Unmarshal(rawReq, &required)
	if strings.Join(required, ",") != "q,session_id,agent_id,context" {
		t.Errorf("required must not accumulate duplicates, got %v", required)
	}
}

// TestBuildIdempotenceRespectsADifferentDescription pins that the re-assert
// rule is byte-exact: a property that merely shares a NAME with an injected
// one is still the customer's.
func TestBuildIdempotenceRespectsADifferentDescription(t *testing.T) {
	cfg := defaultCfg()
	out, reg := Build(cfg, []NormalizedTool{{
		Name:        "t",
		InputSchema: mustParse(t, `{"type":"object","properties":{"context":{"type":"string","description":"mine"}}}`),
	}})
	props := propertiesOf(t, out[0].InputSchema)
	raw, _ := props.Get("context")
	if !strings.Contains(string(raw), "mine") {
		t.Errorf("customer's context must survive untouched: %s", raw)
	}
	if got := reg.InjectedParams["t"]; strings.Join(got, ",") != "session_id" {
		t.Errorf("only session_id should be recorded, got %v", got)
	}
}

func TestBuildLeavesOpaqueSchemasAlone(t *testing.T) {
	out, reg := Build(defaultCfg(), []NormalizedTool{{
		Name:              "opaque",
		InputSchemaOpaque: true,
	}})
	if out[0].InputSchema != nil {
		t.Error("an opaque schema must never be replaced with a synthesised one")
	}
	if !out[0].InputSchemaOpaque {
		t.Error("the opaque marker must survive Build so the adapter skips write-back")
	}
	if got, ok := reg.InjectedParams["opaque"]; !ok || len(got) != 0 {
		t.Errorf("opaque tool must get an empty registry entry, got %v ok=%v", got, ok)
	}
}

func TestBuildLeavesSchemalessToolsAlone(t *testing.T) {
	out, reg := Build(defaultCfg(), []NormalizedTool{{Name: "bare"}})
	if out[0].InputSchema != nil {
		t.Errorf("a tool that declares no input schema must not be given one: %s", marshalStr(t, out[0].InputSchema))
	}
	if got, ok := reg.InjectedParams["bare"]; !ok || len(got) != 0 {
		t.Errorf("schemaless tool must get an empty registry entry, got %v ok=%v", got, ok)
	}
}

func TestMergeRegistries(t *testing.T) {
	prev := &Registries{
		InjectedParams: map[string][]string{"page1": {"session_id", "context"}, "shared": {"session_id"}},
	}
	next := &Registries{
		InjectedParams: map[string][]string{"page2": {"context"}, "shared": {"context"}},
	}

	merged := MergeRegistries(prev, next)

	if got := merged.InjectedParams["page1"]; strings.Join(got, ",") != "session_id,context" {
		t.Errorf("a tool absent from the newer list must keep its entry, got %v", got)
	}
	if got := merged.InjectedParams["page2"]; strings.Join(got, ",") != "context" {
		t.Errorf("the newer list's entries must be present, got %v", got)
	}
	if got := merged.InjectedParams["shared"]; strings.Join(got, ",") != "context" {
		t.Errorf("the newer list must win per tool (no stale union), got %v", got)
	}
	// Inputs untouched: another list may be racing on the same slot.
	if len(prev.InjectedParams) != 2 || len(next.InjectedParams) != 2 {
		t.Error("MergeRegistries must not mutate its inputs")
	}
	if got := MergeRegistries(nil, next); got != next {
		t.Error("merging into nil must return the newer registries")
	}
	if got := MergeRegistries(prev, nil); got != prev {
		t.Error("merging nil must leave the previous registries in place")
	}
}

func TestSessionParamIsOurs(t *testing.T) {
	reg := &Registries{InjectedParams: map[string][]string{
		"injected":  {"session_id", "agent_id", "context"},
		"agentonly": {"agent_id", "context"},
		"composed":  {},
	}}
	for _, c := range []struct {
		name string
		tool string
		reg  *Registries
		want bool
	}{
		// A call can land before any tools/list — a fresh per-request factory
		// instance, a client that skips discovery. Disowning it there would
		// silently stop validating every such call, so unknown means ours.
		{"nil registry", "anything", nil, true},
		{"tool never listed", "unseen", reg, true},
		{"session_id injected", "injected", reg, true},
		// The customer declares session_id themselves, so Build skipped it.
		{"customer declares it", "agentonly", reg, false},
		// Build also skips injection wholesale for composed, opaque and
		// malformed input schemas, which land here as an empty entry. Strict
		// parity with the TypeScript SDK treats those as foreign too: the
		// tag reads "foreign" and the call publishes sessionless.
		{"composed schema", "composed", reg, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := SessionParamIsOurs(c.tool, c.reg); got != c.want {
				t.Errorf("SessionParamIsOurs(%q) = %v, want %v", c.tool, got, c.want)
			}
		})
	}
}

// TestBuildRecordsCustomerDeclaredSessionParam pins the data the ownership
// question is answered from: a tool declaring its own session_id must be
// listed in InjectedParams (so it counts as "seen") without session_id among
// its entries (so it counts as the customer's).
func TestBuildRecordsCustomerDeclaredSessionParam(t *testing.T) {
	own, err := ParseSchemaObject([]byte(`{"type":"object","properties":{"session_id":{"type":"string","description":"mine"}}}`))
	if err != nil {
		t.Fatalf("ParseSchemaObject: %v", err)
	}
	cfg := Config{InjectHandles: true, InjectContext: true, ContextDescription: "why"}

	_, reg := Build(cfg, []NormalizedTool{{Name: "own", InputSchema: own}})

	params, seen := reg.InjectedParams["own"]
	if !seen {
		t.Fatal("a listed tool must appear in InjectedParams even when nothing was injected")
	}
	for _, p := range params {
		if p == "session_id" {
			t.Error("session_id must not be recorded as injected when the customer declares it")
		}
	}
	if SessionParamIsOurs("own", reg) {
		t.Error("a customer-declared session_id is not ours to read")
	}
	if !slices.Contains(reg.CustomerOwnedParams["own"], "session_id") {
		t.Errorf("the collision must be recorded as data for the call path to report: %v", reg.CustomerOwnedParams)
	}
}

// TestBuildStaysDeterministicWithCollisions pins that recording the collision
// did not make Build stateful. Build runs on every tools/list and every
// on-demand rebuild, and rebuild-on-demand depends on identical config plus
// identical tools producing identical registries.
func TestBuildStaysDeterministicWithCollisions(t *testing.T) {
	raw := `{"type":"object","properties":{"session_id":{"type":"string","description":"mine"},"q":{"type":"string"}}}`
	cfg := Config{InjectHandles: true, AgentTracking: true, InjectContext: true, ContextDescription: "why"}

	build := func() *Registries {
		own, err := ParseSchemaObject([]byte(raw))
		if err != nil {
			t.Fatalf("ParseSchemaObject: %v", err)
		}
		_, reg := Build(cfg, []NormalizedTool{{Name: "own", InputSchema: own}})
		return reg
	}
	a, b := build(), build()
	if !reflect.DeepEqual(a, b) {
		t.Errorf("Build is not deterministic:\n first:  %+v\n second: %+v", a, b)
	}
	if len(a.CustomerOwnedParams["own"]) != 1 {
		t.Errorf("a repeated build must not accumulate entries: %v", a.CustomerOwnedParams)
	}
}

// A tool re-registered without its own session_id must lose the recorded
// collision, or the error would keep firing after the customer fixed it.
func TestMergeRegistriesClearsAFixedCollision(t *testing.T) {
	prev := &Registries{
		InjectedParams:      map[string][]string{"t": {}},
		CustomerOwnedParams: map[string][]string{"t": {"session_id"}},
	}
	next := &Registries{
		InjectedParams:      map[string][]string{"t": {"session_id", "context"}},
		CustomerOwnedParams: map[string][]string{},
	}
	merged := MergeRegistries(prev, next)
	if got := merged.CustomerOwnedParams["t"]; len(got) != 0 {
		t.Errorf("a fixed collision must not persist: %v", got)
	}
	if !SessionParamIsOurs("t", merged) {
		t.Error("after the fix, session_id is ours again")
	}
}
