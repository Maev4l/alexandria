package domain

import "testing"

func TestNewBookCode(t *testing.T) {
	tests := []struct {
		name, in string
		want     BookCode
	}{
		{"isbn-13", "9782207304662", BookCode{Isbn13: "9782207304662", Isbn10: "2207304663"}},
		{"isbn-10", "2207304663", BookCode{Isbn13: "9782207304662", Isbn10: "2207304663"}},
		{"979 has no isbn-10", "9791026823384", BookCode{Isbn13: "9791026823384"}},
		{"X check digit", "080442957X", BookCode{Isbn13: "9780804429573", Isbn10: "080442957X"}},
		{"lowercase x", "080442957x", BookCode{Isbn13: "9780804429573", Isbn10: "080442957X"}},
		{"X from an isbn-13", "9780804429573", BookCode{Isbn13: "9780804429573", Isbn10: "080442957X"}},
		// The request validation ignores hyphens, so they can reach the lookup.
		{"hyphens in an isbn-10", "2-20730466-3", BookCode{Isbn13: "9782207304662", Isbn10: "2207304663"}},
		// Nine digits (an SBN) pass that validation too: a leading zero makes the ISBN-10.
		{"sbn", "0-8044-2957-X", BookCode{Isbn13: "9780804429573", Isbn10: "080442957X"}},
		{"nine digits", "80442957-X", BookCode{Isbn13: "9780804429573", Isbn10: "080442957X"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NewBookCode(tt.in); got != tt.want {
				t.Errorf("NewBookCode(%q) = %+v, want %+v", tt.in, got, tt.want)
			}
		})
	}
}
