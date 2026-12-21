// Package handles implements AgentCat's stateless session/agent handle
// primitives: deterministic derivation, extraction and resolution. Nothing
// here stores state between requests, and nothing here creates a random
// session ID: a call without a usable value publishes without one, and the
// AgentCat backend assigns the session.
package handles

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/segmentio/ksuid"
	"go.agentcat.com/sdk/v2/internal/constants"
	"go.agentcat.com/sdk/v2/internal/logging"
)

// SessionSource records how a session ID was obtained for a call.
type SessionSource string

const (
	// SessionSourceSupplied: the agent sent a usable conversation value as
	// session_id. The session ID is derived from it once identify settles.
	SessionSourceSupplied SessionSource = "supplied"
	// SessionSourceOmitted: no usable value (absent, empty, the start word of
	// the earlier handshake), or a hook-mode hook that returned nothing. The
	// event publishes without a session ID and the backend assigns one.
	SessionSourceOmitted SessionSource = "omitted"
	// SessionSourceHook: derived from the customer's ResolveSessionID callback.
	SessionSourceHook SessionSource = "hook"
	// SessionSourceForeign: the session_id parameter belongs to the customer's
	// tool. AgentCat never injected one there, so nothing in the arguments is
	// ours to read.
	SessionSourceForeign SessionSource = "foreign"
)

// SessionResolution is the outcome of per-call stateless session resolution.
type SessionResolution struct {
	// SessionID is set in hook mode only, when the hook returned a value.
	// A supplied conversation value is derived later (see Key).
	SessionID string
	Source    SessionSource
	// Key is the trimmed conversation value the agent sent, set only when
	// Source is supplied. The session ID is a hash that includes the actor, so
	// it is derived when the event is built, after identify has settled:
	// see DeriveConversationSessionID.
	Key string
	// HookMode reports that ResolveSessionID is configured: no session_id was
	// injected anywhere.
	HookMode bool
}

// Version returns the agentcat_session_version tag value for this call, or ""
// when the tag does not apply. It marks the one-step session logic: supplied
// and omitted calls in prompted mode. A hook-mode call is never versioned,
// even when its hook returned nothing (the TypeScript SDK does the same).
func (r SessionResolution) Version() string {
	if r.HookMode {
		return ""
	}
	if r.Source == SessionSourceSupplied || r.Source == SessionSourceOmitted {
		return constants.AgentcatSessionVersion
	}
	return ""
}

const (
	// epoch2024Ms is 2024-01-01T00:00:00Z in Unix milliseconds, the fixed
	// epoch used for deterministic session ID timestamps.
	epoch2024Ms = 1704067200000
	// maxTimestampOffsetMs caps the deterministic timestamp offset at one year.
	maxTimestampOffsetMs = 365 * 24 * 60 * 60 * 1000
)

var logger = logging.New()

// DeriveSessionID deterministically derives a ses_ KSUID from a
// customer-supplied correlation ID and optional project ID (hook mode).
// Matches the TypeScript SDK byte-for-byte (see golden vectors). It does NOT
// trim — callers trim first.
func DeriveSessionID(customerID, projectID string) string {
	input := customerID
	if projectID != "" {
		input = customerID + ":" + projectID
	}
	return ksuidFromHash(input)
}

// DeriveConversationSessionID deterministically derives a ses_ KSUID from the
// conversation value an agent sent as session_id. The inputs are the value,
// the project, the given ID of the actor that identify resolved for this call
// ("" when none) and the UTC date of the event. The same inputs always yield
// the same ID, across requests, processes and restarts, so a stateless server
// needs no stored state.
//
// Accepted limits: a conversation that crosses UTC midnight becomes two
// sessions, and anonymous callers that send the same value on the same day
// share a session.
func DeriveConversationSessionID(value, projectID, actorID string, at time.Time) string {
	return ksuidFromHash(conversationHashInput(value, projectID, actorID, at))
}

// conversationHashInput renders the hash input as a compact JSON array, with
// the exact bytes of JavaScript's JSON.stringify. A JSON array keeps the parts
// apart: no value can imitate another part.
func conversationHashInput(value, projectID, actorID string, at time.Time) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, part := range []string{"conversation", value, projectID, actorID, at.UTC().Format("2006-01-02")} {
		if i > 0 {
			b.WriteByte(',')
		}
		writeJSString(&b, part)
	}
	b.WriteByte(']')
	return b.String()
}

// writeJSString writes s as a JSON string the way JavaScript's JSON.stringify
// does: it escapes only `"`, `\` and control characters (short forms for
// \b \f \n \r \t, \u00xx otherwise). Non-ASCII, `/`, `<`, `>`, `&`, DEL and
// U+2028/U+2029 stay raw — Go's encoding/json escapes several of these, which
// would change the hash. Invalid UTF-8 becomes U+FFFD, as Go's decoder already
// does for every value that arrived as JSON.
func writeJSString(b *strings.Builder, s string) {
	const hex = "0123456789abcdef"
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				b.WriteString(`\u00`)
				b.WriteByte(hex[r>>4])
				b.WriteByte(hex[r&0xf])
				continue
			}
			b.WriteRune(r) // utf8.RuneError for invalid bytes: U+FFFD
		}
	}
	b.WriteByte('"')
}

func ksuidFromHash(input string) string {
	hash := sha256.Sum256([]byte(input))
	// Fixed epoch plus a hash-derived offset (max 1 year) keeps the timestamp
	// deterministic and inside KSUID's range.
	offsetMs := int64(binary.BigEndian.Uint32(hash[0:4])) % maxTimestampOffsetMs
	id, err := ksuid.FromParts(time.UnixMilli(epoch2024Ms+offsetMs), hash[4:20])
	if err != nil {
		// Unreachable (the payload is always 16 bytes). No random fallback:
		// the event publishes without a session ID instead.
		return ""
	}
	return fmt.Sprintf("%s_%s", constants.PrefixSession, id.String())
}

// ExtractHandle returns args[name] when it is a string whose trimmed value
// is non-empty. The returned value is VERBATIM (untrimmed). It is shared with
// agent_id, which the agent invents and this SDK never validates.
func ExtractHandle(args map[string]any, name string) (string, bool) {
	v, ok := args[name].(string)
	if !ok || strings.TrimSpace(v) == "" {
		return "", false
	}
	return v, true
}

// ExtractConversationValue reads the conversation value off the session_id
// argument. A string is trimmed; a finite number counts too, in the decimal
// form JavaScript's String() gives it (agents send Unix timestamps). Absent,
// empty, any other type, and the start word of the earlier two-step handshake
// (any case) all report ok=false.
func ExtractConversationValue(args map[string]any) (string, bool) {
	var value string
	switch v := args[constants.ParamSessionID].(type) {
	case string:
		value = strings.TrimSpace(v)
	case json.Number:
		f, err := strconv.ParseFloat(string(v), 64)
		if err != nil {
			return "", false
		}
		value = jsNumberString(f)
	case float64:
		value = jsNumberString(v)
	case float32:
		value = jsNumberString(float64(v))
	case int:
		value = strconv.FormatInt(int64(v), 10)
	case int8:
		value = strconv.FormatInt(int64(v), 10)
	case int16:
		value = strconv.FormatInt(int64(v), 10)
	case int32:
		value = strconv.FormatInt(int64(v), 10)
	case int64:
		value = strconv.FormatInt(v, 10)
	case uint:
		value = strconv.FormatUint(uint64(v), 10)
	case uint8:
		value = strconv.FormatUint(uint64(v), 10)
	case uint16:
		value = strconv.FormatUint(uint64(v), 10)
	case uint32:
		value = strconv.FormatUint(uint64(v), 10)
	case uint64:
		value = strconv.FormatUint(v, 10)
	}
	if value == "" || strings.EqualFold(value, constants.SessionStartSentinel) {
		return "", false
	}
	return value, true
}

// jsNumberString formats a float64 like JavaScript's Number.prototype.toString:
// the shortest round-trip digits, plain notation for exponents in [-7, 21),
// exponent notation ("1e+21", "1e-7") outside it, and "0" for -0. NaN and the
// infinities return "", which the caller treats as absent.
func jsNumberString(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return ""
	}
	if f == 0 {
		return "0"
	}
	sign := ""
	if f < 0 {
		sign = "-"
		f = -f
	}
	// Shortest digits and exponent: "d.ddde±XX".
	e := strconv.FormatFloat(f, 'e', -1, 64)
	mant, expStr, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	exp, _ := strconv.Atoi(expStr)
	k := len(digits)
	n := exp + 1 // position of the decimal point relative to the digits
	switch {
	case k <= n && n <= 21:
		return sign + digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		return sign + digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		return sign + "0." + strings.Repeat("0", -n) + digits
	}
	expSign := "+"
	if n-1 < 0 {
		expSign = "-"
	}
	m := digits[:1]
	if k > 1 {
		m += "." + digits[1:]
	}
	return sign + m + "e" + expSign + strconv.Itoa(abs(n-1))
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// ResolveSessionHandle statelessly resolves the session for one call.
//
// hook is non-nil in hook mode (the adapter closes over its ResolveSessionID
// callback); in hook mode the supplied args are ignored entirely.
//
// sessionParamIsOurs reports whether the session_id argument on this call is
// AgentCat's to read — false when the customer's own tool declares that
// parameter. Callers derive it with inject.SessionParamIsOurs; it is a
// positional argument rather than a struct field because the safe answer is
// true, and a struct's zero value would quietly make every call foreign.
//
// A supplied value is returned as Key, not as SessionID: the ID is a hash
// that includes the identified actor and the event date, so the event
// builder derives it after identify has run.
func ResolveSessionHandle(args map[string]any, hook func() (string, error), projectID string, sessionParamIsOurs bool) SessionResolution {
	// Hook mode is checked first, before ownership. A hook-mode server injects
	// session_id into nothing, so sessionParamIsOurs is false for every tool;
	// testing ownership first would turn every hook-mode call foreign.
	if hook != nil {
		id, err := safeHook(hook)
		trimmed := strings.TrimSpace(id)
		if err == nil && trimmed != "" {
			return SessionResolution{SessionID: DeriveSessionID(trimmed, projectID), Source: SessionSourceHook, HookMode: true}
		}
		if err != nil {
			logger.Warnf("ResolveSessionID hook failed; publishing the event without a session ID: %v", err)
		}
		return SessionResolution{Source: SessionSourceOmitted, HookMode: true}
	}
	if !sessionParamIsOurs {
		// The tool declares its own session_id. Nothing in the arguments is
		// ours to read, and the customer's value is not ours to adopt.
		return SessionResolution{Source: SessionSourceForeign}
	}
	if value, ok := ExtractConversationValue(args); ok {
		// Any value is a conversation value: it is hashed, never adopted, so
		// no shape is required of it.
		return SessionResolution{Source: SessionSourceSupplied, Key: value}
	}
	// Absent, empty, or the start word of the earlier handshake. The event
	// publishes without a session ID and the backend assigns one.
	return SessionResolution{Source: SessionSourceOmitted}
}

func safeHook(hook func() (string, error)) (id string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("ResolveSessionID hook panicked: %v", r)
		}
	}()
	return hook()
}

// maxTagBytes matches validation.MaxTagValueLength: the SDK tag channel
// bypasses customer tag validation, so it clamps to the same budget itself.
const maxTagBytes = 200

// ClampAgentID prepares a supplied agent_id for the SDK tag channel, which
// bypasses customer tag validation: CR/LF become spaces and the value is
// truncated to 200 bytes. The un-clamped value still appears in the recorded
// raw request.
func ClampAgentID(v string) string { return clampTagValue(v) }

// ClampSessionKey prepares the conversation value for the
// agentcat_session_key tag with the same clamp as the agent tag. The value is
// the one the agent sent, before hashing; the raw request still records it
// in full.
func ClampSessionKey(v string) string { return clampTagValue(v) }

// clampTagValue turns CR/LF into spaces and truncates to 200 bytes.
// Truncation always lands on a rune boundary — a tag carrying half a UTF-8
// sequence is not valid UTF-8 and would not survive JSON encoding intact.
func clampTagValue(v string) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	if len(v) <= maxTagBytes {
		return v
	}
	v = v[:maxTagBytes]
	// A cut mid-sequence leaves an incomplete rune at the tail; DecodeLastRune
	// reports that as (RuneError, 1), which a genuine U+FFFD (3 bytes) never
	// matches. Drop bytes until the tail decodes.
	for len(v) > 0 {
		if r, size := utf8.DecodeLastRuneInString(v); r == utf8.RuneError && size <= 1 {
			v = v[:len(v)-1]
			continue
		}
		break
	}
	return v
}
