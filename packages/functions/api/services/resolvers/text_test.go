package resolvers

import "testing"

func TestCleanSummary(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"line breaks", "a<br>b<BR/>c<br />d", "a\nb\nc\nd"},
		{"paragraphs", "<p>One.</p><p>Two.</p>", "One.\n\nTwo."},
		{"tags and entities", "<b>L&#39;ami</b> &amp; moi", "L'ami & moi"},
		{"other tags starting with p", "<pre>x</pre>", "x"},
		{"invisible characters", "a\u200Bb\u0088c", "abc"},
		{"spaces", "a \t  b\n\n\n\nc", "a b\n\nc"},
		{"typography", "« L’été » – fin…", "\" L'été \" - fin..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanSummary(tt.in); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCleanText(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"invisible characters and spaces", "\u0088Une \u0089enquête \u00A0de Hole ", "Une enquête de Hole"},
		// Titles and names are content: their typography is left as the source wrote it.
		{"typographic characters", "L’été", "L’été"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanText(tt.in); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
