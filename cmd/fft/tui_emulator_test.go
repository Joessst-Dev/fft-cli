package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/component"
	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

// fakeEmulator starts a loopback server standing in for the local emulator, and
// points nothing at it: a spec says where the runs go itself.
func (c *cli) fakeEmulator() (baseURL string, emulator *tenant) {
	emulator = &tenant{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		emulator.record(call{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()})
		answerJSON(w, emptyFacilities)
	}))
	DeferCleanup(server.Close)
	return server.URL, emulator
}

// listFacilities answers the configured tenant's facility list, so that a run which
// reached the wrong tenant still succeeds — and the spec then fails on *where* it
// went rather than on an unrelated error.
func listFacilities(w http.ResponseWriter, _ *http.Request) { answerJSON(w, emptyFacilities) }

var _ = Describe("the environment a TUI run is given", func() {
	It("hides the shell's own tenant from it, and lets its policy through", func() {
		// given
		// A shell that is itself pointed at a real tenant, with every identity
		// variable fft reads exported.
		GinkgoT().Setenv(config.EnvBaseURL, "https://acme.api.fulfillmenttools.com")
		GinkgoT().Setenv(config.EnvFirebaseAPIKey, "AIzaSyReal")
		GinkgoT().Setenv(config.EnvEmail, "bot@ocff-acme-prod.com")
		GinkgoT().Setenv(config.EnvPassword, "real-secret")
		GinkgoT().Setenv(config.EnvUsername, "someone")
		GinkgoT().Setenv(config.EnvTenant, "acme")
		GinkgoT().Setenv(config.EnvProjectID, "ocff-acme-prod")
		GinkgoT().Setenv(config.EnvEnvironment, "prod")
		// Policy, not identity.
		GinkgoT().Setenv(config.EnvReadOnly, "1")
		GinkgoT().Setenv(config.EnvHistory, "on")
		GinkgoT().Setenv("FFT_NO_KEYRING", "1")
		GinkgoT().Setenv(component.EnvRoot, "/tmp/components")
		GinkgoT().Setenv("XDG_DATA_HOME", "/tmp/data")
		// A variable the upstream spec has not grown yet, standing in for one it
		// grows later: maskedEnv's fail-closed rule has to hide it without anyone
		// having taught it the name.
		GinkgoT().Setenv("FFT_SOME_FUTURE_VAR", "should-not-leak")

		// when
		lookup := maskedEnv(config.EmulatorEnv("http://localhost:8080"))
		headless, err := config.FromEnv(lookup)

		// then
		project := headless.Project
		Expect(err).NotTo(HaveOccurred())
		Expect(headless.Found).To(BeTrue())
		Expect(project.BaseURL).To(Equal("http://localhost:8080"))
		Expect(project.Email).To(Equal("dev@localhost"))
		Expect(project.FirebaseAPIKey).To(Equal("emulator"))
		Expect(project.Username).To(BeEmpty())
		Expect(project.Tenant).To(BeEmpty())
		Expect(project.ProjectID).To(BeEmpty())
		Expect(project.Environment).To(BeEmpty())

		// The credential is the recipe's fixed token, and the shell's password is not
		// reachable at all — which is what stops a sign-in as somebody real.
		_, hasPassword := lookup(config.EnvPassword)
		Expect(hasPassword).To(BeFalse())
		token, hasToken := lookup(config.EnvIDToken)
		Expect(hasToken).To(BeTrue())
		Expect(token).To(Equal("emulator-token"))

		for _, name := range []string{config.EnvReadOnly, config.EnvHistory, "FFT_NO_KEYRING", component.EnvRoot, "XDG_DATA_HOME"} {
			value, ok := lookup(name)
			Expect(ok).To(BeTrue(), "%s was hidden, and it says what fft may do rather than to whom", name)
			Expect(value).To(Equal(os.Getenv(name)))
		}

		// The actual fail-closed rule: an FFT_ variable maskedEnv does not know by
		// name is hidden too, not merely the ones this spec happens to set above.
		_, hasFuture := lookup("FFT_SOME_FUTURE_VAR")
		Expect(hasFuture).To(BeFalse(), "an FFT_ variable the recipe and the pass-through list both leave out must stay hidden")
	})
})

var _ = Describe("a TUI session pointed at the emulator", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
	})

	It("sends its runs to the emulator, and nothing to the configured tenant", func() {
		// given
		base, emulator := harness.fakeEmulator()
		api := harness.configuredTenant(listFacilities)

		runner := harness.newRunner()
		runner.SetProject("prod")
		runner.SetEmulator(base)

		// when
		id := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(result.Project).To(Equal(config.EphemeralName))
		Expect(emulator.recorded()).To(HaveLen(1))
		Expect(api.recorded()).To(BeEmpty(), "the configured tenant was sent a request")
	})

	It("gives a component it dispatches to the emulator's masked environment, not the shell's own", func() {
		// given
		base, _ := harness.fakeEmulator()
		// The shell's own tenant, exported before fft started. The bug this guards
		// against had componentEnv build the child's environment from os.Environ
		// directly, so this leaked straight through instead of being hidden by
		// maskedEnv like everything else a run pointed at the emulator sees.
		harness.setenv(config.EnvBaseURL, "https://acme.api.fulfillmenttools.com")

		manifest := fakeManifest("probe")
		manifest.Env = []string{config.EnvBaseURL}
		harness.installFake(manifest)

		runner := harness.newRunner()
		runner.SetEmulator(base)

		// when
		// A component dispatch from the UI is refused unless the run is streamed;
		// see Deps.guard.
		id := start(runner, tui.Invocation{Args: []string{"probe"}, Stream: true})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)

		var rep fakeReport
		Expect(json.Unmarshal(result.Stdout, &rep)).To(Succeed(), "stdout: %s", result.Stdout)
		Expect(rep.Env[config.EnvBaseURL]).To(Equal(base),
			"the component read the shell's real FFT_BASE_URL instead of the emulator's own")
	})

	It("signs in to nothing, whatever the shell was going to sign in as", func() {
		// given
		base, _ := harness.fakeEmulator()
		// A shell headless against a real tenant, signing in with a password.
		harness.headless()

		runner := harness.newRunner()
		runner.SetEmulator(base)

		// when
		id := start(runner, tui.Invocation{Args: []string{"auth", "status"}})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)

		var status struct{ Project, Store, SignIn string }
		Expect(json.Unmarshal(result.Stdout, &status)).To(Succeed())
		Expect(status.Project).To(Equal(config.EphemeralName))
		Expect(status.Store).To(Equal("env"))
		// Not "password": the shell's FFT_PASSWORD never reached the run, so there is
		// nothing to sign in with but the recipe's fixed token.
		Expect(status.SignIn).To(Equal("idToken"))
	})

	It("keeps the session's read-only floor across the switch", func() {
		// given
		base, emulator := harness.fakeEmulator()
		harness.setenv(config.EnvReadOnly, "1")

		runner := harness.newRunner()
		runner.SetEmulator(base)

		// when
		id := start(runner, tui.Invocation{Args: []string{"picking", "add-pick-job", "--data", `{"pickLineItems":[]}`}})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.ReadOnly), "stderr: %s", result.Stderr)
		Expect(emulator.recorded()).To(BeEmpty(), "a read-only session sent a write to the emulator")
	})

	It("goes on listing the configured projects, which are what it switches back to", func() {
		// given
		base, _ := harness.fakeEmulator()
		harness.configuredTenant(listFacilities)

		runner := harness.newRunner()
		runner.SetEmulator(base)

		// when
		id := start(runner, tui.Invocation{Args: []string{"project", "list"}})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(string(result.Stdout)).To(ContainSubstring(`"prod"`))
		Expect(string(result.Stdout)).To(ContainSubstring(`"other"`))
		Expect(string(result.Stdout)).NotTo(ContainSubstring(`"` + config.EphemeralName + `"`))
	})

	It("points the runs back at the selected project", func() {
		// given
		base, emulator := harness.fakeEmulator()
		api := harness.configuredTenant(listFacilities)

		runner := harness.newRunner()
		runner.SetProject("prod")
		runner.SetEmulator(base)
		runner.SetEmulator("")

		// when
		id := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(result.Project).To(Equal("prod"))
		Expect(api.recorded()).To(HaveLen(1))
		Expect(emulator.recorded()).To(BeEmpty())
	})

	It("leaves a run that was already started where it was started", func() {
		// given
		base, emulator := harness.fakeEmulator()
		arrived, release := make(chan struct{}, 1), make(chan struct{})
		api := harness.configuredTenant(func(w http.ResponseWriter, r *http.Request) {
			arrived <- struct{}{}
			<-release
			listFacilities(w, r)
		})

		runner := harness.newRunner()
		runner.SetProject("prod")

		id := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
		Eventually(arrived).WithTimeout(runTimeout).Should(Receive())

		// when
		// The switch lands while the request is in flight. The user confirmed this run
		// against the project that was on screen when they started it.
		runner.SetEmulator(base)
		close(release)
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(result.Project).To(Equal("prod"))
		Expect(api.recorded()).To(HaveLen(1))
		Expect(emulator.recorded()).To(BeEmpty())
	})
})

var _ = Describe("a run the TUI is streaming", func() {
	It("does not hold the config file, so a switch behind a running server still happens", func() {
		// given
		harness := newCLI()
		arrived, release := make(chan struct{}, 1), make(chan struct{})
		harness.configuredTenant(func(w http.ResponseWriter, r *http.Request) {
			arrived <- struct{}{}
			<-release
			listFacilities(w, r)
		})
		letGo := func() {
			select {
			case <-release:
			default:
				close(release)
			}
		}
		DeferCleanup(letGo)

		runner := harness.newRunner()
		// A streaming run that does not end until it is let go, standing in for the
		// emulator: `fft emulator` is a component, and a spec has none installed.
		held := start(runner, tui.Invocation{Args: []string{"facility", "list"}, Stream: true})
		// Registered after the runner's own cleanup, so it runs first: the held run
		// is let go and has ended before the runner shuts down.
		DeferCleanup(func() {
			letGo()
			awaitDone(runner, held)
		})
		Eventually(arrived).WithTimeout(runTimeout).Should(Receive())

		// when
		// Exclusive, and it rewrites the config file. Before, this waited for the
		// server to be stopped — and Go's RWMutex would have queued every later run
		// behind it, so the whole UI would have stopped with it.
		id := start(runner, tui.Invocation{Args: []string{"project", "use", "other"}, Exclusive: true})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(harness.activeProject()).To(Equal("other"))
	})

	It("hides a tenant variable from a component whatever case the shell spelled it in", func() {
		// given
		harness := newCLI()
		base, _ := harness.fakeEmulator()
		// Windows environment lookups ignore case, so a mask that only strips the
		// canonical spelling is one a child can walk straight through. The component
		// asks for the canonical name; the shell exported the other one.
		harness.setenv("fft_password", "real-secret")
		harness.setenv(config.EnvBaseURL, "https://acme.api.fulfillmenttools.com")

		manifest := fakeManifest("probe")
		manifest.Env = []string{config.EnvBaseURL}
		harness.installFake(manifest)

		runner := harness.newRunner()
		runner.SetEmulator(base)

		// when
		id := start(runner, tui.Invocation{Args: []string{"probe"}, Stream: true})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)

		var rep fakeReport
		Expect(json.Unmarshal(result.Stdout, &rep)).To(Succeed(), "stdout: %s", result.Stdout)
		Expect(rep.Env[config.EnvBaseURL]).To(Equal(base))
		for name, value := range rep.Env {
			Expect(strings.ToUpper(name)).NotTo(Equal(config.EnvPassword),
				"the shell's password reached the component as %q=%q", name, value)
		}
	})

	It("does not sweep a pre-v2 config file, which it holds no lock on", func() {
		// given
		harness := newCLI()
		// A version-1 config with the Firebase API key still in the plaintext field,
		// as a pre-migration fft would have left it.
		Expect(os.MkdirAll(filepath.Dir(harness.configPath), 0o700)).To(Succeed())
		Expect(os.WriteFile(harness.configPath, []byte(`version: 1
activeProject: legacy
projects:
    - name: legacy
      baseUrl: https://legacy.api.fulfillmenttools.com
      firebaseApiKey: AIzaSyLegacy
      email: bot@ocff-acme-prd.com
`), 0o600)).To(Succeed())
		runner := harness.newRunner()

		// when / then
		// Two runs in turn, each checked before the next: the streaming run must
		// leave the file alone before the ordinary run may sweep it.
		id := start(runner, tui.Invocation{Args: []string{"project", "list"}, Stream: true})
		Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))

		// The sweep is a read-modify-write, and this run takes no lock: doing it here
		// is how it loses an exclusive run's update.
		Expect(harness.secrets.Snapshot()).NotTo(HaveKey("fft:legacy:apiKey"))
		data, err := os.ReadFile(harness.configPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(ContainSubstring("firebaseApiKey"))

		// Deferred, not dropped: the next ordinary run holds the lock and does it.
		id = start(runner, tui.Invocation{Args: []string{"project", "list"}})
		Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))
		Expect(harness.secrets.Snapshot()).To(HaveKeyWithValue("fft:legacy:apiKey", "AIzaSyLegacy"))
	})
})

var _ = Describe("the commands a TUI session never redirects", func() {
	It("is the fft project group, and nothing else", func() {
		// given
		runner := newCLIRunner(context.Background(), newCLI().deps, uiRun{})
		DeferCleanup(runner.Close)

		var managed, free []string
		var walk func(cmd *cobra.Command, path []string)
		walk = func(cmd *cobra.Command, path []string) {
			if cmd.Runnable() {
				line := strings.Join(path, " ")
				if runner.classify(path).managesProjects {
					managed = append(managed, line)
				} else {
					free = append(free, line)
				}
			}
			for _, sub := range cmd.Commands() {
				walk(sub, append(slices.Clone(path), sub.Name()))
			}
		}
		underProject := func(line string) bool { return line == "project" || strings.HasPrefix(line, "project ") }

		// when
		walk(runner.catalog, nil)

		// then
		Expect(managed).NotTo(BeEmpty())
		for _, line := range managed {
			Expect(underProject(line)).To(BeTrue(),
				"%q is not under fft project, but a session pointed at the emulator would not redirect it", line)
		}
		for _, line := range free {
			Expect(underProject(line)).To(BeFalse(),
				"%q is under fft project, but would be redirected away from the config file", line)
		}
	})
})
