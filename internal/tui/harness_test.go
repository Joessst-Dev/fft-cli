package tui

import (
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeRunner records what the UI asks of it and runs nothing. A spec finishes a
// run by handing the model the event the real runner would have sent.
type fakeRunner struct {
	started   []Invocation
	cancelled []RunID
	answers   []answer
	projects  []string
	emulators []string
	events    chan RunEvent
	startErr  error
}

// answer is one call to [Runner.Answer].
type answer struct {
	run      RunID
	question uint64
	yes      bool
}

func newFakeRunner() *fakeRunner {
	runner := &fakeRunner{events: make(chan RunEvent)}
	// Anything still waiting on an event gives up once the spec is over.
	DeferCleanup(func() { close(runner.events) })
	return runner
}

func (r *fakeRunner) Start(inv Invocation) (RunID, error) {
	if r.startErr != nil {
		return 0, r.startErr
	}
	r.started = append(r.started, inv)
	return RunID(len(r.started)), nil
}

func (r *fakeRunner) Cancel(id RunID)         { r.cancelled = append(r.cancelled, id) }
func (r *fakeRunner) Events() <-chan RunEvent { return r.events }
func (r *fakeRunner) Answer(id RunID, questionID uint64, yes bool) {
	r.answers = append(r.answers, answer{run: id, question: questionID, yes: yes})
}
func (r *fakeRunner) SetProject(name string)         { r.projects = append(r.projects, name) }
func (r *fakeRunner) SetEmulator(base string)        { r.emulators = append(r.emulators, base) }
func (r *fakeRunner) args(id RunID) []string         { return r.started[id-1].Args }
func (r *fakeRunner) stdin(id RunID) string          { return string(r.started[id-1].Stdin) }
func (r *fakeRunner) exclusive(id RunID) bool        { return r.started[id-1].Exclusive }
func (r *fakeRunner) invocation(id RunID) Invocation { return r.started[id-1] }

// commandLines is every started invocation's argv, joined, in order.
func (r *fakeRunner) commandLines() []string {
	lines := make([]string, len(r.started))
	for i, inv := range r.started {
		lines[i] = strings.Join(inv.Args, " ")
	}
	return lines
}

// harness drives the root model the way Bubble Tea would, one message at a time.
type harness struct {
	r      *fakeRunner
	m      *app
	now    time.Time
	done   map[RunID]bool
	editor *fakeEditor
	env    map[string]string
	tmp    string

	// questions counts the questions the harness has had runs ask.
	questions uint64
}

func newHarness(opts Options) *harness {
	driver := &harness{
		r:      newFakeRunner(),
		now:    time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC),
		done:   map[RunID]bool{},
		editor: &fakeEditor{},
		env:    map[string]string{"EDITOR": "fake-editor --wait"},
		tmp:    GinkgoT().TempDir(),
	}
	opts.Runner = driver.r
	opts.Now = func() time.Time { return driver.now }
	if opts.Catalog == nil {
		opts.Catalog = fakeCatalog{}
	}
	opts.execProcess = driver.editor.exec
	opts.getenv = func(name string) string { return driver.env[name] }
	opts.environ = func() []string {
		environ := make([]string, 0, len(driver.env))
		for name, value := range driver.env {
			environ = append(environ, name+"="+value)
		}
		return environ
	}
	opts.tempDir = driver.tmp
	driver.m = newApp(opts)
	driver.send(tea.WindowSizeMsg{Width: 140, Height: 40})
	// Init's own command waits on the runner; only its side effects matter here.
	_ = driver.m.Init()
	return driver
}

func (h *harness) send(message tea.Msg) tea.Cmd {
	_, cmd := h.m.Update(message)
	return cmd
}

// press sends each key in turn, and returns what the last one asked for.
func (h *harness) press(keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, name := range keys {
		cmd = h.send(keyPress(name))
	}
	return cmd
}

// typeText types s one character at a time.
func (h *harness) typeText(text string) {
	for _, char := range text {
		h.send(tea.KeyPressMsg{Code: char, Text: string(char)})
	}
}

func keyPress(name string) tea.KeyPressMsg {
	special := map[string]tea.KeyPressMsg{
		"enter":     {Code: tea.KeyEnter},
		"esc":       {Code: tea.KeyEscape},
		"tab":       {Code: tea.KeyTab},
		"shift+tab": {Code: tea.KeyTab, Mod: tea.ModShift},
		"up":        {Code: tea.KeyUp},
		"down":      {Code: tea.KeyDown},
		"space":     {Code: tea.KeySpace, Text: " "},
		"ctrl+c":    {Code: 'c', Mod: tea.ModCtrl},
		"ctrl+p":    {Code: 'p', Mod: tea.ModCtrl},
		"ctrl+r":    {Code: 'r', Mod: tea.ModCtrl},
		"ctrl+s":    {Code: 's', Mod: tea.ModCtrl},
		"left":      {Code: tea.KeyLeft},
		"right":     {Code: tea.KeyRight},
	}
	if pressed, ok := special[name]; ok {
		return pressed
	}
	runes := []rune(name)
	Expect(runes).To(HaveLen(1), "not a key the harness knows: %q", name)
	return tea.KeyPressMsg{Code: runes[0], Text: name}
}

// lookup is the most recent run started with exactly args.
func (h *harness) lookup(args ...string) RunID {
	GinkgoHelper()
	want := strings.Join(args, " ")
	for i := len(h.r.started); i > 0; i-- {
		if strings.Join(h.r.started[i-1].Args, " ") == want && !h.done[RunID(i)] {
			return RunID(i)
		}
	}
	Fail("no unfinished run of: " + want + "\nstarted: " + strings.Join(h.r.commandLines(), " | "))
	return 0
}

// finish ends the run started with args, as the runner would report it.
func (h *harness) finish(result Result, args ...string) tea.Cmd {
	GinkgoHelper()
	return h.finishID(h.lookup(args...), result)
}

func (h *harness) finishID(id RunID, result Result) tea.Cmd {
	h.done[id] = true
	return h.send(runEventMsg{ID: id, State: RunDone, Invocation: h.r.invocation(id), At: h.now, Result: result})
}

// wait lets the clock run past the moment a dialog starts taking keys.
func (h *harness) wait() {
	h.now = h.now.Add(armDelay)
}

// ask has run id ask text, as the runner reports a command's question, and returns
// the question's id.
func (h *harness) ask(id RunID, text, confirm string) uint64 {
	h.questions++
	inv := Invocation{}
	if int(id) <= len(h.r.started) {
		inv = h.r.invocation(id)
	}
	h.send(runEventMsg{ID: id, State: RunRunning, Invocation: inv, At: h.now,
		Question: &Question{ID: h.questions, Text: text, Confirm: confirm}})
	return h.questions
}

// chunk has run id produce output, as the runner reports a streaming run's.
func (h *harness) chunk(id RunID, text string) {
	h.send(runEventMsg{ID: id, State: RunRunning, Invocation: h.r.invocation(id), At: h.now,
		Chunk: &Chunk{Stderr: true, Bytes: []byte(text)}})
}

func ok(stdout string) Result { return Result{ExitCode: 0, Stdout: []byte(stdout)} }

func failed(code int, stderr string) Result {
	return Result{ExitCode: code, Stderr: []byte(stderr)}
}

// view is the screen as a user reads it, without the escape sequences.
func (h *harness) view() string {
	return ansi.Strip(h.m.View().Content)
}

// msgsOf runs cmd and whatever it batches, and returns the messages that arrive
// promptly. A command that waits — on the runner, on a timer — is left waiting.
func msgsOf(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	select {
	case message := <-got:
		if batch, isBatch := message.(tea.BatchMsg); isBatch {
			return msgsOfBatch(batch)
		}
		return []tea.Msg{message}
	case <-time.After(50 * time.Millisecond):
		return nil
	}
}

func msgsOfBatch(batch tea.BatchMsg) []tea.Msg {
	var all []tea.Msg
	for _, batched := range batch {
		all = append(all, msgsOf(batched)...)
	}
	return all
}

func quits(cmd tea.Cmd) bool {
	return slices.ContainsFunc(msgsOf(cmd), func(message tea.Msg) bool {
		_, isQuit := message.(tea.QuitMsg)
		return isQuit
	})
}

// clipboard is what cmd put on the clipboard, "" if nothing. Bubble Tea's message
// for it is unexported, and is a string underneath.
func clipboard(cmd tea.Cmd) string {
	for _, message := range msgsOf(cmd) {
		value := reflect.ValueOf(message)
		if value.Kind() == reflect.String && strings.Contains(value.Type().String(), "setClipboard") {
			return value.String()
		}
	}
	return ""
}

var errShutDown = errors.New("the command runner has been shut down")

const (
	twoProjects = `[
	  {"name":"staging","active":true,"baseUrl":"https://staging.example.com","email":"bot@ocff-acme-staging.com","credential":"keyring","readOnly":false},
	  {"name":"prod","active":false,"baseUrl":"https://prod.example.com","email":"bot@ocff-acme-prd.com","credential":"keyring","readOnly":true}
	]`

	validToken = `{"project":"staging","store":"keyring","signIn":"password","token":"valid",
	  "expired":false,"expiresAt":"2026-07-12T12:42:00Z"}`
)

// loaded has the harness answer the two runs the UI starts with.
func (h *harness) loaded(projects, status string) {
	GinkgoHelper()
	h.finish(ok(projects), "project", "list")
	h.finish(ok(status), "auth", "status")
}

// pump hands the model every message cmd produces, and what those produce in turn,
// the way Bubble Tea would: how the list's search results come back.
func (h *harness) pump(cmd tea.Cmd) {
	for range 4 {
		msgs := msgsOf(cmd)
		if len(msgs) == 0 {
			return
		}
		var next []tea.Cmd
		for _, message := range msgs {
			next = append(next, h.send(message))
		}
		cmd = tea.Batch(next...)
	}
}

// search types query into the operations list's search, and applies it.
func (h *harness) search(query string) {
	GinkgoHelper()
	h.pump(h.press("/"))
	for _, char := range query {
		h.pump(h.send(tea.KeyPressMsg{Code: char, Text: string(char)}))
	}
}

// files is every file in the harness's temporary directory.
func (h *harness) files() []string {
	GinkgoHelper()
	entries, err := os.ReadDir(h.tmp)
	Expect(err).NotTo(HaveOccurred())
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// fakeEditor stands in for tea.ExecProcess: it records the editor the UI would
// hand the terminal to, and runs nothing until a spec says how the editor exits.
type fakeEditor struct {
	cmds      []*exec.Cmd
	callbacks []tea.ExecCallback
}

// editorOpened is what the fake's command produces; the real one hands the
// terminal over instead.
type editorOpened struct{}

func (e *fakeEditor) exec(command *exec.Cmd, callback tea.ExecCallback) tea.Cmd {
	e.cmds = append(e.cmds, command)
	e.callbacks = append(e.callbacks, callback)
	return func() tea.Msg { return editorOpened{} }
}

// path is the file the last editor was opened on.
func (e *fakeEditor) path() string {
	GinkgoHelper()
	Expect(e.cmds).NotTo(BeEmpty(), "no editor was opened")
	args := e.cmds[len(e.cmds)-1].Args
	return args[len(args)-1]
}

// exit has the last editor save content, unless it is nil, and exit with err.
func (h *harness) editorExits(content []byte, err error) tea.Cmd {
	GinkgoHelper()
	path := h.editor.path()
	if content != nil {
		Expect(os.WriteFile(path, content, 0o600)).To(Succeed())
	}
	callback := h.editor.callbacks[len(h.editor.callbacks)-1]
	return h.send(callback(err))
}

// The operations the fake catalog lists.
var (
	opListFacilities = Operation{
		ID: "searchFacility", Summary: "Search facilities", Method: "POST", Path: "/api/facilities/search",
		Tag: "Facilities (Core)", Permissions: []string{"FACILITY_READ"},
		// The real searchFacility is sent by two hand-written commands, and by fft api,
		// and opens fft facility search by default. The fake's default is deliberately
		// the other one: most specs need a read whose form has flags of every kind and
		// no body, and the search's required body would put an editor in each of them.
		Command: Command{
			Path: []string{"facility", "list"}, Curated: true, Table: true,
			Flags: []Flag{
				{Name: "status", Kind: FlagList, Usage: "Only facilities in this status", Enum: []string{"ONLINE", "OFFLINE"}},
				{Name: "size", Kind: FlagInt, Usage: "Page size", Default: "20"},
				{Name: "all", Kind: FlagBool, Usage: "Every page"},
			},
		},
		Also: []Command{
			{
				Path: []string{"facility", "search"}, Curated: true, Table: true, Body: true, BodyRequired: true,
				Flags: []Flag{
					{Name: "max-items", Kind: FlagInt, Usage: "Stop after this many"},
					{Name: "all", Kind: FlagBool, Usage: "Every page"},
				},
			},
			{
				Path: []string{"api", "searchFacility"}, Body: true,
				Flags: []Flag{
					{Name: "header", Kind: FlagPairs},
					{Name: "param", Kind: FlagPairs},
					{Name: "query", Kind: FlagPairs},
				},
			},
		},
	}
	opDeleteFacility = Operation{
		ID: "deleteFacility", Summary: "Delete a facility", Method: "DELETE", Path: "/api/facilities/{facilityId}",
		Tag: "Facilities (Core)", Mutates: true, Permissions: []string{"FACILITY_WRITE"},
		Command: Command{
			Path: []string{"facility", "delete"}, Curated: true, Confirms: true,
			Args: []Arg{{Name: "id", Required: true}},
		},
	}
	opReplaceFacility = Operation{
		ID: "replaceFacility", Summary: "Replace a facility", Method: "PUT", Path: "/api/facilities/{facilityId}",
		Tag: "Facilities (Core)", Mutates: true, SampleBody: `{"name":"sample"}`,
		Command: Command{
			Path: []string{"facility", "update"}, Curated: true, Body: true, BodyRequired: true, Example: true,
			Args: []Arg{{Name: "id", Required: true}},
			Flags: []Flag{
				{Name: "kind", Kind: FlagString, WithExample: true},
				{Name: "if-version", Kind: FlagInt},
			},
		},
	}
	opAddPickJob = Operation{
		ID: "addPickJob", Summary: "Create a pick job", Method: "POST", Path: "/api/pickjobs",
		Tag: "Picking (Operations)", Mutates: true, SampleBody: `{"pickLineItems":[]}`,
		Description: "Creates a pick job for the given line items.",
		Command:     Command{Path: []string{"picking", "add-pick-job"}, Body: true, BodyRequired: true},
	}
	opUnlockOrder = Operation{
		ID: "orderAction", Summary: "Unlock an order", Method: "POST", Path: "/api/orders/{orderId}/actions",
		Tag: "Orders (Operations)", Mutates: true,
		Command: Command{
			Path: []string{"order", "unlock"}, Curated: true,
			Args: []Arg{{Name: "id", Required: true}},
		},
	}
	opAPIGetPickJobs = Operation{
		ID: "getPickJobs", Summary: "List pick jobs", Method: "GET", Path: "/api/pickjobs",
		Tag: "Picking (Operations)",
		Command: Command{
			Path: []string{"api", "getPickJobs"},
			Flags: []Flag{
				{Name: "header", Kind: FlagPairs},
				{Name: "param", Kind: FlagPairs},
				{Name: "query", Kind: FlagPairs},
			},
		},
	}
	opGetPickJob = Operation{
		ID: "getPickJob", Summary: "Get a pick job", Method: "GET", Path: "/api/pickjobs/{pickJobId}",
		Tag: "Picking (Operations)",
		Command: Command{
			Path:  []string{"picking", "get-pick-job"},
			Flags: []Flag{{Name: "pick-job-id", Kind: FlagString, Required: true, Usage: "The pick job"}},
		},
	}
)

// fakeCatalog lists a handful of operations, and draws a table by quoting what it
// was given.
type fakeCatalog struct{}

func (fakeCatalog) Groups() []OperationGroup {
	return []OperationGroup{
		{Tag: "Facilities (Core)", Operations: []Operation{opDeleteFacility, opReplaceFacility, opListFacilities}},
		{Tag: "Picking (Operations)", Operations: []Operation{opAddPickJob, opGetPickJob}},
	}
}

func (fakeCatalog) Table(cmd Command, stdout []byte) (string, error) {
	if !cmd.Table {
		return "", errors.New("no table")
	}
	return "TABLE OF " + string(stdout), nil
}
