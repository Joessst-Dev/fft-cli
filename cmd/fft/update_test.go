package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/buildinfo"
	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/testsupport"
	"github.com/Joessst-Dev/fft-cli/internal/update"
)

// The release this fft pretends to be, and the moment it pretends it is. A
// cache's age is then arithmetic, not a function of how long the suite took.
const testVersion = "v1.2.1"

var testNow = time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)

const testNotice = "⚡ fft v1.3.0 is available (you have v1.2.1) — brew upgrade fft"

// github is a stand-in for api.github.com that counts what reached it. The count
// is the assertion: a fresh cache must make *no* request, and only a request
// that never happened can be proved by counting.
//
// The counter is atomic because the background check may still be in flight in
// its own goroutine while the spec reads it.
type github struct {
	url      string
	requests atomic.Int64
}

// fakeGitHub replaces api.github.com, and makes the command tree a v1.2.1
// release build with a terminal to print to — the two conditions without which
// the notice is suppressed and there would be nothing to test.
func (c *cli) fakeGitHub(handler http.HandlerFunc) *github {
	fakeGitHub := &github{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fakeGitHub.requests.Add(1)
		handler(w, r)
	}))
	DeferCleanup(srv.Close)
	fakeGitHub.url = srv.URL

	c.asVersion(testVersion)
	c.deps.Terminal = ptr(true)

	c.updateCache = filepath.Join(GinkgoT().TempDir(), "fft", "update.json")
	c.deps.Update = update.New(testVersion, c.updateCache,
		update.WithURL(srv.URL),
		update.WithClock(func() time.Time { return testNow }),
		update.WithUpgradeHint("brew upgrade fft"),
	)

	// The background check outlives the command on purpose — in production the
	// process exits and takes the goroutine with it. A spec has no such luxury:
	// Ginkgo removes the temp directory above the moment the spec ends, and a
	// goroutine still writing the cache into it loses a race with that removal
	// ("directory not empty"). So the spec joins the goroutine it started, which
	// is the only reason Deps.updateDone exists.
	//
	// Registered *after* the temp directory, and therefore run before it: cleanups
	// are LIFO. Registering this any earlier — in newCLI, say — would let the
	// directory be removed out from under the goroutine, which is precisely the
	// flake it is here to prevent.
	DeferCleanup(c.awaitUpdateCheck)

	return fakeGitHub
}

// awaitUpdateCheck waits for the background release check, if one was started.
//
// It is also how a spec reads what that check wrote: join the goroutine, then
// assert on the cache synchronously. Polling the file with Eventually instead is
// a race against a goroutine we own, and Gomega's one-second default is a race
// the Windows runner loses — twice observed in CI, once here and once on main,
// both times with the check still healthy and half its own deadline left.
func (c *cli) awaitUpdateCheck() {
	if c.deps.updateDone == nil {
		return
	}
	// Generously: the goroutine's own deadline is 1.5s, and it always honours it.
	Eventually(c.deps.updateDone, 5*time.Second).Should(BeClosed())
}

// asVersion is the ldflags-stamped version, for the duration of the spec. It is
// what tells fft whether it is a release build at all, and there is no other way
// in: production sets it at link time.
func (c *cli) asVersion(version string) {
	previous := buildinfo.Version
	buildinfo.Version = version
	DeferCleanup(func() { buildinfo.Version = previous })
}

// cachedRelease puts a cache file in place, as a previous run would have left it.
func (c *cli) cachedRelease(version string, age time.Duration) {
	GinkgoHelper()

	data, err := json.Marshal(update.State{
		CheckedAt:     testNow.Add(-age),
		LatestVersion: version,
		URL:           "https://github.com/Joessst-Dev/fft-cli/releases/tag/" + version,
	})
	Expect(err).NotTo(HaveOccurred())

	Expect(os.MkdirAll(filepath.Dir(c.updateCache), 0o700)).To(Succeed())
	Expect(os.WriteFile(c.updateCache, data, 0o600)).To(Succeed())
}

// cached is what the update check left behind, or an error while it has not left
// anything behind yet.
//
// It returns the error rather than asserting on it so that the caller may say
// Expect(c.cached()).To(...): Gomega asserts the trailing error is nil, and the
// spec reads as one line about the cache rather than two.
func (c *cli) cached() (update.State, error) {
	data, err := os.ReadFile(c.updateCache)
	if err != nil {
		return update.State{}, err
	}

	var state update.State
	if err := json.Unmarshal(data, &state); err != nil {
		return update.State{}, err
	}
	return state, nil
}

// configure writes a config file. A headless run never reads one, and
// settings.updateCheck lives nowhere else.
func (c *cli) configure(fftConfig *config.Config) {
	GinkgoHelper()
	Expect(config.NewStore(c.configPath).Save(fftConfig)).To(Succeed())
}

// rateLimited is GitHub with the hour's unauthenticated budget spent: a 403 whose
// headers say the refusal is arithmetic rather than permission.
func rateLimited(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("X-RateLimit-Limit", "60")
	w.Header().Set("X-RateLimit-Remaining", "0")
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(testNow.Add(43*time.Minute).Unix(), 10))
	w.WriteHeader(http.StatusForbidden)
}

// latestRelease is GitHub answering that the newest release is v1.3.0.
func latestRelease(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, err := w.Write([]byte(`{"tag_name":"v1.3.0","html_url":"https://github.com/Joessst-Dev/fft-cli/releases/tag/v1.3.0"}`))
	Expect(err).NotTo(HaveOccurred())
}

// deletedOK is a tenant that accepts the delete. `fft facility delete` is the
// vehicle for the notice specs because it writes *nothing* to stdout: that is
// what lets a spec assert stdout is byte-empty, which is the contract.
func deletedOK(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

var _ = Describe("the update notice", func() {
	var (
		harness    *cli
		fakeGitHub *github
	)

	BeforeEach(func() {
		harness = newCLI()
		harness.fakeAPI(deletedOK)
		fakeGitHub = harness.fakeGitHub(latestRelease)
	})

	When("the cache was refreshed less than 24 hours ago", func() {
		BeforeEach(func() {
			harness.cachedRelease("v1.3.0", 23*time.Hour)
		})

		It("says so on stderr, and leaves stdout byte-empty", func() {
			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring(testNotice))

			// The whole contract in one line: a notice on stdout would corrupt the
			// one stream a script is allowed to trust.
			Expect(harness.out()).To(BeEmpty())
		})

		It("makes no request to GitHub at all", func() {
			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(fakeGitHub.requests.Load()).To(BeZero())
		})

		It("says nothing when the cached release is the one already installed", func() {
			// given
			harness.cachedRelease(testVersion, time.Hour)

			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).NotTo(ContainSubstring("available"))
			Expect(fakeGitHub.requests.Load()).To(BeZero())
		})

		It("says nothing when the cached release is older than the one installed", func() {
			// given
			harness.cachedRelease("v1.2.0", time.Hour)

			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).NotTo(ContainSubstring("available"))
		})
	})

	When("the cache is stale", func() {
		BeforeEach(func() {
			harness.cachedRelease("v1.2.1", 25*time.Hour)
		})

		It("asks GitHub in the background and rewrites the cache", func() {
			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))

			// In the background: the command has already returned, so the answer is
			// awaited here rather than in the command, which is the point.
			harness.awaitUpdateCheck()

			Expect(harness.cached()).To(HaveField("LatestVersion", Equal("v1.3.0")))
			Expect(fakeGitHub.requests.Load()).To(BeEquivalentTo(1))
		})
	})

	When("there is no cache at all", func() {
		It("asks GitHub, and writes the cache the next run will read", func() {
			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			harness.awaitUpdateCheck()

			Expect(harness.cached()).To(And(
				HaveField("LatestVersion", Equal("v1.3.0")),
				HaveField("CheckedAt", Equal(testNow)),
			))
		})

		It("writes that cache 0600 — nobody else's business which version you run", func() {
			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))

			// The background check writes the cache by rename, so the file appears
			// already carrying its final mode: once the check has finished there is no
			// window in which it exists and is still world-readable.
			harness.awaitUpdateCheck()

			Expect(harness.updateCache).To(BeAnExistingFile())
			testsupport.ExpectOwnerOnlyFile(harness.updateCache)
		})
	})

	Describe("giving up silently", func() {
		DescribeTable("when GitHub cannot answer",
			func(handler http.HandlerFunc) {
				// given
				harness = newCLI()
				harness.fakeAPI(deletedOK)
				fakeGitHub = harness.fakeGitHub(handler)

				// when
				exit := harness.run("facility", "delete", "BER-01", "--yes")

				// then
				Expect(exit).To(Equal(exitcode.OK))
				Expect(harness.errOut()).NotTo(ContainSubstring("available"))
				Expect(harness.errOut()).To(ContainSubstring("Deleted facility"))

				// Stamped even so: without it, a user with no network would ask GitHub
				// on every single invocation for the rest of time.
				harness.awaitUpdateCheck()

				Expect(harness.cached()).To(HaveField("CheckedAt", Equal(testNow)))
			},
			Entry("404, because there are no releases yet", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			})),
			Entry("403, the unauthenticated rate limit", http.HandlerFunc(rateLimited)),
			Entry("a body that is not a release", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, err := w.Write([]byte(`<html>`))
				Expect(err).NotTo(HaveOccurred())
			})),
		)
	})

	When("GitHub is slower than the command", func() {
		It("does not delay it: a user on a plane waits for nothing", func() {
			// given
			blocked := make(chan struct{})

			harness = newCLI()
			harness.fakeAPI(deletedOK)
			fakeGitHub = harness.fakeGitHub(func(_ http.ResponseWriter, r *http.Request) {
				select {
				case <-blocked:
				case <-r.Context().Done():
				}
			})
			// Released before the server is closed, which is the reverse of the order
			// they were registered in — LIFO, which is what makes this safe.
			DeferCleanup(func() { close(blocked) })

			start := time.Now()

			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			elapsed := time.Since(start)

			// The check has its own 1.5s deadline; the command must not have waited
			// anywhere near it. The result is simply dropped.
			Expect(elapsed).To(BeNumerically("<", update.Timeout))
			Expect(harness.errOut()).NotTo(ContainSubstring("available"))
		})

		It("has already stamped the cache, so the next run does not ask again", func() {
			// given
			// The bug this pins: the process exits while the request is still in
			// flight — every command is faster than a round trip to GitHub — and the
			// goroutine dies with it, having written nothing. fft would then ask
			// GitHub on *every single invocation*, forever. Observed against the real
			// binary before the stamp was moved ahead of the request.
			blocked := make(chan struct{})

			harness = newCLI()
			harness.fakeAPI(deletedOK)
			harness.fakeGitHub(func(_ http.ResponseWriter, r *http.Request) {
				select {
				case <-blocked:
				case <-r.Context().Done():
				}
			})
			DeferCleanup(func() { close(blocked) })

			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))

			// Synchronously: no Eventually, because nothing may be waited for. The
			// answer never arrived, and the stamp is there regardless.
			Expect(harness.cached()).To(HaveField("CheckedAt", Equal(testNow)))
		})
	})

	Describe("when the notice must not be shown", func() {
		BeforeEach(func() {
			harness.cachedRelease("v1.3.0", time.Hour)
		})

		// Each of these must suppress the *check* as well as the notice: a run whose
		// notice nobody would see has no business spending the machine's share of
		// GitHub's rate limit.
		It("stays quiet with -o json, where a machine is reading", func() {
			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).NotTo(ContainSubstring("available"))
			Expect(fakeGitHub.requests.Load()).To(BeZero())
		})

		It("stays quiet with -o yaml", func() {
			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes", "-o", "yaml")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).NotTo(ContainSubstring("available"))
		})

		It("stays quiet when stderr is not a terminal — a pipe, a log file, a CI job", func() {
			// given
			harness.deps.Terminal = ptr(false)

			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).NotTo(ContainSubstring("available"))
			Expect(fakeGitHub.requests.Load()).To(BeZero())
		})

		It("stays quiet when FFT_NO_UPDATE_CHECK is set", func() {
			// given
			harness.setenv("FFT_NO_UPDATE_CHECK", "1")

			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).NotTo(ContainSubstring("available"))
			Expect(fakeGitHub.requests.Load()).To(BeZero())
		})

		It("stays quiet on a dev build, which has no version to compare", func() {
			// given
			harness.asVersion("dev")

			// when
			exit := harness.run("facility", "delete", "BER-01", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).NotTo(ContainSubstring("available"))
			Expect(fakeGitHub.requests.Load()).To(BeZero())
		})

		DescribeTable("on a command that is about versions already",
			func(args ...string) {
				// when
				exit := harness.run(args...)

				// then
				Expect(exit).To(Equal(exitcode.OK))
				Expect(harness.errOut()).NotTo(ContainSubstring("available"))
			},
			Entry("fft version", "version"),
			Entry("fft completion", "completion", "bash"),
			// Every TAB keypress runs this one. Starting an HTTP request on each is
			// the single worst place in the tree to do it.
			Entry("the hidden completion command", "__complete", "facility", ""),
		)
	})

	Describe("a command that merely shares a name with fft update", func() {
		// The bug this pins: exempting every command with an *ancestor* named
		// "update" also exempts `fft facility update` and `fft stock update`. A user
		// whose daily driver is one of those would never be told about a release —
		// and their cache would never even be stamped, so fft would ask GitHub again
		// on the very next invocation.
		DescribeTable("is not exempt: it is a resource command, not a version command",
			func(entity, id, body string) {
				// given
				harness = newCLI()
				harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
					writeJSON(w, http.StatusOK, body)
				})
				harness.fakeGitHub(latestRelease)
				harness.cachedRelease("v1.3.0", time.Hour)

				// when
				// --if-version skips the read-before-write. What is on trial here is the
				// command's *name*, not the shape of its requests.
				exit := harness.run(entity, "update", id,
					"--file", tempFile(body), "--if-version", "1")

				// then
				Expect(exit).To(Equal(exitcode.OK))
				Expect(harness.errOut()).To(ContainSubstring(testNotice))
			},
			Entry("fft facility update", "facility", "BER-01",
				`{"id":"BER-01","name":"Berlin","type":"MANAGED_FACILITY","version":1}`),
			Entry("fft stock update", "stock", "STK-1",
				`{"id":"STK-1","tenantArticleId":"4711","value":20,"version":1}`),
		)
	})
})

// settings.updateCheck lives in the config file, and a headless run deliberately
// never reads one — so these specs are the one place the FFT_* variables must
// not be set, which is why they are not inside the Describe above.
var _ = Describe("settings.updateCheck in the config file", func() {
	var (
		harness    *cli
		fakeGitHub *github
	)

	// configured writes a config file with one project, and the given setting.
	configured := func(updateCheck bool) {
		fftConfig := config.New()
		fftConfig.Projects = []config.Project{{
			Name:           "staging",
			BaseURL:        "https://staging.api.fulfillmenttools.com",
			FirebaseAPIKey: "AIza",
			Email:          "bot@ocff-acme-staging.com",
		}}
		fftConfig.ActiveProject = "staging"
		fftConfig.Settings.UpdateCheck = updateCheck
		harness.configure(fftConfig)
	}

	BeforeEach(func() {
		harness = newCLI()
		fakeGitHub = harness.fakeGitHub(latestRelease)
		harness.cachedRelease("v1.3.0", time.Hour)
	})

	It("shows the notice when it is true, which is what a fresh config says", func() {
		// given
		configured(true)

		// when
		exit := harness.run("project", "list")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring(testNotice))
	})

	It("stays quiet when it is false, and asks GitHub nothing", func() {
		// given
		configured(false)

		// when
		exit := harness.run("project", "list")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).NotTo(ContainSubstring("available"))
		Expect(fakeGitHub.requests.Load()).To(BeZero())
	})

	// The setting defaults to true and a missing file is not an error, so a first
	// run gets the notice. Both halves of that are load-bearing: were a missing
	// file to fail the load, updateAllowed would read the failure as "no", and
	// every user would be silently denied the notice until the day they first ran
	// `fft project add`. There is nothing to see when that breaks — which is why
	// it is pinned here rather than left to the two specs above, both of which
	// write a config file first.
	It("shows the notice on a fresh install, where there is no config file at all", func() {
		// given
		Expect(harness.configPath).NotTo(BeAnExistingFile())

		// when
		exit := harness.run("project", "list")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring(testNotice))
	})
})

// The specs run in the developer's environment, or the CI runner's, and fft reads
// a great deal of it. This pins the harness that takes it away from them.
var _ = Describe("the spec harness", func() {
	// FFT_NO_UPDATE_CHECK is the one that bit: CI exports it for every job, so the
	// update check was switched off underneath its own specs — green locally, red
	// on all six matrix jobs. FFT_OUTPUT stands for the rest of the FFT_* surface
	// viper's AutomaticEnv exposes, any of which a developer may have exported.
	DescribeTable("clears the variables the machine exported, so the specs test fft and not the machine",
		func(name string) {
			// given
			GinkgoT().Setenv(name, "1")

			// when
			newCLI()

			// then
			_, set := os.LookupEnv(name)
			Expect(set).To(BeFalse(), "%s survived newCLI: the spec is reading the machine's environment", name)
		},
		Entry("FFT_NO_UPDATE_CHECK, which every CI job exports", "FFT_NO_UPDATE_CHECK"),
		Entry("FFT_OUTPUT, which viper reads as --output", "FFT_OUTPUT"),
		Entry("FFT_BASE_URL, which would synthesize a headless project", config.EnvBaseURL),
	)

	It("points every path fft resolves on its own at a directory of the spec's own", func() {
		// when
		newCLI()

		// then
		for _, name := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME"} {
			Expect(os.Getenv(name)).To(BeADirectory(), "%s must be the spec's, never the developer's", name)
		}
	})
})

var _ = Describe("fft update check", func() {
	var (
		harness    *cli
		fakeGitHub *github
	)

	BeforeEach(func() {
		harness = newCLI()
		fakeGitHub = harness.fakeGitHub(latestRelease)
	})

	It("asks GitHub even when the cache is fresh: the user asked for an answer now", func() {
		// given
		harness.cachedRelease(testVersion, time.Minute)

		// when
		exit := harness.run("update", "check")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(fakeGitHub.requests.Load()).To(BeEquivalentTo(1))

		// Synchronously, unlike the background check: the command waited for it.
		Expect(harness.cached()).To(HaveField("LatestVersion", Equal("v1.3.0")))
	})

	It("renders the answer as data, and the upgrade path as advice on stderr", func() {
		// when
		exit := harness.run("update", "check")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(ContainSubstring("CURRENT"))
		Expect(harness.out()).To(ContainSubstring("v1.3.0"))
		Expect(harness.out()).To(ContainSubstring("update available"))
		Expect(harness.errOut()).To(ContainSubstring(testNotice))
	})

	It("emits the release as JSON on stdout, with nothing but data on it", func() {
		// when
		exit := harness.run("update", "check", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var view struct {
			Current  string `json:"current"`
			Latest   string `json:"latest"`
			UpToDate bool   `json:"upToDate"`
			URL      string `json:"url"`
		}
		Expect(json.Unmarshal([]byte(harness.out()), &view)).To(Succeed())

		Expect(view.Current).To(Equal(testVersion))
		Expect(view.Latest).To(Equal("v1.3.0"))
		Expect(view.UpToDate).To(BeFalse())
		Expect(view.URL).To(ContainSubstring("releases/tag/v1.3.0"))
	})

	It("reports that fft is up to date when it is", func() {
		// given
		harness = newCLI()
		fakeGitHub = harness.fakeGitHub(func(w http.ResponseWriter, _ *http.Request) {
			_, err := w.Write([]byte(`{"tag_name":"v1.2.1"}`))
			Expect(err).NotTo(HaveOccurred())
		})

		// when
		exit := harness.run("update", "check")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(ContainSubstring("up to date"))
		Expect(harness.errOut()).NotTo(ContainSubstring("available"))
		Expect(fakeGitHub.requests.Load()).To(BeEquivalentTo(1))
	})

	It("says the truth on a dev build: not 'up to date', which would be a lie", func() {
		// given
		// `go build` produces "dev", which has no place in the version ordering. The
		// command is deliberately exempt from the release-build gate — you may always
		// ask — but the answer must not be an invented one. A dev binary six releases
		// behind reporting "up to date" is exactly the answer a script would act on.
		harness.asVersion("dev")
		harness.deps.Update = update.New("dev", harness.updateCache, update.WithURL(fakeGitHub.url))

		// when
		exit := harness.run("update", "check")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(ContainSubstring("unknown"))
		Expect(harness.out()).NotTo(ContainSubstring("up to date"))
		Expect(harness.errOut()).NotTo(ContainSubstring("available"))
	})

	It("reports upToDate as null on a dev build, because the answer is unknown", func() {
		// given
		harness.asVersion("dev")
		harness.deps.Update = update.New("dev", harness.updateCache, update.WithURL(fakeGitHub.url))

		// when
		exit := harness.run("update", "check", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var view map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &view)).To(Succeed())
		Expect(view).To(HaveKeyWithValue("upToDate", BeNil()))
	})

	It("honours --timeout, rather than a deadline baked into the HTTP client", func() {
		// given
		// The bug this pins: a 1.5s timeout on the checker's own http.Client silently
		// overruled --timeout, so a user on a slow link had no way to wait longer.
		slow := make(chan struct{})
		DeferCleanup(func() { close(slow) })

		harness = newCLI()
		harness.fakeGitHub(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(2 * update.Timeout):
			case <-slow:
			case <-r.Context().Done():
				return
			}
			latestRelease(w, r)
		})

		// when
		exit := harness.run("update", "check", "--timeout", "20s")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(ContainSubstring("v1.3.0"))
	})

	It("does not repeat the notice on stderr under -o json: it is already in the payload", func() {
		// when
		exit := harness.run("update", "check", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(BeEmpty())
	})

	It("refuses a response too large to be a release, rather than truncating it", func() {
		// given
		harness = newCLI()
		harness.fakeGitHub(func(w http.ResponseWriter, _ *http.Request) {
			// The write is expected to fail: refusing the response means closing the
			// connection while this body is still going out, which the server sees as
			// a reset. Asserting it succeeded would fail the spec exactly when the
			// code under test does the right thing.
			_, _ = w.Write([]byte(`{"tag_name":"v1.3.0","padding":"` + strings.Repeat("A", 2<<20) + `"}`))
		})

		// when
		exit := harness.run("update", "check")

		// then
		Expect(exit).NotTo(Equal(exitcode.OK))
	})

	It("needs no project: it talks to GitHub, not to a tenant", func() {
		// when
		// No config file, no FFT_* variables — the state of a fresh install, where
		// every other command would exit 3.
		exit := harness.run("update", "check")

		// then
		Expect(exit).To(Equal(exitcode.OK))
	})

	It("fails, loudly, when GitHub cannot answer — unlike the background check", func() {
		// given
		harness = newCLI()
		harness.fakeGitHub(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		})

		// when
		// Unavailable, not General: a script wrapping this needs to tell "GitHub had
		// no answer, ask later" from "fft is broken". A 403 with requests still in
		// hand is a refusal of GitHub's own, so the status is still the news.
		exit := harness.run("update", "check")

		// then
		Expect(exit).To(Equal(exitcode.Unavailable))
		Expect(harness.errOut()).To(ContainSubstring("403"))
		Expect(harness.out()).To(BeEmpty())
	})

	It("explains a rate-limited 403 instead of reporting it as 'Forbidden'", func() {
		// given
		// The report behind #157. The hourly budget belongs to the machine's IP
		// address and is shared with every other unauthenticated caller on it, so the
		// message has to say which limit was hit, when it lifts, and whose it is —
		// "403 Forbidden" sent users looking for a permission fft never needed.
		harness = newCLI()
		harness.fakeGitHub(rateLimited)

		// when
		exit := harness.run("update", "check")

		// then
		Expect(exit).To(Equal(exitcode.Unavailable))
		Expect(harness.out()).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("rate limiting this IP address"))
		Expect(harness.errOut()).To(ContainSubstring("60 unauthenticated requests an hour"))
		Expect(harness.errOut()).To(ContainSubstring("resets in 43m"))
		Expect(harness.errOut()).To(ContainSubstring("shared with every unauthenticated caller"))
		Expect(harness.errOut()).To(ContainSubstring("FFT_NO_UPDATE_CHECK=1"))
		Expect(harness.errOut()).NotTo(ContainSubstring("Forbidden"))
	})
})
