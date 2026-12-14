package tui

import (
	"encoding/json"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// headlessExplanation is why the Projects screen changes nothing in headless mode.
// It says what `project add` and its siblings would say, before sending them.
const headlessExplanation = "fft is running from the environment (FFT_BASE_URL is set), so projects " +
	"cannot be added, switched, changed or removed here. Unset the FFT_* variables to manage the config file."

// emulatorExplanation is why the Projects screen changes nothing about the
// emulator row. It is not the headless one: unsetting FFT_* would not help, because
// the emulator was never in the config file to begin with.
const emulatorExplanation = "the emulator is not a configured project — it is the local server the " +
	"UI starts, and it is never written to the config file. Press enter to work against it, " +
	"or e for the pane that runs it."

// projectRow is one entry of `fft project list -o json`, or the row the UI adds
// for the emulator.
type projectRow struct {
	Name       string `json:"name"`
	Active     bool   `json:"active"`
	BaseURL    string `json:"baseUrl"`
	Email      string `json:"email"`
	Credential string `json:"credential"`
	ReadOnly   bool   `json:"readOnly"`
	Ephemeral  bool   `json:"ephemeral"`

	// emulator marks the row the UI adds rather than one fft listed, and is never
	// decoded: `fft project list` reads the config file, and the emulator is not in
	// it — nor may it ever be, since it cannot be signed in to.
	emulator bool
}

type projectKeys struct {
	up       key.Binding
	down     key.Binding
	use      key.Binding
	readOnly key.Binding
	remove   key.Binding
	refresh  key.Binding
	add      key.Binding
	reload   key.Binding
	emulator key.Binding
}

func newProjectKeys() projectKeys {
	return projectKeys{
		up:       key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "select")),
		down:     key.NewBinding(key.WithKeys("down", "j")),
		use:      key.NewBinding(key.WithKeys("enter", "u"), key.WithHelp("enter", "use")),
		readOnly: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "read-only on/off")),
		remove:   key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "remove")),
		refresh:  key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "refresh token")),
		add:      key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "add")),
		reload:   key.NewBinding(key.WithKeys("ctrl+r"), key.WithHelp("ctrl+r", "reload")),
		emulator: key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "emulator")),
	}
}

// projectsScreen lists the configured projects and manages them, each action
// through the fft command that does it.
type projectsScreen struct {
	s    *session
	st   styles
	keys projectKeys

	rows   []projectRow
	cursor int

	// listed is how many rows fft returned, which the emulator row the UI adds is
	// not one of: "no projects are configured" is a statement about the config file.
	listed int

	loaded  bool
	warmed  bool
	notice  string
	refused bool

	// refusedEmulator is the emulator row's counterpart to refused: a change refused
	// because the row is not in the config file, rather than because this process
	// may not write to it.
	refusedEmulator bool

	failure *failure

	dialog dialog
	form   *addForm

	// emulator runs the local offline tenant. It is a pane of this screen rather
	// than a screen of its own: what it offers is another thing to work against.
	emulator *emulatorPane
}

func newProjectsScreen(shared *session, theme styles) *projectsScreen {
	projects := &projectsScreen{s: shared, st: theme, keys: newProjectKeys(), emulator: newEmulatorPane(shared, theme)}
	// What follows the pane pointing the session, whether the user asked from the
	// row or the emulator became ready a moment later: say so where the row is, and
	// read the credential state again — it is the environment's now, not a
	// configured project's.
	projects.emulator.afterUse = func() tea.Cmd {
		projects.succeed("Now using the emulator at " + projects.emulator.baseURL() + ".")
		projects.syncCurrent()
		return projects.refreshStatus(false)
	}
	// The list behind the pane said the session was using the emulator; once it has
	// stopped, only the warning above the table is still true.
	projects.emulator.afterStop = func() { projects.notice = "" }
	return projects
}

// components is where the emulator pane learns whether the emulator is installed;
// see [componentSource].
func (p *projectsScreen) setComponents(source componentSource) {
	p.emulator.components = source
}

// init loads the list and the current project's credential state.
func (p *projectsScreen) init() tea.Cmd {
	return tea.Batch(p.reload(), p.refreshStatus(true))
}

func (p *projectsScreen) focused() bool { return p.dialog != nil || p.form != nil }

func (p *projectsScreen) selected() (projectRow, bool) {
	return pick(p.rows, &p.cursor)
}

func (p *projectsScreen) update(message tea.Msg) tea.Cmd {
	if p.dialog != nil {
		return updateDialog(&p.dialog, message)
	}
	if p.form != nil {
		switch event, cmd := p.form.update(message); event {
		case formCancelled:
			p.form = nil
			return nil
		case formSubmitted:
			return p.submitForm()
		default:
			return cmd
		}
	}

	keyMsg, isKey := message.(tea.KeyPressMsg)
	if !isKey {
		return nil
	}
	return p.listKey(keyMsg)
}

// listKey handles a key on the list, with neither a dialog nor the form open.
func (p *projectsScreen) listKey(keyMessage tea.KeyPressMsg) tea.Cmd {
	if p.emulator.open {
		// The pane is what is drawn, so it is what the keys act on: an a here must not
		// open the add form over a list nobody can see.
		return p.emulator.update(keyMessage)
	}
	row, ok := p.selected()
	switch {
	case key.Matches(keyMessage, p.keys.emulator):
		p.emulator.open = true
		// Read once, so the pane can say whether the emulator is installed.
		if p.emulator.components != nil {
			return p.emulator.components.want()
		}
		return nil
	case key.Matches(keyMessage, p.keys.up):
		p.cursor--
		p.selected()
	case key.Matches(keyMessage, p.keys.down):
		p.cursor++
		p.selected()
	case key.Matches(keyMessage, p.keys.reload):
		return tea.Batch(p.reload(), p.refreshStatus(false))
	case key.Matches(keyMessage, p.keys.refresh):
		return p.refreshToken()
	case key.Matches(keyMessage, p.keys.add):
		if p.refuseHeadless() {
			return nil
		}
		p.form = newAddForm(p.st)
	case !ok:
		return nil
	case key.Matches(keyMessage, p.keys.use):
		switch {
		case row.emulator:
			return p.useEmulator()
		case p.s.usingEmulator() && p.s.headless:
			// Leaving the emulator is not a change to the config file, so headless mode
			// has nothing to refuse: the environment already names the project fft goes
			// back to, and there is no `project use` to run.
			return p.leaveEmulator()
		case p.refuseHeadless():
			return nil
		}
		return p.use(row.Name)
	case key.Matches(keyMessage, p.keys.readOnly):
		if p.refuseEmulator(row) || p.refuseHeadless() {
			return nil
		}
		p.dialog = armed(p.readOnlyDialog(row), p.s.now, true)
	case key.Matches(keyMessage, p.keys.remove):
		if p.refuseEmulator(row) || p.refuseHeadless() {
			return nil
		}
		p.dialog = armed(p.removeDialog(row), p.s.now, true)
	}
	return nil
}

// useEmulator points the session at the emulator, starting it first if it is not
// already listening.
func (p *projectsScreen) useEmulator() tea.Cmd {
	// The pane owns the emulator's lifetime, and says what it did; the row only
	// shows it where the user pressed the key.
	notice, failed, cmd := p.emulator.use()
	if failed != nil {
		p.notice, p.refused, p.refusedEmulator, p.failure = "", false, false, failed
		return cmd
	}
	if notice != "" {
		p.succeed(notice)
	}
	return cmd
}

// leaveEmulator points the session back at the project fft's own resolution picks.
func (p *projectsScreen) leaveEmulator() tea.Cmd {
	p.s.selectEmulator("")
	p.syncCurrent()
	p.succeed("No longer using the emulator.")
	return p.refreshStatus(false)
}

// refuseEmulator stops a change to a row that is not in the config file, and says
// why. Nothing is sent.
func (p *projectsScreen) refuseEmulator(row projectRow) bool {
	if !row.emulator {
		return false
	}
	p.notice = ""
	p.refusedEmulator = true
	return true
}

// refuseHeadless stops a change to the config file that headless mode would
// refuse anyway, and says why. Nothing is sent.
func (p *projectsScreen) refuseHeadless() bool {
	if !p.s.headless {
		return false
	}
	p.notice = ""
	p.refused = true
	return true
}

func (p *projectsScreen) succeed(notice string) {
	p.notice = notice
	p.refused, p.refusedEmulator = false, false
	p.failure = nil
}

func (p *projectsScreen) fail(what string, result Result) {
	p.notice = ""
	p.failure = &failure{what: what, result: result}
}

func (p *projectsScreen) reload() tea.Cmd {
	args := []string{"project", "list"}
	return p.s.start(action{inv: Invocation{Args: args}, display: commandLine(args)}, func(result Result) tea.Cmd {
		if result.ExitCode != exitcode.OK {
			p.fail("listing the projects", result)
			return nil
		}
		var rows []projectRow
		if err := json.Unmarshal(result.Stdout, &rows); err != nil {
			p.fail("reading the project list", errorResult(err))
			return nil
		}
		p.setRows(rows)
		return nil
	})
}

func (p *projectsScreen) setRows(rows []projectRow) {
	first := !p.loaded
	p.listed = len(rows)
	p.rows, p.loaded = append(rows, p.emulatorRow()), true

	// From what fft listed, never from the row the UI added: the emulator says
	// nothing about which project fft resolves, or about whether the config file is
	// this process's to change.
	p.s.resolved, p.s.headless = "", p.s.startedHeadless
	for _, row := range rows {
		if row.Active {
			p.s.resolved = row.Name
		}
		if row.Ephemeral {
			p.s.headless = true
		}
	}

	if i := p.syncCurrent(); first && i >= 0 {
		p.cursor = i
	}
	p.selected()
}

// emulatorRow is the local emulator, as the list shows it. It is composed, not
// read: the emulator is not in the config file, so nothing lists it, and everything
// about it follows from the port the pane would start it on.
func (p *projectsScreen) emulatorRow() projectRow {
	row := projectRow{
		Name:    "emulator",
		BaseURL: p.emulator.baseURL(),
		// The environment-backed store, which is what a run pointed here reads its
		// credential from and what `fft auth status` then reports. ReadOnly is left
		// false: the session's floor is the only thing that protects a local server
		// that is thrown away, and the table already applies it to every row.
		Credential: "env",
		emulator:   true,
	}
	// Read out of what the runs are actually given, rather than written again here.
	for _, envVar := range config.EmulatorEnv(row.BaseURL) {
		if envVar.Name == config.EnvEmail {
			row.Email = envVar.Value
		}
	}
	return row
}

// selectProject makes name the UI's project, and carries over what the list
// already says about it rather than waiting for the list to be read again.
func (p *projectsScreen) selectProject(name string) {
	p.s.selectProject(name)
	p.syncCurrent()
}

// syncCurrent copies the current project's read-only mark from the list, and
// returns its row, or -1 when the list does not have it.
func (p *projectsScreen) syncCurrent() int {
	current := p.s.currentProject()
	p.s.projectReadOnly = false
	for i, row := range p.rows {
		// Never the emulator's row, whose name is the UI's label rather than one out
		// of the config file: a configured project that happens to be called emulator
		// is a different thing that lists under the same word.
		if !row.emulator && row.Name == current {
			p.s.projectReadOnly = row.ReadOnly
			return i
		}
	}
	return -1
}

// refreshStatus reads the current project's credential state. At startup it also
// signs in, if the next authenticated run would have to: see [projectsScreen.warmUp].
func (p *projectsScreen) refreshStatus(startup bool) tea.Cmd {
	act := p.s.scoped("auth", "status")
	asked := p.s.switches
	return p.s.start(act, func(result Result) tea.Cmd {
		// First, before anything is cleared or reported: an answer read before a
		// switch is about the project the UI left, and the switch reads the state
		// again. Neither its success nor its failure may touch what that read says.
		if p.s.switches != asked {
			return nil
		}
		p.s.status = nil
		switch result.ExitCode {
		case exitcode.OK:
		case exitcode.Config:
			// No project to report on; the list says so better than an error would.
			return nil
		default:
			p.fail("reading the credential state", result)
			return nil
		}
		var status authStatus
		if err := json.Unmarshal(result.Stdout, &status); err != nil {
			p.fail("reading the credential state", errorResult(err))
			return nil
		}
		if cur := p.s.currentProject(); cur != "" && status.Project != cur {
			// fft's own resolution moved under a read the UI did not switch for — the
			// active project removed, say. What moved it reads the state again.
			return nil
		}
		p.s.status = &status
		p.s.signIns++
		if startup && !p.warmed && needsSignIn(&status) {
			return p.warmUp()
		}
		return nil
	})
}

// needsSignIn reports whether the next authenticated run would mint a token. The
// session keeps what it mints for every run after it, the environment's projects
// included, whose store keeps nothing: a fixed id token is the only credential
// there is nothing to mint for.
func needsSignIn(status *authStatus) bool {
	return status.SignIn == "password" && status.Token != "valid"
}

// warmUp signs in to the current project with one run that has the runner to
// itself.
//
// The runs share the session's token, but the first of several started side by
// side would still sign in while the others wait on it — and a keychain prompt, if
// the system raises one, would appear under whatever the user happened to start.
// One run first, alone, puts both at a moment the user can connect to what they
// just did.
func (p *projectsScreen) warmUp() tea.Cmd {
	p.warmed = true
	act := p.s.scoped("auth", "whoami")
	act.inv.Exclusive = true
	// The user asked for a switch, not for this request: history leaves it out.
	act.inv.Background = true
	// Named now: by the time it answers, the UI may have switched on, and a failure
	// must name the project that failed, not the one in use.
	name := p.s.currentProject()
	return p.s.start(act, func(result Result) tea.Cmd {
		if result.ExitCode != exitcode.OK {
			p.fail("signing in to "+name, result)
		}
		return p.refreshStatus(false)
	})
}

func (p *projectsScreen) useAction(name string) action {
	args := nounArgs("project", "use", name)
	return action{inv: Invocation{Args: args, Exclusive: true}, display: commandLine(args)}
}

// use makes name the active project and the one the UI acts on, then signs in to
// it before anything else can run.
func (p *projectsScreen) use(name string) tea.Cmd {
	p.succeed("Switching to " + name + "…")
	// project use is exclusive and can queue behind a run already holding the
	// config file's read lock, so it can take a while — long enough for the user
	// to change their mind and press enter on the emulator row instead. Recording
	// the selection count now, and checking it below, is the same staleness guard
	// the emulator's own arm uses against the mirror-image race.
	asked := p.s.selections
	return p.s.start(p.useAction(name), func(result Result) tea.Cmd {
		if result.ExitCode != exitcode.OK {
			// A refused switch changed nothing, so there is nothing to reload.
			p.fail("switching to "+name, result)
			return nil
		}
		if p.s.selections != asked {
			// The session has moved on to something else since this was asked for;
			// selecting the project now would silently move it back. The list is
			// still worth a reload, since fft's own active project did change.
			return p.reload()
		}
		p.selectProject(name)
		p.succeed("Now using " + name + ".")
		return tea.Batch(p.reload(), p.warmUp())
	})
}

func (p *projectsScreen) readOnlyDialog(row projectRow) dialog {
	if row.ReadOnly {
		return p.allowWritesDialog(row)
	}
	args := nounArgs("project", "read-only", row.Name)
	act := action{inv: Invocation{Args: args, Exclusive: true}, display: commandLine(args)}
	return &confirmDialog{
		question: fmt.Sprintf("Make %s read-only?", row.Name),
		detail:   "fft will refuse every request that would change it.",
		command:  act.display,
		onYes: func() tea.Cmd {
			return p.startReadOnly(act, row.Name, row.Name+" is read-only.")
		},
	}
}

// allowWritesDialog asks before a project's writes are armed again. That takes a
// protection away, so it is confirmed the way a removal is: by typing the name.
func (p *projectsScreen) allowWritesDialog(row projectRow) dialog {
	// The command asks before re-arming writes, and a run has no terminal to ask
	// on. This dialog is that question, so its answer is the --yes.
	args := nounArgs("project", "read-only", row.Name, "--off", "--yes")
	act := action{inv: Invocation{Args: args, Exclusive: true}, display: commandLine(args)}
	question := fmt.Sprintf("Allow writes to %s again?", row.Name)
	detail := "fft will send creates, updates and deletes to it again."
	return newTypeNameDialog(p.st, question, detail, row.Name, act.display, func() tea.Cmd {
		done := row.Name + " accepts writes again."
		if p.s.readOnlyFloor {
			// The project's own setting is off, but the session's floor is not, and a
			// notice that said only the first would promise writes that are refused.
			done = row.Name + " accepts writes again, but this session still refuses every write " +
				"(fft tui --read-only or FFT_READ_ONLY)."
		}
		return p.startReadOnly(act, row.Name, done)
	})
}

// startReadOnly runs a read-only change, and reloads the list either way.
func (p *projectsScreen) startReadOnly(act action, name, done string) tea.Cmd {
	return p.s.start(act, func(result Result) tea.Cmd {
		if result.ExitCode != exitcode.OK {
			p.fail("changing "+name, result)
		} else {
			p.succeed(done)
		}
		return p.reload()
	})
}

func (p *projectsScreen) removeDialog(row projectRow) dialog {
	args := nounArgs("project", "remove", row.Name, "--yes")
	act := action{inv: Invocation{Args: args, Exclusive: true}, display: commandLine(args)}
	question := fmt.Sprintf("Remove %s and its stored credentials?", row.Name)
	return newTypeNameDialog(p.st, question, "", row.Name, act.display, func() tea.Cmd {
		return p.s.start(act, func(result Result) tea.Cmd {
			if result.ExitCode != exitcode.OK {
				p.fail("removing "+row.Name, result)
				return p.reload()
			}
			p.succeed("Removed " + row.Name + ".")
			switch row.Name {
			case p.s.project:
				// The UI's choice is gone with it; fft's own resolution decides again.
				// A session working against the emulator stays there: it is the project
				// it would have gone back to that was removed, not the emulator.
				p.s.forgetProject()
				p.syncCurrent()
			case p.s.currentProject():
				// fft's own choice is gone; until the list says what it chooses now,
				// nothing known about the removed project may pass for the current one.
				p.s.forgetCurrent()
			}
			return tea.Batch(p.reload(), p.refreshStatus(false))
		})
	})
}

func (p *projectsScreen) refreshToken() tea.Cmd {
	act := p.s.scoped("auth", "refresh")
	act.inv.Exclusive = true
	p.succeed("Refreshing the token…")
	return p.s.start(act, func(result Result) tea.Cmd {
		if result.ExitCode != exitcode.OK {
			p.fail("refreshing the token", result)
		} else {
			p.succeed("Signed in again.")
		}
		return p.refreshStatus(false)
	})
}

func (p *projectsScreen) submitForm() tea.Cmd {
	form := p.form
	act := form.action()
	name := form.value(rowName)
	form.submitting = true
	form.failure = nil
	// See use: the add can take a while, and the emulator row is reachable while
	// it is in flight.
	asked := p.s.selections
	return p.s.start(act, func(result Result) tea.Cmd {
		return p.addFinished(form, name, asked, result)
	})
}

// addFinished takes result, the result of adding name from form. asked is how many
// choices of a project the user had made when it was submitted: one made since
// wins over the active project fft chose.
func (p *projectsScreen) addFinished(form *addForm, name string, asked uint64, result Result) tea.Cmd {
	form.submitting = false
	if result.ExitCode != exitcode.OK {
		form.failure = &failure{what: "adding " + name, result: result}
		return nil
	}
	// Only the form that was submitted may be answered with a question. One the
	// user has since closed, or replaced with another, has left the screen, and a
	// question asked in its place would take the keys of whatever came next.
	stillOpen := p.form == form
	if stillOpen {
		p.form = nil
	}

	var added projectRow
	// The table's summary is enough if the document cannot be read: the command
	// has already succeeded, and the list is about to be reloaded.
	_ = json.Unmarshal(result.Stdout, &added)

	if added.Active && p.s.project == "" && p.s.selections == asked && !p.s.usingEmulator() {
		// fft made it the active project, and the UI follows fft's choice — unless
		// the user has since chosen something else, or is working against the
		// emulator, in which case following it now would silently move the session
		// onto a tenant. Adding a project is not a request to leave the emulator,
		// and a first run with nothing configured is exactly when both happen at
		// once; the switch is offered below instead of made here.
		p.succeed("Added " + name + "; it is now the active project.")
		p.selectProject(name)
		return tea.Batch(p.reload(), p.warmUp())
	}

	if name == p.s.currentProject() {
		// A --force add under the name in use: the UI stays on it, but it may now
		// sign in as someone else, whose roles and token are not the old ones.
		p.s.forgetCurrent()
		p.succeed("Replaced " + name + ".")
		return tea.Batch(p.reload(), p.warmUp())
	}

	if p.s.usingEmulator() {
		// Said plainly, because fft may well have made it active and the table is
		// about to mark it so while the session goes on reaching the emulator.
		p.succeed("Added " + name + ", but this session is still using the emulator.")
		if !stillOpen {
			return p.reload()
		}
		p.dialog = armed(&confirmDialog{
			question: fmt.Sprintf("Switch to %s now?", name),
			detail:   "This session stops using the emulator, which goes on running.",
			command:  p.useAction(name).display,
			onYes:    func() tea.Cmd { return p.use(name) },
		}, p.s.now, true)
		return p.reload()
	}

	if !stillOpen {
		p.succeed("Added " + name + ". Select it and press enter to switch to it.")
		return p.reload()
	}
	p.succeed("Added " + name + ".")
	// The form was still open, so the question is in front of the user now, and
	// may meet a key meant for the form.
	p.dialog = armed(&confirmDialog{
		question: fmt.Sprintf("Switch to %s now?", name),
		command:  p.useAction(name).display,
		onYes:    func() tea.Cmd { return p.use(name) },
	}, p.s.now, true)
	return p.reload()
}

func (p *projectsScreen) bindings() []key.Binding {
	switch {
	case p.dialog != nil:
		return p.dialog.bindings()
	case p.form != nil:
		return p.form.bindings()
	}
	if p.emulator.open {
		return p.emulator.bindings()
	}
	keys := p.keys
	if p.s.headless {
		// The changes are refused here, so the help does not offer them — but the
		// emulator row is still selectable, and enter is what selects it.
		return []key.Binding{keys.up, keys.use, keys.refresh, keys.reload, keys.emulator}
	}
	return []key.Binding{keys.up, keys.use, keys.readOnly, keys.remove, keys.refresh, keys.add, keys.reload, keys.emulator}
}

func (p *projectsScreen) legend() []legendSection {
	keys := p.keys
	main := legendSection{entries: []legendEntry{
		{of: keys.up, desc: "select a project"},
		{of: keys.use, keys: "enter, u", desc: "use it (fft project use), or the emulator row to work offline"},
		{of: keys.readOnly, desc: "make it read-only, or allow writes again"},
		{of: keys.remove, desc: "remove it and its stored credentials"},
		{of: keys.refresh, desc: "sign in again now (fft auth refresh)"},
		{of: keys.add, desc: "add a project"},
		{of: keys.reload, desc: "read the list and the credentials again"},
		{of: keys.emulator, desc: "run the local offline emulator"},
	}}
	if p.s.headless {
		main.note = "Running from the environment: enter, u, r, d and a change nothing here, " +
			"except on the emulator row, which is not in the config file."
		// The add form never opens here; the emulator pane still does.
		return []legendSection{main, p.emulator.legend()}
	}
	form := newFormKeys()
	return []legendSection{main, {
		title:   "In the add form",
		compact: true,
		entries: []legendEntry{
			{of: form.next, keys: "tab/↓/enter", desc: "next field"},
			{of: form.prev, keys: "shift+tab/↑", desc: "previous field"},
			{of: form.toggle, desc: "switch a toggle"},
			{of: form.submit, desc: "add the project (so does enter on the last field)"},
			{of: form.cancel, desc: "cancel"},
		},
	}, p.emulator.legend()}
}

func (p *projectsScreen) equivalent() shellCommand {
	switch {
	case p.dialog != nil:
		return p.dialog.equivalent()
	case p.form != nil:
		return commandLine(p.form.args())
	case p.emulator.open:
		return p.emulator.equivalent()
	}
	if row, ok := p.selected(); ok {
		if row.emulator {
			// There is no `fft project use emulator` to show — it is not in the config
			// file. What a shell does instead is run the emulator and export the recipe.
			return p.emulator.equivalent()
		}
		if !p.s.headless {
			return p.useAction(row.Name).display
		}
	}
	return commandLine([]string{"project", "list"})
}

func (p *projectsScreen) view(width, height int) string {
	theme := p.st
	if p.dialog != nil {
		// A dialog has the keyboard, over the list and over the form alike, so it is
		// drawn in their place: first, where no height can cut it off.
		return strings.Join([]string{theme.title.Render("Projects"), "", p.dialog.view(theme, width, height-2)}, "\n")
	}
	if p.form != nil {
		return p.form.view(width)
	}
	if p.emulator.open {
		return p.emulator.view(width, height)
	}

	lines := []string{theme.title.Render("Projects")}
	if p.s.headless {
		lines = append(lines, theme.warnText.Render("Running from the environment: projects are read-only here."))
	}
	if p.s.usingEmulator() && !p.emulator.running() {
		lines = append(lines, theme.warnText.Render(
			"Using the emulator, which is not running: requests fail until it is started (e, then s)."))
	}
	lines = append(lines, "")

	switch {
	case !p.loaded && p.failure == nil:
		lines = append(lines, theme.dim.Render("Loading projects…"))
	default:
		// Said above the table rather than instead of it: once the list has been read,
		// the emulator row is still there, and it is the one thing a first run can
		// usefully press enter on. Only once it has been read — a list that could not
		// be read says nothing about what is configured, and the failure below says
		// what actually happened.
		if p.loaded && p.listed == 0 {
			lines = append(lines, "No projects are configured. Press a to add one.", "")
		}
		lines = append(lines, p.table(width)...)
	}

	lines = append(lines, "")
	if p.notice != "" {
		lines = append(lines, wrap(theme.okText.Render(output.SanitizeCell(p.notice)), width))
	}
	if p.refused {
		lines = append(lines, wrap(theme.warnText.Render("Nothing was sent: "+headlessExplanation), width))
	}
	if p.refusedEmulator {
		lines = append(lines, wrap(theme.warnText.Render("Nothing was sent: "+emulatorExplanation), width))
	}
	if p.failure != nil {
		lines = append(lines, p.failure.view(theme, width))
	}
	return strings.Join(lines, "\n")
}

// projectColumns ends in an unnamed one, which only the emulator row fills: it is
// not a configured project, and a table that did not say so would be offering a
// row that r and d refuse.
var projectColumns = []string{"NAME", "BASE URL", "EMAIL", "CREDENTIAL", "ACCESS", ""}

func (p *projectsScreen) table(width int) []string {
	current := p.s.currentProject()
	cells := make([][]string, 0, len(p.rows)+1)
	cells = append(cells, projectColumns)
	for _, row := range p.rows {
		name := "  " + row.Name
		if row.emulator && p.s.usingEmulator() || !row.emulator && row.Name == current {
			name = "* " + row.Name
		}
		access := "writable"
		if row.ReadOnly || p.s.readOnlyFloor {
			access = "read-only"
		}
		mark := ""
		if row.emulator {
			mark = "(emulator)"
		}
		cells = append(cells, []string{
			output.SanitizeCell(name),
			output.SanitizeCell(row.BaseURL),
			output.SanitizeCell(row.Email),
			output.SanitizeCell(row.Credential),
			access,
			mark,
		})
	}

	widths := make([]int, len(projectColumns))
	for _, row := range cells {
		for i, cell := range row {
			widths[i] = max(widths[i], ansi.StringWidth(cell))
		}
	}

	lines := make([]string, 0, len(cells))
	for i, row := range cells {
		var builder strings.Builder
		for j, cell := range row {
			builder.WriteString(cell)
			if j < len(row)-1 {
				builder.WriteString(strings.Repeat(" ", widths[j]-ansi.StringWidth(cell)+2))
			}
		}
		marker := "  "
		// Trimmed because the last column is empty on every row but the emulator's,
		// and a header line padded out to a column nothing in it fills is trailing
		// whitespace on every screen.
		line := strings.TrimRight(builder.String(), " ")
		switch {
		case i == 0:
			line = p.st.dim.Render(marker + line)
		case i-1 == p.cursor:
			line = p.st.selected.Render("> " + line)
		default:
			line = marker + line
		}
		lines = append(lines, clip(line, width))
	}
	return lines
}
