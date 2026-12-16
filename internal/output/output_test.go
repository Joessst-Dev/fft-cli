package output_test

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// capturedPrinter is a Printer together with the two buffers it writes to.
type capturedPrinter struct {
	*output.Printer
	out    *bytes.Buffer
	errOut *bytes.Buffer
}

// newPrinter builds a Printer over two buffers — which is what every command's
// streams are under test — and hands back the two it wrote to.
func newPrinter(format output.Format, colour bool) capturedPrinter {
	var out, errOut bytes.Buffer
	return capturedPrinter{Printer: output.New(&out, &errOut, format, colour), out: &out, errOut: &errOut}
}

var sgr = regexp.MustCompile("\x1b\\[[0-9;]*m")

// visible is what a terminal actually draws: the cell without its colour codes.
func visible(cell string) string { return sgr.ReplaceAllString(cell, "") }

var _ = Describe("ParseFormat", func() {
	DescribeTable("accepting the formats a command may render in",
		func(in string, want output.Format) {
			// when
			format, err := output.ParseFormat(in)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(format).To(Equal(want))
		},
		Entry("table", "table", output.Table),
		Entry("json", "json", output.JSON),
		Entry("yaml", "yaml", output.YAML),
		Entry("in the case a hurried user types", "  JSON ", output.JSON),
	)

	It("names the formats that would have worked", func() {
		// when
		_, err := output.ParseFormat("xml")

		// then
		Expect(err).To(MatchError(ContainSubstring("table, json, yaml")))
	})
})

var _ = Describe("Printer", func() {
	rows := output.Rows{
		Headers: []string{"NAME", "STATUS"},
		Rows:    [][]string{{"Berlin", "ONLINE"}},
	}

	Describe("the stdout/stderr contract", func() {
		It("keeps notices off stdout, so a pipe into jq is never contaminated", func() {
			// given
			printer := newPrinter(output.JSON, false)

			// when
			printer.Notef("Total: %d", 2133)
			printer.Warnf("there are more results")
			renderErr := printer.Render(rows, map[string]string{"name": "Berlin"})

			// then
			Expect(renderErr).To(Succeed())
			Expect(printer.errOut.String()).To(ContainSubstring("Total: 2133"))
			Expect(printer.errOut.String()).To(ContainSubstring("there are more results"))
			// Everything on stdout, and only that, parses as the data it claims to be.
			var data map[string]string
			Expect(json.Unmarshal(printer.out.Bytes(), &data)).To(Succeed())
			Expect(data).To(HaveKeyWithValue("name", "Berlin"))
		})

		It("marks a warning as one, and leaves a notice unadorned", func() {
			// given
			printer := newPrinter(output.Table, false)

			// when
			printer.Notef("Now using project %q.", "prod")
			printer.Warnf("no credentials are stored")

			// then
			Expect(printer.errOut.String()).To(Equal("Now using project \"prod\".\nWarning: no credentials are stored\n"))
		})
	})

	Describe("Render", func() {
		It("renders a table for a human", func() {
			// given
			printer := newPrinter(output.Table, false)

			// when
			renderErr := printer.Render(rows, nil)

			// then
			Expect(renderErr).To(Succeed())
			Expect(printer.out.String()).To(Equal("NAME     STATUS\nBerlin   ONLINE\n"))
		})

		It("renders the data, not the table, as JSON", func() {
			// given
			printer := newPrinter(output.JSON, false)

			// when
			renderErr := printer.Render(rows, map[string]int{"version": 41})

			// then
			Expect(renderErr).To(Succeed())
			Expect(printer.out.String()).To(MatchJSON(`{"version":41}`))
		})

		It("renders the data as YAML", func() {
			// given
			printer := newPrinter(output.YAML, false)

			// when
			renderErr := printer.Render(rows, map[string]int{"version": 41})

			// then
			Expect(renderErr).To(Succeed())
			Expect(printer.out.String()).To(Equal("version: 41\n"))
		})
	})

	Describe("RenderRaw", func() {
		// This is the half of the contract that a script depends on: -o json is the
		// API's own JSON, not fft's summary of it.
		raw := []byte(`{"id":"abc","version":9007199254740993,"unmodelled":{"deep":[1,2]}}`)

		It("prints every field the API sent, including the ones fft has no model for", func() {
			// given
			printer := newPrinter(output.JSON, false)

			// when
			renderRawErr := printer.RenderRaw(rows, raw)

			// then
			Expect(renderRawErr).To(Succeed())
			var doc map[string]any
			Expect(json.Unmarshal(printer.out.Bytes(), &doc)).To(Succeed())
			Expect(doc).To(HaveKey("unmodelled"))
		})

		It("does not round a number through float64 on its way to the pipe", func() {
			// given
			printer := newPrinter(output.JSON, false)

			// when
			renderRawErr := printer.RenderRaw(rows, raw)

			// then
			Expect(renderRawErr).To(Succeed())
			// A decode into map[string]any would answer 9007199254740992. The bytes are
			// only re-indented, never re-encoded, so the id survives intact.
			Expect(printer.out.String()).To(ContainSubstring("9007199254740993"))
		})

		It("emits a YAML number as a number, not as a quoted string", func() {
			// given
			printer := newPrinter(output.YAML, false)

			// when
			renderRawErr := printer.RenderRaw(rows, []byte(`{"version":41}`))

			// then
			Expect(renderRawErr).To(Succeed())
			Expect(printer.out.String()).To(Equal("version: 41\n"))
		})

		It("still renders the view model as the table", func() {
			// given
			printer := newPrinter(output.Table, false)

			// when
			renderRawErr := printer.RenderRaw(rows, raw)

			// then
			Expect(renderRawErr).To(Succeed())
			Expect(printer.out.String()).To(ContainSubstring("Berlin"))
			Expect(printer.out.String()).NotTo(ContainSubstring("unmodelled"))
		})
	})

	Describe("Empty", func() {
		It("leaves stdout empty and says so on stderr, so a pipe gets nothing", func() {
			// given
			printer := newPrinter(output.Table, false)

			// when
			emptyErr := printer.Empty("facilities")

			// then
			Expect(emptyErr).To(Succeed())
			Expect(printer.out.String()).To(BeEmpty())
			Expect(printer.errOut.String()).To(Equal("No facilities found.\n"))
		})

		It("emits an empty array under -o json, so `jq length` answers 0", func() {
			// given
			printer := newPrinter(output.JSON, false)

			// when
			emptyErr := printer.Empty("facilities")

			// then
			Expect(emptyErr).To(Succeed())
			Expect(strings.TrimSpace(printer.out.String())).To(Equal("[]"))
			Expect(printer.errOut.String()).To(BeEmpty())
		})
	})

	Describe("the table", func() {
		It("prints nothing at all when there are no rows to print", func() {
			// given
			printer := newPrinter(output.Table, false)

			// when
			renderErr := printer.Render(output.Rows{Headers: []string{"NAME"}}, nil)

			// then
			Expect(renderErr).To(Succeed())
			// A lone header row over an empty result is noise a script has to filter.
			Expect(printer.out.String()).To(BeEmpty())
		})

		It("keeps columns aligned when a cell is coloured", func() {
			// The regression this package exists to prevent. text/tabwriter measures a
			// cell in bytes, counts the ten bytes of a colour escape as ten columns, and
			// shifts every column to the right of it — even with tabwriter.Escape. So the
			// widths here are measured on what a terminal actually draws.

			// given
			printer := newPrinter(output.Table, true)
			style := printer.Style()

			// when
			renderErr := printer.Render(output.Rows{
				Headers: []string{"NAME", "STATUS", "CITY"},
				Rows: [][]string{
					{"a", style.Green("ONLINE"), "Berlin"},
					{"bbbbbbbbbb", "OFFLINE", "Hamburg"},
				},
			}, nil)

			// then
			Expect(renderErr).To(Succeed())
			lines := strings.Split(strings.TrimRight(printer.out.String(), "\n"), "\n")
			Expect(lines).To(HaveLen(3))
			// Every CITY cell starts in the same column once the escapes are stripped.
			at := func(line, cell string) int { return strings.Index(visible(line), cell) }
			Expect(at(lines[0], "CITY")).To(Equal(at(lines[1], "Berlin")))
			Expect(at(lines[1], "Berlin")).To(Equal(at(lines[2], "Hamburg")))
		})

		It("emits no escape codes at all when colour is off", func() {
			// given
			printer := newPrinter(output.Table, false)
			style := printer.Style()

			// when
			renderErr := printer.Render(output.Rows{
				Headers: []string{"STATUS"},
				Rows:    [][]string{{style.Green("ONLINE")}},
			}, nil)

			// then
			Expect(renderErr).To(Succeed())
			// A golden-file spec, and a redirected stdout, both depend on this.
			Expect(printer.out.String()).To(Equal("STATUS\nONLINE\n"))
		})

		DescribeTable("keeps every value on its own row, away from the terminal's controls",
			func(color bool) {
				// given
				printer := newPrinter(output.Table, color)
				style := printer.Style()

				// when
				renderErr := printer.Render(output.Rows{
					Headers: []string{"NAME", "STATUS"},
					Rows: [][]string{
						{"real\nforged\x1b]52;c;cGF5bG9hZA==\a\u202e", style.Green("ON\rLINE")},
					},
				}, nil)

				// then
				Expect(renderErr).To(Succeed())
				lines := strings.Split(strings.TrimRight(printer.out.String(), "\n"), "\n")
				Expect(lines).To(HaveLen(2))
				Expect(visible(lines[1])).To(HavePrefix("real forged]52;c;cGF5bG9hZA==   ONLINE"))
				Expect(printer.out.String()).NotTo(ContainSubstring("\x1b]"))
				Expect(printer.out.String()).NotTo(ContainSubstring("\a"))
				Expect(printer.out.String()).NotTo(ContainSubstring("\u202e"))
				if color {
					Expect(lines[1]).To(ContainSubstring(style.Green("ONLINE")), "the printer's own colour survives")
				} else {
					Expect(printer.out.String()).NotTo(ContainSubstring("\x1b"))
				}
			},
			Entry("in colour", true),
			Entry("without colour", false),
		)

		It("keeps only its own colours in a value, and never lets one bleed past its cell", func() {
			// given
			printer := newPrinter(output.Table, true)
			style := printer.Style()

			// when
			renderErr := printer.Render(output.Rows{
				Headers: []string{"NAME", "CITY"},
				Rows: [][]string{
					{"\x1b[8mhidden", "Berlin"},
					{"\x1b[31mred", style.Green("ONLINE")},
				},
			}, nil)

			// then
			Expect(renderErr).To(Succeed())
			lines := strings.Split(strings.TrimRight(printer.out.String(), "\n"), "\n")
			Expect(lines).To(HaveLen(3))
			Expect(printer.out.String()).NotTo(ContainSubstring("\x1b[8m"), "a value concealed itself")
			Expect(lines[1]).To(HavePrefix("hidden   "))
			Expect(lines[2]).To(HavePrefix("\x1b[31mred\x1b[0m"), "the value's colour runs on into the next cell")
			Expect(lines[2]).To(HaveSuffix(style.Green("ONLINE")))
		})

		It("leaves no trailing whitespace on a line", func() {
			// given
			printer := newPrinter(output.Table, false)

			// when
			renderErr := printer.Render(output.Rows{
				Headers: []string{"NAME", "CITY"},
				Rows:    [][]string{{"a", "Berlin"}},
			}, nil)

			// then
			Expect(renderErr).To(Succeed())
			for _, line := range strings.Split(strings.TrimRight(printer.out.String(), "\n"), "\n") {
				Expect(line).To(Equal(strings.TrimRight(line, " ")))
			}
		})
	})
})

var _ = Describe("Style", func() {
	It("paints nothing when colour is disabled", func() {
		// given
		printer := newPrinter(output.Table, false)

		// when
		style := printer.Style()

		// then
		Expect(style.Green("ONLINE")).To(Equal("ONLINE"))
		Expect(style.Bold("NAME")).To(Equal("NAME"))
		Expect(style.Faint("-")).To(Equal("-"))
	})

	It("paints when colour is enabled, whatever fatih/color's global thinks", func() {
		// given
		// fatih/color decides for itself, package-wide, from os.Stdout. A Printer
		// writing to a buffer must not be at the mercy of that — nor race another
		// spec that flipped it.
		printer := newPrinter(output.Table, true)
		style := printer.Style()

		// when
		painted := style.Green("ONLINE")

		// then
		Expect(painted).NotTo(Equal("ONLINE"))
		Expect(visible(painted)).To(Equal("ONLINE"))
	})

	It("leaves an empty string alone rather than emitting a bare escape pair", func() {
		// given
		printer := newPrinter(output.Table, true)

		// when
		painted := printer.Style().Green("")

		// then
		Expect(painted).To(BeEmpty())
	})
})
