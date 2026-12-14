// Package docsmd holds the small Markdown transforms shared by the two
// documentation-site generators — tools/docsgen (guide pages from the skill
// assets) and fft gen-docs (the CLI reference).
package docsmd

import "strings"

// EscapeAngles escapes a bare '<' (to &lt;) that sits outside fenced and inline
// code, so a placeholder like <id> in prose is not parsed as an HTML tag.
//
// VitePress compiles rendered Markdown as a Vue template, and a stray "<id>" reads
// as an element with no closing tag — a hard build error. Only '<' opens a tag, so
// only '<' is touched: '>' is left alone, both because it opens nothing and because
// escaping it would mangle a blockquote marker. Code is left untouched too — there
// Markdown already escapes the angle brackets, and escaping again would show the
// entities raw.
func EscapeAngles(markdown string) string {
	lines := strings.Split(markdown, "\n")
	inFence := false
	for i, line := range lines {
		if IsFenceDelimiter(line) {
			inFence = !inFence
			continue
		}
		if !inFence {
			lines[i] = escapeLine(line)
		}
	}
	return strings.Join(lines, "\n")
}

// IsFenceDelimiter reports whether a line opens or closes a fenced code block —
// a (possibly indented) run of at least three backticks or tildes. Both this
// package and tools/docsgen walk Markdown line-by-line tracking fence state, and
// must agree on what a fence looks like or one of them will silently process
// text the other treats as code.
func IsFenceDelimiter(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

// escapeLine escapes '<' outside inline code spans on a single line.
//
// A code span opens on a run of one or more backticks and closes on the next
// run of the same length — the CommonMark rule that lets a span delimited by
// two backticks wrap content containing a literal single backtick. Toggling on
// every single backtick would read that opening run as open-then-immediately-
// close, leaving the content in between unprotected.
func escapeLine(line string) string {
	var escaped strings.Builder
	runes := []rune(line)
	inCode := false
	codeDelim := 0
	for i := 0; i < len(runes); {
		if runes[i] == '`' {
			end := backtickRunEnd(runes, i)
			escaped.WriteString(string(runes[i:end]))
			inCode, codeDelim = toggleCodeSpan(inCode, codeDelim, end-i)
			i = end
			continue
		}
		if runes[i] == '<' && !inCode {
			escaped.WriteString("&lt;")
		} else {
			escaped.WriteRune(runes[i])
		}
		i++
	}
	return escaped.String()
}

// toggleCodeSpan applies one run of backticks to the code-span state: outside a
// span any run opens one, inside a span only a run of the opening length closes it.
func toggleCodeSpan(inCode bool, codeDelim, run int) (bool, int) {
	switch {
	case !inCode:
		return true, run
	case run == codeDelim:
		return false, 0
	}
	return inCode, codeDelim
}

// backtickRunEnd returns the index just past the run of backticks starting at
// start.
func backtickRunEnd(runes []rune, start int) int {
	end := start
	for end < len(runes) && runes[end] == '`' {
		end++
	}
	return end
}
