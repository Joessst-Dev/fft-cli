package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/auth"
	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/secrets"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

// mintingSource stands in for a Firebase token source: it mints a token the first
// time it is asked and every time it is renewed, and counts the mints in a counter
// shared by every source a spec builds.
type mintingSource struct {
	mints *atomic.Int64

	mu    sync.Mutex
	token string
}

func (s *mintingSource) Token(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" {
		s.mint()
	}
	return s.token, nil
}

func (s *mintingSource) Renew(context.Context) (auth.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mint()
	return auth.Token{ID: s.token}, nil
}

// mint must be called with mu held.
func (s *mintingSource) mint() {
	s.token = fmt.Sprintf("token-%d", s.mints.Add(1))
}

// tokenCounts are what a spec's token sources did: how many were built, and how
// many tokens they minted between them.
type tokenCounts struct {
	builds atomic.Int64
	mints  atomic.Int64
}

// countTokens replaces the spec's token sources with minting ones.
func (c *cli) countTokens() *tokenCounts {
	counts := &tokenCounts{}
	c.deps.NewTokenSource = func(config.Project, secrets.Store, func() time.Time, io.Writer) (auth.TokenSource, error) {
		counts.builds.Add(1)
		return &mintingSource{mints: &counts.mints}, nil
	}
	return counts
}

// bearers are the Authorization headers the tenant received, in order.
type bearers struct {
	mu   sync.Mutex
	seen []string
}

func (b *bearers) add(bearer string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seen = append(b.seen, bearer)
}

func (b *bearers) all() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.seen...)
}

const emptyFacilities = `{"facilities":[],"total":0}`

func answerJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

var _ = Describe("the TUI session's tokens", func() {
	var (
		harness *cli
		counts  *tokenCounts
		seen    *bearers
	)

	BeforeEach(func() {
		harness = newCLI()
		counts = harness.countTokens()
		seen = &bearers{}
	})

	runOK := func(runner tui.Runner, args ...string) {
		GinkgoHelper()
		id := start(runner, tui.Invocation{Args: args})
		result := awaitDone(runner, id)[id]
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
	}

	When("the project's store keeps no token between runs", func() {
		BeforeEach(func() {
			// The environment's store is read-only: a minted token has nowhere to go.
			harness.fakeTenant(func(w http.ResponseWriter, r *http.Request, _ []byte) {
				seen.add(r.Header.Get("Authorization"))
				answerJSON(w, emptyFacilities)
			})
		})

		It("signs in once for runs started side by side, and signs every one of them with that token", func() {
			// given
			runner := harness.newRunner()

			const runs = 3 * runnerSlots
			ids := make([]tui.RunID, runs)

			// when
			for i := range ids {
				ids[i] = start(runner, tui.Invocation{Args: []string{"facility", "list"}})
			}

			// then
			for id, result := range awaitDone(runner, ids...) {
				Expect(result.ExitCode).To(Equal(exitcode.OK), "run %d: %s", id, result.Stderr)
			}

			Expect(counts.mints.Load()).To(BeEquivalentTo(1))
			Expect(counts.builds.Load()).To(BeEquivalentTo(1))
			Expect(seen.all()).To(HaveLen(runs))
			Expect(seen.all()).To(HaveEach("Bearer token-1"))
		})

		It("signs in again for a command typed in a shell, which is a session of its own", func() {
			// given
			Expect(harness.run("facility", "list")).To(Equal(exitcode.OK), harness.errOut())

			// when
			exit := harness.run("facility", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(counts.mints.Load()).To(BeEquivalentTo(2))
		})

		It("builds a source of its own for a run that traces its requests", func() {
			// given
			runner := harness.newRunner()

			runOK(runner, "facility", "list", "--debug")
			runOK(runner, "facility", "list", "--debug")

			// when
			runOK(runner, "facility", "list")

			// then
			Expect(counts.builds.Load()).To(BeEquivalentTo(3))
		})
	})

	It("renews the shared token after a 401, and the runs after it use the new one", func() {
		// given
		harness.fakeTenant(func(w http.ResponseWriter, r *http.Request, _ []byte) {
			bearer := r.Header.Get("Authorization")
			seen.add(bearer)
			if bearer == "Bearer token-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			answerJSON(w, emptyFacilities)
		})
		runner := harness.newRunner()

		runOK(runner, "facility", "list")

		// when
		runOK(runner, "facility", "list")

		// then
		Expect(seen.all()).To(Equal([]string{"Bearer token-1", "Bearer token-2", "Bearer token-2"}))
		Expect(counts.mints.Load()).To(BeEquivalentTo(2))
	})

	When("the projects come from the config file", func() {
		var runner *cliRunner

		BeforeEach(func() {
			harness.configuredTenant(func(w http.ResponseWriter, r *http.Request) {
				seen.add(r.Header.Get("Authorization"))
				answerJSON(w, emptyFacilities)
			})
			runner = harness.newRunner()
			runner.SetProject("prod")
		})

		It("keeps one source per project for as long as nothing changes", func() {
			// given
			runOK(runner, "facility", "list")

			// when
			runOK(runner, "facility", "list")

			// then
			Expect(counts.builds.Load()).To(BeEquivalentTo(1))
		})

		It("forgets every token when the UI selects a project", func() {
			// given
			runOK(runner, "facility", "list")
			runner.SetProject("prod")

			// when
			runOK(runner, "facility", "list")

			// then
			Expect(counts.builds.Load()).To(BeEquivalentTo(2))
			Expect(seen.all()).To(Equal([]string{"Bearer token-1", "Bearer token-2"}))
		})

		It("forgets every token after a command that rewrites the config file", func() {
			// given
			runOK(runner, "facility", "list")
			runOK(runner, "project", "use", "prod")

			// when
			runOK(runner, "facility", "list")

			// then
			Expect(counts.builds.Load()).To(BeEquivalentTo(2))
		})

		It("keeps the token of a run the UI asked to run alone", func() {
			// given
			id := start(runner, tui.Invocation{Args: []string{"facility", "list"}, Exclusive: true})
			Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))

			// when
			runOK(runner, "facility", "list")

			// then
			Expect(counts.builds.Load()).To(BeEquivalentTo(1))
			Expect(counts.mints.Load()).To(BeEquivalentTo(1))
		})

		It("signs the runs after a refresh with the refreshed token", func() {
			// given
			runOK(runner, "facility", "list")
			// Alone, as the Projects screen starts it.
			id := start(runner, tui.Invocation{Args: []string{"auth", "refresh"}, Exclusive: true})
			Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))

			// when
			runOK(runner, "facility", "list")

			// then
			Expect(counts.builds.Load()).To(BeEquivalentTo(1))
			Expect(seen.all()).To(Equal([]string{"Bearer token-1", "Bearer token-2"}))
		})

		When("building a token source waits on the user", func() {
			var (
				building chan struct{}
				release  func()
			)

			BeforeEach(func() {
				building = make(chan struct{}, 8)
				unblock := make(chan struct{})
				release = sync.OnceFunc(func() { close(unblock) })
				harness.deps.NewTokenSource = func(config.Project, secrets.Store, func() time.Time, io.Writer) (auth.TokenSource, error) {
					counts.builds.Add(1)
					building <- struct{}{}
					// A keychain dialog nobody has answered yet.
					<-unblock
					return &mintingSource{mints: &counts.mints}, nil
				}
				runner = harness.newRunner()
				// After the runner's own cleanup is registered, so that it runs first: the
				// runner cannot shut down while a build waits.
				DeferCleanup(release)
				runner.SetProject("prod")
			})

			It("still lets the UI switch project and start other runs", func() {
				// given
				first := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
				Eventually(building).WithTimeout(runTimeout).Should(Receive())

				// when / then
				// Each step is checked before the next: the switch and the second run must
				// both end while the first run's build still waits.
				switched := make(chan tui.RunID)
				go func() {
					defer GinkgoRecover()
					runner.SetProject("other")
					id, err := runner.Start(tui.Invocation{Args: []string{"version"}})
					Expect(err).NotTo(HaveOccurred())
					switched <- id
				}()
				var second tui.RunID
				Eventually(switched).WithTimeout(runTimeout).Should(Receive(&second))
				Expect(awaitDone(runner, second)[second].ExitCode).To(Equal(exitcode.OK))

				release()
				Expect(awaitDone(runner, first)[first].ExitCode).To(Equal(exitcode.OK))
			})

			It("builds once for the runs that ask meanwhile", func() {
				// given
				first := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
				Eventually(building).WithTimeout(runTimeout).Should(Receive())
				second := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
				awaitState(runner, second, tui.RunRunning)

				// when
				release()

				// then
				for id, result := range awaitDone(runner, first, second) {
					Expect(result.ExitCode).To(Equal(exitcode.OK), "run %d: %s", id, result.Stderr)
				}
				Expect(counts.builds.Load()).To(BeEquivalentTo(1))
			})

			It("does not keep a source whose build began before a switch", func() {
				// given
				first := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
				Eventually(building).WithTimeout(runTimeout).Should(Receive())

				switched := make(chan struct{})
				go func() {
					defer close(switched)
					runner.SetProject("prod")
				}()
				Eventually(switched).WithTimeout(runTimeout).Should(BeClosed())

				release()
				Expect(awaitDone(runner, first)[first].ExitCode).To(Equal(exitcode.OK))

				// when
				runOK(runner, "facility", "list")

				// then
				Expect(counts.builds.Load()).To(BeEquivalentTo(2), "a source built before the switch was kept after it")
			})
		})

		It("does not hand a project changed outside the session the token of the account it was", func() {
			// given
			runOK(runner, "facility", "list")

			fftConfig, err := harness.deps.Config.Load()
			Expect(err).NotTo(HaveOccurred())
			project, err := fftConfig.Resolve("prod")
			Expect(err).NotTo(HaveOccurred())
			project.Email = "someone-else@ocff-acme-prod.com"
			fftConfig.Upsert(project)
			Expect(harness.deps.Config.Save(fftConfig)).To(Succeed())

			// when
			runOK(runner, "facility", "list")

			// then
			Expect(counts.builds.Load()).To(BeEquivalentTo(2))
			Expect(seen.all()).To(Equal([]string{"Bearer token-1", "Bearer token-2"}))
		})
	})
})
