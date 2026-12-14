package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// keptRuns is how many finished runs the panel remembers. Enough to scroll back
// over a session's recent work, and a bound on what a long session holds.
const keptRuns = 100

// keptOutputBytes is how much output the session holds across its finished runs.
// The runner already bounds each run; this bounds the hundred of them, newest
// first, so that a session spent paging through large lists does not grow
// without limit. An older run's output beyond it is dropped, and its response
// says so.
const keptOutputBytes = 64 << 20

// runEntry is one invocation as the panel shows it.
type runEntry struct {
	id      RunID
	display shellCommand
	state   RunState
	queued  time.Time
	started time.Time
	result  Result

	// asking is set while the run waits for the user to answer its question.
	asking bool

	// dropped is set once the run's output has been let go to stay within
	// keptOutputBytes.
	dropped bool
}

// runList is every run of the session, oldest first.
type runList struct {
	entries []*runEntry
	byID    map[RunID]*runEntry
}

func newRunList() *runList {
	return &runList{byID: make(map[RunID]*runEntry)}
}

func (l *runList) add(id RunID, display shellCommand, at time.Time) {
	entry := &runEntry{id: id, display: display, state: RunQueued, queued: at}
	l.entries = append(l.entries, entry)
	l.byID[id] = entry
	l.trim()
}

func (l *runList) update(event RunEvent) {
	entry, ok := l.byID[event.ID]
	if !ok {
		return
	}
	entry.state = event.State
	switch event.State {
	case RunQueued:
		entry.queued = event.At
	case RunRunning:
		if event.Chunk != nil {
			// Output while it runs: it started when it said so first, and how long it
			// has been going is not reset by having something to say.
			return
		}
		if event.Question != nil {
			// Asked while it runs: it started when it said so first.
			entry.asking = true
			return
		}
		entry.started = event.At
	case RunDone:
		entry.asking = false
		entry.result = event.Result
		l.shed(keptOutputBytes)
	}
}

// shed drops the output of the oldest finished runs until what is left fits in
// budget.
func (l *runList) shed(budget int) {
	kept := 0
	for i := len(l.entries) - 1; i >= 0; i-- {
		entry := l.entries[i]
		size := len(entry.result.Stdout) + len(entry.result.Stderr)
		if size == 0 {
			continue
		}
		if kept+size <= budget {
			kept += size
			continue
		}
		entry.result.Stdout, entry.result.Stderr = nil, nil
		entry.dropped = true
	}
}

// trim forgets the oldest finished runs beyond keptRuns. A run still in flight is
// never forgotten: it is the one a user may want to cancel.
func (l *runList) trim() {
	excess := len(l.entries) - keptRuns
	if excess <= 0 {
		return
	}
	kept := l.entries[:0]
	for _, entry := range l.entries {
		if excess > 0 && entry.state == RunDone {
			delete(l.byID, entry.id)
			excess--
			continue
		}
		kept = append(kept, entry)
	}
	l.entries = kept
}

func (l *runList) inFlight() int {
	count := 0
	for _, entry := range l.entries {
		if entry.state != RunDone {
			count++
		}
	}
	return count
}

// runsPanel is the drawer listing the session's runs, newest first.
type runsPanel struct {
	s      *session
	cursor int
	keys   runsKeys
}

type runsKeys struct {
	up     key.Binding
	down   key.Binding
	open   key.Binding
	cancel key.Binding
	close  key.Binding
}

func newRunsPanel(shared *session) *runsPanel {
	return &runsPanel{
		s: shared,
		keys: runsKeys{
			up:     key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "select")),
			down:   key.NewBinding(key.WithKeys("down", "j")),
			open:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open response")),
			cancel: key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "cancel run")),
			close:  key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "close")),
		},
	}
}

// newestFirst is the order the panel lists runs in: what just happened is what
// the user opened the panel to see.
func (p *runsPanel) newestFirst() []*runEntry {
	runs := slices.Clone(p.s.runs.entries)
	slices.Reverse(runs)
	return runs
}

func (p *runsPanel) selected() *runEntry {
	entry, _ := pick(p.newestFirst(), &p.cursor)
	return entry
}

// panelAction is what a key on the panel asks of the UI around it.
type panelAction int

const (
	panelStay panelAction = iota
	panelClose
	// panelOpen asks for the selected run's response.
	panelOpen
)

// update handles a key, and says what the UI should do next.
func (p *runsPanel) update(keyMessage tea.KeyPressMsg) panelAction {
	switch {
	case key.Matches(keyMessage, p.keys.up):
		p.cursor--
	case key.Matches(keyMessage, p.keys.down):
		p.cursor++
	case key.Matches(keyMessage, p.keys.open):
		if entry := p.selected(); entry != nil {
			return panelOpen
		}
	case key.Matches(keyMessage, p.keys.cancel):
		if entry := p.selected(); entry != nil && entry.state != RunDone {
			p.s.runner.Cancel(entry.id)
		}
	case key.Matches(keyMessage, p.keys.close):
		return panelClose
	}
	p.selected()
	return panelStay
}

func (p *runsPanel) bindings() []key.Binding {
	return []key.Binding{p.keys.up, p.keys.open, p.keys.cancel, p.keys.close}
}

func (p *runsPanel) legend() legendSection {
	keys := p.keys
	return legendSection{
		title:   "In the running commands panel (i)",
		compact: true,
		entries: []legendEntry{
			{of: keys.up, desc: "select"},
			{of: keys.open, desc: "open its response"},
			{of: keys.cancel, desc: "cancel it"},
			{of: keys.close, keys: "esc/i", desc: "close"},
		},
	}
}

func (p *runsPanel) equivalent() shellCommand {
	if entry := p.selected(); entry != nil {
		return entry.display
	}
	return shellCommand{}
}

func (p *runsPanel) view(theme styles, spin string, width, height int) string {
	runs := p.newestFirst()
	title := fmt.Sprintf("Commands — %d running", p.s.runs.inFlight())
	lines := []string{theme.title.Render(title)}
	if len(runs) == 0 {
		lines = append(lines, theme.dim.Render("Nothing has run yet."))
	}

	// The panel's border and padding take four columns and two rows.
	inner := width - 4
	rows := max(height-3, 1)
	p.selected()
	first := max(0, p.cursor-rows+1)
	for i := first; i < len(runs) && i < first+rows; i++ {
		lines = append(lines, p.row(theme, runs[i], spin, i == p.cursor, inner))
	}
	return theme.panel.Render(strings.Join(lines, "\n"))
}

func (p *runsPanel) row(theme styles, entry *runEntry, spin string, selected bool, width int) string {
	now := p.s.now()
	var state string
	switch {
	case entry.state == RunQueued:
		state = theme.dim.Render("queued " + elapsed(now.Sub(entry.queued)))
	case entry.state == RunRunning && entry.asking:
		state = theme.warnText.Render("waiting for your answer")
	case entry.state == RunRunning:
		state = spin + " running " + elapsed(now.Sub(entry.started))
	case entry.state == RunDone:
		took := elapsed(entry.result.Duration)
		if entry.result.ExitCode == exitcode.OK {
			state = theme.okText.Render("ok") + " " + took
		} else {
			state = theme.errorText.Render(fmt.Sprintf("exit %d %s", entry.result.ExitCode,
				exitcode.Meaning(entry.result.ExitCode))) + " " + took
		}
	}

	marker := "  "
	if selected {
		marker = "> "
	}
	line := fmt.Sprintf("%s#%-3d %s  %s", marker, entry.id, output.SanitizeCell(entry.display.String()), state)
	if selected {
		line = theme.selected.Render(line)
	}
	return clip(line, width)
}

// elapsed renders a duration as briefly as its size allows.
func elapsed(duration time.Duration) string {
	switch {
	case duration < time.Millisecond:
		return "<1ms"
	case duration < time.Second:
		return duration.Round(time.Millisecond).String()
	case duration < time.Minute:
		return duration.Round(100 * time.Millisecond).String()
	default:
		return duration.Round(time.Second).String()
	}
}
