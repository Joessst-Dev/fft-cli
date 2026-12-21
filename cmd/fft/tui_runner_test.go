package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

// runTimeout bounds how long a spec waits for a run to report. It is only ever
// reached on a failure, so it is sized for the slowest runner CI has rather than the
// typical one: a bound a green run can reach is a flake, not a check. That runner is
// Windows under -race, where 10s was not enough for a run that sends nothing and
// spawns nothing — a `project add` timed out a few seconds into the suite, in a job
// where another package's three trivial specs took 15.5s against their usual 1.1s.
const runTimeout = 30 * time.Second

// newRunner is a runner over the spec's Deps, shut down when the spec ends.
func (c *cli) newRunner() *cliRunner {
	runner := newCLIRunner(context.Background(), c.deps, uiRun{})
	DeferCleanup(runner.Close)
	return runner
}

// awaitDone reads r's events until every run in ids has finished, and returns
// their results.
func awaitDone(runner tui.Runner, ids ...tui.RunID) map[tui.RunID]tui.Result {
	GinkgoHelper()

	want := make(map[tui.RunID]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}

	done := make(map[tui.RunID]tui.Result, len(ids))
	for len(done) < len(ids) {
		var event tui.RunEvent
		Eventually(runner.Events()).WithTimeout(runTimeout).Should(Receive(&event))
		if event.State == tui.RunDone && want[event.ID] {
			done[event.ID] = event.Result
		}
	}
	return done
}

// awaitState reads r's events until run id enters state.
func awaitState(runner tui.Runner, id tui.RunID, state tui.RunState) {
	GinkgoHelper()
	for {
		var event tui.RunEvent
		Eventually(runner.Events()).WithTimeout(runTimeout).Should(Receive(&event))
		if event.ID == id && event.State == state {
			return
		}
	}
}

// configuredTenant is [cli.fakeTenant] reached through the config file rather than
// the environment: two projects, "prod" (the active one) and "other", both pointing
// at it. The runner's config-file handling can only be seen with a config file.
func (c *cli) configuredTenant(handle func(w http.ResponseWriter, r *http.Request)) *tenant {
	api := &tenant{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.record(call{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()})
		handle(w, r)
	}))
	DeferCleanup(srv.Close)

	fftConfig := config.New()
	fftConfig.ActiveProject = "prod"
	for _, name := range []string{"prod", "other"} {
		fftConfig.Upsert(config.Project{
			Name:           name,
			BaseURL:        srv.URL + "/" + name,
			FirebaseAPIKey: "AIzaSyExample",
			Email:          "bot@ocff-acme-" + name + ".com",
		})
	}
	Expect(c.deps.Config.Save(fftConfig)).To(Succeed())
	return api
}

// activeProject is the project the config file on disk names as active.
func (c *cli) activeProject() string {
	GinkgoHelper()
	fftConfig, err := c.deps.Config.Load()
	Expect(err).NotTo(HaveOccurred())
	return fftConfig.ActiveProject
}

// start starts one invocation and fails the spec if the runner refuses it.
func start(runner tui.Runner, invocation tui.Invocation) tui.RunID {
	GinkgoHelper()
	id, err := runner.Start(invocation)
	Expect(err).NotTo(HaveOccurred())
	return id
}

// tuiRunnerSpecCommandAt is the command of the last operation in groups whose
// command has path.
func tuiRunnerSpecCommandAt(groups []tui.OperationGroup, path []string) tui.Command {
	var found tui.Command
	for _, group := range groups {
		found = tuiRunnerSpecLastCommandAt(group.Operations, path, found)
	}
	return found
}

// tuiRunnerSpecLastCommandAt is the command of the last of operations at path,
// or found when none is.
func tuiRunnerSpecLastCommandAt(operations []tui.Operation, path []string, found tui.Command) tui.Command {
	for _, operation := range operations {
		if slices.Equal(operation.Command.Path, path) {
			found = operation.Command
		}
	}
	return found
}

var _ = Describe("the TUI's command runner", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
	})

	It("sends a generated operation with its body on stdin, and returns the API's JSON", func() {
		// given
		api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"pj-1","status":"OPEN"}`))
		})
		runner := harness.newRunner()

		// when
		id := start(runner, tui.Invocation{
			Args:  []string{"picking", "add-pick-job", "--file", "-"},
			Stdin: []byte(`{"pickLineItems":[]}`),
		})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(result.Status).To(Equal(http.StatusOK))
		Expect(result.Duration).To(BeNumerically(">", 0))

		sent := api.only()
		Expect(sent.Method).To(Equal(http.MethodPost))
		Expect(sent.json()).To(HaveKey("pickLineItems"))

		// -o json was added for the UI, so stdout is the API's document.
		var doc map[string]any
		Expect(json.Unmarshal(result.Stdout, &doc)).To(Succeed(), "stdout was not JSON: %s", result.Stdout)
		Expect(doc).To(HaveKeyWithValue("id", "pj-1"))
	})

	It("runs a curated command whose table, read back from its JSON, is the one the shell prints", func() {
		// given
		harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSON(w, http.StatusOK, fixture("facility_managed.json"))
		})
		runner := harness.newRunner()

		// when / then
		id := start(runner, tui.Invocation{Args: []string{"facility", "get", "BER-01"}})
		result := awaitDone(runner, id)[id]
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)

		get := tuiRunnerSpecCommandAt(runner.Catalog().Groups(), []string{"facility", "get"})
		Expect(get.Table).To(BeTrue())
		table, err := runner.Catalog().Table(get, result.Stdout)
		Expect(err).NotTo(HaveOccurred())

		Expect(harness.run("facility", "get", "BER-01")).To(Equal(exitcode.OK), harness.errOut())
		Expect(table).To(Equal(harness.out()))
		Expect(table).To(ContainSubstring("BER-01"))
	})

	It("sends a read two commands share through the curated one, as written, with the table the shell prints", func() {
		// given
		api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSON(w, http.StatusOK, stockPage(fixture("stock.json"), fixture("stock_empty.json")))
		})
		runner := harness.newRunner()
		const body = `{"query":{"and":[{"tenantArticleId":{"eq":"4711"}},{"value":{"notEq":16777217}}]},"size":10}`

		search := catalogOps(runner.Catalog())["searchStock"].Command
		Expect(search.Path).To(Equal([]string{"stock", "search"}))
		Expect(search.Table).To(BeTrue())

		// when / then
		id := start(runner, tui.Invocation{Args: append(slices.Clone(search.Path), "--file", "-"), Stdin: []byte(body)})
		result := awaitDone(runner, id)[id]
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)

		sent := api.only()
		Expect(sent.Method).To(Equal(http.MethodPost))
		Expect(sent.Path).To(Equal("/api/stocks/search"))
		Expect(string(sent.Body)).To(Equal(body))

		table, err := runner.Catalog().Table(search, result.Stdout)
		Expect(err).NotTo(HaveOccurred())

		file := filepath.Join(GinkgoT().TempDir(), "query.json")
		Expect(os.WriteFile(file, []byte(body), 0o600)).To(Succeed())
		Expect(harness.run("stock", "search", "--file", file)).To(Equal(exitcode.OK), harness.errOut())
		Expect(table).To(Equal(harness.out()))
		Expect(table).To(ContainSubstring("shelf-a-12"))
	})

	It("never puts what a run reads on stdin into an event", func() {
		// given
		const body = `{"pickLineItems":[],"note":"stdin-must-not-appear"}`
		harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"pj-1"}`))
		})
		runner := harness.newRunner()

		// when
		id := start(runner, tui.Invocation{Args: []string{"picking", "add-pick-job", "--file", "-"}, Stdin: []byte(body)})
		var events []tui.RunEvent
		for {
			var event tui.RunEvent
			Eventually(runner.Events()).WithTimeout(runTimeout).Should(Receive(&event))
			events = append(events, event)
			if event.ID == id && event.State == tui.RunDone {
				break
			}
		}

		// then
		Expect(events).To(HaveLen(3))
		Expect(events[2].Result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", events[2].Result.Stderr)
		for _, event := range events {
			Expect(event.Invocation.Stdin).To(BeNil(), "state %d", event.State)
			Expect(fmt.Sprintf("%+v", event)).NotTo(ContainSubstring("stdin-must-not-appear"))
		}
	})

	It("refuses a write against a read-only project without sending anything", func() {
		// given
		api := harness.readOnlyProject(true)
		runner := harness.newRunner()
		runner.SetProject("prod")

		// when
		id := start(runner, tui.Invocation{
			Args:  []string{"picking", "add-pick-job", "--file", "-"},
			Stdin: []byte(`{"pickLineItems":[]}`),
		})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.ReadOnly))
		Expect(result.Status).To(BeZero(), "no response can have arrived")
		Expect(string(result.Stderr)).To(ContainSubstring(`project "prod" is read-only`))
		Expect(api.recorded()).To(BeEmpty(), "a read-only project was sent a request")
	})

	It("ends a cancelled run as an interrupted command would", func() {
		// given
		arrived := make(chan struct{}, 1)
		harness.fakeTenant(func(_ http.ResponseWriter, r *http.Request, _ []byte) {
			arrived <- struct{}{}
			// Held until fft gives up on it, which is the thing under test.
			<-r.Context().Done()
		})
		runner := harness.newRunner()

		id := start(runner, tui.Invocation{Args: []string{"picking", "get-pick-job", "--pick-job-id", "pj-1"}})
		Eventually(arrived).WithTimeout(runTimeout).Should(Receive())

		// when
		runner.Cancel(id)

		// then
		Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.Interrupted))
	})

	It("does not run a cancelled command that was waiting for the config file", func() {
		// given
		arrived := make(chan struct{}, 1)
		release := make(chan struct{})
		harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
			arrived <- struct{}{}
			<-release
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"pj-1"}`))
		})
		releaseAll := sync.OnceFunc(func() { close(release) })
		DeferCleanup(releaseAll)
		runner := harness.newRunner()

		// A read holds the config file open for reading, so the switch below has to
		// wait for it.
		blocking := start(runner, tui.Invocation{Args: []string{"picking", "get-pick-job", "--pick-job-id", "pj-1"}})
		Eventually(arrived).WithTimeout(runTimeout).Should(Receive())

		switching := start(runner, tui.Invocation{Args: []string{"project", "use", "other"}})
		awaitState(runner, switching, tui.RunRunning)

		// when
		runner.Cancel(switching)
		releaseAll()
		results := awaitDone(runner, blocking, switching)

		// then
		Expect(results[blocking].ExitCode).To(Equal(exitcode.OK), "stderr: %s", results[blocking].Stderr)
		Expect(results[switching].ExitCode).To(Equal(exitcode.Interrupted), "stderr: %s", results[switching].Stderr)
		Expect(harness.activeProject()).To(Equal("prod"), "a cancelled switch went ahead")
	})

	It("refuses a component's command inside the run itself, whatever resolved it beforehand", func() {
		// given
		harness.installFake(fakeManifest("hello"))
		var stdout, stderr bytes.Buffer

		// when
		code := execute(context.Background(), harness.deps.forRun(bytes.NewReader(nil), uiRun{}),
			[]string{"hello"}, nil, &stdout, &stderr)

		// then
		Expect(code).To(Equal(exitcode.Usage))
		Expect(stderr.String()).To(ContainSubstring("hello component"))
		Expect(stdout.String()).To(BeEmpty(), "the component ran anyway")
	})

	It("refuses a component's command, which would take over the terminal", func() {
		// given
		harness.installFake(fakeManifest("hello"))
		runner := harness.newRunner()

		// when
		id := start(runner, tui.Invocation{Args: []string{"hello"}})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.Usage))
		Expect(string(result.Stderr)).To(ContainSubstring("hello component"))
		Expect(result.Stdout).To(BeEmpty(), "the component ran anyway")
	})

	It("runs commands side by side, never more than its slots at once", func() {
		// given
		var inFlight, peak atomic.Int32
		release := make(chan struct{})

		api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			current := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				highest := peak.Load()
				if current <= highest || peak.CompareAndSwap(highest, current) {
					break
				}
			}
			<-release

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"pj-1"}`))
		})
		// Registered after the tenant, so it runs first: a handler still parked on
		// release would otherwise hold the server's Close forever.
		releaseAll := sync.OnceFunc(func() { close(release) })
		DeferCleanup(releaseAll)

		runner := harness.newRunner()

		const runs = 3 * runnerSlots
		ids := make([]tui.RunID, 0, runs)

		// when / then
		// A sequence: the runs must be seen held at the bound before they are
		// released.
		for range runs {
			ids = append(ids, start(runner, tui.Invocation{
				Args: []string{"picking", "get-pick-job", "--pick-job-id", "pj-1"},
			}))
		}

		// The runs arrive at the tenant and pile up there, up to the bound and no
		// further: the rest wait for a slot.
		Eventually(inFlight.Load).WithTimeout(runTimeout).Should(BeEquivalentTo(runnerSlots))
		Consistently(inFlight.Load).WithTimeout(100 * time.Millisecond).Should(BeEquivalentTo(runnerSlots))

		releaseAll()

		for id, result := range awaitDone(runner, ids...) {
			Expect(result.ExitCode).To(Equal(exitcode.OK), "run %d: %s", id, result.Stderr)
		}
		Expect(api.recorded()).To(HaveLen(runs))
		Expect(peak.Load()).To(BeEquivalentTo(runnerSlots))
	})

	Describe("a command that must run alone", func() {
		var (
			runner     *cliRunner
			arrived    chan struct{}
			releaseAll func()
			blocking   tui.RunID
		)

		BeforeEach(func() {
			arrived = make(chan struct{}, 1)
			release := make(chan struct{})
			harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
				arrived <- struct{}{}
				<-release
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"pj-1"}`))
			})
			releaseAll = sync.OnceFunc(func() { close(release) })
			DeferCleanup(releaseAll)

			runner = harness.newRunner()
			blocking = start(runner, tui.Invocation{Args: []string{"picking", "get-pick-job", "--pick-job-id", "pj-1"}})
			Eventually(arrived).WithTimeout(runTimeout).Should(Receive())
		})

		DescribeTable("waits for every run in flight to finish",
			func(invocation tui.Invocation) {
				// when / then
				// A sequence: the exclusive run must be seen held while the run in flight
				// lasts, before that run is released.
				alone := start(runner, invocation)
				awaitState(runner, alone, tui.RunRunning)

				// A free slot is not enough: the run in flight still holds the config file.
				Consistently(runner.Events()).WithTimeout(200 * time.Millisecond).ShouldNot(Receive())

				releaseAll()
				for id, result := range awaitDone(runner, blocking, alone) {
					Expect(result.ExitCode).To(Equal(exitcode.OK), "run %d: %s", id, result.Stderr)
				}
			},
			Entry("when the caller asks for it", tui.Invocation{Args: []string{"version"}, Exclusive: true}),
			Entry("when the command rewrites the config file", tui.Invocation{Args: []string{"project", "use", "other"}}),
		)

		It("holds back the runs that start after it", func() {
			// given
			releaseAll()
			Expect(awaitDone(runner, blocking)[blocking].ExitCode).To(Equal(exitcode.OK))

			// Now the exclusive run is the one in flight, held by the tenant in turn.
			second := make(chan struct{})
			harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
				arrived <- struct{}{}
				<-second
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"pj-1"}`))
			})
			releaseSecond := sync.OnceFunc(func() { close(second) })
			DeferCleanup(releaseSecond)

			// when / then
			// A sequence: the run after the exclusive one must be seen held before the
			// exclusive one is released.
			alone := start(runner, tui.Invocation{
				Args:      []string{"picking", "get-pick-job", "--pick-job-id", "pj-1"},
				Exclusive: true,
			})
			Eventually(arrived).WithTimeout(runTimeout).Should(Receive())

			after := start(runner, tui.Invocation{Args: []string{"version"}})
			awaitState(runner, after, tui.RunRunning)
			Consistently(runner.Events()).WithTimeout(200 * time.Millisecond).ShouldNot(Receive())

			releaseSecond()
			for id, result := range awaitDone(runner, alone, after) {
				Expect(result.ExitCode).To(Equal(exitcode.OK), "run %d: %s", id, result.Stderr)
			}
		})
	})

	When("every slot is taken", func() {
		var (
			runner     *cliRunner
			api        *tenant
			held       []tui.RunID
			releaseAll func()
		)

		BeforeEach(func() {
			arrived := make(chan struct{}, runnerSlots)
			release := make(chan struct{})
			api = harness.configuredTenant(func(w http.ResponseWriter, request *http.Request) {
				if strings.HasSuffix(request.URL.Path, "/HOLD") {
					arrived <- struct{}{}
					<-release
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"pj-1"}`))
			})
			releaseAll = sync.OnceFunc(func() { close(release) })
			DeferCleanup(releaseAll)

			runner = harness.newRunner()
			runner.SetProject("prod")
			held = nil
			for range runnerSlots {
				held = append(held, start(runner, tui.Invocation{Args: []string{"picking", "get-pick-job", "--pick-job-id", "HOLD"}}))
			}
			for range runnerSlots {
				Eventually(arrived).WithTimeout(runTimeout).Should(Receive())
			}
		})

		It("sends a queued run to the project selected when it was started, not when its turn came", func() {
			// when
			queued := start(runner, tui.Invocation{Args: []string{"picking", "get-pick-job", "--pick-job-id", "QUEUED"}})
			runner.SetProject("other")
			releaseAll()
			results := awaitDone(runner, append(held, queued)...)

			// then
			Expect(results[queued].ExitCode).To(Equal(exitcode.OK), "stderr: %s", results[queued].Stderr)
			Expect(api.recorded()).To(ContainElement(HaveField("Path", "/prod/api/pickjobs/QUEUED")))
			Expect(api.recorded()).NotTo(ContainElement(HaveField("Path", "/other/api/pickjobs/QUEUED")))
		})

		It("runs the commands that must run alone in the order they were started", func() {
			// when
			var switches []tui.RunID
			for _, name := range []string{"other", "prod", "other", "prod", "other", "prod", "other"} {
				switches = append(switches, start(runner, tui.Invocation{Args: []string{"project", "use", name}}))
			}
			releaseAll()

			// then
			var ran []tui.RunID
			finished := map[tui.RunID]bool{}
			for len(finished) < len(held)+len(switches) {
				var event tui.RunEvent
				Eventually(runner.Events()).WithTimeout(runTimeout).Should(Receive(&event))
				switch {
				case event.State == tui.RunRunning && slices.Contains(switches, event.ID):
					Expect(event.Invocation.Exclusive).To(BeTrue(), "project use rewrites the config file")
					ran = append(ran, event.ID)
				case event.State == tui.RunDone:
					Expect(event.Result.ExitCode).To(Equal(exitcode.OK), "run %d: %s", event.ID, event.Result.Stderr)
					finished[event.ID] = true
				}
			}
			Expect(ran).To(Equal(switches))
			Expect(harness.activeProject()).To(Equal("other"), "the last switch did not win")
		})

		It("keeps the line moving past an exclusive run cancelled while it waited", func() {
			// given
			first := start(runner, tui.Invocation{Args: []string{"project", "use", "prod"}})
			second := start(runner, tui.Invocation{Args: []string{"version"}, Exclusive: true})
			third := start(runner, tui.Invocation{Args: []string{"project", "use", "other"}})

			// when
			runner.Cancel(first)
			releaseAll()
			results := awaitDone(runner, append(held, first, second, third)...)

			// then
			Expect(results[first].ExitCode).To(Equal(exitcode.Interrupted))
			Expect(results[second].ExitCode).To(Equal(exitcode.OK), "stderr: %s", results[second].Stderr)
			Expect(results[third].ExitCode).To(Equal(exitcode.OK), "stderr: %s", results[third].Stderr)
			Expect(harness.activeProject()).To(Equal("other"))
		})
	})

	It("ends a run cancelled while it waited for a slot, without sending it", func() {
		// given
		arrived := make(chan struct{}, runnerSlots)
		release := make(chan struct{})
		api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			arrived <- struct{}{}
			<-release
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"pj-1"}`))
		})
		releaseAll := sync.OnceFunc(func() { close(release) })
		DeferCleanup(releaseAll)
		runner := harness.newRunner()

		held := make([]tui.RunID, 0, runnerSlots)
		for range runnerSlots {
			held = append(held, start(runner, tui.Invocation{Args: []string{"picking", "get-pick-job", "--pick-job-id", "pj-1"}}))
		}
		for range runnerSlots {
			Eventually(arrived).WithTimeout(runTimeout).Should(Receive())
		}

		// when / then
		queued := start(runner, tui.Invocation{Args: []string{"picking", "add-pick-job", "--data", `{"pickLineItems":[]}`}})
		awaitState(runner, queued, tui.RunQueued)
		runner.Cancel(queued)

		// It ends while every slot is still taken: it never needed one to stop.
		Expect(awaitDone(runner, queued)[queued].ExitCode).To(Equal(exitcode.Interrupted))

		releaseAll()
		awaitDone(runner, held...)
		Expect(api.recorded()).To(HaveLen(runnerSlots), "the cancelled run was sent")
	})

	It("shuts down while its runs are blocked on an events buffer nobody reads", func() {
		// given
		runner := newCLIRunner(context.Background(), harness.deps, uiRun{})

		// Three events a run, and more runs than the buffer has room for.
		for range runnerEventBuffer {
			start(runner, tui.Invocation{Args: []string{"version"}})
		}
		Eventually(func() int { return len(runner.events) }).WithTimeout(runTimeout).Should(Equal(runnerEventBuffer))

		closed := make(chan struct{})

		// when
		go func() {
			defer close(closed)
			runner.Close()
		}()

		// then
		Eventually(closed).WithTimeout(runTimeout).Should(BeClosed())

		// Whatever was buffered is still delivered, and then the stream ends.
		Eventually(runner.Events()).WithTimeout(runTimeout).Should(BeClosed())
	})

	It("refuses a write in a session started read-only", func() {
		// given
		api := harness.readOnlyProject(false)
		runner := newCLIRunner(context.Background(), harness.deps, uiRun{readOnly: true})
		DeferCleanup(runner.Close)

		// when
		id := start(runner, tui.Invocation{Args: []string{"picking", "add-pick-job", "--data", `{"pickLineItems":[]}`}})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.ReadOnly), "stderr: %s", result.Stderr)
		Expect(api.recorded()).To(BeEmpty())
	})

	It("refuses to start anything once it has been shut down", func() {
		// given
		runner := harness.newRunner()
		runner.Close()

		// when
		_, err := runner.Start(tui.Invocation{Args: []string{"version"}})

		// then
		Expect(err).To(MatchError(errRunnerClosed))
		Expect(runner.Events()).To(BeClosed())
	})

	Describe("the command line it runs", func() {
		var runner *cliRunner

		BeforeEach(func() {
			runner = harness.newRunner()
		})

		It("answers in the API's JSON, whatever the config file prefers", func() {
			// given
			api := harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"facilities":[{"id":"f-1","name":"Berlin"}],"total":1}`))
			})
			fftConfig, err := harness.deps.Config.Load()
			Expect(err).NotTo(HaveOccurred())
			fftConfig.Settings.Output = "table"
			Expect(harness.deps.Config.Save(fftConfig)).To(Succeed())

			// when
			id := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
			result := awaitDone(runner, id)[id]

			// then
			Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
			Expect(api.recorded()).To(HaveLen(1))
			Expect(json.Valid(result.Stdout)).To(BeTrue(), "stdout was not JSON: %s", result.Stdout)
		})

		It("acts on the project the UI selected", func() {
			// given
			api := harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"facilities":[],"total":0}`))
			})
			runner.SetProject("other")

			// when
			id := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
			result := awaitDone(runner, id)[id]

			// then
			Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
			Expect(api.recorded()).To(ConsistOf(HaveField("Path", HavePrefix("/other/"))))
		})

		It("sends an invocation pinned to a project there, whichever project is selected", func() {
			// given
			api := harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
				answerJSON(w, emptyFacilities)
			})
			runner.SetProject("other")

			// when
			id := start(runner, tui.Invocation{Args: []string{"facility", "list"}, Project: "prod"})
			result := awaitDone(runner, id)[id]

			// then
			Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
			Expect(api.recorded()).To(ConsistOf(HaveField("Path", HavePrefix("/prod/"))))
			Expect(result.Project).To(Equal("prod"))
		})

		It("reports the project a run acted on, even when fft's own resolution chose it", func() {
			// given
			harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
				answerJSON(w, emptyFacilities)
			})

			// when
			id := start(runner, tui.Invocation{Args: []string{"facility", "list"}})

			// then
			Expect(awaitDone(runner, id)[id].Project).To(Equal("prod"))
		})

		It("reports no project for a run that never chose one", func() {
			// given
			harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
				answerJSON(w, emptyFacilities)
			})

			// when
			id := start(runner, tui.Invocation{Args: []string{"facility", "list", "--no-such-flag"}})
			result := awaitDone(runner, id)[id]

			// then
			Expect(result.ExitCode).To(Equal(exitcode.Usage))
			Expect(result.Project).To(BeEmpty())
		})

		It("keeps only the first part of an answer too large to hold, and says so", func() {
			// given
			harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				answerJSON(w, `{"id":"pj-1","note":"`+strings.Repeat("x", 4096)+`"}`)
			})
			runner.stdoutLimit = 1024

			// when
			id := start(runner, tui.Invocation{Args: []string{"picking", "get-pick-job", "--pick-job-id", "pj-1"}})
			result := awaitDone(runner, id)[id]

			// then
			Expect(result.ExitCode).To(Equal(exitcode.OK), "the command must finish however much the UI keeps")
			Expect(result.Stdout).To(HaveLen(1024))
			Expect(result.StdoutTruncated).To(BeTrue())
			Expect(result.StderrTruncated).To(BeFalse())
		})

		It("keeps the whole of an answer that fits", func() {
			// given
			harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				answerJSON(w, `{"id":"pj-1"}`)
			})

			// when
			id := start(runner, tui.Invocation{Args: []string{"picking", "get-pick-job", "--pick-job-id", "pj-1"}})
			result := awaitDone(runner, id)[id]

			// then
			Expect(json.Valid(result.Stdout)).To(BeTrue())
			Expect(result.StdoutTruncated).To(BeFalse())
		})

		// A --project that is really the value of the flag before it used to hide the
		// selection from a runner that looked for the flag by name, and the run then
		// went to the active project instead of the selected one.
		It("acts on the selected project when --project is only another flag's value", func() {
			// given
			api := harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"facilities":[],"total":0}`))
			})
			runner.SetProject("other")

			// when
			id := start(runner, tui.Invocation{Args: []string{"facility", "list", "--tenant-facility-id", "--project"}})
			result := awaitDone(runner, id)[id]

			// then
			Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
			Expect(api.recorded()).To(ConsistOf(HaveField("Path", HavePrefix("/other/"))))
		})

		DescribeTable("refuses a global flag the UI decides, sending nothing",
			func(flag ...string) {
				// given
				api := harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusInternalServerError)
				})
				runner.SetProject("other")

				// when
				id := start(runner, tui.Invocation{Args: append([]string{"facility", "list"}, flag...)})
				result := awaitDone(runner, id)[id]

				// then
				Expect(result.ExitCode).To(Equal(exitcode.Usage), "stderr: %s", result.Stderr)
				Expect(string(result.Stderr)).To(ContainSubstring("fft tui"))
				Expect(api.recorded()).To(BeEmpty())
			},
			Entry("--project", "--project", "prod"),
			Entry("--project=", "--project=prod"),
			Entry("-o", "-o", "table"),
			Entry("--no-keyring", "--no-keyring"),
		)

		// A value-taking flag at the end of a command line used to swallow the first
		// flag the runner appended, and the one after that became the command: with a
		// component named after an output format, `--timeout` ran it.
		It("does not run a component a dangling flag would have led to", func() {
			// given
			harness.installFake(fakeManifest("json"))

			// when
			id := start(runner, tui.Invocation{Args: []string{"--timeout"}})
			result := awaitDone(runner, id)[id]

			// then
			Expect(result.ExitCode).To(Equal(exitcode.Usage), "stderr: %s", result.Stderr)
			Expect(result.Stdout).To(BeEmpty(), "the component ran")
		})

		It("does not let the caller rewrite a queued command through its own slice", func() {
			// given
			args := []string{"version"}

			// when
			id := start(runner, tui.Invocation{Args: args})
			args[0] = "nonsense"

			// then
			Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))
		})
	})
})

// runDepsClassification is every Deps field, and what forRun does with it. A field
// added to Deps and not here fails the spec below, which is the prompt to decide
// whether a concurrent TUI run may share it.
var runDepsClassification = map[string]string{
	"Config": "shared",
	// Shared, except for a run the UI gave an environment of its own: the credential
	// then lives in that environment, and the run opens the store it describes. See
	// [sharedSecrets].
	"Secrets":        "shared",
	"Clock":          "shared",
	"Verify":         "shared",
	"NewTokenSource": "shared",
	"NewInstaller":   "shared",
	"Retry":          "shared",
	"Update":         "shared",
	"unused":         "shared",
	"Components":     "shared",

	"In":       "per run",
	"Terminal": "per run",

	"Printer":             "rebuilt",
	"Debug":               "rebuilt",
	"Project":             "rebuilt",
	"Ephemeral":           "rebuilt",
	"lookupEnv":           "rebuilt",
	"Timeout":             "rebuilt",
	"AssumeYes":           "rebuilt",
	"ReadOnlyFlag":        "rebuilt",
	"ReadOnlyEnv":         "rebuilt",
	"noKeyringFromConfig": "rebuilt",
	"explicitNoKeyring":   "rebuilt",
	"cfg":                 "rebuilt",
	"componentWarnings":   "rebuilt",
	"updates":             "rebuilt",
	"updateState":         "rebuilt",
	"updateDone":          "rebuilt",
	"StartTUI":            "zero",
	"observeStatus":       "caller",
	"tokens":              "caller",
	"Prompt":              "caller",
	"HistoryPath":         "shared",
	"historyMaxBytes":     "shared",
	"run":                 "rebuilt",
	"ui":                  "per run",
}

var _ = Describe("the buffer a TUI run's output is kept in", func() {
	It("keeps the first bytes up to its limit, and says it dropped the rest", func() {
		// given
		buffer := cappedBuffer{limit: 10}

		// when / then
		for _, chunk := range []string{"abc", "defghij", "klm"} {
			written, err := buffer.Write([]byte(chunk))
			Expect(err).NotTo(HaveOccurred())
			Expect(written).To(Equal(len(chunk)))
		}
		Expect(string(buffer.buf)).To(Equal("abcdefghij"))
		Expect(buffer.dropped).To(BeTrue())
	})

	It("never reserves more than its limit, however it is written to", func() {
		// given
		const limit = 1000
		buffer := cappedBuffer{limit: limit}

		// when / then
		for range 300 {
			_, _ = buffer.Write([]byte("0123456"))
			Expect(cap(buffer.buf)).To(BeNumerically("<=", limit))
		}
		Expect(buffer.buf).To(HaveLen(limit))
	})

	It("keeps nothing, and reserves nothing, with no room at all", func() {
		// given
		buffer := cappedBuffer{}

		// when
		_, _ = buffer.Write([]byte("x"))

		// then
		Expect(buffer.buf).To(BeEmpty())
		Expect(cap(buffer.buf)).To(BeZero())
		Expect(buffer.dropped).To(BeTrue())
	})
})

var _ = Describe("a Deps for one TUI run", func() {
	It("has every field classified", func() {
		// given
		deps := reflect.TypeFor[Deps]()

		// when / then
		for i := range deps.NumField() {
			structField := deps.Field(i)
			Expect(runDepsClassification).To(HaveKey(structField.Name),
				"Deps.%s is new: decide in Deps.forRun whether a concurrent run shares it, sets it, or rebuilds it, "+
					"and record the decision in runDepsClassification", structField.Name)
		}
	})

	It("carries the shared fields over, and nothing it must rebuild", func() {
		// given
		parent := newCLI().deps
		parent.Project = "prod"
		parent.cfg = config.New()
		parent.AssumeYes = true

		in := bytes.NewReader(nil)

		// when
		child := parent.forRun(in, uiRun{readOnly: true})

		// then
		Expect(child.Config).To(BeIdenticalTo(parent.Config))
		Expect(child.Secrets).To(BeIdenticalTo(parent.Secrets))
		Expect(child.In).To(BeIdenticalTo(in))
		Expect(child.Terminal).To(HaveValue(BeFalse()))
		Expect(child.ui).To(HaveValue(Equal(uiRun{readOnly: true})))

		Expect(child.Project).To(BeEmpty())
		Expect(child.cfg).To(BeNil())
		Expect(child.AssumeYes).To(BeFalse())
	})
})
