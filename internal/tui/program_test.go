package tui

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// scriptedRunner finishes every run on its own, the way the real runner does, and
// answers as a tenant with two projects would. It is safe for the program's
// goroutines.
type scriptedRunner struct {
	mu        sync.Mutex
	events    chan RunEvent
	next      RunID
	log       []string
	selected  []string
	emulators []string
	active    string
	hold      map[string]bool
}

func newScriptedRunner() *scriptedRunner {
	return &scriptedRunner{events: make(chan RunEvent, 64), active: "staging", hold: map[string]bool{}}
}

func (r *scriptedRunner) Start(inv Invocation) (RunID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	id := r.next
	line := strings.Join(inv.Args, " ")
	r.log = append(r.log, line)

	result := r.answer(inv.Args)
	held := r.hold[line]
	go func() {
		r.events <- RunEvent{ID: id, State: RunQueued, Invocation: inv, At: time.Now()}
		r.events <- RunEvent{ID: id, State: RunRunning, Invocation: inv, At: time.Now()}
		if !held {
			r.events <- RunEvent{ID: id, State: RunDone, Invocation: inv, At: time.Now(), Result: result}
		}
	}()
	return id, nil
}

// answer is what the command would print. The caller holds mu.
func (r *scriptedRunner) answer(args []string) Result {
	switch strings.Join(args[:2], " ") {
	case "project list":
		return ok(strings.NewReplacer("STAGING", boolJSON(r.active == "staging"), "PROD", boolJSON(r.active == "prod")).Replace(`[
		  {"name":"staging","active":STAGING,"baseUrl":"https://staging.example.com","credential":"keyring"},
		  {"name":"prod","active":PROD,"baseUrl":"https://prod.example.com","credential":"keyring","readOnly":true}
		]`))
	case "auth status":
		project := r.active
		if count := len(r.selected); count > 0 && r.selected[count-1] != "" {
			project = r.selected[count-1]
		}
		return ok(`{"project":"` + project + `","store":"keyring","signIn":"password","token":"valid","expiresAt":"2026-07-12T13:00:00Z"}`)
	case "project use":
		r.active = args[2]
	case "picking get-pick-job":
		result := ok(`{"id":"pj-1","status":"OPEN"}`)
		result.Status = 200
		return result
	}
	return ok(`{}`)
}

func boolJSON(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func (r *scriptedRunner) Cancel(RunID)               {}
func (r *scriptedRunner) Answer(RunID, uint64, bool) {}
func (r *scriptedRunner) Events() <-chan RunEvent    { return r.events }

func (r *scriptedRunner) SetProject(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.selected = append(r.selected, name)
}

func (r *scriptedRunner) SetEmulator(base string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.emulators = append(r.emulators, base)
}

func (r *scriptedRunner) commandLines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.log)
}

func (r *scriptedRunner) projects() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.selected)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(data)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// snapshot is the model's state, as read on the program's own event loop.
type snapshot struct {
	view     string
	inFlight int
}

// snapshotRequest asks a [probed] model for a snapshot.
type snapshotRequest chan snapshot

// probed answers snapshot requests from inside Update, which is the one place the
// model may be read while the program runs.
type probed struct{ *app }

func (p probed) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if request, isReq := message.(snapshotRequest); isReq {
		request <- snapshot{view: ansi.Strip(p.app.View().Content), inFlight: p.s.runs.inFlight()}
		return p, nil
	}
	_, cmd := p.app.Update(message)
	return p, cmd
}

// These run the UI as a real Bubble Tea program — its event loop, its renderer,
// the runner's event channel — and drive it only by sending it keys. What the
// program ends with is read from the model Run returns, once nothing else touches
// it.
var _ = Describe("the UI as a running program", func() {
	var (
		runner  *scriptedRunner
		out     *syncBuffer
		program *tea.Program
		ended   chan tea.Model
	)

	BeforeEach(func() {
		runner = newScriptedRunner()
		out = &syncBuffer{}
	})

	run := func() {
		now := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
		program = tea.NewProgram(probed{newApp(Options{Runner: runner, Catalog: fakeCatalog{}, Now: func() time.Time { return now }})},
			tea.WithContext(context.Background()),
			tea.WithInput(nil),
			tea.WithOutput(out),
			tea.WithWindowSize(120, 30),
			tea.WithoutSignals(),
		)
		ended = make(chan tea.Model, 1)
		go func() {
			defer GinkgoRecover()
			model, err := program.Run()
			// Killed is how cleanup ends a program a failed spec left running.
			if !errors.Is(err, tea.ErrProgramKilled) {
				Expect(err).NotTo(HaveOccurred())
			}
			ended <- model
		}()
		DeferCleanup(func() {
			program.Kill()
			Eventually(ended).Should(Receive())
		})
	}

	finalView := func() string {
		GinkgoHelper()
		var model tea.Model
		Eventually(ended).WithTimeout(5 * time.Second).Should(Receive(&model))
		ended <- model
		return ansi.Strip(model.View().Content)
	}

	current := func() snapshot {
		request := make(snapshotRequest, 1)
		program.Send(request)
		select {
		case snap := <-request:
			return snap
		case <-time.After(time.Second):
			return snapshot{inFlight: -1}
		}
	}
	view := func() string { return current().view }
	inFlight := func() int { return current().inFlight }

	// loaded waits until the list is on screen, so that a key sent next has rows to
	// act on.
	loaded := func() {
		GinkgoHelper()
		Eventually(view).Should(ContainSubstring("prod.example.com"))
	}

	It("switches project: the switch, then a sign-in on its own, then the new state", func() {
		// when / then
		run()
		Eventually(runner.commandLines).Should(Equal([]string{"project list", "auth status"}))
		Eventually(out.String).Should(ContainSubstring("\x1b[?1049h"), "the UI is not on the alternate screen")
		loaded()

		program.Send(keyPress("down"))
		program.Send(keyPress("enter"))

		Eventually(runner.projects).Should(Equal([]string{"prod"}))
		Eventually(runner.commandLines).Should(HaveLen(6))
		lines := runner.commandLines()
		Expect(lines[2]).To(Equal("project use prod"))
		Expect(lines[3:5]).To(ConsistOf("project list", "auth whoami"))
		Expect(lines[5]).To(Equal("auth status"))
		Eventually(inFlight).Should(BeZero())

		program.Send(keyPress("q"))
		final := finalView()
		Expect(final).To(ContainSubstring("Now using prod."))
		Expect(final).To(ContainSubstring("fft · prod · RO · token 1h00m left"))
		Expect(final).To(MatchRegexp(`\* prod`))
	})

	It("finds an operation, sends it, and shows what came back", func() {
		// given
		run()
		loaded()

		program.Send(keyPress("2"))

		// when / then
		program.Send(keyPress("/"))
		for _, char := range "getPick" {
			program.Send(tea.KeyPressMsg{Code: char, Text: string(char)})
		}
		// The search answers in the background; enter applies it once it has.
		Eventually(view).Should(ContainSubstring("1 operation"))
		program.Send(keyPress("enter"))
		program.Send(keyPress("enter"))
		Eventually(view).Should(ContainSubstring("--pick-job-id (required)"))

		program.Send(keyPress("enter"))
		for _, char := range "pj-1" {
			program.Send(tea.KeyPressMsg{Code: char, Text: string(char)})
		}
		program.Send(keyPress("enter"))
		program.Send(keyPress("s"))

		Eventually(runner.commandLines).Should(ContainElement("picking get-pick-job --pick-job-id pj-1"))
		Eventually(view).Should(ContainSubstring(`"status": "OPEN"`))
		Expect(view()).To(ContainSubstring("exit 0 (success) · HTTP 200"))
		Expect(view()).To(ContainSubstring("[4 Response]"))
	})

	It("asks before quitting while a command runs, and quits on yes", func() {
		// given
		runner.hold["project use prod"] = true
		run()
		loaded()

		program.Send(keyPress("down"))

		// when / then
		program.Send(keyPress("enter"))
		Eventually(runner.commandLines).Should(HaveLen(3))

		Eventually(inFlight).Should(Equal(1))
		program.Send(keyPress("q"))
		Eventually(view).Should(ContainSubstring("1 command is still running"))
		Expect(ended).NotTo(Receive(), "quit without asking")

		program.Send(keyPress("y"))
		Expect(finalView()).To(ContainSubstring("1 command is still running"))
	})
})
