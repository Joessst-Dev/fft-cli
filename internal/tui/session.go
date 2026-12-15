package tui

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// runEventMsg carries one of the runner's events into Update.
type runEventMsg RunEvent

// runnerClosedMsg says the runner has shut down and will send nothing more.
type runnerClosedMsg struct{}

// waitForEvent delivers the runner's next event. Update asks for the one after it
// each time one arrives, so exactly one of these is ever waiting.
func waitForEvent(events <-chan RunEvent) tea.Cmd {
	return func() tea.Msg {
		event, ok := <-events
		if !ok {
			return runnerClosedMsg{}
		}
		return runEventMsg(event)
	}
}

// action is one command the UI can run, and the command line it stands for.
type action struct {
	inv Invocation

	// display is the fft command a user would type for the same effect. It is
	// never where a secret goes; neither is inv.Args.
	display shellCommand
}

// session is the state every screen shares: the runner, the project the UI acts
// on, and what is known about it.
//
// The model is a tree of pointers, updated only on Bubble Tea's event loop, so a
// run's completion callback may change the screen that started it directly.
type session struct {
	runner Runner
	now    func() time.Time

	// project is the project the UI selected, "" while fft's own resolution — the
	// active project, or the environment's — decides.
	project string

	// resolved is the project fft's own resolution picks, as `project list` last
	// reported it.
	resolved string

	// switches counts every invalidation of what is known about the current
	// project — a selection, but also a project removed out from under it
	// ([session.forgetProject], [session.forgetCurrent]). A run that reads
	// something about the current project notes it when it starts, and an answer
	// that arrives after a switch is about a project the UI has left.
	switches uint64

	// selections counts only the UI's own choice of a project or the emulator —
	// [session.selectProject] and [session.selectEmulator] specifically, not
	// every reason switches advances. A pending "use it when ready" arm
	// ([emulatorPane.armedAt]) needs that narrower signal: a project removed out
	// from under the current selection also bumps switches, but it is not the
	// user choosing something else, and must not cancel an arm they never
	// contradicted.
	selections uint64

	// readOnlyFloor is fft tui --read-only or FFT_READ_ONLY: every project is
	// read-only for this session, whatever its configuration says.
	readOnlyFloor bool

	// headless is set when the config file is not fft's to change in this process:
	// the caller said so at the start, or `project list` has since reported the
	// environment's project.
	headless bool

	// startedHeadless is what the caller said, which a list without the
	// environment's project does not overrule.
	startedHeadless bool

	// projectReadOnly is whether the current project is configured read-only.
	projectReadOnly bool

	// emulator is the base URL of the local emulator this session points its runs
	// at, "" when they go to a configured project.
	//
	// It is not a project name. The emulator is not in the config file and must
	// never be written to it, so it is held here rather than in project — and the
	// `fft project` commands, which manage that file, go on seeing the real
	// environment whatever this says.
	emulator string

	// status is the current project's credential state, nil until known.
	status *authStatus

	// grants is what the user's roles permit, nil until whoami has said. It
	// applies only while its project is the current one.
	grants *grants

	// signIns counts the times the current project's credential state was read
	// successfully — at startup, after a sign-in or a token refresh, on a reload. A
	// read that failed for want of credentials may succeed after one.
	signIns uint64

	runs *runList
	done map[RunID]func(Result) tea.Cmd

	// questions are what running commands are waiting to be told, oldest first.
	// The first is the one asked; the others wait their turn.
	questions []*question

	// streams are the callbacks watching a streaming run's output, by run. A run
	// that asked to stream reports its output as it goes, and only whoever started
	// it knows what to do with it. Dropped when the run ends.
	//
	// A watcher may answer with work of its own: the emulator's pane points the
	// session at it on the line that says the port is bound, and what follows from
	// that is a read of the credential state.
	streams map[RunID]func(*Chunk) tea.Cmd

	// declined are the runs the user answered no, until the run's caller has
	// heard how it ended: a command told no fails, and that failure is the
	// user's choice rather than something that went wrong.
	declined map[RunID]bool

	// st draws the questions' dialogs.
	st styles

	// requests are the runs the Request screen sent, as they were sent, so that
	// the Response screen can send one again. They are forgotten with the run.
	requests map[RunID]*sentRequest

	// The editor seams: how a process takes over the terminal, where its
	// environment is read, and where its temporary files go.
	execProcess func(*exec.Cmd, tea.ExecCallback) tea.Cmd
	getenv      func(string) string
	environ     func() []string
	tempDir     string

	// tempDirs are the private directories an editor is still working in. Each is
	// removed, with everything the editor left in it, when its editor exits, and
	// whatever is left when the UI ends is removed then.
	tempDirs map[string]bool
}

// sentRequest is a request the Request screen sent: the operation, and the
// invocation with its body.
type sentRequest struct {
	op  Operation
	inv Invocation

	// project is the project it was pinned to, "" when fft's own resolution
	// chose. The run's result says which one that was.
	project string

	// from says where the body came from, "" for the form's own.
	from string
}

func newSession(opts Options, theme styles) *session {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	execProcess := opts.execProcess
	if execProcess == nil {
		execProcess = tea.ExecProcess
	}
	getenv := opts.getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	environ := opts.environ
	if environ == nil {
		environ = os.Environ
	}
	return &session{
		runner:        opts.Runner,
		now:           now,
		st:            theme,
		execProcess:   execProcess,
		getenv:        getenv,
		environ:       environ,
		tempDir:       opts.tempDir,
		tempDirs:      make(map[string]bool),
		requests:      make(map[RunID]*sentRequest),
		project:       opts.Project,
		readOnlyFloor: opts.ReadOnly,
		// Known before the list is: a key pressed while it loads is refused as
		// surely as one pressed after.
		headless:        opts.Headless,
		startedHeadless: opts.Headless,
		runs:            newRunList(),
		done:            make(map[RunID]func(Result) tea.Cmd),
		streams:         make(map[RunID]func(*Chunk) tea.Cmd),
		declined:        make(map[RunID]bool),
	}
}

// usingEmulator reports whether this session's runs go to the local emulator.
func (s *session) usingEmulator() bool { return s.emulator != "" }

// currentProject is the name of the project the next run acts on, "" when none
// is known — the emulator included, which is not one.
func (s *session) currentProject() string {
	if s.usingEmulator() {
		return ""
	}
	if s.project != "" {
		return s.project
	}
	return s.resolved
}

// target is the project a request is pinned to: the one the UI names, so that it
// goes where the screen said it would. It is "" when fft's own resolution must
// decide — headless, where the environment names the project and the config file
// is not consulted, and before the UI has learnt which project is active.
func (s *session) target() string {
	if s.headless || s.usingEmulator() {
		return ""
	}
	return s.currentProject()
}

// named is how a question names the project a request goes to.
func (s *session) named() string {
	if s.usingEmulator() {
		return "the emulator"
	}
	if project := s.currentProject(); project != "" {
		return project
	}
	return "the active project"
}

// readOnly reports whether writes to the current project are refused.
func (s *session) readOnly() bool {
	return s.readOnlyFloor || s.projectReadOnly
}

// selectProject makes name the project every later run acts on. What was known
// about the previous one no longer applies.
func (s *session) selectProject(name string) {
	// A project and the emulator are alternatives, and this is the way back: the
	// emulator row has no fft project use to run, so choosing a configured project is
	// how a session stops talking to it. setEmulator rather than selectEmulator,
	// because this is one choice and must count once.
	s.setEmulator("")
	s.setProject(name)
	// Unconditionally, even when it names the project already in use: choosing it
	// again is still a choice, and a pending emulator arm it contradicts must go.
	s.selections++
}

// forgetProject drops the UI's selection and leaves the choice to fft's own
// resolution. Unlike [session.selectProject] it does not change where the runs go:
// it is for a project that has been *removed*, and removing one is not a request to
// stop working against the emulator.
func (s *session) forgetProject() { s.setProject("") }

func (s *session) setProject(name string) {
	s.project = name
	s.forgetCurrent()
	s.runner.SetProject(name)
}

// selectEmulator points every later run at the local emulator serving baseURL, ""
// to point them back at the selected project.
//
// The UI's own project selection is left standing underneath, so that pointing back
// returns to the project the user was on rather than to whatever fft would resolve.
func (s *session) selectEmulator(baseURL string) {
	s.selections++
	s.setEmulator(baseURL)
}

// setEmulator changes where the runs go without counting a choice, for the caller
// that is already counting one of its own. A call that changes nothing does
// nothing: it is not a selection, and must not cancel a pending arm.
func (s *session) setEmulator(baseURL string) {
	if s.emulator == baseURL {
		return
	}
	s.emulator = baseURL
	s.forgetCurrent()
	s.runner.SetEmulator(baseURL)
}

// forgetCurrent drops what is known about the current project, and has every read
// about it that is still on its way ignored. A selection needs it, and so does a
// project that stays selected while its name comes to stand for another account,
// or for nothing.
func (s *session) forgetCurrent() {
	s.switches++
	s.status = nil
	s.grants = nil
}

// lacking is the permissions operation wants that the user appears to hold none of on the
// current project, nil when they hold one or when nobody can tell. See [grants].
func (s *session) lacking(operation Operation) []string {
	if s.usingEmulator() {
		// The emulator authenticates nobody, so there are no roles to lack: greying an
		// operation here would be a guess dressed up as the tenant's answer.
		return nil
	}
	if s.grants == nil || s.grants.project != s.currentProject() {
		return nil
	}
	return s.grants.lacking(operation)
}

// lackingNotes is what a question about sending operation to project adds when the user
// appears to lack its permission there: nothing, or the one note. project is ""
// for the current one; the roles of any other are not known.
func (s *session) lackingNotes(operation Operation, project string) []string {
	if project != "" && project != s.currentProject() {
		return nil
	}
	if note := lackingNote(s.lacking(operation)); note != "" {
		return []string{note}
	}
	return nil
}

// scoped is the display of a command that acts on the current project: the
// --project a shell would need, since the UI's choice is not in its argv.
func (s *session) scoped(args ...string) action {
	return action{inv: Invocation{Args: args}, display: s.displayFor(args, s.project)}
}

// displayFor is args as a shell would need them to act on project: with the
// --project the UI decides beside the command line. The environment's project is
// the one a shell with the same environment reaches without it.
func (s *session) displayFor(args []string, project string) shellCommand {
	// The emulator is addressed by an environment, not by a --project, so a shell
	// reaching it runs the bare command with the recipe exported; the emulator pane
	// is where that recipe is.
	if project == "" || s.headless || s.usingEmulator() {
		return commandLine(args)
	}
	return commandLine(append(slices.Clone(args), "--project", project))
}

// watch has observe called with every chunk of run id's output, until the run ends. It
// is only ever called for an [Invocation] that asked to Stream.
func (s *session) watch(id RunID, observe func(*Chunk) tea.Cmd) {
	if id == 0 {
		return
	}
	s.streams[id] = observe
}

// start runs act, and calls done with its result once it has finished.
func (s *session) start(act action, done func(Result) tea.Cmd) tea.Cmd {
	_, cmd := s.launch(act, done)
	return cmd
}

// launch is start, and says which run it started: 0 when the runner refused it,
// in which case done has already been called.
func (s *session) launch(act action, done func(Result) tea.Cmd) (RunID, tea.Cmd) {
	id, err := s.runner.Start(act.inv)
	if err != nil {
		// Nothing ran. The caller hears about it the way it hears about any other
		// failure, so that no screen needs a second error path.
		return 0, done(errorResult(err))
	}
	s.runs.add(id, act.display, s.now())
	s.done[id] = done
	// A request is kept only as long as its run is.
	maps.DeleteFunc(s.requests, func(kept RunID, _ *sentRequest) bool {
		_, ok := s.runs.byID[kept]
		return !ok
	})
	return id, nil
}

// cleanup removes the directories an editor was still working in.
func (s *session) cleanup() {
	for dir := range s.tempDirs {
		// Best effort, as the UI goes: there is nobody left to tell.
		_ = os.RemoveAll(dir)
		delete(s.tempDirs, dir)
	}
}

// handle applies a runner event, and returns whatever the finished run's caller
// wants to happen next.
func (s *session) handle(event RunEvent) tea.Cmd {
	s.runs.update(event)
	if event.Chunk != nil {
		// Output, not a change of state: it goes to whoever asked to watch this run,
		// and nothing else about the run has happened.
		if watch := s.streams[event.ID]; watch != nil {
			return watch(event.Chunk)
		}
		return nil
	}
	if event.Question != nil {
		s.ask(event)
	}
	if event.State != RunDone {
		return nil
	}
	delete(s.streams, event.ID)
	// A run that has ended is asking nothing any more: it was cancelled, or timed
	// out, while its question waited.
	s.questions = slices.DeleteFunc(s.questions, func(pending *question) bool { return pending.run == event.ID })
	defer delete(s.declined, event.ID)
	done, ok := s.done[event.ID]
	if !ok {
		return nil
	}
	delete(s.done, event.ID)
	return done(event.Result)
}

// wasDeclined reports whether the user answered no to a question run id asked.
// It is known until the run's caller has been told how the run ended.
func (s *session) wasDeclined(id RunID) bool {
	return s.declined[id]
}

// question is a question a running command asked, and the dialog that asks it.
type question struct {
	run    RunID
	id     uint64
	dialog *armedDialog

	// yes is what the dialog was answered with, once it has been.
	yes bool
}

// ask queues the question event carries.
func (s *session) ask(event RunEvent) {
	entry, known := s.runs.byID[event.ID]
	if !known {
		// Not a run this UI started, so there is nobody to show it to who knows
		// what it is about; and silence would leave the run waiting for ever.
		s.runner.Answer(event.ID, event.Question.ID, false)
		return
	}
	pending := &question{run: event.ID, id: event.Question.ID}
	yes := func() tea.Cmd {
		pending.yes = true
		return nil
	}

	detail := fmt.Sprintf("Command #%d is waiting for your answer", event.ID)
	if event.Invocation.Project != "" {
		detail += ", on project " + event.Invocation.Project
	}
	detail += "."

	// The command's question is about what it looked up, in its own words; the
	// body it acts with is shown under it, because the question may not say.
	var preview *bodyPreview
	var notes []string
	if sent := s.requests[event.ID]; sent != nil {
		preview = previewOf(sent.inv.Stdin, sent.from)
		notes = s.lackingNotes(sent.op, sent.project)
	}

	var asked dialog
	if word := event.Question.Confirm; word != "" {
		typed := newTypeNameDialog(s.st, event.Question.Text, detail+" It cannot be undone.", word, entry.display, yes)
		typed.what = "word"
		typed.preview = preview
		typed.notes = notes
		asked = typed
	} else {
		asked = &confirmDialog{
			question: event.Question.Text,
			notes:    notes,
			detail:   detail,
			command:  entry.display,
			onYes:    yes,
			preview:  preview,
		}
	}
	// Armed only once it is in front of the user, which may be well after it came.
	pending.dialog = armed(asked, s.now, false)
	s.questions = append(s.questions, pending)
}

// asking is the question the UI asks now, nil when no command is waiting.
func (s *session) asking() *question {
	if len(s.questions) == 0 {
		return nil
	}
	return s.questions[0]
}

// answerWith hands message to the question being asked, and sends the answer once it
// has one.
func (s *session) answerWith(message tea.Msg) tea.Cmd {
	pending := s.asking()
	if pending == nil {
		return nil
	}
	finished, cmd := pending.dialog.update(message)
	if !finished {
		return cmd
	}
	s.questions = s.questions[1:]
	if entry, ok := s.runs.byID[pending.run]; ok {
		entry.asking = false
	}
	if !pending.yes {
		s.declined[pending.run] = true
	}
	s.runner.Answer(pending.run, pending.id, pending.yes)
	return cmd
}

// failure is a run that did not succeed, as a screen shows it.
type failure struct {
	what   string
	result Result
}

// errorResult is an error the TUI met itself, rather than one a command reported,
// as the Result of a failed command, so that a screen shows both the same way.
func errorResult(err error) Result {
	return Result{ExitCode: exitcode.General, Stderr: []byte(err.Error())}
}

// view renders the failure: what was being done, the exit code and what it means,
// and the tail of what the command said about it.
func (f failure) view(theme styles, width int) string {
	var builder strings.Builder
	builder.WriteString(theme.errorText.Render(fmt.Sprintf("%s failed: exit %d (%s)",
		output.SanitizeCell(f.what), f.result.ExitCode, exitcode.Meaning(f.result.ExitCode))))
	for _, line := range stderrTail(f.result.Stderr, 6) {
		builder.WriteString("\n  ")
		builder.WriteString(clip(line, width-2))
	}
	return builder.String()
}

// stderrTail is the last count non-empty lines of a command's stderr, stripped of
// anything a terminal would act on: the text is the API's as much as fft's.
func stderrTail(stderr []byte, count int) []string {
	lines := make([]string, 0, count)
	for line := range strings.SplitSeq(output.Sanitize(string(stderr)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	return lines
}

// authStatus is `fft auth status -o json`.
type authStatus struct {
	Project   string     `json:"project"`
	Store     string     `json:"store"`
	SignIn    string     `json:"signIn"`
	Token     string     `json:"token"`
	Expired   bool       `json:"expired"`
	ExpiresAt *time.Time `json:"expiresAt"`
}

// tokenSummary is the status bar's word on the current token.
func (a *authStatus) tokenSummary(now time.Time) string {
	if a == nil {
		return "token ?"
	}
	prefix := "token"
	if a.SignIn == "idToken" {
		prefix = "fixed token"
	}
	switch a.Token {
	case "none":
		switch {
		case a.SignIn == "none":
			return "no credentials"
		case a.Store == "env":
			// The environment's store keeps no token, so the state it reports says
			// nothing about the one this session holds in memory.
			return "token not stored (environment)"
		}
		return "not signed in"
	case "unknown":
		return prefix + " expiry unknown"
	case "expired":
		return prefix + " expired"
	}
	if a.ExpiresAt == nil {
		return prefix + " " + a.Token
	}
	left := a.ExpiresAt.Sub(now)
	if left <= 0 {
		return prefix + " expired"
	}
	return prefix + " " + remaining(left) + " left"
}

// remaining renders a token's remaining life to the minute, which is all a status
// bar needs.
func remaining(duration time.Duration) string {
	switch {
	case duration < time.Minute:
		return "<1m"
	case duration < time.Hour:
		return fmt.Sprintf("%dm", int(duration/time.Minute))
	default:
		return fmt.Sprintf("%dh%02dm", int(duration/time.Hour), int(duration%time.Hour/time.Minute))
	}
}
