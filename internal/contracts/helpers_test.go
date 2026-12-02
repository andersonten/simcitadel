package contracts

import (
	"testing"
)

// decodeTestJSON decodes a JSON document the way the validators read a body.
func decodeTestJSON(t *testing.T, s string) any {
	t.Helper()
	v, err := decodeJSON([]byte(s))
	if err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return v
}
