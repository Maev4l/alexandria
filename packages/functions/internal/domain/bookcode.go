package domain

import (
	"strconv"
	"strings"
)

// BookCode holds both forms of an ISBN. Isbn10 is empty when there is none (979).
type BookCode struct{ Isbn13, Isbn10 string }

// NewBookCode derives both forms from a code that already passed validation, in
// either form. The check digits are computed here because the conversions of the
// ISBN library used for validation return wrong values.
func NewBookCode(code string) BookCode {
	// Validation ignores hyphens and accepts a lowercase x, while the sources
	// expect neither.
	digits := strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r == 'X':
			return r
		case r == 'x':
			return 'X'
		}
		return -1
	}, code)

	// Nine digits are an SBN, which is an ISBN-10 without its leading zero.
	if len(digits) == 9 {
		digits = "0" + digits
	}

	switch {
	case len(digits) == 10:
		body := "978" + digits[:9]
		return BookCode{Isbn13: body + isbn13CheckDigit(body), Isbn10: digits}
	case len(digits) == 13 && strings.HasPrefix(digits, "978"):
		body := digits[3:12]
		return BookCode{Isbn13: digits, Isbn10: body + isbn10CheckDigit(body)}
	default:
		return BookCode{Isbn13: digits}
	}
}

// isbn13CheckDigit takes the first 12 digits: weights alternate between 1 and 3,
// and the check digit completes the sum to a multiple of 10.
func isbn13CheckDigit(body string) string {
	sum := 0
	for i, r := range body {
		weight := 1
		if i%2 == 1 {
			weight = 3
		}
		sum += int(r-'0') * weight
	}
	return strconv.Itoa((10 - sum%10) % 10)
}

// isbn10CheckDigit takes the first 9 digits: weights go from 10 down to 2, and
// the check digit (X standing for 10) completes the sum to a multiple of 11.
func isbn10CheckDigit(body string) string {
	sum := 0
	for i, r := range body {
		sum += int(r-'0') * (10 - i)
	}
	return string("0123456789X"[(11-sum%11)%11])
}
