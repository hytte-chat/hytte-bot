package main

import (
	"strings"
	"testing"
)

func TestRoll(t *testing.T) {
	for _, spec := range []string{"", "d20", "2d6", "20d4"} {
		out, err := roll(spec)
		if err != nil || !strings.HasPrefix(out, "🎲 ") {
			t.Fatalf("roll(%q) = %q, %v", spec, out, err)
		}
	}
	for _, spec := range []string{"x", "0d6", "21d6", "2d1", "2d", "-1d6"} {
		if _, err := roll(spec); err == nil {
			t.Fatalf("roll(%q) accepted", spec)
		}
	}
}
