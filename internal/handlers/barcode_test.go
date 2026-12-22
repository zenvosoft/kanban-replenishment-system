package handlers

import (
	"strings"
	"testing"
)

func TestCode39(t *testing.T) {
	for r, p := range code39Bars {
		if len(p) != 9 || strings.Count(p, "1") != 3 {
			t.Errorf("%q must have nine elements, three of them wide: %s", r, p)
		}
	}
	svg, err := code39("K12-03")
	if err != nil {
		t.Fatal(err)
	}
	// Eight characters with five bars each; 15 modules and a gap per character
	// (no gap after the last), and 20 modules of quiet zone.
	if n := strings.Count(string(svg), "<rect"); n != 40 {
		t.Errorf("%d bars, want 40", n)
	}
	if want := `viewBox="0 0 147 40"`; !strings.Contains(string(svg), want) {
		t.Errorf("missing %s in %.80s", want, svg)
	}
	if _, err := code39("ä"); err == nil {
		t.Error("a character outside the set must be refused")
	}
}
