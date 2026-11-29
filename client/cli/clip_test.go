package cli

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// --watch cuts long data at a character, never inside one.
func TestWatchCutsLongDataAtACharacter(t *testing.T) {
	cut := clip(strings.Repeat("😀", 150))
	if !utf8.ValidString(cut) || cut != strings.Repeat("😀", 50)+"…" {
		t.Fatalf("cut to %q", cut)
	}
}
