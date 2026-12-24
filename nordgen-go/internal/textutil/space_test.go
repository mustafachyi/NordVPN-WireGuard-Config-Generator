package textutil

import "testing"

func TestTrimSpace(t *testing.T) {
	for input, want := range map[string]string{
		"":                             "",
		"\t\x1c\u2003a\x1db\x1e\x1f\n": "a\x1db",
		"\x1bvalue\x7f":                "\x1bvalue\x7f",
		"\x1c\x1d\x1e\x1f":             "",
	} {
		if got := TrimSpace(input); got != want {
			t.Errorf("TrimSpace(%q) = %q, want %q", input, got, want)
		}
	}
}
