package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// screenNames are the screens in tab order; the number key for each is its
// position, counting from one.
var screenNames = []string{
	"Projects", "Operations", "Request", "Response", "Templates", "History", "Roles", "Components", "Network",
}

// The screens' positions in screenNames.
const (
	tabProjects = iota
	tabOperations
	tabRequest
	tabResponse
	tabTemplates
	tabHistory
	tabRoles
	tabComponents
	tabNetwork
)

// copier is a screen whose y copies something other than its command while it
// shows it: the path of a file it wrote, which is what the user wants next.
type copier interface {
	// copyText is what y copies, "" for the screen's command as usual.
	copyText() string
}

// screen is one tab of the UI.
type screen interface {
	// update handles a key, or text pasted while the screen is focused.
	update(message tea.Msg) tea.Cmd
	view(width, height int) string
	bindings() []key.Binding

	// legend is every key the screen takes, in each of its modes, with what it
	// does: the hint line shows the keys that work right now, the legend all of them.
	legend() []legendSection

	// equivalent is the fft command for what the screen's focused action would do.
	equivalent() shellCommand

	// focused reports whether a dialog or a text field has the keyboard, in which
	// case the global keys, but for ctrl+c, are the screen's to interpret.
	focused() bool
}

// receiver is a screen that takes messages other than keys: the results of work it
// started in the background. Every receiver is offered every such message, and
// ignores what is not its own.
type receiver interface {
	receive(message tea.Msg) tea.Cmd
}

// app is the root model: the tab bar, the screen underneath it, the in-flight
// panel, the status bar and the hint line.
type app struct {
	s          *session
	st         styles
	keys       globalKeys
	legendKeys legendKeys
	events     <-chan RunEvent

	spin     spinner.Model
	spinning bool

	width, height int

	current    int
	screens    []screen
	projects   *projectsScreen
	operations *operationsScreen
	request    *requestScreen
	response   *responseScreen
	templates  *templatesScreen
	history    *historyScreen
	roles      *rolesScreen
	components *componentsScreen
	network    *networkScreen

	panel     *runsPanel
	showPanel bool

	confirmQuit bool

	// legendOpen is set while the key legend is drawn in place of the screen, and
	// legendScroll is how far down it is scrolled.
	legendOpen   bool
	legendScroll int

	// flash is a one-keystroke message in the status bar, such as what y copied.
	flash string

	// background is the question about the terminal's background, whose answer
	// arrives among the keys.
	background backgroundQuery
}

func newApp(opts Options) *app {
	theme := newStyles(opts.Color)
	shared := newSession(opts, theme)

	model := &app{
		s:          shared,
		st:         theme,
		keys:       newGlobalKeys(),
		legendKeys: newLegendKeys(),
		events:     opts.Runner.Events(),
		spin:       spinner.New(spinner.WithSpinner(spinner.MiniDot)),
		panel:      newRunsPanel(shared),
	}
	model.projects = newProjectsScreen(shared, theme)
	model.operations = newOperationsScreen(shared, theme, model, opts.Catalog)
	model.request = newRequestScreen(shared, theme, model)
	model.response = newResponseScreen(shared, theme, opts.Catalog, model)
	model.templates = newTemplatesScreen(shared, theme, model, opts.Catalog)
	model.history = newHistoryScreen(shared, theme, model, opts.Catalog, opts.History)
	model.roles = newRolesScreen(shared, theme, opts.Catalog)
	model.components = newComponentsScreen(shared, theme)
	model.network = newNetworkScreen(shared, theme)
	model.operations.hint = model.hint
	// The emulator is a component, and the pane that runs it asks this screen
	// whether it is installed rather than reading the list a second time.
	model.projects.setComponents(model.components)
	model.screens = []screen{
		model.projects,
		model.operations,
		model.request,
		model.response,
		model.templates,
		model.history,
		model.roles,
		model.components,
		model.network,
	}
	return model
}

// hint is what the Operations list shows beside operation: how often it was sent to the
// current project, and what the user appears to lack for it.
func (m *app) hint(operation Operation) opHint {
	return opHint{uses: m.history.usesOf(operation.ID), lacking: m.s.lacking(operation)}
}

var _ navigator = (*app)(nil)

func (m *app) openOperations() tea.Cmd {
	m.current = tabOperations
	return nil
}

func (m *app) openRequest(operation Operation) tea.Cmd {
	m.request.open(operation)
	m.current = tabRequest
	return nil
}

func (m *app) openRequestScreen() tea.Cmd {
	m.current = tabRequest
	return nil
}

func (m *app) sendBody(operation Operation, body []byte, from string) tea.Cmd {
	m.current = tabRequest
	return m.request.sendBody(operation, body, from)
}

func (m *app) unsentForm(body []byte) (form, lost string) {
	return m.request.unsent(body)
}

func (m *app) openRecalled(operation Operation, prior recalled) tea.Cmd {
	m.request.openRecalled(operation, prior)
	m.current = tabRequest
	return nil
}

func (m *app) templatesChanged() {
	m.templates.changed()
}

func (m *app) openResponse(id RunID) {
	m.response.show(id)
	m.current = tabResponse
	// What was asked for is drawn, and what is drawn has the keyboard.
	m.showPanel = false
}

func (m *app) showing(scr screen) bool {
	return m.screens[m.current] == scr && !m.showPanel && !m.confirmQuit && !m.legendOpen
}

func (m *app) Init() tea.Cmd {
	cmds := []tea.Cmd{waitForEvent(m.events), m.projects.init()}
	// Only the colours depend on the answer, and a terminal that answers after fft
	// has exited prints the reply at the shell's prompt: without colour, nothing
	// is asked.
	if m.st.color {
		m.background.ask(m.s.now())
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	return tea.Batch(cmds...)
}

func (m *app) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = message.Width, message.Height
	case runEventMsg:
		if message.State == RunDone && message.Result.Recorded {
			// Recorded before the runner says it is done.
			m.history.runFinished()
		}
		m.response.observe(RunEvent(message))
		cmds = append(cmds, m.s.handle(RunEvent(message)), waitForEvent(m.events))
	case tea.BackgroundColorMsg:
		m.background.answered()
		m.st.hint = newHintStyles(m.st.color, message.IsDark())
	case uv.UnknownEvent:
		// Bubble Tea hands on what the terminal reader could not decode as is.
		m.background.unknown(message, m.s.now())
	case runnerClosedMsg:
		// The runner is shut down only as the UI goes; there is nothing left to wait for.
	case spinner.TickMsg:
		if m.s.runs.inFlight() == 0 {
			// Dropping the tick stops the spinner; the next run starts it again.
			m.spinning = false
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(message)
		cmds = append(cmds, cmd)
	case tea.KeyPressMsg:
		if key.Matches(message, m.keys.forceQ) || !m.background.swallow(message, m.s.now()) {
			cmds = append(cmds, m.key(message))
		}
	case tea.PasteMsg:
		// A paste is typing, so it goes where typing goes: to a focused field. With
		// nothing focused, pasted text would be read as a burst of commands.
		switch m.owner() {
		case ownerFocused:
			cmds = append(cmds, m.screens[m.current].update(message))
		case ownerQuestion:
			cmds = append(cmds, m.s.answerWith(message))
		}
	default:
		cmds = append(cmds, m.broadcast(message)...)
	}

	if m.s.runs.inFlight() > 0 && !m.spinning {
		m.spinning = true
		cmds = append(cmds, m.spin.Tick)
	}
	// A question is armed from the moment it is what the user sees, which may be
	// long after it arrived.
	if m.owner() == ownerQuestion {
		m.s.asking().dialog.arm()
	}
	m.operations.resize(m.width, m.bodyHeight(m.hintLine()))
	cmds = append(cmds, m.readShown())
	m.history.sync()
	return m, tea.Batch(cmds...)
}

// broadcast hands a message no case of Update claims to every screen that listens
// for one.
func (m *app) broadcast(message tea.Msg) []tea.Cmd {
	var cmds []tea.Cmd
	for _, scr := range m.screens {
		if listener, ok := scr.(receiver); ok {
			cmds = append(cmds, listener.receive(message))
		}
	}
	return cmds
}

// readShown reads what the screen on display shows and is not current: the
// templates, the history, the user's roles, the installed components. Each is read
// when somebody looks, not when the UI starts, and read again once it may have
// changed — after a run for the history, after a project switch for the roles.
func (m *app) readShown() tea.Cmd {
	switch m.screens[m.current] {
	case m.templates:
		return m.templates.shown()
	case m.operations:
		return tea.Batch(m.roles.want(), m.history.want())
	case m.request:
		return m.roles.want()
	case m.history:
		return m.history.want()
	case m.roles:
		return m.roles.want()
	case m.components:
		return m.components.want()
	case m.network:
		return m.network.want()
	}
	return nil
}

// bodyHeight is how many rows the screen gets under the tabs and above the status
// bar and hint, which may take several rows: none on a terminal too small for
// more than those.
func (m *app) bodyHeight(hint string) int {
	return max(m.height-3-lipgloss.Height(hint), 0)
}

// ruleMinBody is the fewest body rows the rule above the hint is drawn beside. The
// rule is only a divider, and a short terminal needs the row more.
const ruleMinBody = 8

// hintLine is the keys that work right now, on as many rows as they need, under a
// rule that sets them apart from the status bar.
func (m *app) hintLine() string {
	return m.hintLineOf(m.bindings())
}

func (m *app) hintLineOf(help helpKeys) string {
	hint := hintView(m.st, m.width, help)
	if m.width <= 0 || m.height-3-lipgloss.Height(hint)-1 < ruleMinBody {
		return hint
	}
	return m.st.hint.rule.Render(strings.Repeat("─", m.width)) + "\n" + hint
}

// keyOwner is the part of the UI the next key goes to.
type keyOwner int

const (
	// ownerScreen is the screen, under the global keys.
	ownerScreen keyOwner = iota
	// ownerPanel is the command panel, under the global keys.
	ownerPanel
	// ownerFocused is a dialog or a form on the screen: its own keys, and ctrl+c.
	ownerFocused
	// ownerQuestion is a question a running command asks: its own keys, and ctrl+c.
	ownerQuestion
	// ownerLegend is the key legend: its own keys, and quit.
	ownerLegend
	// ownerQuit is the question whether to quit.
	ownerQuit
)

// owner decides who has the keyboard. The key handling, the body, the hint line
// and the status bar all ask it, so that whatever takes the next key is what is
// drawn: a question the user cannot see must never be one a keystroke answers.
//
// A command's question comes when the command gets to it, not when the user asks
// for it, so it waits behind whatever the user is in the middle of: a field being
// typed into, a dialog, the open command panel, where the run shows as waiting.
// Whatever screen is underneath, it is asked as soon as none of those is open.
func (m *app) owner() keyOwner {
	switch {
	case m.confirmQuit:
		return ownerQuit
	case m.legendOpen:
		return ownerLegend
	case m.screens[m.current].focused():
		return ownerFocused
	case m.showPanel:
		return ownerPanel
	case m.s.asking() != nil:
		return ownerQuestion
	default:
		return ownerScreen
	}
}

func (m *app) key(keyMessage tea.KeyPressMsg) tea.Cmd {
	m.flash = ""
	scr := m.screens[m.current]

	switch m.owner() {
	case ownerQuit:
		switch {
		case key.Matches(keyMessage, yesKey), key.Matches(keyMessage, m.keys.forceQ):
			return tea.Quit
		case key.Matches(keyMessage, noKey):
			m.confirmQuit = false
		}
		return nil
	case ownerFocused:
		if key.Matches(keyMessage, m.keys.forceQ) {
			return m.quit()
		}
		return scr.update(keyMessage)
	case ownerQuestion:
		if key.Matches(keyMessage, m.keys.forceQ) {
			return m.quit()
		}
		return m.s.answerWith(keyMessage)
	case ownerLegend:
		return m.legendKey(keyMessage)
	}

	switch {
	case key.Matches(keyMessage, m.keys.quit):
		return m.quit()
	case key.Matches(keyMessage, m.keys.help):
		m.legendOpen, m.legendScroll = true, 0
	case key.Matches(keyMessage, m.keys.runs):
		m.showPanel = !m.showPanel
	case key.Matches(keyMessage, m.keys.copy):
		return m.copyEquivalent()
	case key.Matches(keyMessage, m.keys.next):
		m.current = (m.current + 1) % len(m.screens)
	case key.Matches(keyMessage, m.keys.prev):
		m.current = (m.current + len(m.screens) - 1) % len(m.screens)
	case key.Matches(keyMessage, m.keys.projects):
		// Projects is where a project is switched; a picker of its own can come later.
		m.current = tabProjects
		m.showPanel = false
	default:
		return m.screenKey(scr, keyMessage)
	}
	return nil
}

// screenKey handles a key none of the global ones match: a screen's number, else
// the runs panel's key while it is open, else the screen's own.
func (m *app) screenKey(scr screen, keyMessage tea.KeyPressMsg) tea.Cmd {
	for i, binding := range m.keys.screens {
		if key.Matches(keyMessage, binding) {
			m.current = i
			return nil
		}
	}
	// An open panel has the keyboard, so that its c cancels a run rather than
	// meaning whatever c means on the screen underneath.
	if m.showPanel {
		switch m.panel.update(keyMessage) {
		case panelClose:
			m.showPanel = false
		case panelOpen:
			m.openResponse(m.panel.selected().id)
		}
		return nil
	}
	return scr.update(keyMessage)
}

// legendKey handles a key while the legend is open. It swallows every key it does
// not know: the legend covers the screen, and a key must not act on what the user
// cannot see.
func (m *app) legendKey(keyMessage tea.KeyPressMsg) tea.Cmd {
	keys := m.legendKeys
	switch {
	case key.Matches(keyMessage, keys.close):
		m.legendOpen = false
	case key.Matches(keyMessage, m.keys.quit):
		return m.quit()
	case key.Matches(keyMessage, keys.up):
		m.scrollLegend(-1)
	case key.Matches(keyMessage, keys.down):
		m.scrollLegend(1)
	case key.Matches(keyMessage, keys.pageUp):
		m.scrollLegend(-max(m.legendHeight()-2, 1))
	case key.Matches(keyMessage, keys.pageDn):
		m.scrollLegend(max(m.legendHeight()-2, 1))
	}
	return nil
}

// quit leaves at once when nothing is running, and asks first when something is:
// leaving cancels it, and a write that is cancelled may or may not have landed.
func (m *app) quit() tea.Cmd {
	if m.s.runs.inFlight() == 0 {
		return tea.Quit
	}
	m.confirmQuit = true
	return nil
}

// equivalent is the command the part of the UI with the keyboard stands for. A
// focused dialog or form shows its own, and the quit question and the legend stand
// for none: while they are open, y copies nothing.
func (m *app) equivalent() shellCommand {
	switch m.owner() {
	case ownerPanel:
		return m.panel.equivalent()
	case ownerScreen:
		return m.screens[m.current].equivalent()
	default:
		return shellCommand{}
	}
}

// copyEquivalent puts the focused action's fft command on the clipboard, through
// the terminal (OSC 52), so that it works over SSH too.
func (m *app) copyEquivalent() tea.Cmd {
	if copyable, ok := m.screens[m.current].(copier); ok && m.owner() == ownerScreen {
		if text := copyable.copyText(); text != "" {
			m.flash = "Copied: " + output.SanitizeCell(text)
			return tea.SetClipboard(text)
		}
	}
	equivalent := m.equivalent()
	switch {
	case equivalent.empty():
		m.flash = "Nothing to copy here."
		return nil
	case equivalent.unportable:
		m.flash = "This command cannot be copied safely: a value holds a quote, a backslash or a " +
			"control character that shells do not all read the same way."
		return nil
	}
	m.flash = "Copied: " + equivalent.line
	return tea.SetClipboard(equivalent.line)
}

// bindings is what the hint line offers. While a dialog, a form or the quit
// question has the keyboard, the global keys do nothing, so only its own keys are
// shown: a hint that offered y to copy under a dialog whose y means yes would be
// advertising the wrong one. For the same reason ? is offered only where it opens
// the legend, and inside the legend as what closes it.
func (m *app) bindings() helpKeys {
	switch m.owner() {
	case ownerQuit:
		return helpKeys{local: []key.Binding{yesKey, noKey}}
	case ownerFocused:
		return helpKeys{local: m.screens[m.current].bindings()}
	case ownerQuestion:
		return helpKeys{local: m.s.asking().dialog.bindings()}
	case ownerLegend:
		return m.legendBindings(m.legendScrolls())
	case ownerPanel:
		return helpKeys{local: m.panel.bindings(), global: m.keys.bindings()}
	default:
		return helpKeys{local: m.screens[m.current].bindings(), global: m.keys.bindings()}
	}
}

func (m *app) View() tea.View {
	tabs := m.tabBar()
	status := m.statusBar()
	hint := m.hintLine()

	// Tabs, a blank line, the body, the status bar and the hint. On a terminal too
	// small for all of it the body gets nothing, and the frame loses rows from the
	// top (chromeOnly), so that nothing is ever drawn past the last row.
	bodyHeight := m.bodyHeight(hint)

	owner := m.owner()
	var body string
	switch owner {
	case ownerQuit:
		body = m.quitDialog()
	case ownerQuestion:
		body = m.s.asking().dialog.view(m.st, m.width, bodyHeight)
	case ownerLegend:
		body = m.legendView(m.legendHeight())
	default:
		body = m.screens[m.current].view(m.width, bodyHeight)
	}

	// The panel is drawn only while it has the keyboard: under a focused dialog it
	// would take half the body, and could cut off the very question being asked.
	if owner == ownerPanel {
		body = m.withPanel(body, bodyHeight)
	}

	var content string
	switch {
	case m.height > 0 && owner == ownerLegend && m.legendHeight() > bodyHeight:
		// Too short for the legend beside the chrome: it takes the terminal, and its
		// title says how to close it.
		content = fit(body, m.height)
	case m.height > 0 && owner >= ownerFocused && lipgloss.Height(body) > bodyHeight:
		// A question that does not fit beside the chrome gets the whole terminal:
		// the tabs and the help can go, the question the next key answers cannot.
		content = fit(body, m.height)
	case m.height > 0 && bodyHeight > 0:
		content = strings.Join([]string{tabs, "", fit(body, bodyHeight), status, hint}, "\n")
	case m.height > 0:
		content = chromeOnly(m.height, tabs, status, hint)
	default:
		content = strings.Join([]string{tabs, "", body, status, hint}, "\n")
	}

	view := tea.NewView(content)
	// The alternate screen gives the shell's scrollback back untouched on exit.
	view.AltScreen = true
	view.WindowTitle = "fft"
	return view
}

// chromeOnly draws the frame of a terminal with no row left for the body, within
// height rows. What cannot fit goes from the top: the blank row, the tabs, the
// status bar, then the hint's rows, the screen's keys before the global ones. The
// hint's last row, which says where every other key is listed, goes last.
func chromeOnly(height int, tabs, status, hint string) string {
	rows := slices.Concat([]string{status}, strings.Split(hint, "\n"))
	switch free := height - len(rows); {
	case free >= 2:
		rows = slices.Concat([]string{tabs, ""}, rows)
	case free == 1:
		rows = slices.Concat([]string{tabs}, rows)
	default:
		rows = rows[len(rows)-height:]
	}
	return fit(strings.Join(rows, "\n"), height)
}

// withPanel puts the command panel under body, both within bodyHeight rows. The
// panel keeps its rows first: it is what has the keyboard.
func (m *app) withPanel(body string, bodyHeight int) string {
	if m.height <= 0 {
		return body + "\n" + m.panel.view(m.st, m.spin.View(), m.width, 5)
	}
	panelHeight := min(max(bodyHeight/2, 5), bodyHeight)
	panel := fit(m.panel.view(m.st, m.spin.View(), m.width, panelHeight), panelHeight)
	above := bodyHeight - panelHeight
	if above <= 0 {
		return panel
	}
	return fit(body, above) + "\n" + panel
}

func (m *app) tabBar() string {
	tabs := make([]string, len(screenNames))
	for i, name := range screenNames {
		label := fmt.Sprintf("%d %s", i+1, name)
		if i == m.current {
			tabs[i] = m.st.activeTab.Render("[" + label + "]")
		} else {
			tabs[i] = m.st.tab.Render(" " + label + " ")
		}
	}
	return clip(lipgloss.JoinHorizontal(lipgloss.Top, tabs...), m.width)
}

func (m *app) statusBar() string {
	project := m.s.currentProject()
	switch {
	case m.s.usingEmulator():
		// Named by where it is, not by a name: the emulator is not a project, and the
		// bar must not read like one the user could switch back to by name.
		project = "emulator (" + m.s.emulator + ")"
	case project == "":
		project = "no project"
	case m.s.headless && m.s.project == "":
		project += " (environment)"
	}
	parts := []string{"fft", output.SanitizeCell(project)}
	if m.s.readOnly() {
		parts = append(parts, m.st.badge.Render("RO"))
	}
	// The token's state is read from a command's JSON, like any other response.
	parts = append(parts, output.SanitizeCell(m.s.status.tokenSummary(m.s.now())))
	if running := m.s.runs.inFlight(); running > 0 {
		parts = append(parts, fmt.Sprintf("%s %d running", m.spin.View(), running))
	}
	if waiting := len(m.s.questions); waiting > 0 {
		parts = append(parts, m.st.warnText.Render(fmt.Sprintf("%d waiting for your answer", waiting)))
	}
	left := " " + strings.Join(parts, " · ")

	right := m.flash
	if right == "" {
		if equivalent := m.equivalent(); !equivalent.empty() {
			right = "$ " + equivalent.String()
		}
	}
	line := left
	if right != "" {
		line += "   " + output.SanitizeCell(right)
	}
	line = clip(line, m.width)
	if m.width > 0 {
		return m.st.statusBar.Width(m.width).Render(line)
	}
	return m.st.statusBar.Render(line)
}

func (m *app) quitDialog() string {
	running := m.s.runs.inFlight()
	noun := "commands are"
	if running == 1 {
		noun = "command is"
	}
	confirm := &confirmDialog{
		question: fmt.Sprintf("%d %s still running. Quit and cancel them?", running, noun),
		detail:   "A write that is cancelled may already have reached the tenant.",
	}
	if m.network.crawl != 0 {
		// An hour of reading is not lost: the journal keeps it.
		confirm.detail += " A snapshot that is stopped can be resumed: press 9, then r."
	}
	return confirm.view(m.st, m.width, 0)
}

// fit makes text exactly height lines tall: cut when it is longer, padded when it is
// shorter, so that what comes after it stays where it is.
func fit(text string, height int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > height {
		lines = lines[:max(height, 0)]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}
