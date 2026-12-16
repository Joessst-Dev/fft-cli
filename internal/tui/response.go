package tui

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/Joessst-Dev/fft-cli/internal/atomicfile"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// responseTab is one view of a response.
type responseTab int

const (
	tabJSON responseTab = iota
	tabTable
	tabStderr
)

func (t responseTab) String() string {
	switch t {
	case tabTable:
		return "Table"
	case tabStderr:
		return "Stderr"
	default:
		return "JSON"
	}
}

type responseKeys struct {
	nextTab key.Binding
	prevTab key.Binding
	scroll  key.Binding
	rerun   key.Binding
	save    key.Binding
	cancel  key.Binding
	back    key.Binding
}

func newResponseKeys() responseKeys {
	return responseKeys{
		nextTab: key.NewBinding(key.WithKeys("right"), key.WithHelp("←/→", "view")),
		prevTab: key.NewBinding(key.WithKeys("left")),
		scroll:  key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓/h/l", "scroll")),
		rerun:   key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "send again")),
		save:    key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "save body")),
		cancel:  key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "cancel")),
		back:    key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "request")),
	}
}

// responseScreen shows one run's outcome: how it ended, what it printed, and what
// it said on stderr.
type responseScreen struct {
	s    *session
	st   styles
	cat  Catalog
	nav  navigator
	keys responseKeys

	// id is the run on display, 0 before there is one.
	id  RunID
	tab responseTab
	vp  viewport.Model

	// shown is what the viewport holds, so that it is filled only when that changes
	// rather than on every frame.
	shown viewKey

	dialog  dialog
	notice  string
	failure *failure

	// cancelled is set once c was pressed on the run on display. What the cancel
	// did is only known when the run ends.
	cancelled bool
}

// viewKey is what decides the viewport's contents.
type viewKey struct {
	id      RunID
	tab     responseTab
	state   RunState
	dropped bool
	width   int
}

func newResponseScreen(shared *session, theme styles, cat Catalog, nav navigator) *responseScreen {
	view := viewport.New()
	view.KeyMap.Left = key.NewBinding(key.WithKeys("h"))
	view.KeyMap.Right = key.NewBinding(key.WithKeys("l"))
	return &responseScreen{s: shared, st: theme, cat: cat, nav: nav, keys: newResponseKeys(), vp: view}
}

// show puts run id on display.
func (p *responseScreen) show(id RunID) {
	p.id = id
	p.tab = tabJSON
	p.dialog, p.notice, p.failure = nil, "", nil
	p.cancelled = false
	p.shown = viewKey{}
	p.vp.GotoTop()
}

func (p *responseScreen) entry() *runEntry {
	if p.id == 0 {
		return nil
	}
	return p.s.runs.byID[p.id]
}

func (p *responseScreen) request() *sentRequest { return p.s.requests[p.id] }

func (p *responseScreen) focused() bool { return p.dialog != nil }

// tabs are the views this response has. A table is there only for a curated
// command that prints one.
func (p *responseScreen) tabs() []responseTab {
	if sent := p.request(); sent != nil && sent.op.Command.Table && p.cat != nil {
		return []responseTab{tabJSON, tabTable, tabStderr}
	}
	return []responseTab{tabJSON, tabStderr}
}

// current is the view on display: the one chosen, or the JSON when the table
// chosen has gone with the run's request.
func (p *responseScreen) current() responseTab {
	if slices.Contains(p.tabs(), p.tab) {
		return p.tab
	}
	return tabJSON
}

// observe takes a run event, and says what a cancel did once the run it was
// pressed on has ended.
func (p *responseScreen) observe(event RunEvent) {
	if event.ID != p.id || event.State != RunDone || !p.cancelled {
		return
	}
	p.cancelled = false
	p.say(cancelOutcome(event.Result))
}

func (p *responseScreen) moveTab(by int) {
	tabs := p.tabs()
	i := slices.Index(tabs, p.current())
	p.tab = tabs[(i+by+len(tabs))%len(tabs)]
	p.vp.GotoTop()
}

func (p *responseScreen) update(message tea.Msg) tea.Cmd {
	if p.dialog != nil {
		return updateDialog(&p.dialog, message)
	}
	keyMsg, isKey := message.(tea.KeyPressMsg)
	entry := p.entry()
	if !isKey || entry == nil {
		return nil
	}

	switch {
	case key.Matches(keyMsg, p.keys.nextTab):
		p.moveTab(1)
	case key.Matches(keyMsg, p.keys.prevTab):
		p.moveTab(-1)
	case key.Matches(keyMsg, p.keys.cancel):
		if entry.state != RunDone {
			p.s.runner.Cancel(entry.id)
			p.cancelled = true
			p.say("Cancelling…")
		}
	case key.Matches(keyMsg, p.keys.rerun):
		return p.rerun(entry)
	case key.Matches(keyMsg, p.keys.save):
		p.askSavePath(entry)
	case key.Matches(keyMsg, p.keys.back):
		return p.nav.openRequestScreen()
	default:
		var cmd tea.Cmd
		p.vp, cmd = p.vp.Update(keyMsg)
		return cmd
	}
	return nil
}

func (p *responseScreen) say(notice string) {
	p.notice, p.failure = notice, nil
}

func (p *responseScreen) fail(what string, err error) {
	p.notice = ""
	p.failure = &failure{what: what, result: errorResult(err)}
}

// rerun sends the request again, to the project it went to the first time, and
// asks again first if it is a write.
func (p *responseScreen) rerun(entry *runEntry) tea.Cmd {
	sent := p.request()
	switch {
	case sent == nil:
		p.say("Only a request sent from the Request screen can be sent again from here.")
		return nil
	case entry.state != RunDone:
		p.say("It is still running.")
		return nil
	}

	again := &sentRequest{op: sent.op, inv: sent.inv, project: sent.project, from: sent.from}
	again.inv.Stdin = bytes.Clone(sent.inv.Stdin)
	// The project the run acted on, when fft's own resolution chose it: the active
	// project may have moved since.
	if entry.result.Project != "" {
		again.project = entry.result.Project
	}
	again.inv.Project = again.project
	act := action{inv: again.inv, display: p.s.displayFor(again.inv.Args, again.project)}

	send := func() tea.Cmd { return p.s.sendRequest(p.nav, act, again) }
	if !asksFirst(sent.op) {
		return send()
	}
	project := again.project
	if project == "" {
		project = "the active project"
	}
	p.dialog = armed(&confirmDialog{
		question: fmt.Sprintf("Send %s to %s again?", cmp.Or(sent.op.Summary, sent.op.ID), project),
		notes:    p.s.lackingNotes(sent.op, again.project),
		detail:   writeDetail(sent.op, false),
		command:  act.display,
		onYes:    send,
		preview:  previewOf(again.inv.Stdin, again.from),
	}, p.s.now, true)
	return nil
}

// previewOf is newBodyPreview, nil for a request without a body.
func previewOf(body []byte, from string) *bodyPreview {
	if body == nil {
		return nil
	}
	return newBodyPreview(body, from)
}

// askSavePath asks where to save the response body.
func (p *responseScreen) askSavePath(entry *runEntry) {
	switch {
	case entry.state != RunDone:
		p.say("It is still running.")
		return
	case entry.dropped:
		p.say("This response is no longer held in memory: send the request again to save it.")
		return
	case len(entry.result.Stdout) == 0:
		p.say("There is no response body to save.")
		return
	case entry.result.StdoutTruncated:
		// A cut-off document saved to a file is one that looks complete to whoever
		// opens it next.
		p.say("The response was too large to keep whole, so it cannot be saved from here. " +
			"Run the command in a shell and redirect its output instead.")
		return
	}

	ext := ".json"
	if !json.Valid(entry.result.Stdout) {
		ext = ".out"
	}
	body := entry.result.Stdout
	p.dialog = newInputDialog(p.st, "Save the response body to:",
		"Written with mode 0600. A relative path is relative to where fft was started.",
		fmt.Sprintf("response-%d%s", entry.id, ext),
		func(path string) tea.Cmd { return p.checkSave(path, body) })
}

// checkSave writes body to path, asking first if that replaces a file.
func (p *responseScreen) checkSave(path string, body []byte) tea.Cmd {
	target, err := savePath(path)
	if err != nil {
		p.fail("saving the response", err)
		return nil
	}
	if !target.exists {
		p.save(target.path, body)
		return nil
	}
	p.dialog = armed(&confirmDialog{
		question: "Replace " + target.path + "?",
		detail:   "The file exists. Its contents will be lost.",
		onYes: func() tea.Cmd {
			p.save(target.path, body)
			return nil
		},
	}, p.s.now, true)
	return nil
}

func (p *responseScreen) save(target string, body []byte) {
	// atomicfile renames a new 0600 file over the target: a symlink put there is
	// replaced, never followed, and a failed write leaves the old file whole.
	if err := atomicfile.Write(target, body); err != nil {
		p.fail("saving the response", err)
		return
	}
	p.say(fmt.Sprintf("Saved %d bytes to %s.", len(body), target))
}

// saveTarget is the file [savePath] resolved a response to be saved in.
type saveTarget struct {
	// path is absolute.
	path string
	// exists reports a plain file already there, which saving would replace.
	exists bool
}

// savePath resolves where a response is saved, and whether a file is already
// there. It refuses anything but a plain file in an existing directory: saving
// never creates directories, and never writes through a link, into a device or
// over a directory.
func savePath(path string) (saveTarget, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return saveTarget{}, errors.New("no file named")
	}
	if rest, ok := strings.CutPrefix(path, "~"+string(filepath.Separator)); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return saveTarget{}, fmt.Errorf("find your home directory: %w", err)
		}
		path = filepath.Join(home, rest)
	}
	target, err := filepath.Abs(path)
	if err != nil {
		return saveTarget{}, fmt.Errorf("resolve %s: %w", path, err)
	}

	dir, err := os.Stat(filepath.Dir(target))
	switch {
	case err != nil:
		return saveTarget{}, fmt.Errorf("%s: the directory must already exist: %w", target, err)
	case !dir.IsDir():
		return saveTarget{}, fmt.Errorf("%s is not a directory", filepath.Dir(target))
	}

	info, err := os.Lstat(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return saveTarget{path: target}, nil
	case err != nil:
		return saveTarget{}, fmt.Errorf("check %s: %w", target, err)
	case !info.Mode().IsRegular():
		return saveTarget{}, fmt.Errorf("%s is not a plain file (%s): choose another name", target, info.Mode().Type())
	default:
		return saveTarget{path: target, exists: true}, nil
	}
}

func (p *responseScreen) bindings() []key.Binding {
	keys := p.keys
	entry := p.entry()
	switch {
	case p.dialog != nil:
		return p.dialog.bindings()
	case entry == nil:
		return nil
	case entry.state != RunDone:
		return []key.Binding{keys.cancel, keys.back}
	}
	bindings := []key.Binding{keys.nextTab, keys.scroll}
	if p.request() != nil {
		bindings = append(bindings, keys.rerun)
	}
	return append(bindings, keys.save, keys.back)
}

func (p *responseScreen) legend() []legendSection {
	keys := p.keys
	return []legendSection{{entries: []legendEntry{
		{of: keys.nextTab, desc: "switch between JSON, Table and Stderr"},
		{of: keys.scroll, keys: "↑/↓, j/k", desc: "scroll"},
		{keys: "h/l", desc: "scroll sideways"},
		{keys: "pgup/pgdn, b/f", desc: "scroll a page (space scrolls a page down too)"},
		{keys: "u/d", desc: "scroll half a page (so do ctrl+u/ctrl+d)"},
		{of: keys.rerun, desc: "send the same request again"},
		{of: keys.save, desc: "save the response body to a file"},
		{of: keys.cancel, desc: "cancel the request while it runs"},
		{of: keys.back, desc: "back to Request"},
	}}}
}

func (p *responseScreen) equivalent() shellCommand {
	switch entry := p.entry(); {
	case p.dialog != nil:
		return p.dialog.equivalent()
	case entry == nil:
		return shellCommand{}
	default:
		return entry.display
	}
}

func (p *responseScreen) view(width, height int) string {
	theme := p.st
	entry := p.entry()
	switch {
	case entry == nil && p.id != 0:
		return theme.title.Render("Response") + "\n\nThat run is no longer kept: the session remembers its newest runs only."
	case entry == nil:
		return theme.title.Render("Response") + "\n\nNothing has been sent yet. Send a request from the Request screen (3)."
	}
	lines := []string{p.header(entry), theme.dim.Render(clip("$ "+output.SanitizeCell(entry.display.String()), width))}
	if p.dialog != nil {
		return strings.Join(append(lines, "", p.dialog.view(theme, width, height-len(lines)-1)), "\n")
	}
	if entry.state != RunDone {
		if entry.asking {
			lines = append(lines, "", theme.warnText.Render("It is waiting for your answer to its question."))
		}
		lines = append(lines, "", "Press c to cancel it.")
		if p.notice != "" {
			lines = append(lines, wrap(theme.okText.Render(output.SanitizeCell(p.notice)), width))
		}
		return strings.Join(lines, "\n")
	}

	lines = append(lines, p.tabBar())
	for _, note := range p.caveats(entry) {
		lines = append(lines, wrap(theme.warnText.Render(note), width))
	}
	if p.notice != "" {
		lines = append(lines, wrap(theme.okText.Render(output.SanitizeCell(p.notice)), width))
	}
	if p.failure != nil {
		lines = append(lines, p.failure.view(theme, width))
	}

	p.fill(entry, width, max(height-len(lines)-1, 1))
	return strings.Join(append(lines, "", p.vp.View()), "\n")
}

// cancelOutcome says what a cancel turned out to do: a command that finished its
// work before the cancel reached it reports how it ended, and a write among those
// has landed.
func cancelOutcome(result Result) string {
	if result.ExitCode == exitcode.Interrupted {
		return "Cancelled. A write that had already reached the tenant may still have landed."
	}
	return "It finished before the cancel reached it: this is how it ended."
}

func (p *responseScreen) header(entry *runEntry) string {
	theme := p.st
	now := p.s.now()
	switch entry.state {
	case RunQueued:
		return theme.dim.Render("queued " + elapsed(now.Sub(entry.queued)))
	case RunRunning:
		return "running " + elapsed(now.Sub(entry.started))
	}

	result := entry.result
	outcome := fmt.Sprintf("exit %d (%s)", result.ExitCode, exitcode.Meaning(result.ExitCode))
	if result.ExitCode == exitcode.OK {
		outcome = theme.okText.Render(outcome)
	} else {
		outcome = theme.errorText.Render(outcome)
	}
	parts := []string{outcome}
	if result.Status != 0 {
		parts = append(parts, fmt.Sprintf("HTTP %d", result.Status))
	} else {
		parts = append(parts, "no HTTP response")
	}
	parts = append(parts, elapsed(result.Duration))
	if result.Project != "" {
		parts = append(parts, output.SanitizeCell(result.Project))
	}
	return strings.Join(parts, " · ")
}

func (p *responseScreen) tabBar() string {
	var parts []string
	for _, t := range p.tabs() {
		if t == p.current() {
			parts = append(parts, p.st.activeTab.Render("["+t.String()+"]"))
		} else {
			parts = append(parts, p.st.tab.Render(" "+t.String()+" "))
		}
	}
	return strings.Join(parts, "")
}

// caveats are what the user must know before trusting what the tabs show.
func (p *responseScreen) caveats(entry *runEntry) []string {
	var notes []string
	switch {
	case entry.dropped:
		notes = append(notes, fmt.Sprintf("This response is no longer held in memory: the session keeps the newest %d MiB of output.",
			keptOutputBytes>>20))
	case entry.result.StdoutTruncated:
		notes = append(notes, fmt.Sprintf("Only the first %s of the response is shown: the rest was too large to keep.",
			byteSize(len(entry.result.Stdout))))
	}
	if entry.result.StderrTruncated {
		notes = append(notes, "Stderr was too long to keep whole; only its beginning is shown.")
	}
	return notes
}

func byteSize(size int) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(size)/(1<<10))
	default:
		return fmt.Sprintf("%d bytes", size)
	}
}

// fill puts the current tab's contents in the viewport, when they have changed.
func (p *responseScreen) fill(entry *runEntry, width, height int) {
	p.vp.SetWidth(width)
	p.vp.SetHeight(height)

	tab := p.current()
	shown := viewKey{id: entry.id, tab: tab, state: entry.state, dropped: entry.dropped, width: width}
	if shown == p.shown {
		return
	}
	p.shown = shown

	// A table is as wide as its widest row, and wrapping it would break its
	// columns; everything else wraps.
	p.vp.SoftWrap = tab != tabTable
	p.vp.SetContent(p.contents(entry))
}

func (p *responseScreen) contents(entry *runEntry) string {
	result := entry.result
	switch p.current() {
	case tabStderr:
		if len(result.Stderr) == 0 {
			return p.st.dim.Render("The command said nothing on stderr.")
		}
		return output.Sanitize(string(result.Stderr))
	case tabTable:
		table, err := p.cat.Table(p.request().op.Command, result.Stdout)
		switch {
		case err != nil:
			return p.st.errorText.Render("The table cannot be drawn: " + output.SanitizeCell(err.Error()))
		case table == "":
			return p.st.dim.Render("No rows.")
		default:
			return output.Sanitize(table)
		}
	}
	return p.document(result)
}

// document is stdout as the JSON tab shows it: indented when it is JSON, as text
// when it is text, and described when it is neither.
func (p *responseScreen) document(result Result) string {
	out := result.Stdout
	switch {
	case len(bytes.TrimSpace(out)) == 0:
		note := "The command printed no data."
		if len(result.Stderr) > 0 {
			note += " See the Stderr view for what it said."
		}
		return p.st.dim.Render(note)
	case json.Valid(out):
		var indented bytes.Buffer
		if err := json.Indent(&indented, out, "", "  "); err == nil {
			return output.Sanitize(indented.String())
		}
	case !utf8.Valid(out) || bytes.IndexByte(out, 0) >= 0:
		return p.st.dim.Render(fmt.Sprintf(
			"The response is %s of binary data, such as a PDF. Press s to save it to a file.", byteSize(len(out))))
	}
	return output.Sanitize(string(out))
}

// inputDialog asks for one line of text.
type inputDialog struct {
	question string
	detail   string
	input    textinput.Model
	onSubmit func(value string) tea.Cmd
}

func newInputDialog(theme styles, question, detail, value string, onSubmit func(string) tea.Cmd) *inputDialog {
	in := textinput.New()
	in.Prompt = "> "
	in.SetStyles(theme.input)
	in.SetWidth(formInputWidth)
	in.SetValue(value)
	in.CursorEnd()
	in.Focus()
	return &inputDialog{question: question, detail: detail, input: in, onSubmit: onSubmit}
}

func (d *inputDialog) update(message tea.Msg) (bool, tea.Cmd) {
	if keyMsg, isKey := message.(tea.KeyPressMsg); isKey {
		switch {
		case key.Matches(keyMsg, cancelKey):
			return true, nil
		case key.Matches(keyMsg, submitKey):
			return true, d.onSubmit(d.input.Value())
		}
	}
	// Typed, not submitted: enter is still the user's to press.
	message = trimPaste(message)
	var cmd tea.Cmd
	d.input, cmd = d.input.Update(message)
	return false, cmd
}

func (d *inputDialog) view(theme styles, width, _ int) string {
	lines := []string{theme.title.Render(output.SanitizeCell(d.question))}
	if d.detail != "" {
		lines = append(lines, output.SanitizeCell(d.detail))
	}
	lines = append(lines, d.input.View(), "", "enter confirm · esc cancel")
	return theme.dialog.Width(dialogWidth(width)).Render(strings.Join(lines, "\n"))
}

func (d *inputDialog) bindings() []key.Binding { return []key.Binding{submitKey, cancelKey} }

func (d *inputDialog) equivalent() shellCommand { return shellCommand{} }
