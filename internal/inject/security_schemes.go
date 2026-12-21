package inject

import (
	"bytes"
	"encoding/json"
)

// SharedSecuritySchemes returns the `_meta.securitySchemes` array that every
// listed tool declares, when all of them declare the same one. Each element of
// perTool is one tool's `_meta.securitySchemes` value, or nil when the tool
// declares none.
//
// The arrays are compared as serialized JSON. A server where one tool
// declares none, where a value is not an array, or where two tools differ has
// no single answer, so nothing is returned; neither is anything for a server
// with no tools. The result is a fresh decoded copy ([]any), never one of the
// inputs, so a caller may attach it to a listed tool without sharing state
// with a registered one.
func SharedSecuritySchemes(perTool []any) []any {
	var shared []byte
	for _, schemes := range perTool {
		if schemes == nil {
			return nil
		}
		raw, err := json.Marshal(schemes)
		if err != nil {
			return nil
		}
		canonical := canonicalJSON(raw)
		if len(canonical) == 0 || canonical[0] != '[' {
			return nil
		}
		if shared != nil && !bytes.Equal(shared, canonical) {
			return nil
		}
		shared = canonical
	}
	if shared == nil {
		return nil
	}
	var out []any
	if err := json.Unmarshal(shared, &out); err != nil || out == nil {
		return nil
	}
	return out
}
