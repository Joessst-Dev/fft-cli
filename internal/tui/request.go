package tui

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// requestField is one row of the request form: a positional argument or a flag.
type requestField struct {
	arg   *Arg
	flag  *Flag
	input textinput.Model

	// switched is what an on/off field says. Unset sends nothing, and leaves the
	// command's default; off sends --name=false, which a generated command passes
	// on to the API as an explicit false.
	switched switchState
}

// switchState is the value of an on/off field.
type switchState int

const (
	switchUnset switchState = iota
	switchOn
	switchOff
)

// next is the state space moves to: unset, on, off, and round again.
func (s switchState) next() switchState { return (s + 1) % 3 }

func (f *requestField) label() string {
	if f.arg != nil {
		return "<" + f.arg.Name + ">"
	}
	return "--" + f.flag.Name
}

func (f *requestField) required() bool {
	if f.arg != nil {
		return f.arg.Required
	}
	return f.flag.Required
}

func (f *requestField) toggle() bool { return f.flag != nil && f.flag.Kind == FlagBool }

func (f *requestField) value() string { return strings.TrimSpace(f.input.Value()) }

type requestKeys struct {
	up     key.Binding
	down   key.Binding
	edit   key.Binding
	toggle key.Binding
	editor key.Binding
	send   key.Binding
	save   key.Binding
	clear  key.Binding
	back   key.Binding

	done     key.Binding
	next     key.Binding
	prev     key.Binding
	revert   key.Binding
	sendEdit key.Binding
}

func newRequestKeys() requestKeys {
	return requestKeys{
		up:     key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "select")),
		down:   key.NewBinding(key.WithKeys("down", "j")),
		edit:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "edit")),
		toggle: key.NewBinding(key.WithKeys("space"), key.WithHelp("space", "on/off/unset")),
		editor: key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit body")),
		send:   key.NewBinding(key.WithKeys("s", "ctrl+s"), key.WithHelp("s", "send")),
		save:   key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "save as template")),
		clear:  key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "clear")),
		back:   key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "operations")),

		done:     key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "done")),
		next:     key.NewBinding(key.WithKeys("tab", "down"), key.WithHelp("tab", "next")),
		prev:     key.NewBinding(key.WithKeys("shift+tab", "up")),
		revert:   key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "undo")),
		sendEdit: key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "send")),
	}
}

// requestScreen is a form for one operation, built from its command's arguments
// and flags. What it sends is that command line, with the body on stdin.
type requestScreen struct {
	s    *session
	st   styles
	nav  navigator
	keys requestKeys

	op     *Operation
	fields []*requestField
	cursor int

	// editing is set while the selected field has the keyboard; before is what it
	// held when editing started, for esc to put back.
	editing bool
	before  string

	// body is the request body, nil when there is none to send. example is a
	// sample the command printed, kept so that e does not ask for it twice.
	body    []byte
	example []byte

	// from says where body came from — a saved template — for the question
	// asked before it is sent; "" once it is the user's own.
	from string

	// busy is set while the example is being fetched or the editor is open, so
	// that e does not open a second one.
	busy bool

	// gen counts the forms opened. An answer that arrives for an earlier one is
	// about a form that is gone.
	gen uint64

	dialog   dialog
	notice   string
	problems []string
	failure  *failure

	// notes are what a command the form ran said on stderr beside succeeding.
	notes []string

	// sent is the command line and body the form last sent, and saved the body it
	// last saved as a template: work in either is not lost with the form.
	sent  *sentForm
	saved []byte

	// recalled is the command line the form was filled in with from the history,
	// nil for a form the user filled in. Those values are not the user's work
	// until they change one.
	recalled []string
}

// sentForm is what the form held when it was sent.
type sentForm struct {
	args []string
	body []byte
}

func newRequestScreen(shared *session, theme styles, nav navigator) *requestScreen {
	return &requestScreen{s: shared, st: theme, nav: nav, keys: newRequestKeys()}
}

// open replaces the form with one for operation.
func (r *requestScreen) open(operation Operation) {
	r.gen++
	r.op = &operation
	r.fields = nil
	r.cursor, r.editing = 0, false
	r.body, r.example, r.busy, r.from = nil, nil, false, ""
	r.sent, r.saved, r.recalled = nil, nil, nil
	r.dialog, r.notice, r.problems, r.failure, r.notes = nil, "", nil, nil, nil

	for i := range operation.Command.Args {
		r.fields = append(r.fields, r.newField(&operation.Command.Args[i], nil))
	}
	for i := range operation.Command.Flags {
		r.fields = append(r.fields, r.newField(nil, &operation.Command.Flags[i]))
	}
}

func (r *requestScreen) newField(arg *Arg, flag *Flag) *requestField {
	in := formInput(r.st)
	if flag != nil {
		in.Placeholder = placeholderFor(*flag)
	} else {
		in.Placeholder = arg.Name
	}
	return &requestField{arg: arg, flag: flag, input: in}
}

// placeholderFor is the hint an empty field shows: what the command does without
// it, or what kind of value it takes.
func placeholderFor(flag Flag) string {
	hint := kindName(flag.Kind)
	switch {
	case len(flag.Enum) > 0:
		hint = strings.Join(flag.Enum, " | ")
	case flag.Kind == FlagBool:
		hint = "unset"
	case flag.Kind == FlagList:
		hint = "comma-separated"
	case flag.Kind == FlagPairs:
		hint = "name=value, comma-separated"
	}
	if flag.Default != "" {
		hint += ", default " + flag.Default
	}
	return output.SanitizeCell(hint)
}

func (r *requestScreen) focused() bool { return r.editing || r.dialog != nil }

func (r *requestScreen) selected() *requestField {
	field, _ := pick(r.fields, &r.cursor)
	return field
}

func (r *requestScreen) update(message tea.Msg) tea.Cmd {
	if r.dialog != nil {
		return updateDialog(&r.dialog, message)
	}
	if r.op == nil {
		return nil
	}
	if r.editing {
		return r.editKey(message)
	}
	keyMsg, isKey := message.(tea.KeyPressMsg)
	if !isKey {
		return nil
	}

	switch {
	case key.Matches(keyMsg, r.keys.up):
		r.cursor--
		r.selected()
	case key.Matches(keyMsg, r.keys.down):
		r.cursor++
		r.selected()
	case key.Matches(keyMsg, r.keys.toggle):
		if field := r.selected(); field != nil && field.toggle() {
			field.switched = field.switched.next()
		}
	case key.Matches(keyMsg, r.keys.edit):
		field := r.selected()
		switch {
		case field == nil:
		case field.toggle():
			field.switched = field.switched.next()
		default:
			r.editing, r.before = true, field.input.Value()
			return field.input.Focus()
		}
	case key.Matches(keyMsg, r.keys.clear):
		if field := r.selected(); field != nil {
			field.input.SetValue("")
			field.switched = switchUnset
		}
	case key.Matches(keyMsg, r.keys.editor):
		return r.editBody()
	case key.Matches(keyMsg, r.keys.send):
		return r.send()
	case key.Matches(keyMsg, r.keys.save):
		r.askTemplateName()
	case key.Matches(keyMsg, r.keys.back):
		return r.nav.openOperations()
	}
	return nil
}

// editKey handles a key or a paste while a field has the keyboard.
func (r *requestScreen) editKey(message tea.Msg) tea.Cmd {
	field := r.selected()
	if keyMsg, isKey := message.(tea.KeyPressMsg); isKey {
		switch {
		case key.Matches(keyMsg, r.keys.done):
			r.stopEditing()
			return nil
		case key.Matches(keyMsg, r.keys.revert):
			field.input.SetValue(r.before)
			r.stopEditing()
			return nil
		case key.Matches(keyMsg, r.keys.sendEdit):
			r.stopEditing()
			return r.send()
		case key.Matches(keyMsg, r.keys.next), key.Matches(keyMsg, r.keys.prev):
			return r.editAdjacent(keyMsg)
		}
	}
	// A copied value brings its line break along, which no argument wants.
	message = trimPaste(message)
	var cmd tea.Cmd
	field.input, cmd = field.input.Update(message)
	return cmd
}

// editAdjacent moves the keyboard from the field being edited to the next or the
// previous one.
func (r *requestScreen) editAdjacent(keyMsg tea.KeyPressMsg) tea.Cmd {
	r.stopEditing()
	if key.Matches(keyMsg, r.keys.next) {
		r.cursor++
	} else {
		r.cursor--
	}
	// An on/off row takes no typing, so the form stops there.
	if next := r.selected(); next != nil && !next.toggle() {
		r.editing, r.before = true, next.input.Value()
		return next.input.Focus()
	}
	return nil
}

func (r *requestScreen) stopEditing() {
	r.editing = false
	if field := r.selected(); field != nil {
		field.input.Blur()
	}
}

// editBody opens the body in the user's editor, starting from the body so far,
// else from the command's own example, else from the operation's sample.
func (r *requestScreen) editBody() tea.Cmd {
	cmd := r.op.Command
	switch {
	case !cmd.Body:
		r.say(fmt.Sprintf("fft %s takes no request body.", strings.Join(cmd.Path, " ")))
		return nil
	case r.busy:
		return nil
	case r.body != nil:
		return r.launchEditor(r.body)
	case r.example != nil:
		return r.launchEditor(r.example)
	case !cmd.Example:
		return r.launchEditor([]byte(sampleOf(*r.op)))
	}

	// The command prints an example of its own, and the form's flags may shape it:
	// fft connection create --type CUSTOMER prints a customer connection.
	args := r.exampleArgs()
	act := action{inv: Invocation{Args: args}, display: commandLine(args)}
	gen := r.gen
	r.busy = true
	r.say("Fetching the example body…")
	return r.s.start(act, func(result Result) tea.Cmd {
		if gen != r.gen {
			return nil
		}
		r.busy = false
		example := result.Stdout
		note := ""
		if result.ExitCode != exitcode.OK || !json.Valid(example) {
			example = []byte(sampleOf(*r.op))
			note = "The command did not print an example, so this is the operation's sample body."
		}
		r.example = example
		// Only onto the screen that asked, while nothing else has the keyboard: an
		// editor that opened over another screen would take a keystroke meant for it.
		if !r.nav.showing(r) || r.focused() {
			r.say("The example body is ready: press e to edit it.")
			return nil
		}
		cmd := r.launchEditor(example)
		if note != "" && r.failure == nil {
			r.say(note)
		}
		return cmd
	})
}

// exampleArgs is the command line that prints the command's own example: its
// arguments, and those of its flags that may go with --example.
func (r *requestScreen) exampleArgs() []string {
	args := slices.Clone(r.op.Command.Path)
	for _, field := range r.fields {
		if field.flag != nil && !field.flag.WithExample {
			continue
		}
		args = append(args, r.fieldArgs(field)...)
	}
	return append(args, "--example")
}

func sampleOf(operation Operation) string {
	if operation.SampleBody != "" {
		return operation.SampleBody
	}
	return "{}\n"
}

func (r *requestScreen) launchEditor(body []byte) tea.Cmd {
	cmd, err := r.s.openEditor(body, r.gen)
	if err != nil {
		r.fail("opening the editor", err)
		return nil
	}
	r.busy = true
	return cmd
}

// receive takes the editor's exit.
func (r *requestScreen) receive(message tea.Msg) tea.Cmd {
	done, ok := message.(editorDoneMsg)
	if !ok {
		return nil
	}
	// The file goes whatever becomes of its contents.
	body, err := r.s.finishEditing(done)
	if done.gen != r.gen {
		return nil
	}
	r.busy = false
	if err != nil {
		r.fail("editing the body", err)
		return nil
	}

	r.problems = nil
	if !bytes.Equal(body, r.body) {
		r.from = ""
	}
	switch {
	case len(bytes.TrimSpace(body)) == 0:
		r.body = nil
		r.say("The body is empty, so none will be sent.")
	case !json.Valid(body):
		// Kept, so that the next e reopens it rather than losing the edit.
		r.body = body
		r.problems = []string{"the body is not valid JSON: press e to fix it"}
	default:
		r.body = body
		r.say("The body is ready to send.")
	}
	return nil
}

func (r *requestScreen) say(notice string) {
	r.notice, r.failure, r.notes = notice, nil, nil
}

func (r *requestScreen) fail(what string, err error) {
	r.notice = ""
	r.failure = &failure{what: what, result: errorResult(err)}
}

// validate finds what the command would refuse, so that the form can say so before
// anything runs. It is a courtesy: the command checks again.
func (r *requestScreen) validate() []string {
	var check requestCheck
	for _, field := range r.fields {
		check.field(field)
	}
	problems := check.problems
	cmd := r.op.Command
	switch {
	case cmd.BodyRequired && r.body == nil:
		problems = append(problems, "the body is required: press e to write it")
	case r.body != nil && !json.Valid(r.body):
		problems = append(problems, "the body is not valid JSON: press e to fix it")
	}
	return problems
}

// requestCheck is validate's walk through the fields, in order.
type requestCheck struct {
	problems []string

	// emptyArg is the first argument left empty. An argument is known by its
	// place, so one left empty would have the next one filled in taken for it.
	emptyArg *requestField
}

// field checks the next field.
func (check *requestCheck) field(field *requestField) {
	value := field.value()
	if field.toggle() {
		return
	}
	if value == "" {
		if field.required() {
			check.problems = append(check.problems, field.label()+" is required")
		}
		if field.arg != nil && check.emptyArg == nil {
			check.emptyArg = field
		}
		return
	}
	if field.flag == nil {
		if check.emptyArg != nil && !check.emptyArg.required() {
			check.problems = append(check.problems, fmt.Sprintf("%s needs %s filled in before it", field.label(), check.emptyArg.label()))
		}
		return
	}
	var err error
	switch field.flag.Kind {
	case FlagInt:
		_, err = strconv.ParseInt(value, 10, 64)
	case FlagFloat:
		_, err = strconv.ParseFloat(value, 64)
	case FlagDuration:
		_, err = time.ParseDuration(value)
	}
	if err != nil {
		check.problems = append(check.problems, fmt.Sprintf("%s wants %s, not %q", field.label(), kindName(field.flag.Kind), value))
	}
}

// fieldArgs is what field adds to the command line.
func (r *requestScreen) fieldArgs(field *requestField) []string {
	if field.arg != nil {
		return nil
	}
	name := "--" + field.flag.Name
	switch {
	case field.toggle():
		switch field.switched {
		case switchOn:
			return []string{name}
		case switchOff:
			return []string{name + "=false"}
		default:
			return nil
		}
	case field.value() == "":
		return nil
	case field.flag.Kind == FlagList, field.flag.Kind == FlagPairs:
		return listArgs(name, field)
	default:
		return flagArg(name, field.value())
	}
}

// listArgs is what a list field adds: the flag once for each of its values.
func listArgs(name string, field *requestField) []string {
	values := strings.Split(field.value(), ",")
	if field.flag.Kind == FlagPairs {
		values = splitPairs(field.value())
	}
	var out []string
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, flagArg(name, value)...)
		}
	}
	return out
}

// splitPairs splits "a=1, b=x,y" into "a=1" and " b=x,y": a comma separates two
// pairs only when what follows it starts with a name and an equals sign, so that a
// list value — status=OPEN,CLOSED — stays one pair. A value whose own comma is
// followed by something that looks like a name= is split; the form cannot tell it
// from a second pair, and the command line shows what was made of it.
func splitPairs(text string) []string {
	var pairs []string
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] != ',' {
			continue
		}
		name, _, found := strings.Cut(strings.TrimLeft(text[i+1:], " "), "=")
		if found && isPairName(name) {
			pairs = append(pairs, text[start:i])
			start = i + 1
		}
	}
	return append(pairs, text[start:])
}

// isPairName reports whether name can be the name in a name=value pair: a query
// parameter, a path parameter or a header name.
func isPairName(name string) bool {
	if name == "" {
		return false
	}
	for _, char := range name {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
		case strings.ContainsRune("-_.[]", char):
		default:
			return false
		}
	}
	return true
}

// flagArg spells a flag and its value. A value that starts with a dash is joined
// to its flag, so that nothing can read it as a flag of its own.
func flagArg(name, value string) []string {
	if strings.HasPrefix(value, "-") {
		return []string{name + "=" + value}
	}
	return []string{name, value}
}

// args is the command line the form describes.
//
// It never carries --yes. A command that asks before it acts asks in the UI, in
// its own words, once it has looked up what it is about to act on; a --yes would
// have the user confirm the form's summary of the operation instead.
func (r *requestScreen) args() []string {
	cmd := r.op.Command
	args := slices.Clone(cmd.Path)

	var positional []string
	dashed := false
	for _, field := range r.fields {
		if field.arg != nil && field.value() != "" {
			positional = append(positional, field.value())
			dashed = dashed || strings.HasPrefix(field.value(), "-")
		}
	}
	if !dashed {
		args = append(args, positional...)
	}
	for _, field := range r.fields {
		args = append(args, r.fieldArgs(field)...)
	}
	if r.body != nil {
		args = append(args, "--file", "-")
	}
	if dashed {
		// After every flag: an argument that starts with a dash is only an argument
		// once the flags have ended.
		args = append(append(args, "--"), positional...)
	}
	return args
}

// send sends the request, asking first when it is a write.
//
// The project is decided once, here, and everything after uses that one value:
// the question names it, the command shown is built for it, and the run is pinned
// to it. A run left to the runner's own choice would act on whatever is selected
// when it is dequeued, and a `project use` queued ahead of it can change that
// after the user said yes to a different project.
func (r *requestScreen) send() tea.Cmd {
	if r.busy {
		r.say("The editor has the body: finish there first.")
		return nil
	}
	r.problems = r.validate()
	if len(r.problems) > 0 {
		return nil
	}
	project := r.s.target()
	if !asksFirst(*r.op) {
		return r.start(project)
	}

	r.dialog = armed(&confirmDialog{
		question: fmt.Sprintf("Send %s to %s?", cmp.Or(r.op.Summary, r.op.ID), r.s.named()),
		notes:    r.s.lackingNotes(*r.op, project),
		detail:   writeDetail(*r.op, r.s.readOnly()),
		command:  r.display(project),
		onYes:    func() tea.Cmd { return r.start(project) },
		preview:  r.preview(),
	}, r.s.now, true)
	return nil
}

// preview is the body the form sends, as a question about sending it shows it;
// nil when there is none.
func (r *requestScreen) preview() *bodyPreview {
	return previewOf(r.body, r.from)
}

// asksFirst reports whether the UI asks before sending operation. A write is asked about,
// except by a command that asks its own question: that one names what it is about
// to change, and asking twice teaches the user to say yes without reading.
func asksFirst(operation Operation) bool {
	return operation.Mutates && !operation.Command.Confirms
}

// writeDetail is what the question about sending operation says under it.
func writeDetail(operation Operation, readOnly bool) string {
	detail := fmt.Sprintf("%s %s changes data on the tenant.", operation.Method, operation.Path)
	if readOnly {
		detail += " This project or session is read-only, so fft will refuse it and send nothing."
	}
	return detail
}

func (r *requestScreen) display(project string) shellCommand {
	return r.s.displayFor(r.args(), project)
}

// start sends the request to project, "" to leave the choice to fft's own
// resolution.
func (r *requestScreen) start(project string) tea.Cmd {
	sent := &sentRequest{
		op: *r.op,
		inv: Invocation{
			Args:    r.args(),
			Stdin:   bytes.Clone(r.body),
			Project: project,
		},
		project: project,
		from:    r.from,
	}
	act := action{inv: sent.inv, display: r.display(project)}
	r.sent = &sentForm{args: sent.inv.Args, body: sent.inv.Stdin}
	r.notice, r.failure = "", nil
	return r.s.sendRequest(r.nav, act, sent)
}

// unsent names the form and says what it holds that a form for body would lose:
// the arguments and flags filled in, and a body the user wrote. Nothing is lost
// if the form is as it was sent, and a body is not lost if it is body itself, was
// saved as a template, or is the example the form offered.
func (r *requestScreen) unsent(body []byte) (form, lost string) {
	if r.op == nil {
		return "", ""
	}
	form = cmp.Or(r.op.Summary, r.op.ID)
	if r.sent != nil && slices.Equal(r.sent.args, r.args()) && bytes.Equal(r.sent.body, r.body) {
		return form, ""
	}
	if r.recalled != nil && r.body == nil && slices.Equal(r.recalled, r.args()) {
		return form, ""
	}

	var parts []string
	filled := 0
	for _, field := range r.fields {
		if field.value() != "" || field.switched != switchUnset {
			filled++
		}
	}
	switch filled {
	case 0:
	case 1:
		parts = append(parts, "1 filled-in field")
	default:
		parts = append(parts, fmt.Sprintf("%d filled-in fields", filled))
	}
	kept := r.body == nil || bytes.Equal(r.body, body) || bytes.Equal(r.body, r.saved) ||
		bytes.Equal(r.body, r.example) || string(r.body) == sampleOf(*r.op)
	if !kept {
		parts = append(parts, fmt.Sprintf("a %d-byte body", len(r.body)))
	}
	return form, strings.Join(parts, " and ")
}

// sendBody opens a form for operation holding body, which came from from, and sends it
// unless the command needs more than the body, in which case the form waits for
// the rest.
func (r *requestScreen) sendBody(operation Operation, body []byte, from string) tea.Cmd {
	r.open(operation)
	r.body = bytes.Clone(body)
	r.from = from
	if problems := r.validate(); len(problems) > 0 {
		r.say("The body is in the form. Fill in what the command still needs, then press s to send it.")
		r.problems = problems
		return nil
	}
	return r.send()
}

// openRecalled replaces the form with one for operation, filled in with what prior recalls.
// A value history did not keep is left empty rather than filled with its marker.
func (r *requestScreen) openRecalled(operation Operation, prior recalled) {
	r.open(operation)
	r.say(prior.notice())
	r.notes = prior.warnings()
	if !prior.kept {
		return
	}
	positional := 0
	for _, field := range r.fields {
		switch {
		case field.arg != nil:
			fillArg(field, prior.args, positional)
			positional++
		case field.toggle():
			field.switched = prior.switches[field.flag.Name]
		default:
			field.input.SetValue(prior.values[field.flag.Name])
		}
	}
	r.recalled = r.args()
}

// fillArg fills in an argument's field with the positional-th of args, where
// there is one.
func fillArg(field *requestField, args []string, positional int) {
	if positional < len(args) {
		field.input.SetValue(args[positional])
	}
}

// askTemplateName asks what to call the template the form's body is saved as.
func (r *requestScreen) askTemplateName() {
	switch {
	case !r.op.Command.Body:
		r.say(fmt.Sprintf("fft %s takes no request body, so there is nothing to save as a template.",
			strings.Join(r.op.Command.Path, " ")))
		return
	case r.busy:
		r.say("The editor has the body: finish there first.")
		return
	case r.body == nil:
		r.say("There is no body to save yet: press e to write one.")
		return
	case !json.Valid(r.body):
		r.problems = []string{"the body is not valid JSON: press e to fix it"}
		return
	}

	// Taken now: what is saved is the body the user was looking at when they asked,
	// and the project the form sends to is the one the template is recorded under.
	body := bytes.Clone(r.body)
	operation := *r.op
	project := r.s.target()
	r.dialog = newInputDialog(r.st, "Save this request's body as a template named:",
		"Only the body is kept, in your own templates, not the repository's. "+
			"The form's arguments and flags are not part of a template.",
		operation.ID,
		func(name string) tea.Cmd { return r.saveTemplate(strings.TrimSpace(name), operation, body, project) })
}

// saveTemplate runs `template save` with the body on stdin. The command refuses a
// name that is taken, and the form says so.
func (r *requestScreen) saveTemplate(name string, operation Operation, body []byte, project string) tea.Cmd {
	args := nounArgs("template", "save", name, "--operation", operation.ID, "--file", "-")
	act := action{inv: Invocation{Args: args, Stdin: body, Project: project}, display: r.s.displayFor(args, project)}
	gen := r.gen
	r.say("Saving the template " + name + "…")
	return r.s.start(act, func(result Result) tea.Cmd {
		if result.ExitCode == exitcode.OK {
			r.nav.templatesChanged()
		}
		if gen != r.gen {
			return nil
		}
		if result.ExitCode != exitcode.OK {
			r.notice = ""
			r.failure = &failure{what: "saving the template " + name, result: result}
			return nil
		}
		r.saved = body
		r.say(savedNotice(name, result.Stdout))
		// What save said besides: a version it dropped from the body, a project
		// template that hides this one.
		r.notes = stderrTail(result.Stderr, 4)
		return nil
	})
}

// savedNotice is what the form says once `template save` has saved name, which
// printed stdout. It promises the Templates screen only for a template that screen
// will render.
func savedNotice(name string, stdout []byte) string {
	var saved struct {
		ShadowedBy *string `json:"shadowedBy"`
	}
	switch err := json.Unmarshal(stdout, &saved); {
	case err != nil:
		return "Saved the body as the template " + name + "."
	case saved.ShadowedBy != nil:
		return "Saved the body as the template " + name + ", but a project template of the same name hides it: " +
			"the Templates screen renders that one instead."
	default:
		return "Saved the body as the template " + name + ". The Templates screen (5) renders and sends it."
	}
}

// sendRequest starts a request and shows its response, whatever becomes of it.
func (s *session) sendRequest(nav navigator, act action, sent *sentRequest) tea.Cmd {
	id, cmd := s.launch(act, func(Result) tea.Cmd { return nil })
	if id == 0 {
		return cmd
	}
	s.requests[id] = sent
	nav.openResponse(id)
	return cmd
}

func (r *requestScreen) bindings() []key.Binding {
	keys := r.keys
	switch {
	case r.dialog != nil:
		return r.dialog.bindings()
	case r.editing:
		return []key.Binding{keys.done, keys.next, keys.revert, keys.sendEdit}
	case r.op == nil:
		return nil
	}
	bindings := []key.Binding{keys.up, keys.edit}
	if field := r.selected(); field != nil && field.toggle() {
		bindings = append(bindings, keys.toggle)
	}
	bindings = append(bindings, keys.clear)
	if r.op.Command.Body {
		bindings = append(bindings, keys.editor, keys.save)
	}
	return append(bindings, keys.send, keys.back)
}

func (r *requestScreen) legend() []legendSection {
	keys := r.keys
	main := legendSection{entries: []legendEntry{
		{of: keys.up, desc: "select a field"},
		{of: keys.edit, desc: "edit the field, or cycle an on/off flag"},
		{of: keys.toggle, keys: "space", desc: "cycle an on/off flag (on, off, unset)"},
		{of: keys.clear, desc: "clear the field"},
		{of: keys.editor, desc: "edit the body in $VISUAL or $EDITOR"},
		{of: keys.save, desc: "save the body as a template"},
		{of: keys.send, keys: "s, ctrl+s", desc: "send the request"},
		{of: keys.back, desc: "back to Operations"},
	}}
	switch {
	case r.op == nil:
		main.note = "Choose an operation on Operations (2) first: until then these keys do nothing."
	case !r.op.Command.Body:
		main.note = "This operation takes no body, so e and t do nothing here."
	}
	return []legendSection{main, {
		title:   "While typing in a field",
		compact: true,
		entries: []legendEntry{
			{of: keys.done, desc: "done"},
			{of: keys.next, keys: "tab/shift+tab", desc: "next/previous field"},
			{of: keys.revert, desc: "undo"},
			{of: keys.sendEdit, desc: "send"},
		},
	}}
}

func (r *requestScreen) equivalent() shellCommand {
	switch {
	case r.dialog != nil:
		return r.dialog.equivalent()
	case r.op == nil:
		return shellCommand{}
	}
	return r.display(r.s.target())
}

func (r *requestScreen) view(width, height int) string {
	theme := r.st
	if r.op == nil {
		return theme.title.Render("Request") + "\n\nChoose an operation on the Operations screen (2), and press enter."
	}
	operation := *r.op
	header := []string{
		theme.title.Render(output.SanitizeCell(cmp.Or(operation.Summary, operation.ID))),
		theme.dim.Render(output.SanitizeCell(operation.Method + " " + operation.Path + " · " + operation.ID)),
	}
	if r.dialog != nil {
		return strings.Join(append(header, "", r.dialog.view(theme, width, height-len(header)-1)), "\n")
	}

	lines := header
	if operation.Mutates {
		access := "This request changes data: sending it asks first."
		if operation.Command.Confirms {
			access = "This request changes data: the command asks first, once it has looked up what it changes."
		}
		if r.s.readOnly() {
			access = lockBadge + " This project or session is read-only: fft will refuse this write."
		}
		lines = append(lines, theme.warnText.Render(access))
	}
	if note := lackingNote(r.s.lacking(operation)); note != "" {
		lines = append(lines, wrap(theme.warnText.Render(note), width))
	}
	lines = append(lines, "")

	labelWidth := 0
	for _, field := range r.fields {
		labelWidth = max(labelWidth, len(field.label())+len(requiredMark(true)))
	}
	if len(r.fields) == 0 {
		lines = append(lines, theme.dim.Render("This command takes no arguments or flags."))
	}
	for i, field := range r.fields {
		lines = append(lines, r.row(field, i == r.cursor, labelWidth, width))
	}
	if field := r.selected(); field != nil && field.flag != nil && field.flag.Usage != "" {
		lines = append(lines, "", theme.dim.Render(clip(output.SanitizeCell(field.flag.Usage), width)))
	}

	lines = append(lines, "", r.bodyLine())
	if r.notice != "" {
		lines = append(lines, "", wrap(theme.okText.Render(output.SanitizeCell(r.notice)), width))
	}
	for _, note := range r.notes {
		lines = append(lines, wrap(theme.warnText.Render(note), width))
	}
	for _, problem := range r.problems {
		lines = append(lines, theme.errorText.Render("• "+output.SanitizeCell(problem)))
	}
	if r.failure != nil {
		lines = append(lines, r.failure.view(theme, width))
	}
	return strings.Join(lines, "\n")
}

func (r *requestScreen) row(field *requestField, selected bool, labelWidth, width int) string {
	theme := r.st
	marker := "  "
	if selected {
		marker = "> "
	}
	label := fmt.Sprintf("%-*s", labelWidth, output.SanitizeCell(field.label())+requiredMark(field.required()))
	if selected {
		label = theme.selected.Render(label)
	}

	var value string
	switch {
	case field.toggle():
		switch field.switched {
		case switchOn:
			value = "[x] on"
		case switchOff:
			value = "[-] off"
		default:
			value = "[ ] " + theme.dim.Render(field.input.Placeholder)
		}
	case selected && r.editing:
		value = field.input.View()
	case field.value() == "":
		value = theme.dim.Render(field.input.Placeholder)
	default:
		value = output.SanitizeCell(field.input.Value())
	}
	return clip(marker+label+"  "+value, width)
}

func (r *requestScreen) bodyLine() string {
	cmd := r.op.Command
	switch {
	case !cmd.Body:
		return r.st.dim.Render("Body: this command takes none.")
	case r.body != nil:
		return fmt.Sprintf("Body: %d bytes, sent on stdin (e to edit).", len(r.body))
	case cmd.BodyRequired:
		return r.st.warnText.Render("Body: required. Press e to write it, starting from an example.")
	default:
		return r.st.dim.Render("Body: none. Press e to write one, starting from an example.")
	}
}
