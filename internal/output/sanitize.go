package output

import "strings"

// Sanitize strips the control bytes a terminal would act on rather than draw,
// from a string that came out of a file or the network rather than off a
// keyboard.
//
// A field like a template's description or an entity's name is data, not
// something fft composed, and printing it verbatim hands whoever wrote that
// file the cursor: a bare ESC can start a CSI sequence, a bare CR can overwrite
// the line above it, a BEL can ring the bell. None of that requires the sgr
// colour sequences [width] already strips for measurement — this is the
// broader "never let an untrusted string steer the terminal" rule, applied
// before the string is printed at all. Tab and newline survive: multi-line
// text stays multi-line.
//
// The explicit bidirectional overrides and isolates go too. They move nothing
// on the terminal, but they reorder what it draws after them, so a value can
// display as something it does not say — a name that reads as another, a
// command whose arguments appear in a different order.
func Sanitize(text string) string {
	return strings.Map(func(char rune) rune {
		switch {
		case char == '\t' || char == '\n':
			return char
		case char < 0x20 || char == 0x7f:
			return -1
		case char >= 0x80 && char <= 0x9f:
			return -1
		case IsBidiControl(char):
			return -1
		default:
			return char
		}
	}, text)
}

// IsBidiControl reports whether char is an explicit bidirectional embedding,
// override or isolate (U+202A–U+202E, U+2066–U+2069): a character that changes
// the order in which the text after it is displayed.
func IsBidiControl(char rune) bool {
	return (char >= 0x202a && char <= 0x202e) || (char >= 0x2066 && char <= 0x2069)
}

// SanitizeCell is [Sanitize] for a string going into one cell of a table or one
// entry of a numbered list — anywhere the layout is one record per line.
//
// The tab and newline Sanitize keeps are exactly what such a layout cannot
// survive: a newline in a cell is not multi-line text, it is a row the printer
// never counted and the reader cannot tell from a real one, which is how a
// crafted description forges a table row on a stdout that is supposed to be
// only data. A tab is the column separator itself. Both fold to a space, so the
// value stays inside the cell it was printed in.
func SanitizeCell(text string) string {
	return strings.Map(func(char rune) rune {
		if char == '\t' || char == '\n' {
			return ' '
		}
		return char
	}, Sanitize(text))
}
