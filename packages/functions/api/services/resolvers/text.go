package resolvers

import (
	"html"
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
)

// stripHTMLPolicy strips all HTML tags from text
var stripHTMLPolicy = bluemonday.StripTagsPolicy()

var (
	// Tags that stand for a line break: they must become one before the tags are stripped,
	// or the lines they separate run into each other.
	lineBreakTagRe = regexp.MustCompile(`(?i)<br\s*/?>`)
	paragraphTagRe = regexp.MustCompile(`(?i)</?p(\s[^>]*)?>`)

	multipleSpacesRe   = regexp.MustCompile(`[^\S\n]+`)    // Multiple spaces/tabs (not newlines)
	multipleNewlinesRe = regexp.MustCompile(`\n{3,}`)      // 3+ newlines → 2 newlines (paragraph)
	leadingSpacesRe    = regexp.MustCompile(`(?m)^[ \t]+`) // Leading spaces on each line
)

// problematicCharsRe matches Unicode characters that cause display issues
// Includes C0 controls, C1 controls (U+0080-009F), zero-width chars, and other invisibles
var problematicCharsRe = regexp.MustCompile(`[\x00-\x08\x0B\x0C\x0E-\x1F\x7F\x{0080}-\x{009F}\x{200B}-\x{200F}\x{2028}-\x{202F}\x{FEFF}\x{FFFC}]`)

// cleanSummary sanitizes HTML content: converts line-break and paragraph tags to newlines, strips
// remaining tags, unescapes entities, normalizes whitespace
func cleanSummary(text string) string {
	text = lineBreakTagRe.ReplaceAllString(text, "\n")
	text = paragraphTagRe.ReplaceAllString(text, "\n")
	// Strip all remaining HTML tags
	text = stripHTMLPolicy.Sanitize(text)
	// Unescape HTML entities (&amp; -> &, etc.)
	text = html.UnescapeString(text)
	// Remove problematic Unicode characters (zero-width spaces, control chars, etc.)
	text = problematicCharsRe.ReplaceAllString(text, "")
	// Normalize typographic characters to ASCII equivalents
	text = strings.ReplaceAll(text, "\u00A0", " ")   // NBSP -> space
	text = strings.ReplaceAll(text, "\u2013", "-")   // en-dash -> hyphen
	text = strings.ReplaceAll(text, "\u2014", "-")   // em-dash -> hyphen
	text = strings.ReplaceAll(text, "\u2026", "...") // ellipsis -> three dots
	text = strings.ReplaceAll(text, "\u2018", "'")   // left single quote
	text = strings.ReplaceAll(text, "\u2019", "'")   // right single quote
	text = strings.ReplaceAll(text, "\u201C", "\"")  // left double quote
	text = strings.ReplaceAll(text, "\u201D", "\"")  // right double quote
	text = strings.ReplaceAll(text, "\u00AB", "\"")  // « -> "
	text = strings.ReplaceAll(text, "\u00BB", "\"")  // » -> "
	// Normalize whitespace: collapse multiple spaces, remove leading spaces per line
	text = multipleSpacesRe.ReplaceAllString(text, " ")
	text = leadingSpacesRe.ReplaceAllString(text, "")
	text = multipleNewlinesRe.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}

// cleanText tidies a one-line value such as a title or a name: invisible characters are removed
// and white space is collapsed. Typographic characters stay, because they are part of the content.
func cleanText(text string) string {
	return strings.Join(strings.Fields(problematicCharsRe.ReplaceAllString(text, "")), " ")
}
