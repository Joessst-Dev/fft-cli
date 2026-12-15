package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// crawlLogLines is how much of a crawl's progress the screen keeps. A crawl
// says a line every ten seconds or so for an hour and more; the tail is what
// anybody looks at.
const crawlLogLines = 200

// crawlPartialLimit bounds a progress line that never gets its newline.
const crawlPartialLimit = 16 << 10

// networkFile, networkStatus, snapshotSummary, networkFinding, reachRow and
// configProblem are the documents the `fft network` commands print under -o
// json. They are restated here because this package does not import the command
// tree or internal/network; a field either side grows that is not here is only
// not shown.
type networkFile struct {
	Path       string     `json:"path"`
	Exists     bool       `json:"exists"`
	ModifiedAt *time.Time `json:"modifiedAt"`
}

type networkStatus struct {
	Snapshot networkFile `json:"snapshot"`
	Journal  networkFile `json:"journal"`
	Report   networkFile `json:"report"`
	Config   networkFile `json:"config"`
}

type snapshotSummary struct {
	Path          string `json:"path"`
	Facilities    int    `json:"facilities"`
	Online        int    `json:"online"`
	Connections   int    `json:"connections"`
	Groups        int    `json:"groups"`
	Tags          int    `json:"tags"`
	Strategies    int    `json:"strategies"`
	DecisionLogs  int    `json:"decisionLogs"`
	OrderProfiles int    `json:"orderProfiles"`
	Resumed       int    `json:"resumed"`
	Pauses        int    `json:"pauses"`
	Duration      string `json:"duration"`
}

type networkFinding struct {
	Rule       string         `json:"rule"`
	Subject    string         `json:"subject"`
	Facilities []string       `json:"facilities"`
	Profiles   []string       `json:"profiles"`
	Detail     string         `json:"detail"`
	Evidence   map[string]any `json:"evidence"`
	Next       string         `json:"next"`
}

type reachRow struct {
	Connection string `json:"connection"`
	Source     string `json:"source"`
	Kind       string `json:"kind"`
	Result     string `json:"result"`
	Reason     string `json:"reason"`
	Transit    *struct {
		Min float64 `json:"minTransitDays"`
		Max float64 `json:"maxTransitDays"`
	} `json:"transit"`
}

type configProblem struct {
	Line    int    `json:"line"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// networkShown is what the screen's body is showing: the answer of the last
// command it ran.
type networkShown int

const (
	shownNothing networkShown = iota
	shownCrawl
	shownFindings
	shownReach
	shownReport
	shownInfer
	shownProblems
)

type networkKeys struct {
	snapshot key.Binding
	resume   key.Binding
	stop     key.Binding
	check    key.Binding
	reach    key.Binding
	report   key.Binding
	infer    key.Binding
	validate key.Binding
	up       key.Binding
	down     key.Binding
	details  key.Binding
	back     key.Binding
	reload   key.Binding
}

func newNetworkKeys() networkKeys {
	return networkKeys{
		snapshot: key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "snapshot")),
		resume:   key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "resume")),
		stop:     key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "stop")),
		check:    key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "check")),
		reach:    key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "reach")),
		report:   key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "report")),
		infer:    key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "infer")),
		validate: key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "validate")),
		up:       key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "select")),
		down:     key.NewBinding(key.WithKeys("down", "j")),
		details:  key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "details")),
		back:     key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
		reload:   key.NewBinding(key.WithKeys("ctrl+r"), key.WithHelp("ctrl+r", "reload")),
	}
}

// networkScreen runs the `fft network` commands: the crawl that takes a snapshot
// of the tenant's network, and the offline analyses of it.
//
// Like every other screen it acts only through fft command lines, so what it
// does is exactly what the shell would: the crawl is gated, bounded and resumable
// by the command, not here. What it knows about the files — where the snapshot
// is, whether a crawl left a journal, where the report goes — it reads from `fft
// network status`, because those paths are decided in the command tree.
type networkScreen struct {
	s    *session
	st   styles
	keys networkKeys

	// status is the last `network status`, nil until one has answered.
	// statusAt is session.switches when it was asked for: a status read for a
	// project the UI has since left says nothing about the current one.
	status    *networkStatus
	requested bool
	statusAt  uint64
	statusGen uint64
	// statusFailed tells a read that has failed from one still outstanding:
	// status is nil in both, but only the second will answer by itself.
	statusFailed bool

	// crawl is the snapshot being taken, 0 when none is. It keeps the project it
	// was started on whatever is selected since, so it is not dropped on a switch.
	crawl    RunID
	crawlLog lineLog
	summary  *snapshotSummary

	// gen counts the offline commands started, so that only the last one's answer
	// is shown.
	gen uint64

	shown    networkShown
	ran      shellCommand
	findings []networkFinding
	reach    []reachRow
	reachTo  string
	problems []configProblem

	// notes are what the last command said on stderr: the assumptions a check
	// made, a reach's counts, a warning about where a file went.
	notes []string

	cursor int
	detail bool

	notice  string
	failure *failure

	dialog dialog
}

func newNetworkScreen(shared *session, theme styles) *networkScreen {
	return &networkScreen{s: shared, st: theme, keys: newNetworkKeys(),
		crawlLog: newLineLog(crawlLogLines, crawlPartialLimit)}
}

func (n *networkScreen) focused() bool { return n.dialog != nil }

// want reads the status unless it is current. It is called while the screen is
// on display, after every message, so it reads only when nothing has been asked
// for the current project yet. What was shown for another project is dropped
// with it: a finding about a facility of the tenant the user has left is not
// about anything here.
func (n *networkScreen) want() tea.Cmd {
	if n.requested && n.statusAt == n.s.switches {
		return nil
	}
	if n.requested {
		n.forget()
	}
	return n.readStatus()
}

// forget drops everything shown about the project the UI has left, except a
// crawl still running, which goes on with the project it started on.
func (n *networkScreen) forget() {
	n.status = nil
	n.gen++
	// Keyed on the run, not on what is shown: a crawl that has finished leaves
	// shownCrawl behind, and its summary names the previous project's snapshot.
	if n.crawl == 0 {
		n.shown, n.ran = shownNothing, shellCommand{}
		n.summary = nil
		n.crawlLog.reset()
	}
	n.findings, n.reach, n.problems, n.notes = nil, nil, nil, nil
	n.cursor, n.detail = 0, false
	n.notice, n.failure = "", nil
}

func (n *networkScreen) readStatus() tea.Cmd {
	n.requested = true
	n.statusFailed = false
	n.statusAt = n.s.switches
	n.statusGen++
	gen, at := n.statusGen, n.statusAt

	args := []string{"network", "status"}
	act := action{inv: Invocation{Args: args, Background: true}, display: n.s.displayFor(args, n.s.project)}
	return n.s.start(act, func(result Result) tea.Cmd {
		if gen != n.statusGen || at != n.s.switches {
			return nil
		}
		if result.ExitCode != exitcode.OK {
			n.statusFailed = true
			n.fail("reading where the network's files are", result)
			return nil
		}
		var status networkStatus
		if err := json.Unmarshal(result.Stdout, &status); err != nil {
			n.statusFailed = true
			n.fail("reading where the network's files are", errorResult(err))
			return nil
		}
		n.status = &status
		return nil
	})
}

func (n *networkScreen) succeed(notice string) { n.notice, n.failure = notice, nil }

func (n *networkScreen) fail(what string, result Result) {
	n.notice = ""
	n.failure = &failure{what: what, result: result}
}

func (n *networkScreen) update(message tea.Msg) tea.Cmd {
	if n.dialog != nil {
		return updateDialog(&n.dialog, message)
	}
	keyMsg, isKey := message.(tea.KeyPressMsg)
	if !isKey {
		return nil
	}
	keys := n.keys
	switch {
	case key.Matches(keyMsg, keys.snapshot):
		return n.snapshot()
	case key.Matches(keyMsg, keys.resume):
		return n.resume()
	case key.Matches(keyMsg, keys.stop):
		n.stop()
	case key.Matches(keyMsg, keys.check):
		return n.check()
	case key.Matches(keyMsg, keys.reach):
		n.askReach()
	case key.Matches(keyMsg, keys.report):
		return n.report()
	case key.Matches(keyMsg, keys.infer):
		return n.infer()
	case key.Matches(keyMsg, keys.validate):
		return n.validate()
	case key.Matches(keyMsg, keys.reload):
		return n.readStatus()
	case key.Matches(keyMsg, keys.up):
		n.cursor = max(n.cursor-1, 0)
	case key.Matches(keyMsg, keys.down):
		n.cursor = min(n.cursor+1, max(n.rows()-1, 0))
	case key.Matches(keyMsg, keys.details):
		n.detail = n.shown == shownFindings && len(n.findings) > 0 && !n.detail
	case key.Matches(keyMsg, keys.back):
		n.detail = false
	}
	return nil
}

// rows is how many rows the table on display has.
func (n *networkScreen) rows() int {
	switch n.shown {
	case shownFindings:
		return len(n.findings)
	case shownReach:
		return len(n.reach)
	case shownProblems:
		return len(n.problems)
	}
	return 0
}

// confirm opens a yes/no question, armed at once: the key that opened it is
// the one the user just pressed.
func (n *networkScreen) confirm(question, detail string, command shellCommand, onYes func() tea.Cmd) {
	n.dialog = armed(&confirmDialog{question: question, detail: detail, command: command, onYes: onYes}, n.s.now, true)
}

func (n *networkScreen) display(args []string) shellCommand {
	return n.s.displayFor(args, n.s.project)
}

// snapshot starts a crawl, or shows the one running. A crawl that would throw
// away the journal of an interrupted one asks first: that journal may be an
// hour of reading.
func (n *networkScreen) snapshot() tea.Cmd {
	if n.crawl != 0 {
		n.shown, n.detail = shownCrawl, false
		return nil
	}
	// Fails closed: a plain snapshot discards an interrupted crawl's journal, so
	// running it is the destructive step, and an unknown status (not yet read,
	// just forgotten on a project switch, or failed to read) cannot be taken to
	// mean there is no journal.
	if n.status == nil {
		if n.statusFailed {
			// Nothing is in flight, so waiting would never get past this branch.
			// The failure already on screen says why; do not clear it.
			n.notice = "The files could not be read, so a snapshot is not started. Press ctrl+r to read them again."
			return nil
		}
		n.succeed("Still looking for an interrupted crawl. Press s again in a moment, or ctrl+r.")
		return nil
	}
	args := []string{"network", "snapshot"}
	if n.status.Journal.Exists {
		n.confirm("An interrupted crawl can be resumed. Start over, and discard what it read?",
			"Its journal is "+n.status.Journal.Path+". Press n, then r, to resume it instead.",
			n.display(args), func() tea.Cmd { return n.startCrawl(args) })
		return nil
	}
	return n.startCrawl(args)
}

func (n *networkScreen) resume() tea.Cmd {
	if n.crawl != 0 {
		n.shown, n.detail = shownCrawl, false
		return nil
	}
	if n.status != nil && !n.status.Journal.Exists {
		n.succeed("There is no interrupted crawl to resume. Press s to take a snapshot.")
		return nil
	}
	return n.startCrawl([]string{"network", "snapshot", "--resume"})
}

func (n *networkScreen) stop() {
	if n.crawl == 0 {
		n.succeed("No snapshot is being taken.")
		return
	}
	n.s.runner.Cancel(n.crawl)
	n.succeed("Stopping the crawl…")
}

func (n *networkScreen) startCrawl(args []string) tea.Cmd {
	act := action{inv: Invocation{Args: args, Stream: true}, display: n.display(args)}
	n.crawlLog.reset()
	n.summary = nil
	n.shown, n.ran, n.detail = shownCrawl, act.display, false
	n.succeed("Reading the network. A large one takes an hour or more; x stops, and r resumes later.")

	var id RunID
	id, cmd := n.s.launch(act, func(result Result) tea.Cmd {
		if n.crawl != id {
			return nil
		}
		n.crawl = 0
		// Nothing observes this run again after it is done.
		n.crawlLog.flush()
		switch result.ExitCode {
		case exitcode.OK:
			var sum snapshotSummary
			if err := json.Unmarshal(result.Stdout, &sum); err != nil {
				n.fail("reading the snapshot's summary", errorResult(err))
				break
			}
			n.summary = &sum
			n.succeed("Snapshot written to " + sum.Path + ".")
		case exitcode.Interrupted:
			n.succeed("Stopped. Press r to resume the crawl where it stopped.")
		default:
			n.fail("taking the snapshot", result)
		}
		// Whatever happened, the files have: a snapshot, a journal, or neither.
		return n.readStatus()
	})
	n.crawl = id
	n.s.watch(id, func(chunk *Chunk) tea.Cmd {
		n.crawlLog.write(chunk)
		return nil
	})
	return cmd
}

// needsSnapshot says, and is true, when there is known to be no snapshot for an
// offline command to read. While the status is unknown the command is run, and
// says itself what is missing.
func (n *networkScreen) needsSnapshot() bool {
	if n.status == nil || n.status.Snapshot.Exists {
		return false
	}
	n.succeed("There is no snapshot of this project's network yet. Press s to take one.")
	return true
}

// run starts an offline command, and hands its result to done unless another
// command has been started since.
func (n *networkScreen) run(args []string, doing string, done func(Result)) tea.Cmd {
	n.gen++
	gen := n.gen
	act := action{inv: Invocation{Args: args}, display: n.display(args)}
	n.succeed(doing + "…")
	return n.s.start(act, func(result Result) tea.Cmd {
		if gen != n.gen {
			return nil
		}
		n.notice = ""
		done(result)
		return n.readStatus()
	})
}

// show replaces the body with the answer of the command ran.
func (n *networkScreen) show(what networkShown, ran shellCommand, result Result) {
	n.shown, n.ran = what, ran
	n.cursor, n.detail = 0, false
	n.notes = stderrLines(result.Stderr)
	n.failure = nil
}

func (n *networkScreen) check() tea.Cmd {
	if n.needsSnapshot() {
		return nil
	}
	args := []string{"network", "check"}
	return n.run(args, "Checking the network", func(result Result) {
		// 11 is a check that worked and found problems: its answer, not a failure.
		if result.ExitCode != exitcode.OK && result.ExitCode != exitcode.ProblemsFound {
			n.fail("checking the network", result)
			return
		}
		var findings []networkFinding
		if err := json.Unmarshal(result.Stdout, &findings); err != nil {
			n.fail("reading the findings", errorResult(err))
			return
		}
		n.findings = findings
		n.show(shownFindings, n.display(args), result)
		n.notes = answered(n.notes)
	})
}

// findingFacility is the facility a finding is about: its first, else its subject.
func findingFacility(finding networkFinding) string {
	if len(finding.Facilities) > 0 {
		return finding.Facilities[0]
	}
	return finding.Subject
}

// askReach asks which facility the connections should lead to, offering the
// one the selected finding is about.
func (n *networkScreen) askReach() {
	if n.needsSnapshot() {
		return
	}
	suggested := n.reachTo
	// Only the findings table's cursor is the findings'; pick clamps it, which
	// would move the cursor of the reach or problems table on display.
	if n.shown == shownFindings {
		if finding, ok := pick(n.findings, &n.cursor); ok {
			suggested = findingFacility(finding)
		}
	}
	n.dialog = newInputDialog(n.st, "Which facility should the connections reach?",
		"Its tenant facility id, or its platform id.", suggested, func(value string) tea.Cmd {
			value = strings.TrimSpace(value)
			if value == "" {
				return nil
			}
			return n.reachFacility(value)
		})
}

func (n *networkScreen) reachFacility(to string) tea.Cmd {
	args := []string{"network", "reach", "--to", to}
	return n.run(args, "Finding the connections to "+to, func(result Result) {
		if result.ExitCode != exitcode.OK {
			n.fail("finding the connections to "+to, result)
			return
		}
		var rows []reachRow
		if err := json.Unmarshal(result.Stdout, &rows); err != nil {
			n.fail("reading the connections", errorResult(err))
			return
		}
		n.reach, n.reachTo = rows, to
		n.show(shownReach, n.display(args), result)
	})
}

// report writes the HTML page. Its -o json document is the page's data, which
// this screen has no use for; where the page went is the status's to say.
func (n *networkScreen) report() tea.Cmd {
	if n.needsSnapshot() {
		return nil
	}
	args := []string{"network", "report"}
	return n.run(args, "Drawing the report", func(result Result) {
		if result.ExitCode != exitcode.OK {
			n.fail("drawing the report", result)
			return
		}
		n.show(shownReport, n.display(args), result)
		n.notes = without(n.notes, "Report written to ")
	})
}

func (n *networkScreen) infer() tea.Cmd {
	if n.needsSnapshot() {
		return nil
	}
	args := []string{"network", "infer"}
	if n.status != nil && n.status.Config.Exists {
		forced := append(slices.Clone(args), "--force")
		n.confirm(n.status.Config.Path+" exists. Replace it with a fresh proposal?",
			"What you pinned in it is lost, unless it is committed.",
			n.display(forced), func() tea.Cmd { return n.runInfer(forced) })
		return nil
	}
	return n.runInfer(args)
}

func (n *networkScreen) runInfer(args []string) tea.Cmd {
	return n.run(args, "Writing a starter config", func(result Result) {
		if result.ExitCode != exitcode.OK {
			n.fail("writing the config", result)
			return
		}
		n.show(shownInfer, n.display(args), result)
		n.notes = without(n.notes, "Wrote ")
	})
}

func (n *networkScreen) validate() tea.Cmd {
	args := []string{"network", "config", "validate"}
	return n.run(args, "Validating the config", func(result Result) {
		var problems []configProblem
		parsed := json.Unmarshal(result.Stdout, &problems) == nil
		switch {
		case result.ExitCode == exitcode.OK && parsed:
		// 3 with problems on stdout is the answer: the file has them. A 3 without
		// is the command failing to look.
		case result.ExitCode == exitcode.Config && parsed && len(problems) > 0:
		default:
			n.fail("validating the config", result)
			return
		}
		n.problems = problems
		n.show(shownProblems, n.display(args), result)
		n.notes = answered(n.notes)
	})
}

// copyText is what y copies instead of the command, while the screen shows a
// file the user is going to want somewhere else: the report they open in a
// browser, the config they review.
func (n *networkScreen) copyText() string {
	if n.dialog != nil || n.status == nil {
		return ""
	}
	switch n.shown {
	case shownReport:
		return n.status.Report.Path
	case shownInfer:
		return n.status.Config.Path
	case shownCrawl:
		if n.summary != nil {
			return n.summary.Path
		}
	}
	return ""
}

func (n *networkScreen) bindings() []key.Binding {
	if n.dialog != nil {
		return n.dialog.bindings()
	}
	keys := n.keys
	if n.detail {
		return []key.Binding{keys.back, keys.reach}
	}
	bindings := []key.Binding{keys.snapshot}
	switch {
	case n.crawl != 0:
		bindings = append(bindings, keys.stop)
	case n.status != nil && n.status.Journal.Exists:
		bindings = append(bindings, keys.resume)
	}
	bindings = append(bindings, keys.check, keys.reach, keys.report, keys.infer, keys.validate)
	if n.rows() > 0 {
		bindings = append(bindings, keys.up)
	}
	if n.shown == shownFindings && len(n.findings) > 0 {
		bindings = append(bindings, keys.details)
	}
	return bindings
}

func (n *networkScreen) legend() []legendSection {
	keys := n.keys
	return []legendSection{{entries: []legendEntry{
		{of: keys.snapshot, desc: "read the network into a snapshot (fft network snapshot), or show the crawl running"},
		{of: keys.resume, desc: "resume an interrupted crawl (fft network snapshot --resume)"},
		{of: keys.stop, desc: "stop the crawl; r resumes it later"},
		{of: keys.check, desc: "find the routing gaps in the snapshot (fft network check)"},
		{of: keys.reach, desc: "which connections lead to one facility, and why not (fft network reach)"},
		{of: keys.report, desc: "draw the coverage as an HTML page (fft network report); y copies its path"},
		{of: keys.infer, desc: "write a starter fft-network.yaml (fft network infer)"},
		{of: keys.validate, desc: "list the problems in fft-network.yaml (fft network config validate)"},
		{of: keys.up, desc: "select a row"},
		{of: keys.details, desc: "show everything about the selected finding"},
		{of: keys.back, desc: "close the details"},
		{of: keys.reload, desc: "look at the files again"},
	}}}
}

// equivalent is the command whose answer is on display, or the crawl when
// nothing is: the first thing anybody on this screen does.
func (n *networkScreen) equivalent() shellCommand {
	if n.dialog != nil {
		return n.dialog.equivalent()
	}
	if !n.ran.empty() {
		return n.ran
	}
	return n.display([]string{"network", "snapshot"})
}

func (n *networkScreen) view(width, height int) string {
	theme := n.st
	if n.dialog != nil {
		return n.dialog.view(theme, width, height)
	}

	lines := []string{theme.title.Render("Network"), ""}
	lines = append(lines, n.statusLines(width)...)
	lines = append(lines, "")

	var foot []string
	if n.notice != "" {
		foot = append(foot, wrap(theme.okText.Render(output.SanitizeCell(n.notice)), width))
	}
	if n.failure != nil {
		foot = append(foot, n.failure.view(theme, width))
	}
	room := max(height-len(lines)-len(foot)-1, 0)

	lines = append(lines, n.body(width, room)...)
	if len(foot) > 0 {
		lines = append(lines, "")
		lines = append(lines, foot...)
	}
	return strings.Join(lines, "\n")
}

// statusLines say where the files are, from the last `network status`.
func (n *networkScreen) statusLines(width int) []string {
	theme := n.st
	if n.status == nil {
		return []string{theme.dim.Render("Looking at the files…")}
	}
	var lines []string
	snapshot := n.status.Snapshot
	if snapshot.Exists {
		// The age first: a path in the cache directory is long, and how old the
		// snapshot is is what the line is for.
		lines = append(lines, clip(theme.dim.Render("Snapshot"+n.taken(snapshot)+": ")+output.SanitizeCell(snapshot.Path), width))
	} else {
		lines = append(lines, theme.warnText.Render("Snapshot: none yet. Press s to read the network into one."))
	}
	switch {
	case n.crawl != 0:
		lines = append(lines, theme.okText.Render("Crawl: running. s shows it, x stops it."))
	case n.status.Journal.Exists:
		lines = append(lines, theme.warnText.Render("Crawl: an interrupted one can be resumed. Press r."))
	}
	config := n.status.Config
	if config.Exists {
		lines = append(lines, clip(theme.dim.Render("Config: ")+output.SanitizeCell(config.Path), width))
	} else {
		lines = append(lines, clip(theme.dim.Render("Config: none at "+output.SanitizeCell(config.Path)+", so the check infers everything."), width))
	}
	return lines
}

// taken is when the file was written, and how long ago.
func (n *networkScreen) taken(file networkFile) string {
	if file.ModifiedAt == nil {
		return ""
	}
	return fmt.Sprintf(" (taken %s, %s)", file.ModifiedAt.Local().Format("2006-01-02 15:04"), ago(n.s.now().Sub(*file.ModifiedAt)))
}

// ago is duration as a person says it of a file: roughly, and in the past.
func ago(duration time.Duration) string {
	switch {
	case duration < time.Minute:
		return "just now"
	case duration < time.Hour:
		return strconv.Itoa(int(duration/time.Minute)) + "m ago"
	case duration < 48*time.Hour:
		return strconv.Itoa(int(duration/time.Hour)) + "h ago"
	default:
		return strconv.Itoa(int(duration/(24*time.Hour))) + "d ago"
	}
}

// detailed is the finding whose detail is open, false when none is.
func (n *networkScreen) detailed() (networkFinding, bool) {
	if !n.detail {
		return networkFinding{}, false
	}
	return pick(n.findings, &n.cursor)
}

func (n *networkScreen) body(width, room int) []string {
	theme := n.st
	switch n.shown {
	case shownCrawl:
		return n.crawlView(width, room)
	case shownFindings:
		if finding, ok := n.detailed(); ok {
			return n.findingView(finding, width)
		}
		if len(n.findings) == 0 {
			return append([]string{theme.okText.Render("The check found no problems.")}, n.notesView(width)...)
		}
		return n.tableView(n.findingCells(), width, room)
	case shownReach:
		if len(n.reach) == 0 {
			return append([]string{"No connection from an online source could lead to " + output.SanitizeCell(n.reachTo) + "."},
				n.notesView(width)...)
		}
		return n.tableView(n.reachCells(), width, room)
	case shownProblems:
		if len(n.problems) == 0 {
			return append([]string{theme.okText.Render("The config is valid.")}, n.notesView(width)...)
		}
		return n.tableView(n.problemCells(), width, room)
	case shownReport, shownInfer:
		return n.fileView(width)
	}
	return []string{
		"Press s to read the tenant's network into a snapshot, then c to find its routing gaps.",
		theme.dim.Render("t shows the connections to one facility, p draws the coverage as a page for a browser,"),
		theme.dim.Render("n writes a starter fft-network.yaml and v validates it. Only s reaches the tenant, and it only reads."),
	}
}

func (n *networkScreen) crawlView(width, room int) []string {
	theme := n.st
	if n.summary != nil {
		sum := n.summary
		cells := [][]string{
			{"FACILITIES", "ONLINE", "CONNECTIONS", "GROUPS", "STRATEGIES", "DECISION LOGS", "ORDER PROFILES"},
			{strconv.Itoa(sum.Facilities), strconv.Itoa(sum.Online), strconv.Itoa(sum.Connections),
				strconv.Itoa(sum.Groups), strconv.Itoa(sum.Strategies), strconv.Itoa(sum.DecisionLogs),
				strconv.Itoa(sum.OrderProfiles)},
		}
		lines := tableRows(theme, cells, -1, width)
		lines = append(lines, theme.dim.Render(fmt.Sprintf("Read in %s, %d pause(s) for a throttled gateway. y copies the path.",
			output.SanitizeCell(sum.Duration), sum.Pauses)))
		return lines
	}
	lines := []string{theme.dim.Render("Progress")}
	log := n.crawlLog.tail(max(room-1, 0))
	if len(log) == 0 {
		log = []string{theme.dim.Render("(nothing yet)")}
	}
	for _, line := range log {
		lines = append(lines, clip(line, width))
	}
	return lines
}

// tableView is cells with the selected row kept in view, and the notes under it.
func (n *networkScreen) tableView(cells [][]string, width, room int) []string {
	rows := tableRows(n.st, cells, n.cursor, width)
	notes := n.notesView(width)
	fit := max(room-len(notes)-1, 2)
	if len(rows) > fit {
		body := rows[1:]
		first := max(n.cursor-(fit-2), 0)
		shown, _ := window(body, first, fit-1)
		rows = append([]string{rows[0]}, shown...)
	}
	if len(notes) > 0 {
		rows = append(append(rows, ""), notes...)
	}
	return rows
}

func (n *networkScreen) notesView(width int) []string {
	lines := make([]string, 0, len(n.notes))
	for _, note := range n.notes {
		lines = append(lines, clip(n.st.dim.Render(note), width))
	}
	return lines
}

func (n *networkScreen) findingCells() [][]string {
	cells := [][]string{{"RULE", "SUBJECT", "PROFILES", "DETAIL"}}
	for _, finding := range n.findings {
		profiles := "-"
		switch len(finding.Profiles) {
		case 0:
		case 1:
			profiles = finding.Profiles[0]
		default:
			profiles = fmt.Sprintf("%s +%d", finding.Profiles[0], len(finding.Profiles)-1)
		}
		cells = append(cells, []string{
			output.SanitizeCell(finding.Rule), output.SanitizeCell(finding.Subject),
			output.SanitizeCell(profiles), output.SanitizeCell(finding.Detail),
		})
	}
	return cells
}

func (n *networkScreen) reachCells() [][]string {
	cells := [][]string{{"CONNECTION", "SOURCE", "KIND", "RESULT", "TRANSIT", "REASON"}}
	for _, reach := range n.reach {
		transit := "-"
		if reach.Transit != nil {
			transit = fmt.Sprintf("%g-%gd", reach.Transit.Min, reach.Transit.Max)
		}
		cells = append(cells, []string{
			output.SanitizeCell(reach.Connection), output.SanitizeCell(reach.Source), output.SanitizeCell(reach.Kind),
			output.SanitizeCell(reach.Result), transit, output.SanitizeCell(reach.Reason),
		})
	}
	return cells
}

func (n *networkScreen) problemCells() [][]string {
	cells := [][]string{{"LINE", "PATH", "PROBLEM"}}
	for _, problem := range n.problems {
		line := "-"
		if problem.Line > 0 {
			line = strconv.Itoa(problem.Line)
		}
		cells = append(cells, []string{line, output.SanitizeCell(problem.Path), output.SanitizeCell(problem.Message)})
	}
	return cells
}

// findingView is everything the check said about finding: the document -o json gives
// one finding, drawn.
func (n *networkScreen) findingView(finding networkFinding, width int) []string {
	theme := n.st
	lines := []string{theme.title.Render(output.SanitizeCell(finding.Rule + ": " + finding.Subject)), ""}
	lines = append(lines, wrap(output.SanitizeCell(finding.Detail), width))
	field := func(label string, values []string) {
		if len(values) > 0 {
			lines = append(lines, wrap(theme.dim.Render(label+": ")+output.SanitizeCell(strings.Join(values, ", ")), width))
		}
	}
	lines = append(lines, "")
	field("Facilities", finding.Facilities)
	field("Profiles", finding.Profiles)
	if finding.Next != "" {
		lines = append(lines, "", wrap(theme.okText.Render("Next: ")+output.SanitizeCell(finding.Next), width))
	}
	if len(finding.Evidence) > 0 {
		lines = append(lines, "", theme.dim.Render("Evidence"))
		lines = append(lines, evidenceLines(finding, width)...)
	}
	return lines
}

// evidenceLines is a finding's evidence, one line a key, in the keys' order.
func evidenceLines(finding networkFinding, width int) []string {
	var lines []string
	keys := make([]string, 0, len(finding.Evidence))
	for name := range finding.Evidence {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	for _, name := range keys {
		encoded, err := json.Marshal(finding.Evidence[name])
		if err != nil {
			continue
		}
		lines = append(lines, clip("  "+output.SanitizeCell(name+": "+string(encoded)), width))
	}
	return lines
}

// fileView is where the report or the config went, which is the whole answer.
func (n *networkScreen) fileView(width int) []string {
	theme := n.st
	path, what := "", ""
	if n.status != nil {
		path = n.status.Report.Path
		what = "Report written to "
		if n.shown == shownInfer {
			path = n.status.Config.Path
			what = "Config written to "
		}
	}
	var lines []string
	if path != "" {
		lines = append(lines, clip(theme.okText.Render(what)+output.SanitizeCell(path), width))
		hint := "Open it in a browser. y copies the path."
		if n.shown == shownInfer {
			hint = "Review it, keep what you mean, and commit it. y copies the path."
		}
		lines = append(lines, theme.dim.Render(hint))
	}
	if notes := n.notesView(width); len(notes) > 0 {
		lines = append(append(lines, ""), notes...)
	}
	return lines
}

// answered is a command's notes without the error it reports its exit code
// with, and the hint after that. A check's 11 and a validate's 3 are how the shell
// learns the answer is no; on this screen the answer is the table, and an
// "Error:" under it would say the command failed when it did not.
func answered(notes []string) []string {
	for i, note := range notes {
		if strings.HasPrefix(note, "Error: ") {
			return notes[:i]
		}
	}
	return notes
}

// without is notes less the one that says what the screen already shows, in a
// line of its own: where a file was written.
func without(notes []string, prefix string) []string {
	return slices.DeleteFunc(notes, func(note string) bool { return strings.HasPrefix(note, prefix) })
}

// stderrLines are the non-empty lines of what a command said, made safe to
// draw: some of it quotes the tenant's own names.
func stderrLines(stderr []byte) []string {
	var lines []string
	for line := range strings.SplitSeq(output.Sanitize(string(stderr)), "\n") {
		if line = strings.TrimRight(line, " \r\t"); strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
