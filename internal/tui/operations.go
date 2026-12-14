package tui

import (
	"cmp"
	"fmt"
	"io"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/paginator"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// Column widths of the operations list. A tag or an id longer than its column is
// cut, and the describe view shows it whole.
const (
	opTagWidth = 26
	opIDWidth  = 36
)

// opHint is what the list knows about an operation beyond the API's description of
// it: how often this project has sent it, and which permissions the user appears
// to lack for it. Both come from the request history and the user's roles; while
// either is unknown its part of the hint is the zero value, and the list draws
// nothing for it.
type opHint struct {
	uses    int
	lacking []string
}

// noHints is the hint source while there is none.
func noHints(Operation) opHint { return opHint{} }

// navigator moves the UI between screens on a screen's behalf.
type navigator interface {
	// openRequest shows the Request screen with a form for operation.
	openRequest(operation Operation) tea.Cmd

	// openOperations shows the Operations screen.
	openOperations() tea.Cmd

	// openRequestScreen shows the Request screen as it was left.
	openRequestScreen() tea.Cmd

	// openResponse shows the Response screen with run id.
	openResponse(id RunID)

	// sendBody shows the Request screen with a form for operation holding body, and sends
	// it as the form would once nothing more is needed. from says where the body
	// came from, for the question asked before it is sent.
	sendBody(operation Operation, body []byte, from string) tea.Cmd

	// unsentForm names the Request screen's form and says what it holds that
	// replacing it with a form for body would lose; lost is "" when nothing.
	unsentForm(body []byte) (form, lost string)

	// openRecalled shows the Request screen with a form for operation, filled in with what
	// a recorded request gave it. Nothing is sent.
	openRecalled(operation Operation, prior recalled) tea.Cmd

	// templatesChanged says a template was saved or removed.
	templatesChanged()

	// showing reports whether scr is the screen on display.
	showing(scr screen) bool
}

// opItem is one operation in the list.
type opItem struct {
	op     Operation
	filter string
}

func (i opItem) FilterValue() string { return i.filter }

func newOpItem(operation Operation) opItem {
	// What a user remembers an operation by: its id, what it does, or the command
	// they would type.
	filter := operation.ID + " " + operation.Summary + " fft " + strings.Join(operation.Command.Path, " ")
	for _, cmd := range operation.Also {
		if cmd.Curated {
			filter += " fft " + strings.Join(cmd.Path, " ")
		}
	}
	return opItem{op: operation, filter: filter}
}

type operationKeys struct {
	up       key.Binding
	filter   key.Binding
	open     key.Binding
	describe key.Binding
	back     key.Binding
	clear    key.Binding
	accept   key.Binding
	cancel   key.Binding
}

func newOperationKeys() operationKeys {
	return operationKeys{
		up:       key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "select")),
		filter:   key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "search")),
		open:     key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "request")),
		describe: key.NewBinding(key.WithKeys("D"), key.WithHelp("D", "describe")),
		back:     key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
		clear:    key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "clear search")),
		accept:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "done")),
		cancel:   key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
	}
}

// operationsScreen lists every operation, grouped by tag, and searches them.
type operationsScreen struct {
	s    *session
	st   styles
	nav  navigator
	keys operationKeys
	list list.Model

	// describing is the operation whose description is open, nil when the list is
	// showing.
	describing *Operation

	// hint is where the list learns what it shows beyond the spec. See [opHint].
	hint func(Operation) opHint
}

func newOperationsScreen(shared *session, theme styles, nav navigator, cat Catalog) *operationsScreen {
	operations := &operationsScreen{s: shared, st: theme, nav: nav, keys: newOperationKeys(), hint: noHints}

	operationList := list.New(catalogItems(cat), opDelegate{o: operations}, 0, 0)
	operationList.SetShowTitle(false)
	operationList.SetShowHelp(false)
	operationList.SetStatusBarItemName("operation", "operations")
	operationList.Styles = listStyles(theme)
	operationList.FilterInput.Prompt = "Search: "
	operationList.FilterInput.SetStyles(operationList.Styles.Filter)
	if !theme.color {
		operationList.Paginator.Type = paginator.Arabic
	}
	// The UI's own keys decide quitting and help; the list's would act first.
	operationList.DisableQuitKeybindings()
	operationList.KeyMap.ForceQuit = key.NewBinding()
	operationList.KeyMap.ShowFullHelp = key.NewBinding()
	operationList.KeyMap.CloseFullHelp = key.NewBinding()
	operations.list = operationList
	return operations
}

// catalogItems is a list item for every operation of cat, group by group.
func catalogItems(cat Catalog) []list.Item {
	var items []list.Item
	if cat == nil {
		return items
	}
	for _, group := range cat.Groups() {
		for _, operation := range group.Operations {
			items = append(items, newOpItem(operation))
		}
	}
	return items
}

// listStyles are the list's styles in the UI's colours, or none.
func listStyles(theme styles) list.Styles {
	if theme.color {
		defaults := list.DefaultStyles(true)
		defaults.Filter = steadyCursor(defaults.Filter)
		return defaults
	}
	plain := list.Styles{
		TitleBar:  theme.dim.Padding(0, 0, 1, 2),
		StatusBar: theme.dim.Padding(0, 0, 1, 2),
		Filter:    plainInputStyles(),
		// Underlining is not colour: it still shows what matched.
		DefaultFilterCharacterMatch: theme.dim.Underline(true),
		PaginationStyle:             theme.dim.PaddingLeft(2),
		DividerDot:                  theme.dim.SetString(" • "),
	}
	return plain
}

func (o *operationsScreen) focused() bool {
	return o.list.FilterState() == list.Filtering
}

func (o *operationsScreen) selected() (Operation, bool) {
	item, ok := o.list.SelectedItem().(opItem)
	return item.op, ok
}

func (o *operationsScreen) update(message tea.Msg) tea.Cmd {
	keyMsg, isKey := message.(tea.KeyPressMsg)
	if !isKey {
		if o.focused() {
			// Pasted text is typed into the search.
			var cmd tea.Cmd
			o.list, cmd = o.list.Update(message)
			return cmd
		}
		return nil
	}

	if o.describing != nil {
		switch {
		case key.Matches(keyMsg, o.keys.back):
			o.describing = nil
		case key.Matches(keyMsg, o.keys.open):
			operation := *o.describing
			o.describing = nil
			return o.nav.openRequest(operation)
		}
		return nil
	}

	if !o.focused() {
		if cmd, handled := o.listKey(keyMsg); handled {
			return cmd
		}
	}

	var cmd tea.Cmd
	o.list, cmd = o.list.Update(keyMsg)
	return cmd
}

// listKey handles the keys the screen takes over the list's while no search has
// the keyboard, and reports whether the key was one of them.
func (o *operationsScreen) listKey(keyMsg tea.KeyPressMsg) (tea.Cmd, bool) {
	switch {
	case key.Matches(keyMsg, o.keys.open):
		if operation, ok := o.selected(); ok {
			return o.nav.openRequest(operation), true
		}
		return nil, true
	case key.Matches(keyMsg, o.keys.describe):
		if operation, ok := o.selected(); ok {
			o.describing = &operation
		}
		return nil, true
	}
	return nil, false
}

// receive takes the list's own messages: the result of a search, which it runs in
// the background.
func (o *operationsScreen) receive(message tea.Msg) tea.Cmd {
	if _, ok := message.(list.FilterMatchesMsg); !ok {
		return nil
	}
	var cmd tea.Cmd
	o.list, cmd = o.list.Update(message)
	return cmd
}

func (o *operationsScreen) bindings() []key.Binding {
	keys := o.keys
	switch {
	case o.describing != nil:
		return []key.Binding{keys.open, keys.back}
	case o.focused():
		return []key.Binding{keys.accept, keys.cancel}
	case o.list.FilterState() == list.FilterApplied:
		return []key.Binding{keys.up, keys.open, keys.describe, keys.filter, keys.clear}
	default:
		return []key.Binding{keys.up, keys.open, keys.describe, keys.filter}
	}
}

func (o *operationsScreen) legend() []legendSection {
	keys := o.keys
	return []legendSection{
		{entries: []legendEntry{
			{of: keys.up, desc: "select an operation"},
			{keys: "←/→, pgup/pgdn", desc: "previous or next page (so do h/l, b/f and u/d)"},
			{keys: "g/G, home/end", desc: "first or last operation"},
			{of: keys.open, desc: "open its request form"},
			{of: keys.describe, desc: "describe it: path, access, permissions, body, flags"},
			{of: keys.filter, desc: "search by operation id, summary or command"},
			{of: keys.clear, desc: "clear the search you kept"},
		}},
		{title: "While searching", compact: true, entries: []legendEntry{
			{of: keys.accept, keys: "enter/↑/↓", desc: "keep the search"},
			{of: keys.cancel, desc: "drop it"},
		}},
		{title: "In the description", compact: true, entries: []legendEntry{
			{of: keys.open, desc: "open the request form"},
			{of: keys.back, desc: "back to the list"},
		}},
	}
}

func (o *operationsScreen) equivalent() shellCommand {
	operation, ok := o.selected()
	if o.describing != nil {
		operation, ok = *o.describing, true
	}
	if !ok {
		return shellCommand{}
	}
	return o.s.displayFor(operation.Command.Path, o.s.project)
}

// resize tells the list the size of the body it is drawn in, below its title. The
// list pages by its own height, so it must know it before a key moves it.
func (o *operationsScreen) resize(width, height int) {
	if width > 0 && height > 0 && (o.list.Width() != width || o.list.Height() != max(height-2, 1)) {
		o.list.SetSize(width, max(height-2, 1))
	}
}

func (o *operationsScreen) view(width, _ int) string {
	if o.describing != nil {
		return o.describe(*o.describing, width)
	}

	title := o.st.title.Render("Operations")
	if o.s.readOnly() {
		title += "  " + o.st.dim.Render("read-only: a write marked "+lockBadge+" would be refused")
	}
	return title + "\n\n" + o.list.View()
}

// lockBadge marks a write that the current project or session refuses. It is two
// cells wide, like every emoji a terminal draws.
const lockBadge = "🔒"

// badges are an operation's markers, three cells wide: W for a write, and a lock
// for a write the current project or session refuses. Neither needs colour to be
// read.
func (o *operationsScreen) badges(operation Operation) string {
	switch {
	case !operation.Mutates:
		return "   "
	case o.s.readOnly():
		return "W" + lockBadge
	default:
		return "W  "
	}
}

// describe is the whole of what the UI knows about operation.
func (o *operationsScreen) describe(operation Operation, width int) string {
	theme := o.st
	clean := output.SanitizeCell
	lines := []string{
		theme.title.Render(clean(cmp.Or(operation.Summary, operation.ID))),
		"",
		clean(operation.Method + " " + operation.Path),
		"operation  " + clean(operation.ID),
		"tag        " + clean(operation.Tag),
		"command    " + o.s.displayFor(operation.Command.Path, "").String() + commandKind(operation.Command),
	}
	// fft api, which sends every operation, is not worth a line on each.
	for _, cmd := range operation.Also {
		if cmd.Curated {
			lines = append(lines, "also       "+o.s.displayFor(cmd.Path, "").String()+commandKind(cmd))
		}
	}

	switch {
	case !operation.Mutates:
		lines = append(lines, "access     read")
	case o.s.readOnly():
		lines = append(lines, "access     "+theme.warnText.Render("write — refused here: this project or session is read-only"))
	default:
		lines = append(lines, "access     write — sending it asks first")
	}
	if operation.Deprecated {
		lines = append(lines, theme.warnText.Render("deprecated: the API may remove it"))
	}

	perms := "none documented"
	if len(operation.Permissions) > 0 {
		perms = "any of " + clean(strings.Join(operation.Permissions, ", "))
	}
	lines = append(lines, "permission "+perms)

	switch cmd := operation.Command; {
	case !cmd.Body:
		lines = append(lines, "body       none")
	case cmd.BodyRequired:
		lines = append(lines, "body       required, as JSON on stdin")
	default:
		lines = append(lines, "body       optional, as JSON on stdin")
	}

	if args := operation.Command.Args; len(args) > 0 {
		lines = append(lines, "", theme.title.Render("Arguments"))
		for _, arg := range args {
			lines = append(lines, "  <"+clean(arg.Name)+">"+requiredMark(arg.Required))
		}
	}
	if flags := operation.Command.Flags; len(flags) > 0 {
		lines = append(lines, "", theme.title.Render("Flags"))
		for _, flag := range flags {
			lines = append(lines, clip("  "+describeFlagLine(flag), width))
		}
	}
	if operation.Description != "" {
		lines = append(lines, "", wrap(output.Sanitize(operation.Description), width))
	}
	return strings.Join(lines, "\n")
}

func commandKind(cmd Command) string {
	if cmd.Curated {
		return " (hand-written)"
	}
	return " (generated from the API's schema)"
}

func requiredMark(required bool) string {
	if required {
		return " (required)"
	}
	return ""
}

// describeFlagLine is a flag as the describe view and the form's hint show it.
func describeFlagLine(flag Flag) string {
	var builder strings.Builder
	builder.WriteString("--")
	builder.WriteString(flag.Name)
	builder.WriteByte(' ')
	builder.WriteString(kindName(flag.Kind))
	builder.WriteString(requiredMark(flag.Required))
	if flag.Usage != "" {
		builder.WriteString("  ")
		builder.WriteString(flag.Usage)
	}
	if len(flag.Enum) > 0 {
		builder.WriteString("  one of: ")
		builder.WriteString(strings.Join(flag.Enum, ", "))
	}
	if flag.Default != "" {
		builder.WriteString("  default: ")
		builder.WriteString(flag.Default)
	}
	return output.SanitizeCell(builder.String())
}

func kindName(kind FlagKind) string {
	switch kind {
	case FlagBool:
		return "on/off"
	case FlagInt:
		return "integer"
	case FlagFloat:
		return "number"
	case FlagDuration:
		return "duration"
	case FlagList:
		return "list"
	case FlagPairs:
		return "name=value pairs"
	default:
		return "text"
	}
}

// opDelegate draws one operation per line.
type opDelegate struct {
	o *operationsScreen
}

func (d opDelegate) Height() int                         { return 1 }
func (d opDelegate) Spacing() int                        { return 0 }
func (d opDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }

func (d opDelegate) Render(out io.Writer, model list.Model, index int, item list.Item) {
	it, ok := item.(opItem)
	if !ok {
		return
	}
	operations, operation := d.o, it.op
	theme := operations.st
	selected := index == model.Index()

	// A tag is written on the first row of its group, and on the first row of a
	// page, so that every page says which group it is in.
	tag := operation.Tag
	first := index == model.Paginator.Page*model.Paginator.PerPage
	if !first && index > 0 {
		if prev, ok := model.VisibleItems()[index-1].(opItem); ok && prev.op.Tag == tag {
			tag = ""
		}
	}

	hint := operations.hint(operation)
	star := ""
	if hint.uses > 0 {
		star = " ★" + strconv.Itoa(hint.uses)
	}

	marker := "  "
	if selected {
		marker = "> "
	}
	line := marker +
		pad(output.SanitizeCell(tag), opTagWidth) + " " +
		operations.badges(operation) + " " +
		pad(output.SanitizeCell(operation.ID), opIDWidth) +
		star + "  " +
		output.SanitizeCell(operation.Summary)
	command := "  fft " + output.SanitizeCell(strings.Join(operation.Command.Path, " "))

	line = clip(line+theme.dim.Render(command), model.Width())
	switch {
	case selected:
		line = theme.selected.Render(line)
	case len(hint.lacking) > 0:
		// A hint only: roles are scoped to facilities the list cannot see, so a
		// dimmed operation can still be sent.
		line = theme.dim.Render(line)
	}
	_, _ = fmt.Fprint(out, line)
}

// pad cuts text to width cells, or pads it to width with spaces.
func pad(text string, width int) string {
	text = ansi.Truncate(text, width, "…")
	return text + strings.Repeat(" ", max(width-ansi.StringWidth(text), 0))
}
