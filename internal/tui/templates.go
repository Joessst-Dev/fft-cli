package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
	"github.com/Joessst-Dev/fft-cli/internal/template"
)

// templateRow is one entry of `fft template list -o json`.
type templateRow struct {
	Name        string   `json:"name"`
	Scope       string   `json:"scope"`
	OperationID string   `json:"operationId"`
	Project     string   `json:"project"`
	Params      []string `json:"params"`
	Description string   `json:"description"`
	Path        string   `json:"path"`
}

// templateKey is what tells two templates apart: a name is only unique within
// its scope.
type templateKey struct{ scope, name string }

func (r templateRow) key() templateKey { return templateKey{scope: r.Scope, name: r.Name} }

// projectScope is the scope `fft template list` reports for ./.fft/templates, the
// one `--local` reaches.
const projectScope = "project"

// templateDoc is `fft template show <name> -o json`: the template file itself.
type templateDoc struct {
	Description string                   `json:"description"`
	OperationID string                   `json:"operationId"`
	Project     string                   `json:"project"`
	Params      map[string]templateParam `json:"params"`

	// Body is kept as the bytes fft printed, so that a 64-bit id is shown as the
	// digits it is.
	Body json.RawMessage `json:"body"`

	// Resolved is the template show read, which is not necessarily the one the
	// list showed under that name.
	Resolved templateRow `json:"resolved"`
}

// templateParam is one parameter a template declares.
type templateParam struct {
	Path        string          `json:"path"`
	Required    bool            `json:"required"`
	Default     json.RawMessage `json:"default"`
	Description string          `json:"description"`
}

// paramField is one row of a template's parameters form.
type paramField struct {
	name  string
	spec  templateParam
	input textinput.Model

	// asString sends the value with --set-string, whatever it looks like: an id
	// made only of digits would otherwise go out as a number.
	asString bool
}

// takesString reports whether a value for param belongs in the body as a string: the
// saved body holds one where param points, or param's default is one. body is the saved
// body decoded, nil when it could not be.
func takesString(param templateParam, body any) bool {
	if path, err := template.ParsePath(param.Path); err == nil {
		if holdsString(body, path) {
			return true
		}
	}
	return len(param.Default) > 0 && param.Default[0] == '"'
}

// holdsString reports whether body holds a string at path.
func holdsString(body any, path template.Path) bool {
	value, found := template.Lookup(body, path)
	if !found {
		return false
	}
	_, isString := value.(string)
	return isString
}

func (f *paramField) value() string { return strings.TrimSpace(f.input.Value()) }

// setArgs is what f adds to `fft template render`.
func (f *paramField) setArgs() []string {
	if f.value() == "" {
		return nil
	}
	flag := "--set"
	if f.asString {
		flag = "--set-string"
	}
	return flagArg(flag, f.name+"="+f.value())
}

// openTemplate is the template whose detail is on display.
type openTemplate struct {
	// row is the list's entry the template was opened from. Its name is what every
	// command names; which file that reaches is what show says, in doc.
	row templateRow

	// doc is what `template show` said, nil while it is being read, and digest
	// identifies it for `template render --if-digest`. notes are what show warned
	// about on stderr: a project template hiding a user one, a template saved
	// under another project.
	doc    *templateDoc
	digest string
	notes  []string
	params []*paramField

	// form is set while the parameters have the cursor, editing while one of them
	// has the keyboard; before is what it held when editing started.
	form    bool
	cursor  int
	editing bool
	before  string

	// rendered is the body the last render printed, and warnings what it said
	// about it; nil until R or S has rendered it.
	rendered []byte
	warnings []string

	// lines is the body on display — rendered, else saved — as drawn. It is
	// worked out when the body changes rather than on every frame: a body can run
	// to megabytes.
	lines []string

	// scroll is how many lines of the body are scrolled past.
	scroll int
}

// setRendered makes body the rendered body, nil for none, and the one on display.
func (o *openTemplate) setRendered(body []byte) {
	o.rendered = body
	switch {
	case body != nil:
		o.lines = bodyLines(body)
	case o.doc != nil:
		o.lines = bodyLines(o.doc.Body)
	default:
		o.lines = nil
	}
}

// source is the template on display: the one show read, once it has, and the
// list's entry until then.
func (o *openTemplate) source() templateRow {
	if o.doc == nil || o.doc.Resolved.Scope == "" {
		return o.row
	}
	return o.doc.Resolved
}

// moved says the name resolved to another template than the list showed.
func (o *openTemplate) moved() bool {
	return o.source().key() != o.row.key()
}

func (o *openTemplate) selected() *paramField {
	field, _ := pick(o.params, &o.cursor)
	return field
}

type templateKeys struct {
	up     key.Binding
	down   key.Binding
	open   key.Binding
	params key.Binding
	render key.Binding
	send   key.Binding
	remove key.Binding
	reload key.Binding
	back   key.Binding
	scroll key.Binding

	edit   key.Binding
	clear  key.Binding
	done   key.Binding
	next   key.Binding
	prev   key.Binding
	revert key.Binding
	leave  key.Binding
}

func newTemplateKeys() templateKeys {
	return templateKeys{
		up:     key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "select")),
		down:   key.NewBinding(key.WithKeys("down", "j")),
		open:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open")),
		params: key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "parameters")),
		render: key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "render")),
		send:   key.NewBinding(key.WithKeys("S"), key.WithHelp("S", "render and send")),
		remove: key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "remove")),
		reload: key.NewBinding(key.WithKeys("ctrl+r"), key.WithHelp("ctrl+r", "reload")),
		back:   key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "templates")),
		scroll: key.NewBinding(key.WithKeys("up", "down", "k", "j"), key.WithHelp("↑/↓", "scroll")),

		edit:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "edit")),
		clear:  key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "clear")),
		done:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "done")),
		next:   key.NewBinding(key.WithKeys("tab", "down"), key.WithHelp("tab", "next")),
		prev:   key.NewBinding(key.WithKeys("shift+tab", "up")),
		revert: key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "undo")),
		leave:  key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "done")),
	}
}

// templatesScreen lists the saved templates, renders them with the values the user
// gives their parameters, and sends what they render through the operation's
// command — each step through the fft command that does it.
type templatesScreen struct {
	s    *session
	st   styles
	nav  navigator
	keys templateKeys

	// ops is every operation the catalog offers, by id: a template names the one it
	// is for, and the catalog knows the command that sends it.
	ops map[string]Operation

	rows   []templateRow
	notes  []string
	cursor int
	loaded bool

	// requested is set once the list has been asked for since it last changed. The
	// list is read when the screen is first shown, not when the UI starts.
	requested bool

	// listGen counts the lists read, and openGen the templates opened and closed.
	// An answer that arrives for an earlier one is about something no longer on
	// screen. They are counted apart because the list is read again whenever a
	// template is saved or removed, and that says nothing about the template open.
	listGen uint64
	openGen uint64

	open *openTemplate

	// values are what the user gave each template's parameters, kept for as long
	// as the session runs. A project and a user template may share a name, and a
	// value typed for one is not the other's.
	values map[templateKey]map[string]string

	dialog  dialog
	notice  string
	failure *failure
}

func newTemplatesScreen(shared *session, theme styles, nav navigator, cat Catalog) *templatesScreen {
	return &templatesScreen{
		s: shared, st: theme, nav: nav, keys: newTemplateKeys(),
		ops:    operationsByID(cat),
		values: make(map[templateKey]map[string]string),
	}
}

func (t *templatesScreen) focused() bool {
	return t.dialog != nil || (t.open != nil && t.open.editing)
}

// shown is called on every update while the screen is on display, and reads the
// list the first time it is.
func (t *templatesScreen) shown() tea.Cmd {
	if t.requested {
		return nil
	}
	return t.reload()
}

// changed says a template was saved or removed elsewhere, so that the list is read
// again the next time it is shown.
func (t *templatesScreen) changed() {
	t.requested = false
}

func (t *templatesScreen) selected() (templateRow, bool) {
	return pick(t.rows, &t.cursor)
}

func (t *templatesScreen) say(notice string) {
	t.notice, t.failure = notice, nil
}

func (t *templatesScreen) fail(what string, result Result) {
	t.notice = ""
	t.failure = &failure{what: what, result: result}
}

// follow moves the cursor onto the last row of previous's name and scope, and
// leaves it where it is when there is none.
func (t *templatesScreen) follow(previous templateRow) {
	for i, row := range t.rows {
		if row.Name == previous.Name && row.Scope == previous.Scope {
			t.cursor = i
		}
	}
}

func (t *templatesScreen) reload() tea.Cmd {
	t.requested = true
	t.listGen++
	gen := t.listGen
	args := []string{"template", "list"}
	return t.s.start(action{inv: Invocation{Args: args}, display: commandLine(args)}, func(result Result) tea.Cmd {
		if gen != t.listGen {
			return nil
		}
		if result.ExitCode != exitcode.OK {
			t.fail("listing the templates", result)
			return nil
		}
		var rows []templateRow
		if err := json.Unmarshal(result.Stdout, &rows); err != nil {
			t.fail("reading the template list", errorResult(err))
			return nil
		}
		// The selection follows the template, not the row: a template saved since
		// the last read moves the others down, and x on the row the cursor was left
		// at would otherwise name a template the user never picked.
		previous, had := t.selected()
		t.rows, t.loaded = rows, true
		if had {
			t.follow(previous)
		}
		// What list said on stderr: files it could not read, templates a project one
		// hides. Each is about the list on screen, and would otherwise go unseen.
		t.notes = stderrTail(result.Stderr, 4)
		t.selected()
		return nil
	})
}

func (t *templatesScreen) update(message tea.Msg) tea.Cmd {
	if t.dialog != nil {
		return updateDialog(&t.dialog, message)
	}
	if opened := t.open; opened != nil && opened.editing {
		return t.editKey(opened, message)
	}
	keyMsg, isKey := message.(tea.KeyPressMsg)
	if !isKey {
		return nil
	}
	switch opened := t.open; {
	case opened == nil:
		return t.listKey(keyMsg)
	case opened.form:
		return t.formKey(opened, keyMsg)
	default:
		return t.detailKey(opened, keyMsg)
	}
}

func (t *templatesScreen) listKey(keyMessage tea.KeyPressMsg) tea.Cmd {
	row, ok := t.selected()
	switch {
	case key.Matches(keyMessage, t.keys.up):
		t.cursor--
		t.selected()
	case key.Matches(keyMessage, t.keys.down):
		t.cursor++
		t.selected()
	case key.Matches(keyMessage, t.keys.reload):
		return t.reload()
	case !ok:
	case key.Matches(keyMessage, t.keys.open):
		return t.openRow(row, nil)
	case key.Matches(keyMessage, t.keys.params):
		return t.openRow(row, t.startForm)
	case key.Matches(keyMessage, t.keys.render):
		return t.openRow(row, t.renderOnly)
	case key.Matches(keyMessage, t.keys.send):
		return t.openRow(row, t.renderAndSend)
	case key.Matches(keyMessage, t.keys.remove):
		return t.remove(row)
	}
	return nil
}

func (t *templatesScreen) detailKey(opened *openTemplate, keyMessage tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(keyMessage, t.keys.back):
		t.close()
	case key.Matches(keyMessage, t.keys.up):
		opened.scroll = max(opened.scroll-1, 0)
	case key.Matches(keyMessage, t.keys.down):
		opened.scroll = min(opened.scroll+1, t.maxScroll(opened))
	case opened.doc == nil:
		// Everything below needs what show says, and it has not said it yet.
	case key.Matches(keyMessage, t.keys.params):
		return t.startForm(opened)
	case key.Matches(keyMessage, t.keys.render):
		return t.renderOnly(opened)
	case key.Matches(keyMessage, t.keys.send):
		return t.renderAndSend(opened)
	case key.Matches(keyMessage, t.keys.remove):
		return t.remove(opened.source())
	}
	return nil
}

func (t *templatesScreen) formKey(opened *openTemplate, keyMessage tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(keyMessage, t.keys.leave):
		opened.form = false
	case key.Matches(keyMessage, t.keys.up):
		opened.cursor--
		opened.selected()
	case key.Matches(keyMessage, t.keys.down):
		opened.cursor++
		opened.selected()
	case key.Matches(keyMessage, t.keys.edit):
		if field := opened.selected(); field != nil {
			opened.editing, opened.before = true, field.input.Value()
			return field.input.Focus()
		}
	case key.Matches(keyMessage, t.keys.clear):
		if field := opened.selected(); field != nil {
			field.input.SetValue("")
			t.keep(opened)
		}
	case key.Matches(keyMessage, t.keys.render):
		return t.renderOnly(opened)
	case key.Matches(keyMessage, t.keys.send):
		return t.renderAndSend(opened)
	}
	return nil
}

// editKey handles a key or a paste while a parameter has the keyboard.
func (t *templatesScreen) editKey(opened *openTemplate, message tea.Msg) tea.Cmd {
	field := opened.selected()
	if keyMsg, isKey := message.(tea.KeyPressMsg); isKey {
		switch {
		case key.Matches(keyMsg, t.keys.done):
			t.stopEditing(opened)
			return nil
		case key.Matches(keyMsg, t.keys.revert):
			field.input.SetValue(opened.before)
			t.stopEditing(opened)
			return nil
		case key.Matches(keyMsg, t.keys.next), key.Matches(keyMsg, t.keys.prev):
			return t.editAdjacent(opened, keyMsg)
		}
	}
	// A copied value brings its line break along, which no parameter wants.
	message = trimPaste(message)
	var cmd tea.Cmd
	field.input, cmd = field.input.Update(message)
	return cmd
}

// editAdjacent moves the keyboard from the parameter being edited to the next or
// the previous one.
func (t *templatesScreen) editAdjacent(opened *openTemplate, keyMsg tea.KeyPressMsg) tea.Cmd {
	t.stopEditing(opened)
	if key.Matches(keyMsg, t.keys.next) {
		opened.cursor++
	} else {
		opened.cursor--
	}
	next := opened.selected()
	opened.editing, opened.before = true, next.input.Value()
	return next.input.Focus()
}

func (t *templatesScreen) stopEditing(opened *openTemplate) {
	opened.editing = false
	if field := opened.selected(); field != nil {
		field.input.Blur()
	}
	t.keep(opened)
}

// keep remembers opened's parameter values, so that the template opens with them again.
func (t *templatesScreen) keep(opened *openTemplate) {
	kept := make(map[string]string, len(opened.params))
	for _, field := range opened.params {
		if value := field.value(); value != "" {
			kept[field.name] = value
		}
	}
	t.values[opened.source().key()] = kept
}

// close goes back to the list. What was being said about the template goes with
// it: a "Rendering…" left behind would never be answered.
func (t *templatesScreen) close() {
	t.openGen++
	t.open = nil
	t.say("")
}

// openRow shows row's detail, reading it with `template show`, and then does next
// with it, if the detail is still on display by the time it has been read.
func (t *templatesScreen) openRow(row templateRow, next func(*openTemplate) tea.Cmd) tea.Cmd {
	t.openGen++
	gen := t.openGen
	opened := &openTemplate{row: row}
	t.open = opened
	t.say("")
	args := nounArgs("template", "show", row.Name)
	return t.s.start(action{inv: Invocation{Args: args}, display: commandLine(args)}, func(result Result) tea.Cmd {
		if gen != t.openGen {
			return nil
		}
		if result.ExitCode != exitcode.OK {
			t.fail("reading "+row.Name, result)
			return nil
		}
		var doc templateDoc
		digest, err := showDigest(result.Stdout)
		if err == nil {
			err = json.Unmarshal(result.Stdout, &doc)
		}
		if err != nil {
			t.fail("reading "+row.Name, errorResult(err))
			return nil
		}
		opened.digest = digest
		opened.notes = stderrTail(result.Stderr, 4)
		t.setDoc(opened, &doc)
		// Only onto the screen that asked, while nothing else has the keyboard: a
		// form or a dialog that opened over another screen would take its keys.
		if next == nil || !t.nav.showing(t) || t.focused() {
			return nil
		}
		return next(opened)
	})
}

// showDigest is the digest of the template `template show -o json` printed. It
// reads the document the way fft reads a template file, so a document fft would
// refuse — a parameter no --set can reach, say — is refused here too, and never
// becomes a form.
func showDigest(stdout []byte) (string, error) {
	shown, err := template.Decode(stdout)
	if err != nil {
		return "", err
	}
	return template.Digest(shown)
}

func (t *templatesScreen) setDoc(opened *openTemplate, doc *templateDoc) {
	opened.doc = doc
	opened.setRendered(nil)
	names := make([]string, 0, len(doc.Params))
	for name := range doc.Params {
		names = append(names, name)
	}
	slices.Sort(names)

	kept := t.values[opened.source().key()]
	var body any
	dec := json.NewDecoder(bytes.NewReader(doc.Body))
	dec.UseNumber()
	if dec.Decode(&body) != nil {
		body = nil
	}
	opened.params = make([]*paramField, 0, len(names))
	for _, name := range names {
		spec := doc.Params[name]
		in := formInput(t.st)
		in.Placeholder = paramPlaceholder(spec)
		in.SetValue(kept[name])
		opened.params = append(opened.params, &paramField{name: name, spec: spec, input: in, asString: takesString(spec, body)})
	}
}

// paramPlaceholder is what an empty parameter shows: whether the render needs it,
// and what it sends without it.
func paramPlaceholder(param templateParam) string {
	switch {
	case param.Required:
		return "required"
	case len(param.Default) > 0:
		return "default " + output.SanitizeCell(string(param.Default))
	default:
		return "unchanged"
	}
}

func (t *templatesScreen) startForm(opened *openTemplate) tea.Cmd {
	if len(opened.params) == 0 {
		t.say(opened.row.Name + " declares no parameters. Render it as it is with R.")
		return nil
	}
	opened.form = true
	opened.cursor = 0
	return nil
}

// missing is the required parameters o has no value for.
func (o *openTemplate) missing() []string {
	var names []string
	for _, field := range o.params {
		if field.spec.Required && field.value() == "" {
			names = append(names, field.name)
		}
	}
	return names
}

// renderArgs is the `fft template render` command line for o's values. digest,
// unless "", pins the render to the template as show described it.
func (o *openTemplate) renderArgs(digest string) []string {
	var flags []string
	for _, field := range o.params {
		flags = append(flags, field.setArgs()...)
	}
	if digest != "" {
		flags = append(flags, "--if-digest", digest)
	}
	return nounArgs("template", "render", o.row.Name, flags...)
}

// ready says whether opened can be rendered, and opens its parameters when it cannot.
func (t *templatesScreen) ready(opened *openTemplate) bool {
	missing := opened.missing()
	if len(missing) == 0 {
		return true
	}
	opened.form = true
	if i := slices.IndexFunc(opened.params, func(field *paramField) bool { return field.name == missing[0] }); i >= 0 {
		opened.cursor = i
	}
	t.say("Give a value for " + strings.Join(missing, ", ") + " first: the template requires it.")
	return false
}

// render runs `template render` for opened, for project, and hands done what it printed
// and what it warned about.
func (t *templatesScreen) render(opened *openTemplate, project string, done func(body []byte, warnings []string) tea.Cmd) tea.Cmd {
	// Pinned to what show said: render reads the file again, and what it renders
	// must be the template the user has been looking at — the operation S sends
	// it with was read from that, not from whatever the file says by now.
	args := opened.renderArgs(opened.digest)
	act := action{inv: Invocation{Args: args, Project: project}, display: t.s.displayFor(args, project)}
	gen := t.openGen
	t.say("Rendering " + opened.row.Name + "…")
	return t.s.start(act, func(result Result) tea.Cmd {
		if gen != t.openGen || t.open != opened {
			return nil
		}
		if result.ExitCode == exitcode.Conflict {
			return t.reopen(opened)
		}
		if result.ExitCode != exitcode.OK {
			opened.setRendered(nil)
			opened.warnings = nil
			t.fail("rendering "+opened.row.Name, result)
			return nil
		}
		opened.setRendered(bytes.Clone(result.Stdout))
		opened.warnings = stderrTail(result.Stderr, 8)
		opened.scroll = 0
		t.say("")
		return done(opened.rendered, opened.warnings)
	})
}

// reopen reads opened again, because the file changed after it was shown: nothing
// was rendered from it, and nothing is sent until the user has seen what it
// says now.
func (t *templatesScreen) reopen(opened *openTemplate) tea.Cmd {
	t.keep(opened)
	cmd := t.openRow(opened.row, nil)
	t.say(opened.row.Name + " changed on disk after it was opened, so nothing was rendered or sent. " +
		"It has been read again: check it, then press R or S.")
	return cmd
}

func (t *templatesScreen) renderOnly(opened *openTemplate) tea.Cmd {
	if !t.ready(opened) {
		return nil
	}
	return t.render(opened, t.s.target(), func([]byte, []string) tea.Cmd {
		t.say("Rendered. S sends it; nothing has been sent yet.")
		return nil
	})
}

// sender is the operation opened's rendered body is sent with, and why there is none.
func (t *templatesScreen) sender(opened *openTemplate) (Operation, string) {
	id := opened.doc.OperationID
	if id == "" {
		return Operation{}, opened.row.Name + " names no operation, so there is no command to send it with. " +
			"Render it with R, and pipe it into the command you want in a shell."
	}
	operation, ok := t.ops[id]
	switch {
	case !ok:
		return Operation{}, "This fft has no operation " + id + ": the API may have changed since the template was saved."
	case !operation.Command.Body:
		return Operation{}, fmt.Sprintf("fft %s takes no request body, so there is nothing to send %s with.",
			strings.Join(operation.Command.Path, " "), opened.row.Name)
	}
	return operation, ""
}

// renderAndSend renders opened and sends the body it prints through its operation's
// command, on stdin.
//
// The project is decided once, here: the render compares the template with it, and
// the send goes to it. Anything the render warns about is put to the user before
// the body goes anywhere, and the send itself is the Request screen's, so that a
// write is asked about — or asks its own question — exactly as it is there.
func (t *templatesScreen) renderAndSend(opened *openTemplate) tea.Cmd {
	operation, why := t.sender(opened)
	if why != "" {
		t.say(why)
		return nil
	}
	if !t.ready(opened) {
		return nil
	}
	project := t.s.target()
	asked := t.s.switches
	return t.render(opened, project, func(body []byte, warnings []string) tea.Cmd {
		if t.s.switches != asked {
			t.say("The project changed while the template rendered, so nothing was sent. Press S to render it for " +
				t.s.named() + ".")
			return nil
		}
		// Only from the screen that asked, while nothing else has the keyboard: a
		// send that took the user off another screen, or a question that took its
		// keys, would act on a keystroke meant for something else.
		if !t.nav.showing(t) || t.focused() {
			t.say("Rendered " + opened.row.Name + ", and nothing was sent: you had moved on. Press S again to send it.")
			return nil
		}
		command := t.pipeline(opened, operation, project)
		from := templateSource(opened.source())
		send := func() tea.Cmd { return t.handOver(operation, body, from, project, asked, command, false) }
		if len(warnings) == 0 {
			return send()
		}
		t.dialog = armed(&confirmDialog{
			question: fmt.Sprintf("Rendering %s warned. Send it anyway?", opened.row.Name),
			notes:    warnings,
			detail:   "Nothing has been sent yet. A write is asked about again before it goes.",
			command:  command,
			onYes:    send,
			preview:  newBodyPreview(body, from),
		}, t.s.now, true)
		return nil
	})
}

// handOver gives the rendered body to the Request screen, which sends it the way it
// sends a body the user wrote. The form it replaces may hold work of the user's
// that was never sent; unless replace says they have agreed to lose it, they are
// asked first.
func (t *templatesScreen) handOver(operation Operation, body []byte, from, project string, asked uint64,
	command shellCommand, replace bool) tea.Cmd {
	if t.s.switches != asked || t.s.target() != project {
		t.say("The project changed before the template was sent, so nothing was sent. Press S to render it for " +
			t.s.named() + ".")
		return nil
	}
	if form, lost := t.nav.unsentForm(body); lost != "" && !replace {
		t.dialog = armed(&confirmDialog{
			question: fmt.Sprintf("Replace the Request form for %s?", form),
			notes:    []string{"It holds " + lost + " that you have not sent. Replacing the form loses them."},
			detail:   "Nothing has been sent yet. Answer n to keep the form, and send or clear it first.",
			command:  command,
			onYes:    func() tea.Cmd { return t.handOver(operation, body, from, project, asked, command, true) },
		}, t.s.now, true)
		return nil
	}
	return t.nav.sendBody(operation, body, from)
}

// templateSource names row for a question about sending what it rendered: its
// name, its scope, and — for a project template, which came with a clone and
// may say nothing about where it was saved — the file it was read from.
func templateSource(row templateRow) string {
	from := row.Scope + " template " + row.Name
	if row.Scope == projectScope {
		from += " (" + row.Path + ")"
	}
	return from
}

// remove runs `template remove`, which asks its own question before it deletes
// anything.
func (t *templatesScreen) remove(row templateRow) tea.Cmd {
	var flags []string
	if row.Scope == projectScope {
		flags = append(flags, "--local")
	}
	args := nounArgs("template", "remove", row.Name, flags...)
	t.say("Removing " + row.Name + "…")
	var id RunID
	id, cmd := t.s.launch(action{inv: Invocation{Args: args}, display: commandLine(args)}, func(result Result) tea.Cmd {
		switch {
		case result.ExitCode == exitcode.OK:
		case id != 0 && t.s.wasDeclined(id):
			t.say("Nothing was removed.")
			return nil
		default:
			t.fail("removing "+row.Name, result)
			return t.reload()
		}
		if t.open != nil && (t.open.row.key() == row.key() || t.open.source().key() == row.key()) {
			t.close()
		}
		t.say("Removed " + row.Name + ".")
		delete(t.values, row.key())
		return t.reload()
	})
	return cmd
}

// pipeline is the shell pipe that does what S does: the render, into the
// operation's command.
func (t *templatesScreen) pipeline(opened *openTemplate, operation Operation, project string) shellCommand {
	render := t.s.displayFor(opened.renderArgs(""), project)
	send := t.s.displayFor(append(slices.Clone(operation.Command.Path), "--file", "-"), project)
	return shellCommand{
		line:       render.line + " | " + send.line,
		unportable: render.unportable || send.unportable,
	}
}

func (t *templatesScreen) bindings() []key.Binding {
	keys := t.keys
	opened := t.open
	switch {
	case t.dialog != nil:
		return t.dialog.bindings()
	case opened != nil && opened.editing:
		return []key.Binding{keys.done, keys.next, keys.revert}
	case opened != nil && opened.form:
		return []key.Binding{keys.up, keys.edit, keys.clear, keys.render, keys.send, keys.leave}
	case opened != nil:
		bindings := []key.Binding{keys.scroll}
		if opened.doc != nil {
			bindings = append(bindings, keys.params, keys.render, keys.send, keys.remove)
		}
		return append(bindings, keys.back)
	case len(t.rows) == 0:
		return []key.Binding{keys.reload}
	default:
		return []key.Binding{keys.up, keys.open, keys.params, keys.render, keys.send, keys.remove, keys.reload}
	}
}

func (t *templatesScreen) legend() []legendSection {
	keys := t.keys
	return []legendSection{
		{entries: []legendEntry{
			{of: keys.up, desc: "select a template"},
			{of: keys.open, desc: "open it: parameters, body, file"},
			{of: keys.params, desc: "fill in its parameters"},
			{of: keys.render, desc: "render it (fft template render)"},
			{of: keys.send, desc: "render it and send the body"},
			{of: keys.remove, desc: "remove it (fft template remove)"},
			{of: keys.reload, desc: "read the list again"},
		}},
		{title: "In an open template", compact: true, entries: []legendEntry{
			{of: keys.scroll, desc: "scroll"},
			{of: keys.params, desc: "parameters"},
			{of: keys.render, desc: "render"},
			{of: keys.send, desc: "render and send"},
			{of: keys.remove, desc: "remove"},
			{of: keys.back, desc: "back to the list"},
		}},
		{title: "In the parameter form", compact: true, entries: []legendEntry{
			{of: keys.up, desc: "select"},
			{of: keys.edit, desc: "edit a value"},
			{of: keys.clear, desc: "clear it"},
			{of: keys.render, desc: "render"},
			{of: keys.send, desc: "render and send"},
			{of: keys.leave, desc: "close the form"},
		}},
		{title: "While typing a value", compact: true, entries: []legendEntry{
			{of: keys.done, desc: "done"},
			{of: keys.next, keys: "tab/shift+tab", desc: "next/previous"},
			{of: keys.revert, desc: "undo"},
		}},
	}
}

func (t *templatesScreen) equivalent() shellCommand {
	if t.dialog != nil {
		return t.dialog.equivalent()
	}
	opened := t.open
	if opened == nil {
		if row, ok := t.selected(); ok {
			return commandLine(nounArgs("template", "show", row.Name))
		}
		return commandLine([]string{"template", "list"})
	}
	if opened.doc != nil {
		if operation, why := t.sender(opened); why == "" {
			return t.pipeline(opened, operation, t.s.target())
		}
	}
	return t.s.displayFor(opened.renderArgs(""), t.s.target())
}

func (t *templatesScreen) view(width, height int) string {
	theme := t.st
	if t.dialog != nil {
		// A dialog has the keyboard, so it is drawn first, where no height can cut it.
		return strings.Join([]string{theme.title.Render("Templates"), "", t.dialog.view(theme, width, height-2)}, "\n")
	}
	if t.open != nil {
		return t.detail(t.open, width, height)
	}

	lines := []string{theme.title.Render("Templates"), ""}
	switch {
	case !t.loaded && t.failure == nil:
		lines = append(lines, theme.dim.Render("Loading templates…"))
	case t.loaded && len(t.rows) == 0:
		lines = append(lines, "No templates are saved yet. Save a request as one with t on the Request screen, "+
			"or with 'fft template save' in a shell.")
	default:
		lines = append(lines, t.table(width)...)
	}
	for _, note := range t.notes {
		lines = append(lines, theme.warnText.Render(clip(note, width)))
	}
	return strings.Join(append(lines, t.footer(width)...), "\n")
}

// footer is the notice or the failure under whatever the screen shows.
func (t *templatesScreen) footer(width int) []string {
	var lines []string
	if t.notice != "" {
		lines = append(lines, "", wrap(t.st.okText.Render(output.SanitizeCell(t.notice)), width))
	}
	if t.failure != nil {
		lines = append(lines, "", wrap(t.failure.view(t.st, width), width))
	}
	return lines
}

var templateColumns = []string{"NAME", "SCOPE", "OPERATION", "PARAMETERS", "DESCRIPTION"}

func (t *templatesScreen) table(width int) []string {
	cells := make([][]string, 0, len(t.rows)+1)
	cells = append(cells, templateColumns)
	for _, row := range t.rows {
		// Everything but the name comes out of the file, and a project template
		// arrives with a git clone.
		cells = append(cells, []string{
			output.SanitizeCell(row.Name),
			output.SanitizeCell(row.Scope),
			output.SanitizeCell(row.OperationID),
			output.SanitizeCell(strings.Join(row.Params, ", ")),
			output.SanitizeCell(row.Description),
		})
	}

	return tableRows(t.st, cells, t.cursor, width)
}

// detail is opened as the screen shows it: what the template is for, what it sends, its
// parameters, and its body — rendered, once it has been.
func (t *templatesScreen) detail(opened *openTemplate, width, height int) string {
	theme := t.st
	clean := output.SanitizeCell
	source := opened.source()
	head := []string{
		clip(theme.title.Render(clean(source.Name))+"  "+theme.dim.Render(clean(source.Scope)+" scope"), width),
		theme.dim.Render(clip(clean(source.Path), width)),
	}
	doc := opened.doc
	if doc == nil {
		head = append(head, "", theme.dim.Render("Reading the template…"))
		return strings.Join(append(head, t.footer(width)...), "\n")
	}
	if opened.moved() {
		head = append(head, wrap(theme.warnText.Render(clean(fmt.Sprintf(
			"The list showed the %s template %s; the name now reads the %s one above.",
			opened.row.Scope, opened.row.Name, source.Scope))), width))
	}
	for _, note := range opened.notes {
		head = append(head, wrap(theme.warnText.Render(note), width))
	}

	if doc.Description != "" {
		head = append(head, wrap(clean(doc.Description), width))
	}
	head = append(head, "", clip(t.operationLine(doc), width))
	if doc.Project != "" {
		saved := "saved under " + clean(doc.Project)
		if cur := t.s.currentProject(); cur != "" && cur != doc.Project {
			saved = theme.warnText.Render(saved + ", not " + clean(cur) + ": ids in the body may not resolve here")
		}
		head = append(head, wrap(saved, width))
	}

	head = append(head, "", theme.title.Render("Parameters"))
	if len(opened.params) == 0 {
		head = append(head, theme.dim.Render("  none declared"))
	}
	nameWidth := 0
	for _, field := range opened.params {
		nameWidth = max(nameWidth, ansi.StringWidth(clean(field.name)))
	}
	for i, field := range opened.params {
		head = append(head, t.paramRow(opened, field, opened.form && i == opened.cursor, nameWidth, width))
	}
	if field := opened.selected(); opened.form && field != nil && field.spec.Description != "" {
		head = append(head, theme.dim.Render(clip("  "+clean(field.spec.Description), width)))
	}

	for _, warning := range opened.warnings {
		head = append(head, wrap(theme.warnText.Render(clean(warning)), width))
	}
	head = append(head, t.footer(width)...)

	title := "Saved body"
	if opened.rendered != nil {
		title = "Rendered body"
	}
	head = append(head, "", theme.title.Render(title))

	// Counted as drawn: a wrapped description or notice is several rows.
	top := strings.Join(head, "\n")
	room := max(height-lipgloss.Height(top), 1)
	visible, _ := window(opened.lines, opened.scroll, room)
	shown := make([]string, 0, room)
	for _, line := range visible {
		shown = append(shown, clip(line, width))
	}
	return strings.Join(append([]string{top}, shown...), "\n")
}

// maxScroll is the furthest opened's body scrolls: far enough to show its last line.
func (t *templatesScreen) maxScroll(opened *openTemplate) int {
	return max(len(opened.lines)-1, 0)
}

// maxBodyLines is as much of a body as the screen keeps to scroll through. A body
// longer than that is for a shell, where it can be paged and searched.
const maxBodyLines = 10_000

// bodyLines is prettyBody, one line per element.
func bodyLines(body []byte) []string {
	lines := strings.SplitN(prettyBody(body), "\n", maxBodyLines+1)
	if len(lines) > maxBodyLines {
		more := strings.Count(lines[maxBodyLines], "\n") + 1
		lines = append(lines[:maxBodyLines],
			fmt.Sprintf("  … %d more lines not shown: render it in a shell to read them all", more))
	}
	return lines
}

// prettyBody is a JSON body indented, stripped of anything a terminal would act
// on: a body can come out of a file that arrived with a git clone.
func prettyBody(body []byte) string {
	var indented bytes.Buffer
	text := string(body)
	if err := json.Indent(&indented, body, "  ", "  "); err == nil {
		text = "  " + indented.String()
	}
	return strings.TrimRight(output.Sanitize(text), "\n")
}

// operationLine says which operation the template is for, and the command that
// sends it from here.
func (t *templatesScreen) operationLine(doc *templateDoc) string {
	id := output.SanitizeCell(doc.OperationID)
	if id == "" {
		return t.st.dim.Render("operation  none recorded: S cannot send it")
	}
	operation, ok := t.ops[doc.OperationID]
	if !ok {
		return t.st.warnText.Render("operation  " + id + " (this fft does not know it)")
	}
	line := fmt.Sprintf("operation  %s  %s %s  →  fft %s", id, operation.Method, output.SanitizeCell(operation.Path),
		output.SanitizeCell(strings.Join(operation.Command.Path, " ")))
	if operation.Mutates {
		line += "  " + t.st.warnText.Render("(a write)")
	}
	return line
}

func (t *templatesScreen) paramRow(opened *openTemplate, field *paramField, selected bool, nameWidth, width int) string {
	theme := t.st
	marker := "  "
	if selected {
		marker = "> "
	}
	name := output.SanitizeCell(field.name)
	label := name + strings.Repeat(" ", max(nameWidth-ansi.StringWidth(name), 0))
	if selected {
		label = theme.selected.Render(label)
	}
	var value string
	switch {
	case selected && opened.editing:
		value = field.input.View()
	case field.value() == "":
		value = theme.dim.Render(field.input.Placeholder)
	default:
		value = output.SanitizeCell(field.input.Value())
	}
	path := theme.dim.Render(output.SanitizeCell(field.spec.Path))
	return clip(marker+label+"  "+path+"  "+value, width)
}
