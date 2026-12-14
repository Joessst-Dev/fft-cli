package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/Joessst-Dev/fft-cli/internal/output"
	"github.com/Joessst-Dev/fft-cli/internal/secrets"
)

// formInputWidth is how many cells a text row scrolls within: a base URL fits.
const formInputWidth = 60

// formInput is an empty text row of a form, formInputWidth cells wide.
func formInput(theme styles) textinput.Model {
	in := textinput.New()
	in.Prompt = ""
	// Without a width, bubbles shows only a placeholder's first character.
	in.SetWidth(formInputWidth)
	in.SetStyles(theme.input)
	return in
}

// formField is one row of the add form.
type formField struct {
	label string
	kind  fieldKind
	input textinput.Model
	on    bool
}

type fieldKind int

const (
	fieldText fieldKind = iota
	fieldSecret
	fieldToggle
	fieldCheck
)

// The add form's rows, in order. They are the flags of `fft project add`.
const (
	rowName = iota
	rowBaseURL
	rowAPIKey
	rowSignInWith
	rowLogin
	rowProjectID
	rowEnvironment
	rowTenant
	rowPassword
	rowReadOnly
	rowForce
	rowCount
)

type formKeys struct {
	next   key.Binding
	prev   key.Binding
	toggle key.Binding
	submit key.Binding
	cancel key.Binding
}

func newFormKeys() formKeys {
	return formKeys{
		next:   key.NewBinding(key.WithKeys("tab", "down", "enter"), key.WithHelp("tab/enter", "next field")),
		prev:   key.NewBinding(key.WithKeys("shift+tab", "up"), key.WithHelp("shift+tab", "previous field")),
		toggle: key.NewBinding(key.WithKeys("space"), key.WithHelp("space", "toggle")),
		submit: key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "add project")),
		cancel: key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
	}
}

// formEvent is what a key did to the form as a whole.
type formEvent int

const (
	formEditing formEvent = iota
	formSubmitted
	formCancelled
)

// addForm collects a new project. Its secrets — the API key and the password —
// are masked on screen and leave the form only as the run's stdin.
type addForm struct {
	st     styles
	fields []*formField
	focus  int
	keys   formKeys

	// problems are what the form itself found wrong, before anything ran.
	problems []string

	// failure is what `project add` said when it refused.
	failure *failure

	// submitting is set while the add runs, so that a second enter does not send a
	// second one.
	submitting bool
}

func newAddForm(theme styles) *addForm {
	form := &addForm{st: theme, keys: newFormKeys()}

	form.fields = make([]*formField, rowCount)
	text := func(label, placeholder string, kind fieldKind) *formField {
		in := formInput(theme)
		in.Placeholder = placeholder
		if kind == fieldSecret {
			in.EchoMode = textinput.EchoPassword
			in.EchoCharacter = '•'
		}
		return &formField{label: label, kind: kind, input: in}
	}

	form.fields[rowName] = text("Name", "staging", fieldText)
	form.fields[rowBaseURL] = text("Base URL", "https://acme.api.fulfillmenttools.com", fieldText)
	form.fields[rowAPIKey] = text("API key", "the Firebase Web API key", fieldSecret)
	form.fields[rowSignInWith] = &formField{label: "Sign in with", kind: fieldToggle}
	form.fields[rowLogin] = text("Username", "the short login name", fieldText)
	form.fields[rowProjectID] = text("Project id", "acme", fieldText)
	form.fields[rowEnvironment] = text("Environment", "pre or prd", fieldText)
	form.fields[rowTenant] = text("Tenant", "optional", fieldText)
	form.fields[rowPassword] = text("Password", "", fieldSecret)
	form.fields[rowReadOnly] = &formField{label: "Read-only", kind: fieldCheck}
	form.fields[rowForce] = &formField{label: "Replace existing", kind: fieldCheck}

	form.fields[rowName].focus()
	return form
}

func (f *addForm) useEmail() bool { return f.fields[rowSignInWith].on }

func (f *addForm) value(row int) string {
	return strings.TrimSpace(f.fields[row].input.Value())
}

func (f *addForm) update(message tea.Msg) (formEvent, tea.Cmd) {
	switch message := message.(type) {
	case tea.KeyPressMsg:
		return f.key(message)
	case tea.PasteMsg:
		return formEditing, f.paste(message)
	default:
		return formEditing, nil
	}
}

// paste types pasted text into the focused text row. A copied line usually brings
// its line break along, which the field would keep as a trailing space — and a
// password must arrive exactly as it was copied, so the break is dropped.
func (f *addForm) paste(pasteMessage tea.PasteMsg) tea.Cmd {
	field := f.fields[f.focus]
	if field.kind != fieldText && field.kind != fieldSecret {
		return nil
	}
	var cmd tea.Cmd
	field.input, cmd = field.input.Update(trimPaste(pasteMessage))
	return cmd
}

func (f *addForm) key(keyMessage tea.KeyPressMsg) (formEvent, tea.Cmd) {
	switch {
	case key.Matches(keyMessage, f.keys.cancel):
		return formCancelled, nil
	case key.Matches(keyMessage, f.keys.submit):
		return f.submit()
	case keyMessage.String() == "enter" && f.focus == rowCount-1:
		return f.submit()
	case key.Matches(keyMessage, f.keys.next):
		f.move(1)
		return formEditing, nil
	case key.Matches(keyMessage, f.keys.prev):
		f.move(-1)
		return formEditing, nil
	}

	field := f.fields[f.focus]
	switch field.kind {
	case fieldToggle, fieldCheck:
		if key.Matches(keyMessage, f.keys.toggle) {
			f.flip(field)
		}
		return formEditing, nil
	default:
		var cmd tea.Cmd
		field.input, cmd = field.input.Update(keyMessage)
		return formEditing, cmd
	}
}

// flip turns an on/off field over. The sign-in choice decides what the login
// field is called.
func (f *addForm) flip(field *formField) {
	field.on = !field.on
	if f.focus == rowSignInWith {
		f.relabelLogin()
	}
}

func (f *addForm) submit() (formEvent, tea.Cmd) {
	if f.submitting {
		return formEditing, nil
	}
	f.problems = f.validate()
	if len(f.problems) > 0 {
		return formEditing, nil
	}
	return formSubmitted, nil
}

func (f *addForm) move(by int) {
	f.fields[f.focus].blur()
	f.focus = (f.focus + by + rowCount) % rowCount
	f.fields[f.focus].focus()
}

// focus gives a text row the cursor. A toggle or a checkbox has no text input to
// focus: its zero value was never built, and focusing it would start a cursor that
// does not exist.
func (ff *formField) focus() {
	if ff.kind == fieldText || ff.kind == fieldSecret {
		ff.input.Focus()
	}
}

func (ff *formField) blur() {
	if ff.kind == fieldText || ff.kind == fieldSecret {
		ff.input.Blur()
	}
}

func (f *addForm) relabelLogin() {
	login := f.fields[rowLogin]
	if f.useEmail() {
		login.label = "Email"
		login.input.Placeholder = "the full sign-in address"
	} else {
		login.label = "Username"
		login.input.Placeholder = "the short login name"
	}
}

// validate finds what `project add` would refuse, so the form can say so before
// anything runs. It is a courtesy, not the check: the command validates again.
func (f *addForm) validate() []string {
	var problems []string
	require := func(row int, what string) {
		if f.value(row) == "" {
			problems = append(problems, what+" is required")
		}
	}

	require(rowName, "the name")
	if name := f.value(rowName); name != "" {
		if err := secrets.ValidateProjectName(name); err != nil {
			problems = append(problems, err.Error())
		}
	}

	require(rowBaseURL, "the base URL")
	if baseURL := f.value(rowBaseURL); baseURL != "" && !strings.HasPrefix(baseURL, "https://") && !strings.HasPrefix(baseURL, "http://") {
		// http:// is let through for a local emulator; project add refuses it for
		// anything but a loopback host, and says so.
		problems = append(problems, "the base URL must start with https:// (http:// only for localhost)")
	}

	require(rowAPIKey, "the API key")

	login := f.value(rowLogin)
	switch {
	case f.useEmail():
		require(rowLogin, "the email")
		if login != "" && !strings.Contains(login, "@") {
			problems = append(problems, "the email must be a full address")
		}
	default:
		require(rowLogin, "the username")
		if strings.Contains(login, "@") {
			problems = append(problems, "the username is the short login name; switch to email for a full address")
		}
		require(rowProjectID, "the project id (to build the sign-in address)")
		require(rowEnvironment, "the environment (to build the sign-in address)")
	}

	if f.fields[rowPassword].input.Value() == "" {
		problems = append(problems, "the password is required")
	}
	return problems
}

// args is the `project add` command line the form describes. It holds no secret:
// the API key and the password travel on stdin, see [addForm.action].
func (f *addForm) args() []string {
	args := []string{"project", "add", f.value(rowName),
		"--base-url", f.value(rowBaseURL),
	}
	if f.useEmail() {
		args = append(args, "--email", f.value(rowLogin))
	} else {
		args = append(args, "--username", f.value(rowLogin))
	}
	for _, opt := range []struct {
		row  int
		flag string
	}{
		{rowProjectID, "--project-id"},
		{rowEnvironment, "--env"},
		{rowTenant, "--tenant"},
	} {
		if value := f.value(opt.row); value != "" {
			args = append(args, opt.flag, value)
		}
	}
	if f.fields[rowReadOnly].on {
		args = append(args, "--read-only")
	}
	if f.fields[rowForce].on {
		args = append(args, "--force")
	}
	return append(args, "--api-key-stdin", "--password-stdin")
}

// action is the `project add` the form describes, with its secrets. They travel on
// stdin — the API key on the first line, the password after it — so that neither
// the argument list nor its display can hold them. It is built once, on submit;
// what the screen shows is built from [addForm.args] alone.
func (f *addForm) action() action {
	args := f.args()
	// The password is sent exactly as typed; the key is trimmed, as the flag is.
	stdin := f.value(rowAPIKey) + "\n" + f.fields[rowPassword].input.Value()
	return action{
		inv:     Invocation{Args: args, Stdin: []byte(stdin), Exclusive: true},
		display: commandLine(args),
	}
}

// view is the field's value as the form draws it.
func (ff *formField) view() string {
	switch ff.kind {
	case fieldToggle:
		if ff.on {
			return "( ) username  (•) email"
		}
		return "(•) username  ( ) email"
	case fieldCheck:
		if ff.on {
			return "[x]"
		}
		return "[ ]"
	default:
		return ff.input.View()
	}
}

func (f *addForm) bindings() []key.Binding {
	return []key.Binding{f.keys.next, f.keys.prev, f.keys.toggle, f.keys.submit, f.keys.cancel}
}

func (f *addForm) view(width int) string {
	theme := f.st
	lines := []string{theme.title.Render("Add a project"), ""}
	for i, field := range f.fields {
		marker := "  "
		if i == f.focus {
			marker = "> "
		}
		label := fmt.Sprintf("%s%-17s", marker, field.label)
		if i == f.focus {
			label = theme.selected.Render(label)
		}

		lines = append(lines, clip(label+field.view(), width))
	}

	lines = append(lines, "")
	if f.submitting {
		lines = append(lines, theme.dim.Render("Adding the project and checking its credentials…"))
	}
	for _, problem := range f.problems {
		lines = append(lines, theme.errorText.Render("• "+output.SanitizeCell(problem)))
	}
	if f.failure != nil {
		lines = append(lines, f.failure.view(theme, width))
	}
	lines = append(lines,
		theme.dim.Render(clip("runs: "+commandLine(f.args()).String(), width)),
		theme.dim.Render("The API key and password are passed on stdin, never on the command line."))
	return strings.Join(lines, "\n")
}
