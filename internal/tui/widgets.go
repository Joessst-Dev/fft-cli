package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// tableRows lays cells out in aligned columns under the header in cells[0],
// marking the row at cursor (an index into the rows after the header) as selected.
// The last column is never padded, so its width does not matter.
func tableRows(theme styles, cells [][]string, cursor, width int) []string {
	widths := columnWidths(cells)

	lines := make([]string, 0, len(cells))
	for i, row := range cells {
		line := joinCells(row, widths)
		switch {
		case i == 0:
			line = theme.dim.Render("  " + line)
		case i-1 == cursor:
			line = theme.selected.Render("> " + line)
		default:
			line = "  " + line
		}
		lines = append(lines, clip(line, width))
	}
	return lines
}

// columnWidths is the widest cell of each column, in terminal cells, as many
// columns as the header in cells[0] has.
func columnWidths(cells [][]string) []int {
	widths := make([]int, len(cells[0]))
	for _, row := range cells {
		for i, cell := range row {
			widths[i] = max(widths[i], ansi.StringWidth(cell))
		}
	}
	return widths
}

// joinCells is row with each cell but the last padded to its column's width, and
// two spaces between columns.
func joinCells(row []string, widths []int) string {
	var builder strings.Builder
	for j, cell := range row {
		builder.WriteString(cell)
		if j < len(row)-1 {
			builder.WriteString(strings.Repeat(" ", widths[j]-ansi.StringWidth(cell)+2))
		}
	}
	return builder.String()
}

// window is at most room of lines, starting scroll lines in, and where it starts.
// That is less than scroll when the lines have grown fewer or the terminal taller
// since, so that the window never ends in empty rows a scroll back would fill.
func window(lines []string, scroll, room int) (shown []string, first int) {
	first = min(scroll, max(len(lines)-room, 0))
	return lines[first:min(first+room, len(lines))], first
}

// pick is the item at *cursor, after moving the cursor back onto items if they
// have shrunk under it. It is false, and leaves the cursor alone, when there are
// no items.
func pick[T any](items []T, cursor *int) (T, bool) {
	if len(items) == 0 {
		var zero T
		return zero, false
	}
	*cursor = min(max(*cursor, 0), len(items)-1)
	return items[*cursor], true
}

// clip cuts text to width terminal cells. A width of zero or less means the width is
// not known yet, and text is left alone.
func clip(text string, width int) string {
	if width <= 0 {
		return text
	}
	return ansi.Truncate(text, width, "…")
}

// wrap breaks text to width cells, and leaves it alone while the width is unknown.
func wrap(text string, width int) string {
	if width <= 0 {
		return text
	}
	return ansi.Wrap(text, width, "")
}

// trimPaste is message with the line breaks a paste ends in cut off, and any other
// message as it is.
func trimPaste(message tea.Msg) tea.Msg {
	if paste, isPaste := message.(tea.PasteMsg); isPaste {
		paste.Content = strings.TrimRight(paste.Content, "\r\n")
		return paste
	}
	return message
}
