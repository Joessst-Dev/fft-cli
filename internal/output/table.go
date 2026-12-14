package output

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// gap is the number of spaces between two columns.
const gap = 3

// Rows is a rendered table: a header and its rows, already stringified.
//
// A cell may carry colour, because [width] measures what a terminal will
// actually show rather than how many bytes it took to say it.
type Rows struct {
	Headers []string
	Rows    [][]string
}

// sgr matches an ANSI colour sequence: the bytes a terminal consumes and does
// not draw.
var sgr = regexp.MustCompile("\x1b\\[[0-9;]*m")

// width is how many columns a cell occupies on screen.
//
// text/tabwriter cannot do this. It measures cells in runes and counts the ten
// bytes of a colour escape as ten columns, so one coloured cell shifts every
// column to its right — and tabwriter.Escape does not help: the escaped text is
// still counted. Colour and tabwriter are simply incompatible, which is why this
// package pads its own columns.
//
// A double-width rune (CJK, an emoji) still counts as one. No field the API
// returns is plausibly in that alphabet, and guessing wrong there costs a
// misaligned column, not a wrong answer.
func width(cell string) int {
	return utf8.RuneCountInString(sgr.ReplaceAllString(cell, ""))
}

// table writes the header and rows, each column padded to its widest cell. The
// last column is never padded: trailing whitespace is invisible, survives a copy
// and paste, and shows up in a diff.
func (p *Printer) table(rows Rows) error {
	// A lone header row over an empty result is noise a script has to filter out.
	// stdout stays genuinely empty; [Printer.Empty] says so on stderr instead.
	if len(rows.Rows) == 0 {
		return nil
	}

	style := p.Style()

	lines := make([][]string, 0, len(rows.Rows))
	if len(rows.Headers) > 0 {
		header := make([]string, len(rows.Headers))
		for i, heading := range rows.Headers {
			header[i] = style.Bold(p.safeCell(heading))
		}
		lines = append(lines, header)
	}
	for _, row := range rows.Rows {
		safe := make([]string, len(row))
		for i, cell := range row {
			safe[i] = p.safeCell(cell)
		}
		lines = append(lines, safe)
	}

	widths := columnWidths(lines)

	var rendered strings.Builder
	for _, line := range lines {
		writeLine(&rendered, line, widths)
	}

	if _, err := fmt.Fprint(p.out, rendered.String()); err != nil {
		return fmt.Errorf("render the table: %w", err)
	}
	return nil
}

// writeLine writes one row of the table, every column but the last padded to its
// width.
func writeLine(rendered *strings.Builder, line []string, widths []int) {
	for i, cell := range line {
		if i == len(line)-1 {
			rendered.WriteString(cell)
			break
		}
		rendered.WriteString(cell)
		rendered.WriteString(strings.Repeat(" ", widths[i]-width(cell)+gap))
	}
	rendered.WriteByte('\n')
}

// safeCell keeps a cell on its own row and away from the terminal's controls,
// whatever the value it came from — most cells are the API's data, and a
// newline in one forges a row on a stdout that is supposed to be only data.
//
// With colour on, the SGR sequences a row builder painted with [Style] must
// survive, so those are kept and everything between them is sanitized. Only the
// sequences a Style emits are kept: a value cannot conceal itself, blink or paint
// a background. It can still say one of fft's own colours, and so a cell that
// leaves a colour on ends in a reset, lest it bleed into the cells after it. With
// colour off no cell has a reason to hold one, and none survives.
func (p *Printer) safeCell(cell string) string {
	if !p.color {
		return SanitizeCell(cell)
	}
	var safe strings.Builder
	last := 0
	open := false
	for _, loc := range sgr.FindAllStringIndex(cell, -1) {
		safe.WriteString(SanitizeCell(cell[last:loc[0]]))
		if seq := cell[loc[0]:loc[1]]; styleSGR[seq] {
			safe.WriteString(seq)
			open = seq != sgrReset
		}
		last = loc[1]
	}
	safe.WriteString(SanitizeCell(cell[last:]))
	if open {
		safe.WriteString(sgrReset)
	}
	return safe.String()
}

// sgrReset turns every attribute off.
const sgrReset = "\x1b[0m"

// styleSGR is every SGR sequence a [Style] emits, taken from Style itself so that
// a colour added there is kept here too.
var styleSGR = func() map[string]bool {
	style := Style{enabled: true}
	seqs := map[string]bool{sgrReset: true}
	for _, paint := range []func(string) string{style.Bold, style.Faint, style.Green, style.Yellow, style.Red} {
		for _, seq := range sgr.FindAllString(paint("x"), -1) {
			seqs[seq] = true
		}
	}
	return seqs
}()

// columnWidths measures each column across every line. A ragged row — one with
// fewer cells than the header — widens only the columns it actually has, rather
// than panicking on the ones it does not.
func columnWidths(lines [][]string) []int {
	var widths []int

	for _, line := range lines {
		widths = widenColumns(widths, line)
	}
	return widths
}

func widenColumns(widths []int, line []string) []int {
	for i, cell := range line {
		if i >= len(widths) {
			widths = append(widths, 0)
		}
		widths[i] = max(widths[i], width(cell))
	}
	return widths
}
