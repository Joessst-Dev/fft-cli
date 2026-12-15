package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/history"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

// withHistory points the spec's history at a file of its own, and returns the log.
func (c *cli) withHistory() history.Log {
	c.deps.HistoryPath = filepath.Join(GinkgoT().TempDir(), "state", "history.jsonl")
	return history.Log{Path: c.deps.HistoryPath}
}

// recorded reads back every entry of log.
func recorded(log history.Log) []history.Entry {
	GinkgoHelper()
	entries, err := log.Read()
	Expect(err).NotTo(HaveOccurred())
	return entries
}

// historyTenant is [cli.configuredTenant] answering like a tenant: a facility
// search finds one facility, and anything asking for "missing" is not there.
func (c *cli) historyTenant() *tenant {
	return c.configuredTenant(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "missing") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"facilities":[{"id":"f-1","name":"Berlin"}],"total":1,"id":"f-1"}`))
	})
}

var _ = Describe("request history", func() {
	var (
		harness *cli
		log     history.Log
	)

	BeforeEach(func() {
		harness = newCLI()
		log = harness.withHistory()
	})

	When("a configured project is used", func() {
		BeforeEach(func() {
			harness.historyTenant()
		})

		It("records the request: what, where, and how it ended", func() {
			// given
			before := time.Now().UTC()

			// when
			exit := harness.run("facility", "list", "--status", "ONLINE", "--all")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			entries := recorded(log)
			Expect(entries).To(HaveLen(1))
			entry := entries[0]
			Expect(entry.V).To(Equal(history.Version))
			Expect(entry.Source).To(Equal(history.SourceCLI))
			Expect(entry.Project).To(Equal("prod"))
			Expect(entry.OperationID).To(Equal("searchFacility"))
			Expect(entry.Command).To(Equal("fft facility list"))
			Expect(entry.Args).To(Equal([]string{"--all", "--status=ONLINE"}))
			Expect(entry.Status).To(Equal(http.StatusOK))
			Expect(entry.Exit).To(Equal(exitcode.OK))
			Expect(entry.TS).To(BeTemporally(">=", before.Truncate(time.Second)))
		})

		It("records the project a run named, not the active one", func() {
			// when
			exit := harness.run("facility", "get", "f-1", "--project", "other")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(recorded(log)).To(ConsistOf(HaveField("Project", "other")))
		})

		It("records a failure with its status and exit code", func() {
			// when
			exit := harness.run("facility", "get", "missing")

			// then
			Expect(exit).To(Equal(exitcode.NotFound))
			Expect(recorded(log)).To(ConsistOf(And(
				HaveField("OperationID", "getFacility"),
				HaveField("Status", http.StatusNotFound),
				HaveField("Exit", exitcode.NotFound),
				HaveField("Args", []string{"missing"}),
			)))
		})

		It("records an argument that starts with a dash after the flags, where a shell needs it", func() {
			// when / then
			Expect(harness.run("facility", "get", "-o", "json", "--", "--BER-01")).To(Equal(exitcode.OK), harness.errOut())

			Expect(recorded(log)).To(ConsistOf(HaveField("Args", []string{"--output=json", "--", "--BER-01"})))

			Expect(harness.run("history", "list")).To(Equal(exitcode.OK), harness.errOut())
			Expect(harness.out()).To(ContainSubstring("fft facility get --output=json -- --BER-01"))
		})

		It("records an operation reached through fft api by the operation it names", func() {
			// when
			exit := harness.run("api", "getFacility", "--param", "facilityId=f-1")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(recorded(log)).To(ConsistOf(And(
				HaveField("OperationID", "getFacility"),
				HaveField("Command", "fft api"),
				HaveField("Args", []string{"getFacility", "--param=facilityId=<redacted>"}),
			)))
		})

		It("records a usage error on a known operation, though nothing was sent", func() {
			// when
			exit := harness.run("api", "getFacility")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(recorded(log)).To(ConsistOf(And(
				HaveField("OperationID", "getFacility"),
				HaveField("Status", 0),
				HaveField("Exit", exitcode.Usage),
			)))
		})

		It("records a write the read-only gate refused", func() {
			// when
			exit := harness.run("--read-only", "facility", "delete", "f-1", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.ReadOnly))
			Expect(recorded(log)).To(ConsistOf(And(
				HaveField("OperationID", "deleteFacility"),
				HaveField("Project", "prod"),
				HaveField("Exit", exitcode.ReadOnly),
			)))
		})

		It("keeps no request body, header value or credential", func() {
			// when
			exit := harness.run("api", "addPickJob",
				"--data", `{"pickLineItems":[],"secret":"s3cret"}`,
				"--header", "X-Trace=s3cret",
			)

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			data, err := os.ReadFile(log.Path)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("s3cret"))
			Expect(recorded(log)).To(ConsistOf(HaveField("Args", ConsistOf(
				"addPickJob", "--data=<redacted>", "--header=X-Trace=<redacted>",
			))))
		})

		It("keeps where a body came from", func() {
			// given
			harness.stdin.WriteString(`{"pickLineItems":[]}`)

			// when
			exit := harness.run("api", "addPickJob", "--data", "-")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(recorded(log)).To(ConsistOf(HaveField("Args", ConsistOf("addPickJob", "--data=-"))))
		})

		DescribeTable("records nothing for a command line that sent nothing of its own",
			func(args ...string) {
				// when
				harness.run(args...)

				// then
				Expect(recorded(log)).To(BeEmpty())
			},
			Entry("help", "facility", "list", "--help"),
			Entry("an example", "api", "addPickJob", "--example"),
			Entry("a generated command's example", "picking", "add-pick-job", "--example"),
			Entry("a command with no operation", "version"),
			Entry("a project being added", "project", "add", "dev", "--base-url", "https://dev.api.fulfillmenttools.com"),
			Entry("an unknown command", "nonsense"),
			Entry("an unknown operation", "api", "getNonsense"),
		)

		It("records nothing for a component, whose requests fft never sees", func() {
			// given
			harness.installFake(fakeManifest("hello"))

			// when
			exit := harness.run("hello")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(recorded(log)).To(BeEmpty())
		})

		It("records a run from fft tui as the UI's", func() {
			// given
			runner := harness.newRunner()

			// when
			id := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
			results := awaitDone(runner, id)

			// then
			Expect(results[id].ExitCode).To(Equal(exitcode.OK))
			Expect(recorded(log)).To(ConsistOf(And(
				HaveField("Source", history.SourceTUI),
				HaveField("Status", http.StatusOK),
			)))
		})

		It("tells the UI which of its runs were recorded", func() {
			// given
			runner := harness.newRunner()

			// when
			read := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
			bare := start(runner, tui.Invocation{Args: []string{"project", "list"}})
			results := awaitDone(runner, read, bare)

			// then
			Expect(results[read].Recorded).To(BeTrue())
			Expect(results[bare].Recorded).To(BeFalse(), "project list addresses no operation")
		})

		It("records nothing for a run the UI started on its own", func() {
			// given
			runner := harness.newRunner()

			// when / then
			id := start(runner, tui.Invocation{Args: []string{"auth", "whoami"}, Background: true})
			result := awaitDone(runner, id)[id]
			Expect(result.ExitCode).To(Equal(exitcode.OK), string(result.Stderr))
			Expect(result.Recorded).To(BeFalse())
			Expect(recorded(log)).To(BeEmpty())

			id = start(runner, tui.Invocation{Args: []string{"auth", "whoami"}})
			Expect(awaitDone(runner, id)[id].Recorded).To(BeTrue())
			Expect(recorded(log)).To(ConsistOf(HaveField("OperationID", "getEffectivePermissions")))
		})

		It("does not carry a background run's exemption over to the next run", func() {
			// given
			runner := harness.newRunner()
			id := start(runner, tui.Invocation{Args: []string{"facility", "list"}, Background: true})
			awaitDone(runner, id)

			// when
			id = start(runner, tui.Invocation{Args: []string{"facility", "list"}})
			awaitDone(runner, id)

			// then
			Expect(recorded(log)).To(HaveLen(1))
		})

		It("records nothing when the config file says not to", func() {
			// given
			fileConfig, err := harness.deps.Config.Load()
			Expect(err).NotTo(HaveOccurred())
			fileConfig.Settings.NoHistory = true
			Expect(harness.deps.Config.Save(fileConfig)).To(Succeed())

			// when
			exit := harness.run("facility", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(recorded(log)).To(BeEmpty())
		})

		It("records nothing when FFT_HISTORY is off", func() {
			// given
			harness.setenv(config.EnvHistory, "off")

			// when
			exit := harness.run("facility", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(recorded(log)).To(BeEmpty())
		})

		It("says under --debug why an entry could not be written", func() {
			// given
			blocker := filepath.Join(GinkgoT().TempDir(), "a-file")
			Expect(os.WriteFile(blocker, nil, 0o600)).To(Succeed())
			harness.deps.HistoryPath = filepath.Join(blocker, "history.jsonl")

			// when
			exit := harness.run("facility", "list", "--debug")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("history: not recorded"))
		})

		It("stays within its size limit however much is recorded", func() {
			// given
			harness.deps.historyMaxBytes = 2048

			// when
			for range 30 {
				Expect(harness.run("facility", "list", "--status", "ONLINE")).To(Equal(exitcode.OK))
			}

			// then
			info, err := os.Stat(log.Path)
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Size()).To(BeNumerically("<=", 2048))
			Expect(len(recorded(log))).To(BeNumerically("<", 30))
		})
	})

	When("fft runs from the environment", func() {
		BeforeEach(func() {
			harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"facilities":[],"total":0}`))
			})
		})

		It("records nothing: a CI job's history is a file nobody reads", func() {
			// when
			exit := harness.run("facility", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(recorded(log)).To(BeEmpty())
		})

		It("records a run that names a configured project, which is not headless", func() {
			// given
			harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
				answerJSON(w, `{"facilities":[],"total":0}`)
			})

			// when
			exit := harness.run("facility", "list", "--project", "prod")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(recorded(log)).To(ConsistOf(And(
				HaveField("Project", "prod"),
				HaveField("OperationID", "searchFacility"),
			)))
		})

		It("records nothing for a run that names the environment's project", func() {
			// when
			exit := harness.run("facility", "list", "--project", config.EphemeralName)

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(recorded(log)).To(BeEmpty())
		})

		It("records when FFT_HISTORY=on asks it to", func() {
			// given
			harness.setenv(config.EnvHistory, "on")

			// when
			exit := harness.run("facility", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(recorded(log)).To(ConsistOf(HaveField("OperationID", "searchFacility")))
		})

		It("lists the environment's own requests, and not a configured project's", func() {
			// given
			harness.setenv(config.EnvHistory, "on")
			Expect(log.Append(history.Entry{V: history.Version, Project: "prod", OperationID: "getFacility"})).To(Succeed())
			Expect(harness.run("facility", "list")).To(Equal(exitcode.OK), harness.errOut())
			harness.stdout.Reset()

			// when
			exit := harness.run("history", "list", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			var got []history.Entry
			Expect(json.Unmarshal(harness.stdout.Bytes(), &got)).To(Succeed(), harness.out())
			Expect(got).To(ConsistOf(And(
				HaveField("Project", config.EphemeralName),
				HaveField("OperationID", "searchFacility"),
			)))
		})
	})

	// Recording is a side effect nobody asked this command for. Whether it happens,
	// is switched off, or cannot happen, what the command prints and how it exits
	// must be exactly the same.
	DescribeTable("never changes what a command prints or how it exits",
		func(args ...string) {
			// given
			type outcome struct {
				code           int
				stdout, stderr string
			}
			runWith := func(setup func(*cli)) outcome {
				harness := newCLI()
				harness.withHistory()
				harness.historyTenant()
				setup(harness)
				code := harness.run(args...)
				return outcome{code, harness.out(), harness.errOut()}
			}

			// when
			on := runWith(func(*cli) {})
			off := runWith(func(harness *cli) { harness.setenv(config.EnvHistory, "off") })
			broken := runWith(func(harness *cli) {
				blocker := filepath.Join(GinkgoT().TempDir(), "a-file")
				Expect(os.WriteFile(blocker, nil, 0o600)).To(Succeed())
				harness.deps.HistoryPath = filepath.Join(blocker, "history.jsonl")
			})

			// then
			Expect(off).To(Equal(on))
			Expect(broken).To(Equal(on))
		},
		Entry("a successful read", "facility", "list", "-o", "json"),
		Entry("a table", "facility", "list"),
		Entry("a failed read", "facility", "get", "missing"),
		Entry("a refused write", "--read-only", "facility", "delete", "f-1", "--yes"),
		Entry("a usage error", "api", "getFacility"),
	)
})

var _ = Describe("fft history", func() {
	var (
		harness *cli
		log     history.Log
	)

	seed := func(entries ...history.Entry) {
		GinkgoHelper()
		for _, entry := range entries {
			Expect(log.Append(entry)).To(Succeed())
		}
	}

	at := func(project, operation string, minute int) history.Entry {
		return history.Entry{
			V:           history.Version,
			TS:          time.Date(2026, 9, 16, 12, minute, 0, 0, time.UTC),
			Source:      history.SourceCLI,
			Project:     project,
			OperationID: operation,
			Command:     "fft api",
			Args:        []string{operation},
			Status:      http.StatusOK,
			DurationMS:  42,
		}
	}

	BeforeEach(func() {
		harness = newCLI()
		log = harness.withHistory()
		harness.historyTenant()
	})

	Describe("list", func() {
		BeforeEach(func() {
			seed(
				at("prod", "getFacility", 1),
				at("other", "addPickJob", 2),
				at("prod", "searchFacility", 3),
			)
		})

		It("prints the current project's requests as recorded, newest first", func() {
			// when
			exit := harness.run("history", "list", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			var got []history.Entry
			Expect(json.Unmarshal(harness.stdout.Bytes(), &got)).To(Succeed(), harness.out())
			Expect(got).To(Equal([]history.Entry{
				at("prod", "searchFacility", 3),
				at("prod", "getFacility", 1),
			}))
		})

		It("prints every project's requests with --all-projects", func() {
			// when
			exit := harness.run("history", "list", "--all-projects", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			var got []history.Entry
			Expect(json.Unmarshal(harness.stdout.Bytes(), &got)).To(Succeed(), harness.out())
			Expect(got).To(Equal([]history.Entry{
				at("prod", "searchFacility", 3),
				at("other", "addPickJob", 2),
				at("prod", "getFacility", 1),
			}))
		})

		It("prints a table of them", func() {
			// when
			exit := harness.run("history", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			lines := strings.Split(strings.TrimSpace(harness.out()), "\n")
			Expect(lines).To(HaveLen(3))
			Expect(lines[0]).To(MatchRegexp(`^WHEN\s+PROJECT\s+OPERATION\s+STATUS\s+EXIT\s+TOOK\s+COMMAND$`))
			Expect(lines[1]).To(MatchRegexp(`prod\s+searchFacility\s+200\s+0\s+42ms\s+fft api searchFacility$`))
		})

		It("stops at --limit", func() {
			// when
			exit := harness.run("history", "list", "--limit", "1", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var got []history.Entry
			Expect(json.Unmarshal(harness.stdout.Bytes(), &got)).To(Succeed())
			Expect(got).To(ConsistOf(HaveField("OperationID", "searchFacility")))
		})

		It("lists one project's requests when --project names it", func() {
			// when
			exit := harness.run("history", "list", "--project", "other", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var got []history.Entry
			Expect(json.Unmarshal(harness.stdout.Bytes(), &got)).To(Succeed())
			Expect(got).To(ConsistOf(HaveField("OperationID", "addPickJob")))
		})

		It("asks for a project when there is no current one", func() {
			// given
			fileConfig, err := harness.deps.Config.Load()
			Expect(err).NotTo(HaveOccurred())
			fileConfig.ActiveProject = ""
			Expect(harness.deps.Config.Save(fileConfig)).To(Succeed())

			// when
			exit := harness.run("history", "list")

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring("--all-projects"))
			Expect(harness.out()).To(BeEmpty())
		})

		It("refuses a negative --limit", func() {
			// when
			exit := harness.run("history", "list", "--limit", "-1")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.out()).To(BeEmpty())
		})

		It("is not recorded itself", func() {
			// when
			exit := harness.run("history", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(recorded(log)).To(HaveLen(3))
		})
	})

	Describe("list with nothing recorded", func() {
		It("prints an empty JSON list", func() {
			// when
			exit := harness.run("history", "list", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(strings.TrimSpace(harness.out())).To(Equal("[]"))
		})

		It("says so on stderr and prints no table", func() {
			// when
			exit := harness.run("history", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("No recorded requests found."))
		})

		It("says why when recording is off", func() {
			// given
			harness.setenv(config.EnvHistory, "off")

			// when
			exit := harness.run("history", "list", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(strings.TrimSpace(harness.out())).To(Equal("[]"))
			Expect(harness.errOut()).To(ContainSubstring("Requests are not being recorded: FFT_HISTORY is off."))
		})
	})

	Describe("top", func() {
		BeforeEach(func() {
			seed(
				at("prod", "getFacility", 1),
				at("prod", "searchFacility", 2),
				at("prod", "getFacility", 3),
				at("other", "addPickJob", 4),
				at("other", "addPickJob", 5),
				at("other", "addPickJob", 6),
			)
		})

		It("counts the current project's operations, most used first", func() {
			// when
			exit := harness.run("history", "top", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			var got []history.Usage
			Expect(json.Unmarshal(harness.stdout.Bytes(), &got)).To(Succeed(), harness.out())
			Expect(got).To(Equal([]history.Usage{
				{Project: "prod", OperationID: "getFacility", Command: "fft api", Count: 2, LastUsed: at("", "", 3).TS},
				{Project: "prod", OperationID: "searchFacility", Command: "fft api", Count: 1, LastUsed: at("", "", 2).TS},
			}))
		})

		It("counts the project --project names", func() {
			// when
			exit := harness.run("history", "top", "--project", "other", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var got []history.Usage
			Expect(json.Unmarshal(harness.stdout.Bytes(), &got)).To(Succeed())
			Expect(got).To(ConsistOf(And(HaveField("OperationID", "addPickJob"), HaveField("Count", 3))))
		})

		It("counts every project with --all-projects, and stops at --limit", func() {
			// when
			exit := harness.run("history", "top", "--all-projects", "--limit", "2", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var got []history.Usage
			Expect(json.Unmarshal(harness.stdout.Bytes(), &got)).To(Succeed())
			Expect(got).To(HaveExactElements(
				And(HaveField("Project", "other"), HaveField("Count", 3)),
				And(HaveField("Project", "prod"), HaveField("Count", 2)),
			))
		})

		It("prints a table", func() {
			// when
			exit := harness.run("history", "top")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			lines := strings.Split(strings.TrimSpace(harness.out()), "\n")
			Expect(lines).To(HaveLen(3))
			Expect(lines[0]).To(MatchRegexp(`^COUNT\s+LAST USED\s+PROJECT\s+OPERATION\s+COMMAND$`))
			Expect(lines[1]).To(MatchRegexp(`^2\s+.*prod\s+getFacility\s+fft api$`))
		})

		It("prints an empty JSON list for a project with no history", func() {
			// given
			fileConfig, err := harness.deps.Config.Load()
			Expect(err).NotTo(HaveOccurred())
			fileConfig.Upsert(config.Project{Name: "quiet", BaseURL: "https://quiet.api.fulfillmenttools.com", Email: "bot@quiet.com"})
			Expect(harness.deps.Config.Save(fileConfig)).To(Succeed())

			// when
			exit := harness.run("history", "top", "--project", "quiet", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(strings.TrimSpace(harness.out())).To(Equal("[]"))
		})

		It("asks for a project when there is no current one", func() {
			// given
			fileConfig, err := harness.deps.Config.Load()
			Expect(err).NotTo(HaveOccurred())
			fileConfig.ActiveProject = ""
			Expect(harness.deps.Config.Save(fileConfig)).To(Succeed())

			// when
			exit := harness.run("history", "top")

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring("--all-projects"))
			Expect(harness.out()).To(BeEmpty())
		})
	})

	Describe("clear", func() {
		BeforeEach(func() {
			seed(at("prod", "getFacility", 1), at("prod", "getFacility", 2))
		})

		It("deletes the history with --yes, and says so on stderr", func() {
			// when
			exit := harness.run("history", "clear", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(recorded(log)).To(BeEmpty())
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("Cleared 2 entries"))
		})

		It("asks first, and keeps the history on a no", func() {
			// given
			harness.answer("n")

			// when
			exit := harness.run("history", "clear")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(recorded(log)).To(HaveLen(2))
			Expect(harness.errOut()).To(ContainSubstring("Delete the whole request history?"))
		})

		It("clears on a yes", func() {
			// given
			harness.answer("y")

			// when
			exit := harness.run("history", "clear")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(recorded(log)).To(BeEmpty())
		})

		It("refuses without a terminal to ask on", func() {
			// when
			exit := harness.run("history", "clear")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(recorded(log)).To(HaveLen(2))
			Expect(harness.errOut()).To(ContainSubstring("--yes"))
		})
	})
})

// The redaction rules are keyed on flag names, so a flag added tomorrow that
// carries a body or a secret under a new name would be recorded in the clear. This
// walks every command fft has and holds each flag that looks like it could to the
// rules.
var _ = Describe("the history's redaction of every flag in the tree", func() {
	// notABody are flags whose usage mentions JSON without carrying any.
	notABody := map[string]string{
		"file":   "names the file a body is read from; the body itself is never recorded",
		"output": "names an output format",
	}

	It("drops the value of every flag that could carry a body, a credential or a person's data", func() {
		// given
		root := newRootCmd(newCLI().deps)

		var walk func(cmd *cobra.Command)
		walk = func(cmd *cobra.Command) {
			cmd.Flags().VisitAll(func(flag *pflag.Flag) {
				if !strings.Contains(flag.Value.Type(), "string") {
					return
				}
				credential := looksCredential(flag.Name)
				personal := looksPersonal(flag.Name)
				body := strings.Contains(strings.ToLower(flag.Usage), "json")
				if _, excused := notABody[flag.Name]; excused {
					body = false
				}
				if !credential && !personal && !body {
					return
				}

				arg := "--" + flag.Name + "=plainly-a-secret"
				Expect(strings.Join(history.Redact([]string{arg}), " ")).NotTo(ContainSubstring("plainly-a-secret"),
					"%s --%s (%q) would be recorded in the clear: teach history.Redact about it",
					cmd.CommandPath(), flag.Name, flag.Usage)
			})
			for _, subcommand := range cmd.Commands() {
				walk(subcommand)
			}
		}

		// when / then
		walk(root)
	})
})

// looksPersonal is the spec's own, deliberately broader, idea of a flag that
// carries a person's data.
func looksPersonal(name string) bool {
	name = strings.ToLower(name)
	for _, word := range []string{"mail", "phone", "mobile", "address", "street", "postal", "zip",
		"first-name", "last-name", "consumer-name", "user-name", "username", "assigned-user", "search-term"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

// looksCredential is the spec's own, deliberately broader, idea of a
// credential-shaped flag name, so that the guard does not merely restate the rule
// it is guarding.
func looksCredential(name string) bool {
	name = strings.ToLower(name)
	for _, word := range []string{"password", "passwd", "secret", "token", "apikey", "api-key", "auth", "credential"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}
