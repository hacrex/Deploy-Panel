package id

import (
	"testing"
	"time"
)

func TestNewFormat(t *testing.T) {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		v := New()
		if len(v) != 26 {
			t.Fatalf("len(%q) = %d, want 26", v, len(v))
		}
		for _, r := range v {
			if !containsRune(alphabet, r) {
				t.Fatalf("%q contains %q, not a Crockford base32 digit", v, r)
			}
		}
		if seen[v] {
			t.Fatalf("duplicate id %q", v)
		}
		seen[v] = true
	}
}

func TestNewSortsAcrossMilliseconds(t *testing.T) {
	// ULIDs sort by their embedded millisecond timestamp, not by call order
	// within the same millisecond.
	first := New()
	time.Sleep(2 * time.Millisecond)
	second := New()
	if first >= second {
		t.Errorf("id order = %q then %q, want increasing", first, second)
	}
}

func containsRune(s string, r rune) bool {
	for _, c := range s {
		if c == r {
			return true
		}
	}
	return false
}
