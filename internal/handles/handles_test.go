package handles

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var errAny = errors.New("hook failed")

// Golden vectors pinned against the TypeScript SDK (src/tests/handles.test.ts).
// These MUST match across every AgentCat SDK.
func TestDeriveSessionIDGoldenVectors(t *testing.T) {
	cases := []struct{ id, project, want string }{
		{"customer-abc", "proj_1", "ses_2cOHEO0LYGADMzRvWTXXVbbgxgm"},
		{"customer-abc", "", "ses_2cZY3tvyI25O2AmL2CGVo2B1IIj"},
		{" x ", "p", "ses_2c3yR5mYKQdLaXsJNgZH6erbfQK"},
		{"x", "p", "ses_2bw285VY9apdgUgTPXKFnT6P4G0"},
		// Carried over from the retired v1 session derivation (identical
		// algorithm), pinned against the TypeScript SDK's
		// deriveSessionIdFromMCPSession. Together these also pin that a
		// different ID under the same project, and the same ID with and
		// without a project, derive to different sessions.
		{"mcp-session-abc-123", "proj_test123", "ses_2bnWqnQqYsZ7lqMDFWpkqB9Ebay"},
		{"mcp-session-abc-123", "", "ses_2awGVYhEGzrfGtJmPAo5Jc28EV7"},
		{"some-other-session", "proj_test123", "ses_2bcgkVQlG56y9St4NcfT7DarkO4"},
		{"user-session-12345", "proj_abc123xyz", "ses_2aTphr3eCURA3wWq3LqL1JIsNm2"},
	}
	for _, c := range cases {
		if got := DeriveSessionID(c.id, c.project); got != c.want {
			t.Errorf("DeriveSessionID(%q, %q) = %q, want %q", c.id, c.project, got, c.want)
		}
	}
	// Derivation does NOT trim (callers trim); " x " and "x" differ above.
	if DeriveSessionID("a", "p") != DeriveSessionID("a", "p") {
		t.Error("derivation must be stable")
	}
}

func TestExtractHandle(t *testing.T) {
	cases := []struct {
		args map[string]any
		want string
		ok   bool
	}{
		{map[string]any{"session_id": "fix-login-bug"}, "fix-login-bug", true},
		{map[string]any{"session_id": "  weird value  "}, "  weird value  ", true}, // verbatim, trim only gates emptiness
		{map[string]any{"session_id": "   "}, "", false},
		{map[string]any{"session_id": 42}, "", false},
		{map[string]any{}, "", false},
		{nil, "", false},
	}
	for _, c := range cases {
		got, ok := ExtractHandle(c.args, "session_id")
		if got != c.want || ok != c.ok {
			t.Errorf("ExtractHandle(%v) = (%q, %v), want (%q, %v)", c.args, got, ok, c.want, c.ok)
		}
	}
}

// Appendix B of the cross-SDK 2.3 brief, produced by the TypeScript SDK. Every
// AgentCat SDK must reproduce these byte for byte.
func TestDeriveConversationSessionIDVectors(t *testing.T) {
	lastMs := time.Date(2026, 12, 21, 23, 59, 59, 999_000_000, time.UTC)
	nextDay := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, value, project, actor string
		at                          time.Time
		wantInput, want             string
	}{
		{"1", "fix-login-bug", "proj_abc", "user-1", lastMs,
			`["conversation","fix-login-bug","proj_abc","user-1","2026-12-21"]`, "ses_2c4WrzCvn46X8P0oaqtxlQzqn5b"},
		{"2 no actor", "fix-login-bug", "proj_abc", "", lastMs,
			`["conversation","fix-login-bug","proj_abc","","2026-12-21"]`, "ses_2bukOKpFdv94B4gdzXGEsl6mWBL"},
		{"3 no project, no actor", "fix-login-bug", "", "", lastMs,
			`["conversation","fix-login-bug","","","2026-12-21"]`, "ses_2bTpVmIFpy1xoPHmjaKvUicFz9r"},
		{"4 next UTC day", "fix-login-bug", "proj_abc", "user-1", nextDay,
			`["conversation","fix-login-bug","proj_abc","user-1","2026-12-22"]`, "ses_2bgM3puT2VJNeg5e65Dca6l0l6z"},
		{"5 timestamp value", "1766361600", "proj_abc", "user-1", lastMs,
			`["conversation","1766361600","proj_abc","user-1","2026-12-21"]`, "ses_2ausTvp11ZY1BWxzrbUWSKDW5BC"},
		{"6 escapes and non-ASCII", "café \"quoted\" \\ back\ttab", "proj_abc", "用户", lastMs,
			`["conversation","café \"quoted\" \\ back\ttab","proj_abc","用户","2026-12-21"]`, "ses_2aWjT7FG4f96zyKq2CkavPGxaW5"},
		{"7 emoji, slash and HTML characters", "emoji-😀-slug", "proj_abc", "a/b<c>&d", lastMs,
			`["conversation","emoji-😀-slug","proj_abc","a/b<c>&d","2026-12-21"]`, "ses_2cHZgLgHCOteN2Ix0DiV5VX5Hb0"},
		// Beyond Appendix B, also produced by the TypeScript SDK: JSON.stringify
		// leaves U+2028/U+2029 and DEL raw (Go's encoding/json escapes the
		// first two), and uses the short forms \b and \f.
		{"line and paragraph separators", "line sep x", "proj_abc", "user-1", lastMs,
			"[\"conversation\",\"line sep x\",\"proj_abc\",\"user-1\",\"2026-12-21\"]", "ses_2bb2SrNQMrQ4Q2jQyuzEHEXgJRp"},
		{"control characters", "ctl\b\f\r\n\u0001\u001f\u007f", "proj_abc", "user-1", lastMs,
			"[\"conversation\",\"ctl\\b\\f\\r\\n\\u0001\\u001f\u007f\",\"proj_abc\",\"user-1\",\"2026-12-21\"]", "ses_2cAqLlbwdMr7jsLAxi7gDJB5Hwp"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := conversationHashInput(c.value, c.project, c.actor, c.at); got != c.wantInput {
				t.Errorf("hash input:\n got:  %s\n want: %s", got, c.wantInput)
			}
			if got := DeriveConversationSessionID(c.value, c.project, c.actor, c.at); got != c.want {
				t.Errorf("DeriveConversationSessionID = %q, want %q", got, c.want)
			}
		})
	}
}

// The date is the UTC date of the event, whatever the time zone of the value.
func TestDeriveConversationSessionIDUsesTheUTCDate(t *testing.T) {
	utc := time.Date(2026, 12, 21, 23, 59, 59, 999_000_000, time.UTC)
	tokyo := utc.In(time.FixedZone("JST", 9*60*60)) // already 2026-12-22 locally
	if a, b := DeriveConversationSessionID("v", "p", "u", utc), DeriveConversationSessionID("v", "p", "u", tokyo); a != b {
		t.Errorf("same instant in two zones derived %q and %q", a, b)
	}
}

// Hook mode does not change in 2.3.
func TestDeriveSessionIDHookVector(t *testing.T) {
	if got := DeriveSessionID("customer-session-42", "proj_abc"); got != "ses_2c919YHjbR7vTermr7VDVlJRtAM" {
		t.Errorf("DeriveSessionID = %q", got)
	}
}

func TestExtractConversationValue(t *testing.T) {
	for _, c := range []struct {
		name  string
		value any
		want  string
		ok    bool
	}{
		{"slug", "fix-login-bug", "fix-login-bug", true},
		{"trimmed", "  fix-login-bug \n", "fix-login-bug", true},
		{"short values count", "ab", "ab", true},
		{"empty", "", "", false},
		{"blank", " \t ", "", false},
		{"start", "start", "", false},
		{"START", "START", "", false},
		{"padded Start", "  Start ", "", false},
		{"start inside a longer value counts", "start-over", "start-over", true},
		// Numbers count, in the decimal form JavaScript's String() gives them.
		{"float64 timestamp", float64(1766361600), "1766361600", true},
		{"int", 1766361600, "1766361600", true},
		{"int64", int64(-42), "-42", true},
		{"uint", uint(7), "7", true},
		{"json.Number", json.Number("1766361600"), "1766361600", true},
		{"json.Number with a fraction", json.Number("1.50"), "1.5", true},
		{"fraction", 1.5, "1.5", true},
		{"large", 1e21, "1e+21", true},
		{"large integer", 123456789012345680000.0, "123456789012345680000", true},
		{"small", 1e-7, "1e-7", true},
		{"small but plain", -0.000001, "-0.000001", true},
		{"rounding", func() float64 { a, b := 0.1, 0.2; return a + b }(), "0.30000000000000004", true}, // runtime sum: a constant sum is exact
		{"negative zero", math.Copysign(0, -1), "0", true},
		{"float32", float32(0.5), "0.5", true},
		{"NaN", math.NaN(), "", false},
		{"Inf", math.Inf(1), "", false},
		{"json.Number overflow", json.Number("1e400"), "", false},
		{"bool", true, "", false},
		{"object", map[string]any{"a": 1}, "", false},
		{"array", []any{"x"}, "", false},
		{"nil", nil, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := ExtractConversationValue(map[string]any{"session_id": c.value})
			if got != c.want || ok != c.ok {
				t.Errorf("ExtractConversationValue(%#v) = (%q, %v), want (%q, %v)", c.value, got, ok, c.want, c.ok)
			}
		})
	}
	if _, ok := ExtractConversationValue(nil); ok {
		t.Error("nil arguments carry no value")
	}
	if _, ok := ExtractConversationValue(map[string]any{}); ok {
		t.Error("absent session_id carries no value")
	}
}

func TestResolveSessionHandleDecisionTable(t *testing.T) {
	hookOK := func() (string, error) { return " x ", nil }

	for _, c := range []struct {
		name       string
		args       map[string]any
		hook       func() (string, error)
		ours       bool
		wantID     string
		wantKey    string
		wantSource SessionSource
	}{
		{"absent, ours: omitted", map[string]any{}, nil, true, "", "", SessionSourceOmitted},
		{"empty, ours: omitted", map[string]any{"session_id": "  "}, nil, true, "", "", SessionSourceOmitted},
		{"wrong type, ours: omitted", map[string]any{"session_id": true}, nil, true, "", "", SessionSourceOmitted},
		// The start word of the earlier handshake counts as absent: a client
		// with a cached schema can still send it.
		{"start, ours: omitted", map[string]any{"session_id": "start"}, nil, true, "", "", SessionSourceOmitted},
		{"padded START, ours: omitted", map[string]any{"session_id": " START "}, nil, true, "", "", SessionSourceOmitted},
		// Any other value is a conversation value. The ID is derived later,
		// once identify has settled, so the resolution carries only the key.
		{"slug, ours: supplied", map[string]any{"session_id": "fix-login-bug"}, nil, true, "", "fix-login-bug", SessionSourceSupplied},
		{"padded slug, ours: trimmed key", map[string]any{"session_id": " fix-login-bug "}, nil, true, "", "fix-login-bug", SessionSourceSupplied},
		{"old ses_ value, ours: supplied", map[string]any{"session_id": "ses_2c4WrzCvn46X8P0oaqtxlQzqn5b"}, nil, true, "", "ses_2c4WrzCvn46X8P0oaqtxlQzqn5b", SessionSourceSupplied},
		{"number, ours: supplied", map[string]any{"session_id": float64(1766361600)}, nil, true, "", "1766361600", SessionSourceSupplied},
		// The argument is only ours to read when we injected the parameter.
		{"start, not ours: foreign", map[string]any{"session_id": "start"}, nil, false, "", "", SessionSourceForeign},
		{"value, not ours: foreign", map[string]any{"session_id": "customer-value"}, nil, false, "", "", SessionSourceForeign},
		{"absent, not ours: foreign", map[string]any{}, nil, false, "", "", SessionSourceForeign},
		// Hook mode is checked before ownership on purpose: a hook-mode server
		// injects session_id into nothing, so ownership is false for EVERY
		// tool. Reversing the order would turn every hook-mode call foreign.
		{"hook beats foreign", map[string]any{"session_id": "customer-value"}, hookOK, false, "ses_2bw285VY9apdgUgTPXKFnT6P4G0", "", SessionSourceHook},
		{"hook ignores the argument", map[string]any{"session_id": "fix-login-bug"}, hookOK, true, "ses_2bw285VY9apdgUgTPXKFnT6P4G0", "", SessionSourceHook},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ResolveSessionHandle(c.args, c.hook, "p", c.ours)
			if got.Source != c.wantSource {
				t.Errorf("source = %q, want %q", got.Source, c.wantSource)
			}
			if got.SessionID != c.wantID {
				t.Errorf("session = %q, want %q", got.SessionID, c.wantID)
			}
			if got.Key != c.wantKey {
				t.Errorf("key = %q, want %q", got.Key, c.wantKey)
			}
			if want := c.hook != nil; got.HookMode != want {
				t.Errorf("HookMode = %v, want %v", got.HookMode, want)
			}
		})
	}
}

func TestResolveSessionHandleHookFallbacks(t *testing.T) {
	// Hook empty/error/panic → no session ID and source omitted. The SDK never
	// creates a random session ID: the AgentCat backend assigns the session.
	for _, h := range []func() (string, error){
		func() (string, error) { return "", nil },
		func() (string, error) { return "  ", nil },
		func() (string, error) { return "", errAny },
		func() (string, error) { panic("boom") },
	} {
		r := ResolveSessionHandle(nil, h, "p", true)
		if r.SessionID != "" || r.Source != SessionSourceOmitted || r.Key != "" {
			t.Errorf("hook fallback: got %+v", r)
		}
		if !r.HookMode {
			t.Error("a hook-mode fallback is still hook mode")
		}
	}
}

// agentcat_session_version marks the one-step session logic: supplied and
// omitted calls in prompted mode only. The TypeScript SDK leaves it off a
// hook-mode call whose hook returned nothing.
func TestSessionVersion(t *testing.T) {
	for _, c := range []struct {
		res  SessionResolution
		want string
	}{
		{SessionResolution{Source: SessionSourceSupplied, Key: "k"}, "2"},
		{SessionResolution{Source: SessionSourceOmitted}, "2"},
		{SessionResolution{Source: SessionSourceOmitted, HookMode: true}, ""},
		{SessionResolution{Source: SessionSourceHook, SessionID: "ses_x", HookMode: true}, ""},
		{SessionResolution{Source: SessionSourceForeign}, ""},
	} {
		if got := c.res.Version(); got != c.want {
			t.Errorf("%+v.Version() = %q, want %q", c.res, got, c.want)
		}
	}
}

func TestClampSessionKey(t *testing.T) {
	if got := ClampSessionKey("a\r\nb\nc"); got != "a  b c" {
		t.Errorf("newline clamp: %q", got)
	}
	if got := ClampSessionKey(strings.Repeat("x", 250)); len(got) != 200 {
		t.Errorf("length clamp: %d", len(got))
	}
}

func TestClampAgentID(t *testing.T) {
	if got := ClampAgentID("a\r\nb\nc"); got != "a  b c" {
		t.Errorf("newline clamp: %q", got)
	}
	long := strings.Repeat("x", 250)
	if got := ClampAgentID(long); len(got) != 200 {
		t.Errorf("length clamp: %d", len(got))
	}
}

func TestClampAgentIDNeverSplitsARune(t *testing.T) {
	// 100 three-byte runes = 300 bytes; the 200-byte cut lands mid-rune at
	// byte 200 (66 whole runes = 198 bytes, then 2 bytes of the 67th).
	long := strings.Repeat("→", 100)
	got := ClampAgentID(long)

	if !utf8.ValidString(got) {
		t.Errorf("ClampAgentID produced invalid UTF-8: %q", got)
	}
	if len(got) > 200 {
		t.Errorf("ClampAgentID returned %d bytes, want at most 200", len(got))
	}
	if got != strings.Repeat("→", 66) {
		t.Errorf("ClampAgentID = %q, want the first 66 whole runes", got)
	}
	if strings.HasSuffix(long, got) == false && !strings.HasPrefix(long, got) {
		t.Errorf("ClampAgentID must return a prefix of its input, got %q", got)
	}
}

func TestClampAgentIDKeepsExactlyFittingValues(t *testing.T) {
	exact := strings.Repeat("a", 200)
	if got := ClampAgentID(exact); got != exact {
		t.Errorf("a 200-byte value must survive intact, got %d bytes", len(got))
	}
}

// TestClampAgentIDKeepsAReplacementCharacterAtTheCut pins that the trim loop
// distinguishes a genuine U+FFFD from the tail of a split sequence. Both
// decode to RuneError; only the split one has size 1.
//
// The value must be LONGER than the budget or the early exit returns before
// the loop ever runs — the case is only meaningful when the cut actually
// happens, and it has to land exactly on the far side of a whole U+FFFD.
func TestClampAgentIDKeepsAReplacementCharacterAtTheCut(t *testing.T) {
	// 197 ASCII + U+FFFD (3 bytes) = exactly 200, then more to force the cut.
	input := strings.Repeat("a", 197) + "�" + strings.Repeat("b", 50)
	if len(input) <= maxTagBytes {
		t.Fatalf("fixture must exceed the budget to reach the trim loop, got %d bytes", len(input))
	}

	want := strings.Repeat("a", 197) + "�"
	got := ClampAgentID(input)
	if got != want {
		t.Errorf("ClampAgentID = %q (%d bytes), want the whole trailing U+FFFD kept (%d bytes)",
			got, len(got), len(want))
	}
	if !utf8.ValidString(got) {
		t.Errorf("ClampAgentID produced invalid UTF-8: %q", got)
	}
}
