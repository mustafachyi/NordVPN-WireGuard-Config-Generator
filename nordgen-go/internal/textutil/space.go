package textutil

import (
	"strings"
	"unicode"
)

func TrimSpace(value string) string {
	return strings.TrimFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || r >= '\x1c' && r <= '\x1f'
	})
}
