package output

import "github.com/fatih/color"

// Style paints text for a terminal.
//
// A disabled Style returns its argument unchanged, so one call site produces a
// coloured table in a terminal and a byte-for-byte plain one under test — which
// is what makes a golden-file spec possible at all.
//
// Every colour is built with its own *color.Color and forced on explicitly.
// fatih/color otherwise consults a package-level NoColor global that it
// initialises from os.Stdout: a value that is wrong for a Printer writing
// somewhere else, and a data race between two specs running in parallel.
type Style struct{ enabled bool }

// Enabled reports whether this Style paints anything.
//
// It exists for the one caller that has to pass the decision on rather than apply
// it: fft tells a component whether to colour its own output, and the component is
// a different process rendering to the same terminal.
func (s Style) Enabled() bool { return s.enabled }

// Bold is for table headers.
func (s Style) Bold(text string) string { return s.paint(text, color.Bold) }

// Faint is for values a reader should skim past — an absent field, a hint.
func (s Style) Faint(text string) string { return s.paint(text, color.Faint) }

// Green, Yellow and Red carry meaning, not decoration: healthy, degraded,
// stopped. Choosing which is the caller's job, because what counts as healthy is
// the domain's business and not this package's.
func (s Style) Green(text string) string  { return s.paint(text, color.FgGreen) }
func (s Style) Yellow(text string) string { return s.paint(text, color.FgYellow) }
func (s Style) Red(text string) string    { return s.paint(text, color.FgRed) }

func (s Style) paint(text string, attrs ...color.Attribute) string {
	if !s.enabled || text == "" {
		return text
	}

	painter := color.New(attrs...)
	painter.EnableColor()
	return painter.Sprint(text)
}
