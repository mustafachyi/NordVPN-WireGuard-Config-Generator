package textutil

import (
	"math"
	"strings"
	"testing"
)

func TestParseDecimal(t *testing.T) {
	for input, want := range map[string]int{
		" -0_1 ": -1, "+008": 8, "\u0663_\uff14": 34, "\U0001d7ff": 9,
		strings.Repeat("9", 4300): math.MaxInt,
	} {
		if got, ok := ParseDecimal(input); !ok || got != want {
			t.Errorf("ParseDecimal(%q) = %d, %t", input, got, ok)
		}
	}
	for _, input := range []string{"", "-", "1_", "_2", "1__2", "0x10", "1.0", strings.Repeat("1", 4301)} {
		if _, ok := ParseDecimal(input); ok {
			t.Errorf("accepted %q", input)
		}
	}
}
