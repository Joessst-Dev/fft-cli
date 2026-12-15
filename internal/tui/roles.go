package tui

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// whoami is `fft auth whoami -o json`.
type whoami struct {
	UserID string      `json:"userId"`
	Email  string      `json:"email"`
	Roles  []roleGrant `json:"roles"`
}

// scope is what a read about the current project is about: the project, and the
// selection that chose it. A read for another scope says nothing about this one.
type scope struct {
	switches uint64
	project  string
}

func (s *session) scope() scope {
	return scope{switches: s.switches, project: s.currentProject()}
}

type roleKeys struct {
	up      key.Binding
	down    key.Binding
	refresh key.Binding
}

func newRoleKeys() roleKeys {
	return roleKeys{
		up:      key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "scroll")),
		down:    key.NewBinding(key.WithKeys("down", "j")),
		refresh: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh")),
	}
}

// rolesScreen shows the user's roles on the current project, what they permit,
// and the operations they appear not to permit. What it reads is also what the
// Operations list greys, and what a question about sending a request warns of.
type rolesScreen struct {
	s    *session
	st   styles
	keys roleKeys

	// ops is every operation, in the catalog's order.
	ops []Operation

	// asked is the scope roles were last asked for, and requested whether they
	// have been asked for at all. gen counts the reads, so that only the last
	// one's answer is taken.
	asked     scope
	requested bool
	gen       uint64
	loading   bool

	// signIns is the session's count of credential checks when the roles were
	// last asked for. A read that failed is tried again once it has moved.
	signIns uint64

	// shown is the scope what is on display was read for, and project the project
	// whoami answered for; me and missing are nil until a read has succeeded.
	shown   scope
	project string
	me      *whoami
	missing []Operation
	failure *failure
	notice  string

	scroll int
}

func newRolesScreen(shared *session, theme styles, cat Catalog) *rolesScreen {
	roles := &rolesScreen{s: shared, st: theme, keys: newRoleKeys()}
	if cat != nil {
		for _, group := range cat.Groups() {
			roles.ops = append(roles.ops, group.Operations...)
		}
	}
	return roles
}

func (r *rolesScreen) focused() bool { return false }

// want reads the roles, unless they have been asked for the current project
// already. It is called while a screen that uses them is on display, so the
// request is only made once somebody looks.
func (r *rolesScreen) want() tea.Cmd {
	if r.requested && r.asked == r.s.scope() && !r.retry() {
		return nil
	}
	return r.load(true)
}

// retry reports whether the last read, which failed, may succeed now: the
// credentials it lacked have checked out since. Nobody has to press r for the
// greying to come back after a sign-in that works.
func (r *rolesScreen) retry() bool {
	return !r.loading && r.failure != nil && r.shown == r.s.scope() && r.signIns != r.s.signIns
}

// load reads the roles. background is a read nobody asked for, which the request
// history leaves out: it would count as a use of the operation, and star it on the
// Operations list, every time the UI looked. An r is the user's own request, and
// is recorded as `fft auth whoami` typed in a shell would be.
func (r *rolesScreen) load(background bool) tea.Cmd {
	asked := r.s.scope()
	r.asked, r.requested, r.loading = asked, true, true
	r.signIns = r.s.signIns
	r.gen++
	gen := r.gen

	if r.s.usingEmulator() {
		// Nothing is sent. The emulator accepts every request without looking at the
		// bearer token, so it has no accounts and no roles — and it answers whoami
		// from the spec's own sample, which would read as the user's roles and go on
		// to grey operations on the strength of a fixture.
		r.loading, r.shown = false, asked
		r.me, r.missing, r.failure = nil, nil, nil
		r.s.grants = nil
		r.notice = "This session is using the emulator, which authenticates nobody: there is no " +
			"sign-in and no account, so there are no roles to show and no operation is greyed."
		return nil
	}

	act := r.s.scoped("auth", "whoami")
	target := r.s.target()
	act.inv.Project = target
	act.inv.Background = background
	return r.s.start(act, func(result Result) tea.Cmd {
		// An answer for a project the UI has left is not about this one, and the
		// switch asks again once the roles are looked at.
		if gen != r.gen || r.s.switches != asked.switches {
			return nil
		}
		r.loading = false
		r.shown = asked
		r.me, r.missing, r.failure, r.notice = nil, nil, nil, ""
		r.s.grants = nil

		switch result.ExitCode {
		case exitcode.OK:
		case exitcode.Config:
			r.notice = "No project is selected, so there are no roles to show. Add or choose one on the Projects screen (1)."
			return nil
		default:
			r.failure = &failure{what: "reading your roles", result: result}
			return nil
		}

		var me whoami
		if err := json.Unmarshal(result.Stdout, &me); err != nil {
			r.failure = &failure{
				what:   "reading your roles",
				result: errorResult(err),
			}
			return nil
		}
		r.me = &me
		r.project = cmp.Or(result.Project, target, asked.project)
		r.s.grants = newGrants(r.project, me.Roles)
		for _, operation := range r.ops {
			if r.s.grants.check(operation) == accessLacking {
				r.missing = append(r.missing, operation)
			}
		}
		return nil
	})
}

func (r *rolesScreen) update(message tea.Msg) tea.Cmd {
	keyMsg, isKey := message.(tea.KeyPressMsg)
	if !isKey {
		return nil
	}
	switch {
	case key.Matches(keyMsg, r.keys.refresh):
		return r.load(false)
	case key.Matches(keyMsg, r.keys.up):
		r.scroll = max(r.scroll-1, 0)
	case key.Matches(keyMsg, r.keys.down):
		r.scroll++
	}
	return nil
}

func (r *rolesScreen) bindings() []key.Binding {
	return []key.Binding{r.keys.up, r.keys.refresh}
}

func (r *rolesScreen) legend() []legendSection {
	return []legendSection{{entries: []legendEntry{
		{of: r.keys.up, desc: "scroll"},
		{of: r.keys.refresh, desc: "read your roles again (fft auth whoami)"},
	}}}
}

func (r *rolesScreen) equivalent() shellCommand {
	return r.s.scoped("auth", "whoami").display
}

func (r *rolesScreen) view(width, height int) string {
	theme := r.st
	head := []string{theme.title.Render("Roles"), ""}
	current := r.shown == r.s.scope()

	switch {
	case r.loading && (!current || r.me == nil):
		head = append(head, theme.dim.Render("Reading your roles…"))
		return strings.Join(head, "\n")
	case !r.requested || !current:
		head = append(head, theme.dim.Render("Your roles are read when you look at them. Press r to read them now."))
		return strings.Join(head, "\n")
	case r.notice != "":
		head = append(head, wrap(r.notice, width))
		return strings.Join(head, "\n")
	case r.failure != nil:
		head = append(head,
			r.failure.view(theme, width),
			"",
			wrap(theme.warnText.Render("Your roles are unknown, so no operation is greyed. Press r to try again."), width))
		return strings.Join(head, "\n")
	}

	me := r.me
	project := r.project
	if r.s.headless {
		project += " (environment)"
	}
	head = append(head, wrap(output.SanitizeCell(fmt.Sprintf("Signed in as %s (user %s) on %s.",
		me.Email, me.UserID, project)), width), "")

	body := r.roleLines(width)
	body = append(body, "")
	body = append(body, r.missingLines(width)...)
	body = append(body, "")
	body = append(body, strings.Split(wrap(theme.dim.Render("Greying is only a hint: a role can be limited to some "+
		"facilities, which fft cannot see. A greyed operation can still be sent, and the tenant decides."), width), "\n")...)

	top := strings.Join(head, "\n")
	room := max(height-lipgloss.Height(top), 1)
	shown, scroll := window(body, r.scroll, room)
	r.scroll = scroll
	return strings.Join(append([]string{top}, shown...), "\n")
}

// roleLines is the role → permissions table, a role's permissions wrapped under
// its column.
func (r *rolesScreen) roleLines(width int) []string {
	theme := r.st
	if len(r.me.Roles) == 0 {
		return strings.Split(wrap("You hold no roles on this project, so the tenant refuses every request "+
			"that needs a permission.", width), "\n")
	}
	nameWidth := len("ROLE")
	for _, role := range r.me.Roles {
		nameWidth = max(nameWidth, ansi.StringWidth(output.SanitizeCell(role.Name)))
	}
	gap := strings.Repeat(" ", nameWidth+2)
	lines := []string{theme.dim.Render(pad("ROLE", nameWidth) + "  PERMISSIONS")}
	for _, role := range r.me.Roles {
		perms := "none"
		if len(role.Permissions) > 0 {
			perms = output.SanitizeCell(strings.Join(role.Permissions, ", "))
		}
		wrapped := strings.Split(ansi.Wrap(perms, max(width-nameWidth-2, 20), ""), "\n")
		lines = append(lines, pad(output.SanitizeCell(role.Name), nameWidth)+"  "+wrapped[0])
		for _, more := range wrapped[1:] {
			lines = append(lines, gap+more)
		}
	}
	return lines
}

// missingLines lists the operations the roles appear not to permit.
func (r *rolesScreen) missingLines(width int) []string {
	theme := r.st
	if len(r.missing) == 0 {
		return []string{"Your roles permit every operation whose permission the API documents."}
	}
	noun := "operations"
	if len(r.missing) == 1 {
		noun = "operation"
	}
	lines := []string{theme.title.Render(fmt.Sprintf("You appear to lack the permission for %d %s", len(r.missing), noun))}
	for _, operation := range r.missing {
		line := "  " + pad(output.SanitizeCell(operation.ID), opIDWidth) + " " +
			output.SanitizeCell(operation.Method+" "+operation.Path) + "  " +
			theme.dim.Render("needs "+needs(operation.Permissions))
		lines = append(lines, clip(line, width))
	}
	return lines
}

// needs names the permissions an operation accepts, any one of which is enough.
func needs(perms []string) string {
	if len(perms) == 1 {
		return output.SanitizeCell(perms[0])
	}
	return "any of " + output.SanitizeCell(strings.Join(perms, ", "))
}
