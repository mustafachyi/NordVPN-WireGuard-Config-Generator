package textutil

import (
	"math"
	"strings"
	"unicode"
)

func ParseDecimal(value string) (int, bool) {
	value = strings.TrimSpace(value)
	negative := strings.HasPrefix(value, "-")
	if negative || strings.HasPrefix(value, "+") {
		value = value[1:]
	}

	n, digits := 0, 0
	afterDigit := false
	for _, r := range value {
		if r == '_' && afterDigit {
			afterDigit = false
			continue
		}
		if !unicode.IsDigit(r) || digits == 4300 {
			return 0, false
		}
		digit := int(r - '0')
		if r > '9' {
			first := r
			for unicode.IsDigit(first - 1) {
				first--
			}
			digit = int(r-first) % 10
		}
		digits++
		afterDigit = true
		if n > (math.MaxInt-digit)/10 {
			n = math.MaxInt
		} else {
			n = n*10 + digit
		}
	}
	if negative {
		n = -n
	}
	return n, afterDigit
}
