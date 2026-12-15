package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

var _ = Describe("the UI", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{})
	})

	It("refuses to start without a runner to execute commands with", func() {
		// when
		err := Run(context.Background(), Options{})

		// then
		Expect(err).To(MatchError(ContainSubstring("no runner")))
	})

	It("draws on the alternate screen", func() {
		// when
		view := driver.m.View()

		// then
		Expect(view.AltScreen).To(BeTrue())
	})

	Describe("starting up", func() {
		It("lists the projects and reads the credential state, side by side", func() {
			// when / then
			Expect(driver.r.commandLines()).To(Equal([]string{"project list", "auth status"}))
			Expect(driver.r.exclusive(1)).To(BeFalse())
			Expect(driver.r.exclusive(2)).To(BeFalse())
			Expect(driver.view()).To(ContainSubstring("Loading projects"))
		})

		It("shows the projects, marking the one it acts on, and the token's remaining life", func() {
			// when
			driver.loaded(twoProjects, validToken)
			view := driver.view()

			// then
			Expect(view).To(MatchRegexp(`> \* staging\s+https://staging.example.com`))
			Expect(view).To(MatchRegexp(`  prod\s+https://prod.example.com\s+\S+\s+keyring\s+read-only`))
			Expect(view).To(ContainSubstring("fft · staging · token 42m left"))
			Expect(view).NotTo(ContainSubstring("RO"))
		})

		It("signs in first for the environment's project too, whose token only the session keeps", func() {
			// when
			driver.loaded(`[{"name":"env","active":true,"ephemeral":true}]`,
				`{"project":"env","store":"env","signIn":"password","token":"none"}`)

			// then
			Expect(driver.r.exclusive(driver.lookup("auth", "whoami"))).To(BeTrue())
			// The store's "none" is about the store, not about the token the session holds.
			Expect(driver.view()).To(ContainSubstring("token not stored (environment)"))
			Expect(driver.view()).NotTo(ContainSubstring("not signed in"))
		})

		It("signs in first, alone, when the next run would have to", func() {
			// when / then
			driver.loaded(twoProjects, `{"project":"staging","store":"keyring","signIn":"password","token":"expired"}`)

			id := driver.lookup("auth", "whoami")
			Expect(driver.r.exclusive(id)).To(BeTrue())
			Expect(driver.r.invocation(id).Background).To(BeTrue(), "the user sent nothing, so history keeps nothing")

			driver.finishID(id, ok(`{}`))
			Expect(driver.r.commandLines()).To(HaveLen(4))
			Expect(driver.r.commandLines()[3]).To(Equal("auth status"))
		})

		DescribeTable("does not sign in ahead of time when it would buy nothing",
			func(status string) {
				// when
				driver.loaded(twoProjects, status)

				// then
				Expect(driver.r.commandLines()).To(Equal([]string{"project list", "auth status"}))
			},
			Entry("a valid token", validToken),
			Entry("a fixed id token", `{"project":"env","store":"env","signIn":"idToken","token":"unknown"}`),
		)

		It("lists the emulator under the configured projects, marked as what it is", func() {
			// when
			driver.loaded(twoProjects, validToken)

			// then
			Expect(driver.view()).To(MatchRegexp(`emulator\s+http://localhost:8080\s+dev@localhost\s+env\s+writable\s+\(emulator\)`))
			// It came from nowhere but the UI: `fft project list` reads the config file.
			Expect(driver.r.commandLines()).To(Equal([]string{"project list", "auth status"}))
		})

		It("does not call a list it could not read an empty one", func() {
			// given
			driver.finish(failed(exitcode.Config, "Error: the config file cannot be read"), "project", "list")

			// when
			driver.finish(failed(exitcode.Config, "Error: no active project"), "auth", "status")

			// then
			Expect(driver.view()).To(ContainSubstring("listing the projects failed"))
			Expect(driver.view()).NotTo(ContainSubstring("No projects are configured"),
				"a list that could not be read says nothing about what is configured")
		})

		It("shows no project and no error when none is configured", func() {
			// given
			driver.finish(ok(`[]`), "project", "list")

			// when
			driver.finish(failed(exitcode.Config, "Error: no active project"), "auth", "status")
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("No projects are configured. Press a to add one."))
			Expect(view).To(ContainSubstring("fft · no project"))
			Expect(view).NotTo(ContainSubstring("failed"))
		})
	})

	Describe("the read-only badge", func() {
		It("shows when the current project is configured read-only", func() {
			// given
			driver = newHarness(Options{Project: "prod"})

			// when
			driver.loaded(twoProjects, validToken)

			// then
			Expect(driver.view()).To(ContainSubstring("fft · prod · RO"))
		})

		It("shows for every project when the session itself is read-only", func() {
			// given
			driver = newHarness(Options{ReadOnly: true})

			// when
			driver.loaded(twoProjects, validToken)

			// then
			Expect(driver.view()).To(ContainSubstring("fft · staging · RO"))
			Expect(driver.view()).To(MatchRegexp(`staging\s+.*read-only`))
		})
	})

	Describe("a project name edited into the config file by hand", func() {
		const evil = "evil\x1b]52;c;cGF5bG9hZA==\a\u202e"

		BeforeEach(func() {
			driver.loaded(`[{"name":"evil\u001b]52;c;cGF5bG9hZA==\u0007\u202e","active":true,"readOnly":true}]`,
				`{"project":"evil\u001b]52;c;cGF5bG9hZA==\u0007\u202e","store":"keyring","signIn":"password",`+
					`"token":"\u001b[2Jvalid"}`)
		})

		expectHarmless := func() {
			GinkgoHelper()
			content := driver.m.View().Content
			Expect(content).NotTo(ContainSubstring("\x1b]"))
			Expect(content).NotTo(ContainSubstring("\x1b[2J"))
			Expect(content).NotTo(ContainSubstring("\a"))
			Expect(content).NotTo(ContainSubstring("\u202e"))
		}

		It("does not steer the terminal from the list or the status bar", func() {
			// when / then
			Expect(driver.view()).To(ContainSubstring("evil]52;c;cGF5bG9hZA=="))
			expectHarmless()
		})

		It("does not steer it from a dialog", func() {
			// when / then
			driver.press("r")
			Expect(driver.view()).To(ContainSubstring("Allow writes to evil]52;c;cGF5bG9hZA== again?"))
			expectHarmless()
		})

		It("does not steer it from a notice or a failure", func() {
			// when / then
			driver.press("enter")
			Expect(driver.view()).To(ContainSubstring("Switching to evil]52"))
			expectHarmless()

			driver.finish(failed(exitcode.Config, ""), "project", "use", evil)
			Expect(driver.view()).To(ContainSubstring("switching to evil]52;c;cGF5bG9hZA== failed"))
			expectHarmless()
		})
	})

	Describe("switching screens", func() {
		It("goes to a screen by its number", func() {
			// when / then
			driver.press("2")
			Expect(driver.view()).To(ContainSubstring("[2 Operations]"))

			driver.press("5")
			Expect(driver.view()).To(ContainSubstring("[5 Templates]"))

			driver.press("6")
			Expect(driver.view()).To(ContainSubstring("[6 History]"))

			driver.press("7")
			Expect(driver.view()).To(ContainSubstring("[7 Roles]"))

			driver.press("8")
			Expect(driver.view()).To(ContainSubstring("[8 Components]"))

			driver.press("9")
			Expect(driver.view()).To(ContainSubstring("[9 Network]"))
		})

		It("cycles with tab and shift+tab, and ctrl+p goes back to Projects", func() {
			// when / then
			driver.press("tab")
			Expect(driver.view()).To(ContainSubstring("[2 Operations]"))
			driver.press("shift+tab", "shift+tab")
			Expect(driver.view()).To(ContainSubstring("[9 Network]"))
			driver.press("ctrl+p")
			Expect(driver.view()).To(ContainSubstring("[1 Projects]"))
		})

		It("opens the key legend with ?, over the screen", func() {
			// when
			driver.press("?")

			// then
			Expect(driver.view()).To(ContainSubstring("Keys · Projects"))
			Expect(driver.view()).To(ContainSubstring("running commands"))
			Expect(driver.view()).NotTo(ContainSubstring("No projects"))
		})
	})

	Describe("using a project", func() {
		BeforeEach(func() {
			driver.loaded(twoProjects, validToken)
			driver.press("down")
		})

		It("shows the command enter would run", func() {
			// when
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("$ fft project use prod"))
		})

		It("switches with project use, alone, and only then selects it for later runs", func() {
			// when / then
			driver.press("enter")

			id := driver.lookup("project", "use", "prod")
			Expect(driver.r.exclusive(id)).To(BeTrue())
			Expect(driver.r.projects).To(BeEmpty(), "selected before the switch had happened")

			driver.finishID(id, ok(""))
			Expect(driver.r.projects).To(Equal([]string{"prod"}))
			Expect(driver.view()).To(ContainSubstring("Now using prod."))
			Expect(driver.view()).To(ContainSubstring("fft · prod"))

			whoami := driver.lookup("auth", "whoami")
			Expect(driver.r.exclusive(whoami)).To(BeTrue())
			Expect(driver.r.invocation(whoami).Background).To(BeTrue())
			driver.lookup("project", "list")

			driver.finishID(whoami, ok(`{}`))
			driver.lookup("auth", "status")
		})

		It("does not move the session back onto the project once the emulator has been chosen while the switch was still in flight", func() {
			// given
			// The emulator is already listening, but the session is not yet pointed
			// at it.
			driver.press("e")
			driver.finish(ok(emulatorInstalled), "component", "list")
			driver.press("s")
			driver.chunk(driver.lookup("emulator", "--port", "8080"), "fft emulator listening on http://localhost:8080\n")
			driver.press("esc")

			// Cursor is on prod (this Describe's own BeforeEach). Enter starts an
			// exclusive project use, which does not answer yet — project use can queue
			// behind a run holding the config file's read lock, and long enough for
			// the user to change their mind meanwhile.
			driver.press("enter")
			id := driver.lookup("project", "use", "prod")

			driver.press("down")

			// when / then
			driver.press("enter")
			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080"}),
				"enter on the running emulator row should point the session at once")

			// project use finally answers, and did change fft's own active project —
			// but the session has since moved on to the emulator, and following it now
			// would silently move the session back.
			driver.finishID(id, ok(""))

			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080"}),
				"a slow project use moved the session back to the project after the emulator was chosen")
			Expect(driver.view()).To(ContainSubstring("fft · emulator (http://localhost:8080)"))
		})

		It("takes u as well as enter", func() {
			// when
			driver.press("u")

			// then
			driver.lookup("project", "use", "prod")
		})

		It("ignores a credential state read before the switch and answered after it", func() {
			// given
			driver.press("ctrl+r")
			stale := driver.lookup("auth", "status")
			driver.press("enter")
			driver.finish(ok(""), "project", "use", "prod")

			// when
			driver.finishID(stale, ok(validToken))

			// then
			Expect(driver.view()).To(ContainSubstring("fft · prod · RO · token ?"))
		})

		It("keeps the fresh credential state when a read from before the switch answers last", func() {
			// given
			driver.press("ctrl+r")
			stale := driver.lookup("auth", "status")
			driver.press("enter")
			driver.finish(ok(""), "project", "use", "prod")
			driver.finish(ok(`{}`), "auth", "whoami")

			// when / then
			driver.finish(ok(`{"project":"prod","store":"keyring","signIn":"password","token":"valid",
				"expiresAt":"2026-07-12T13:00:00Z"}`), "auth", "status")
			Expect(driver.view()).To(ContainSubstring("token 1h00m left"))

			driver.finishID(stale, ok(validToken))
			Expect(driver.view()).To(ContainSubstring("fft · prod · RO · token 1h00m left"))
		})

		It("does not report a failed read from before the switch", func() {
			// given
			driver.press("ctrl+r")
			stale := driver.lookup("auth", "status")
			driver.press("enter")
			driver.finish(ok(""), "project", "use", "prod")

			// when
			driver.finishID(stale, failed(exitcode.Auth, "Error: staging's keychain entry is unreadable"))

			// then
			Expect(driver.view()).NotTo(ContainSubstring("failed"))
			Expect(driver.view()).NotTo(ContainSubstring("staging's keychain"))
		})

		It("names the project a sign-in failed for, even after switching on", func() {
			// given
			driver.press("enter")
			driver.finish(ok(""), "project", "use", "prod")
			signIn := driver.lookup("auth", "whoami")
			driver.press("up", "enter")
			driver.finish(ok(""), "project", "use", "staging")

			// when
			driver.finishID(signIn, failed(exitcode.Auth, "Error: INVALID_PASSWORD"))

			// then
			Expect(driver.view()).To(ContainSubstring("signing in to prod failed: exit 4"))
			Expect(driver.view()).NotTo(ContainSubstring("signing in to staging failed"))
		})

		It("shows why a switch failed, with the exit code's meaning, and selects nothing", func() {
			// given
			driver.press("enter")

			// when
			driver.finish(failed(exitcode.Config, "Error: project \"prod\" is not configured\nRun 'fft project list'."),
				"project", "use", "prod")
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("switching to prod failed: exit 3 (no active project, or the config is unusable)"))
			Expect(view).To(ContainSubstring(`Error: project "prod" is not configured`))
			Expect(view).To(ContainSubstring("Run 'fft project list'."))
			Expect(driver.r.projects).To(BeEmpty())
		})

		It("keeps what a failed command said from steering the terminal", func() {
			// given
			driver.press("enter")

			// when
			driver.finish(failed(exitcode.General, "Error: \x1b[2Jboom\x07"), "project", "use", "prod")

			// then
			Expect(driver.m.View().Content).NotTo(ContainSubstring("\x1b[2J"))
			Expect(driver.m.View().Content).NotTo(ContainSubstring("\x07"))
			Expect(driver.view()).To(ContainSubstring("Error: [2Jboom"))
		})

		It("reports a runner that would not take the command", func() {
			// given
			driver.r.startErr = errShutDown

			// when
			driver.press("enter")

			// then
			Expect(driver.view()).To(ContainSubstring("switching to prod failed: exit 1"))
			Expect(driver.view()).To(ContainSubstring("shut down"))
		})
	})

	Describe("toggling read-only", func() {
		BeforeEach(func() {
			driver.loaded(twoProjects, validToken)
		})

		It("asks first, naming the project, and sends nothing on no", func() {
			// when / then
			driver.press("r")
			Expect(driver.view()).To(ContainSubstring("Make staging read-only?"))
			Expect(driver.view()).To(ContainSubstring("runs: fft project read-only staging"))

			for _, no := range []string{"n", "esc", "enter"} {
				driver.wait()
				driver.press(no)
				Expect(driver.view()).NotTo(ContainSubstring("Make staging read-only?"))
				driver.press("r")
			}
			Expect(driver.r.commandLines()).To(HaveLen(2))
		})

		It("is not answered by a y pressed as it opens", func() {
			// when
			driver.press("r", "y")

			// then
			Expect(driver.view()).To(ContainSubstring("Make staging read-only?"))
			Expect(driver.r.commandLines()).To(HaveLen(2))
		})

		It("is not answered by pasted text", func() {
			// given
			driver.press("r")
			driver.wait()

			// when
			driver.send(tea.PasteMsg{Content: "y"})

			// then
			Expect(driver.view()).To(ContainSubstring("Make staging read-only?"))
			Expect(driver.r.commandLines()).To(HaveLen(2))
		})

		It("makes a project read-only on yes, without a --yes it does not need", func() {
			// given
			driver.press("r")
			driver.wait()

			// when / then
			driver.press("y")

			id := driver.lookup("project", "read-only", "staging")
			Expect(driver.r.exclusive(id)).To(BeTrue())
			driver.finishID(id, ok(""))
			Expect(driver.view()).To(ContainSubstring("staging is read-only."))
			driver.lookup("project", "list")
		})

		When("the project is read-only", func() {
			BeforeEach(func() {
				driver.press("down", "r")
				driver.wait()
			})

			It("asks for the name to be typed, and takes no y for an answer", func() {
				// when / then
				Expect(driver.view()).To(ContainSubstring("Allow writes to prod again?"))
				Expect(driver.view()).To(ContainSubstring("Type prod to confirm."))
				Expect(driver.view()).To(ContainSubstring("runs: fft project read-only prod --off --yes"))

				driver.press("y", "enter")
				Expect(driver.view()).To(ContainSubstring("That is not the name; nothing was sent."))
				Expect(driver.r.commandLines()).To(HaveLen(2))
			})

			It("sends nothing when cancelled", func() {
				// given
				driver.typeText("prod")

				// when
				driver.press("esc")

				// then
				Expect(driver.view()).NotTo(ContainSubstring("Allow writes"))
				Expect(driver.r.commandLines()).To(HaveLen(2))
			})

			It("allows writes again once the name matches, with the typed name as the command's --yes", func() {
				// given
				driver.typeText("prod")

				// when / then
				driver.press("enter")

				id := driver.lookup("project", "read-only", "prod", "--off", "--yes")
				Expect(driver.r.exclusive(id)).To(BeTrue())
				driver.finishID(id, ok(""))
				Expect(driver.view()).To(ContainSubstring("prod accepts writes again."))
				Expect(driver.view()).NotTo(ContainSubstring("still refuses"))
			})
		})

		It("says the session still refuses writes when it was started read-only", func() {
			// given
			driver = newHarness(Options{ReadOnly: true})
			driver.loaded(twoProjects, validToken)
			driver.press("down", "r")
			driver.wait()
			driver.typeText("prod")
			driver.press("enter")

			// when
			driver.finish(ok(""), "project", "read-only", "prod", "--off", "--yes")

			// then
			Expect(driver.view()).To(ContainSubstring("prod accepts writes again, but this session still refuses every write"))
		})
	})

	Describe("removing a project", func() {
		BeforeEach(func() {
			driver.loaded(twoProjects, validToken)
			driver.press("down", "d")
			driver.wait()
		})

		It("takes nothing typed as it opens", func() {
			// given
			driver = newHarness(Options{})
			driver.loaded(twoProjects, validToken)
			driver.press("down", "d")
			driver.typeText("prod")

			// when
			driver.press("enter")

			// then
			Expect(driver.view()).To(ContainSubstring("Remove prod and its stored credentials?"))
			Expect(driver.view()).NotTo(ContainSubstring("> prod"))
			Expect(driver.r.commandLines()).To(HaveLen(2))
		})

		It("asks for the name to be typed, and sends nothing until it is", func() {
			// when / then
			driver.wait()
			Expect(driver.view()).To(ContainSubstring("Remove prod and its stored credentials?"))
			Expect(driver.view()).To(ContainSubstring("Type prod to confirm."))

			driver.typeText("staging")
			driver.press("enter")
			Expect(driver.view()).To(ContainSubstring("That is not the name; nothing was sent."))
			Expect(driver.r.commandLines()).To(HaveLen(2))
		})

		It("sends nothing when cancelled", func() {
			// given
			driver.typeText("prod")

			// when
			driver.press("esc")

			// then
			Expect(driver.view()).NotTo(ContainSubstring("Type prod to confirm."))
			Expect(driver.r.commandLines()).To(HaveLen(2))
		})

		It("takes the keyboard, so a q in the name is typed rather than quitting", func() {
			// when
			driver.typeText("q")

			// then
			Expect(driver.view()).To(ContainSubstring("> q"))
		})

		It("takes a pasted name, and still waits for enter", func() {
			// when / then
			driver.send(tea.PasteMsg{Content: "prod"})
			Expect(driver.view()).To(ContainSubstring("> prod"))
			Expect(driver.r.commandLines()).To(HaveLen(2))

			driver.press("enter")
			driver.lookup("project", "remove", "prod", "--yes")
		})

		It("removes the project with --yes once the name matches", func() {
			// given
			driver.typeText("prod")

			// when / then
			driver.press("enter")

			id := driver.lookup("project", "remove", "prod", "--yes")
			Expect(driver.r.exclusive(id)).To(BeTrue())
			driver.finishID(id, ok(""))
			Expect(driver.view()).To(ContainSubstring("Removed prod."))
			Expect(driver.r.projects).To(BeEmpty(), "prod was not the UI's project")
		})

		It("gives the choice back to fft when the UI's own project goes", func() {
			// given
			driver = newHarness(Options{Project: "prod"})
			driver.loaded(twoProjects, validToken)
			driver.press("d")
			driver.wait()
			driver.typeText("prod")
			driver.press("enter")

			// when
			driver.finish(ok(""), "project", "remove", "prod", "--yes")

			// then
			Expect(driver.r.projects).To(Equal([]string{""}))
			driver.lookup("auth", "status")
		})
	})

	Describe("refreshing the token", func() {
		It("runs auth refresh alone, shows the project a shell would need, and rereads the state", func() {
			// given
			driver = newHarness(Options{Project: "prod"})
			driver.loaded(twoProjects, validToken)

			// when / then
			driver.press("R")
			id := driver.lookup("auth", "refresh")
			Expect(driver.r.exclusive(id)).To(BeTrue())
			Expect(driver.m.s.runs.byID[id].display.String()).To(Equal("fft auth refresh --project prod"))

			driver.finishID(id, failed(exitcode.Auth, "Error: cannot authenticate"))
			Expect(driver.view()).To(ContainSubstring("refreshing the token failed: exit 4 (authentication failed)"))
			driver.lookup("auth", "status")
		})
	})

	Describe("the add form", func() {
		const (
			apiKey   = "AIzaSyTypedKey"
			password = "hunter2 with spaces"
		)

		fill := func() {
			driver.typeText("qa")
			driver.press("tab")
			driver.typeText("https://qa.example.com")
			driver.press("tab")
			driver.typeText(apiKey)
			driver.press("tab", "tab")
			driver.typeText("bot")
			driver.press("tab")
			driver.typeText("acme")
			driver.press("tab")
			driver.typeText("pre")
			driver.press("tab", "tab")
			driver.typeText(password)
		}

		BeforeEach(func() {
			driver.loaded(twoProjects, validToken)
			driver.press("a")
		})

		It("accepts http:// only as far as project add does, and says so", func() {
			// given
			driver.press("tab")
			driver.typeText("ftp://qa.example.com")

			// when
			driver.press("ctrl+s")

			// then
			Expect(driver.view()).To(ContainSubstring("the base URL must start with https:// (http:// only for localhost)"))
		})

		It("refuses to send what project add would refuse, and says what is missing", func() {
			// when
			driver.press("ctrl+s")
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("the name is required"))
			Expect(view).To(ContainSubstring("the API key is required"))
			Expect(view).To(ContainSubstring("the password is required"))
			Expect(driver.r.commandLines()).To(HaveLen(2))
		})

		It("sends the secrets on stdin and nowhere else", func() {
			// given
			fill()
			// Runs 1 and 2 are the screen's own reads, project list and auth status.
			id := RunID(3)

			// when
			driver.press("ctrl+s")

			// then
			Expect(driver.r.args(id)).To(Equal([]string{
				"project", "add", "qa",
				"--base-url", "https://qa.example.com",
				"--username", "bot",
				"--project-id", "acme",
				"--env", "pre",
				"--api-key-stdin", "--password-stdin",
			}))
			Expect(driver.r.stdin(id)).To(Equal(apiKey + "\n" + password))
			Expect(driver.r.exclusive(id)).To(BeTrue())

			for _, secret := range []string{apiKey, password} {
				Expect(strings.Join(driver.r.args(id), " ")).NotTo(ContainSubstring(secret))
				Expect(driver.view()).NotTo(ContainSubstring(secret))
				Expect(driver.m.s.runs.byID[id].display.String()).NotTo(ContainSubstring(secret))
			}
		})

		It("masks the secrets as they are typed, and keeps q a letter", func() {
			// when
			fill()
			view := driver.view()

			// then
			Expect(view).NotTo(ContainSubstring(apiKey))
			Expect(view).NotTo(ContainSubstring("hunter2"))
			Expect(view).To(ContainSubstring("•••"))
			Expect(view).To(MatchRegexp(`Name\s+qa`))
		})

		It("takes a pasted value into the focused field, without the line break it was copied with", func() {
			// when / then
			driver.send(tea.PasteMsg{Content: "pasted-name"})
			Expect(driver.view()).To(MatchRegexp(`Name\s+pasted-name`))

			fill()
			driver.send(tea.PasteMsg{Content: "-and-more\r\n"})
			driver.press("ctrl+s")
			Expect(driver.r.stdin(3)).To(Equal(apiKey + "\n" + password + "-and-more"))
		})

		It("shows each empty field's placeholder in full", func() {
			// when
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("https://acme.api.fulfillmenttools.com"))
			Expect(view).To(ContainSubstring("the Firebase Web API key"))
		})

		It("signs in with an email when switched to one, and passes the optional flags", func() {
			// given
			driver.typeText("qa")
			driver.press("tab")
			driver.typeText("https://qa.example.com")
			driver.press("tab")
			driver.typeText(apiKey)
			driver.press("tab", "space", "tab")
			driver.typeText("someone@example.com")
			driver.press("tab", "tab", "tab")
			driver.typeText("Acme")
			driver.press("tab")
			driver.typeText(password)

			// when
			driver.press("tab", "space", "tab", "space", "enter")

			// then
			Expect(driver.r.args(3)).To(Equal([]string{
				"project", "add", "qa",
				"--base-url", "https://qa.example.com",
				"--email", "someone@example.com",
				"--tenant", "Acme",
				"--read-only", "--force",
				"--api-key-stdin", "--password-stdin",
			}))
		})

		It("keeps the form open with the command's complaint when the add fails", func() {
			// given
			fill()
			driver.press("ctrl+s")

			// when
			driver.finishID(3, failed(exitcode.Auth, "Error: verify the credentials for \"qa\": INVALID_PASSWORD"))
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("Add a project"))
			Expect(view).To(ContainSubstring("adding qa failed: exit 4 (authentication failed)"))
			Expect(view).To(ContainSubstring("INVALID_PASSWORD"))
		})

		It("offers to switch to the new project, and switches on yes", func() {
			// given
			fill()
			driver.press("ctrl+s")

			// when / then
			driver.finishID(3, ok(`{"name":"qa","active":false}`))

			Expect(driver.view()).To(ContainSubstring("Switch to qa now?"))
			driver.lookup("project", "list")
			driver.press("y")
			Expect(driver.r.commandLines()).NotTo(ContainElement("project use qa"), "a y typed at once answered")

			driver.wait()
			driver.press("y")
			driver.lookup("project", "use", "qa")
		})

		When("the form is no longer open when the add finishes", func() {
			BeforeEach(func() {
				fill()
				driver.press("ctrl+s", "esc")
			})

			It("says the project was added, and asks nothing the next key could answer", func() {
				// given
				driver.press("i")

				// when / then
				driver.finishID(3, ok(`{"name":"qa","active":false}`))

				Expect(driver.view()).NotTo(ContainSubstring("Switch to qa now?"))
				Expect(clipboard(driver.press("y"))).To(Equal("fft project list"), "y copies the panel's selected run")
				Expect(driver.r.commandLines()).NotTo(ContainElement("project use qa"))

				driver.press("esc")
				Expect(driver.view()).To(ContainSubstring("Added qa. Select it and press enter to switch to it."))
			})

			It("leaves a second form's keys to that form", func() {
				// given
				driver.press("a")
				driver.finishID(3, ok(`{"name":"qa","active":false}`))

				// when
				driver.typeText("yard")

				// then
				Expect(driver.view()).To(MatchRegexp(`Name\s+yard`))
				Expect(driver.r.commandLines()).NotTo(ContainElement("project use qa"))
			})
		})

		It("follows fft when the new project became the active one", func() {
			// given
			fill()
			driver.press("ctrl+s")

			// when
			driver.finishID(3, ok(`{"name":"qa","active":true}`))

			// then
			Expect(driver.r.projects).To(Equal([]string{"qa"}))
			driver.lookup("auth", "whoami")
		})

		It("is closed by esc without sending anything", func() {
			// given
			fill()

			// when
			driver.press("esc")

			// then
			Expect(driver.view()).NotTo(ContainSubstring("Add a project"))
			Expect(driver.r.commandLines()).To(HaveLen(2))
		})
	})

	When("fft is running from the environment and the list has not loaded yet", func() {
		BeforeEach(func() {
			driver = newHarness(Options{Headless: true})
		})

		It("refuses the add form already, sending nothing", func() {
			// when
			driver.press("a")

			// then
			Expect(driver.view()).NotTo(ContainSubstring("Add a project"))
			Expect(driver.view()).To(ContainSubstring("Nothing was sent: fft is running from the environment"))
			Expect(driver.r.commandLines()).To(HaveLen(2))
		})

		It("stays headless when the list does not show the environment's project", func() {
			// given
			driver.loaded(twoProjects, validToken)

			// when
			driver.press("a")

			// then
			Expect(driver.view()).NotTo(ContainSubstring("Add a project"))
		})
	})

	When("fft is running from the environment", func() {
		BeforeEach(func() {
			driver.loaded(`[{"name":"env","active":true,"baseUrl":"http://localhost:8080","credential":"env","ephemeral":true}]`,
				`{"project":"env","store":"env","signIn":"idToken","token":"unknown"}`)
		})

		It("says the projects are read-only here, and offers no key that would change them", func() {
			// when
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("Running from the environment"))
			Expect(view).To(ContainSubstring("R refresh token"))
			Expect(view).NotTo(ContainSubstring("a add"))
			Expect(view).To(ContainSubstring("fft · env (environment) · fixed token expiry unknown"))
			// enter is still offered: the emulator row is not in the config file, so
			// selecting it is not a change this mode has any reason to refuse.
			Expect(view).To(ContainSubstring("enter use"))
		})

		DescribeTable("refuses every change to the config file, sending nothing",
			func(key string) {
				// when
				driver.press(key)

				// then
				Expect(driver.view()).To(ContainSubstring("Nothing was sent: fft is running from the environment"))
				Expect(driver.view()).NotTo(ContainSubstring("Add a project"))
				Expect(driver.r.commandLines()).To(HaveLen(2))
			},
			Entry("use", "enter"),
			Entry("read-only", "r"),
			Entry("remove", "d"),
			Entry("add", "a"),
		)

		It("still refreshes the token, which is not a config change", func() {
			// when
			driver.press("R")

			// then
			driver.lookup("auth", "refresh")
		})

		It("still points the session at the emulator, and back off it again", func() {
			// given
			// The emulator row is last, after the one project the environment names.
			driver.press("down")
			driver.press("enter")
			driver.finish(ok(emulatorInstalled), "component", "list")

			// when / then
			driver.chunk(driver.lookup("emulator", "--port", "8080"), "fft emulator listening on http://localhost:8080\n")
			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080"}))

			// And back: leaving is not a change to the config file, so there is no
			// `project use` to refuse — the environment already names where fft goes.
			driver.press("esc", "up")
			driver.press("enter")
			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080", ""}))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("project use")))
			Expect(driver.view()).To(ContainSubstring("No longer using the emulator."))
		})
	})

	Describe("the command panel", func() {
		BeforeEach(func() {
			driver.loaded(twoProjects, validToken)
			driver.press("down", "enter")
		})

		It("lists the runs, newest first, with their state", func() {
			// given
			id := driver.lookup("project", "use", "prod")
			driver.send(runEventMsg{ID: id, State: RunRunning, At: driver.now})
			driver.now = driver.now.Add(1500 * time.Millisecond)

			// when
			driver.press("i")
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("Commands — 1 running"))
			Expect(view).To(MatchRegexp(`> #3 +fft project use prod +\S* ?running 1.5s`))
			Expect(view).To(MatchRegexp(`#1 +fft project list +ok`))
			Expect(view).To(ContainSubstring("1 running"))
		})

		It("cancels the selected run with c", func() {
			// when
			driver.press("i", "c")

			// then
			Expect(driver.r.cancelled).To(Equal([]RunID{3}))
		})

		It("does not cancel a run that has finished", func() {
			// when
			driver.press("i", "down", "c")

			// then
			Expect(driver.r.cancelled).To(BeEmpty())
		})

		It("shows a finished run's exit code and what it means", func() {
			// given
			driver.finish(failed(exitcode.Auth, ""), "project", "use", "prod")

			// when
			driver.press("i")

			// then
			Expect(driver.view()).To(MatchRegexp(`#3 +fft project use prod +exit 4 authentication failed`))
		})

		It("copies the selected run's command", func() {
			// when
			cmd := driver.press("i", "y")

			// then
			Expect(clipboard(cmd)).To(Equal("fft project use prod"))
		})

		It("closes with esc or i", func() {
			// when / then
			driver.press("i", "esc")
			Expect(driver.view()).NotTo(ContainSubstring("Commands —"))
			driver.press("i", "i")
			Expect(driver.view()).NotTo(ContainSubstring("Commands —"))
		})
	})

	Describe("the part of the UI that has the keyboard", func() {
		BeforeEach(func() {
			driver.loaded(twoProjects, validToken)
		})

		It("is drawn in place of the command panel, when a question opens under it", func() {
			// given
			driver.press("a")
			driver.typeText("qa")
			driver.press("tab")
			driver.typeText("https://qa.example.com")
			driver.press("tab")
			driver.typeText("AIzaKey")
			driver.press("tab", "tab")
			driver.typeText("bot@example.com")
			driver.press("shift+tab", "space", "tab", "tab", "tab", "tab", "tab")
			driver.typeText("pw")
			driver.press("ctrl+s")
			driver.m.showPanel = true
			driver.finishID(3, ok(`{"name":"qa","active":false}`))

			// when / then
			driver.wait()

			view := driver.view()
			Expect(view).To(ContainSubstring("Switch to qa now?"))
			Expect(view).NotTo(ContainSubstring("Commands —"))
			Expect(view).NotTo(ContainSubstring("y copy"))
			Expect(view).NotTo(ContainSubstring("i running"))

			driver.press("n")
			Expect(driver.view()).To(ContainSubstring("Commands —"), "the panel is back once the question is answered")
		})

		DescribeTable("offers only its own keys while it is a dialog, a form or the quit question",
			func(open func(driver *harness), own string) {
				// when
				open(driver)
				view := driver.view()

				// then
				Expect(view).To(ContainSubstring(own))
				Expect(view).NotTo(ContainSubstring("y copy"))
				Expect(view).NotTo(ContainSubstring("1-8/tab screens"))
				Expect(view).NotTo(ContainSubstring("all keys"), "? does not open the legend here")
				Expect(view).NotTo(ContainSubstring("$ fft"), "the status bar offers a command to copy")
			},
			Entry("a yes/no dialog", func(driver *harness) { driver.press("r") }, "y yes"),
			Entry("a type-the-name dialog", func(driver *harness) { driver.press("d") }, "enter confirm"),
			Entry("the add form", func(driver *harness) { driver.press("a") }, "ctrl+s add project"),
			Entry("the quit question", func(driver *harness) { driver.press("enter", "q") }, "n/esc no"),
		)

		It("shows the command a form would run on the form itself", func() {
			// given
			driver.press("a")

			// when
			driver.typeText("qa")

			// then
			Expect(driver.view()).To(ContainSubstring("runs: fft project add qa --base-url '' --username ''"))
		})
	})

	It("reads nothing into pasted text while no field has the keyboard", func() {
		// given
		driver.loaded(twoProjects, validToken)

		// when
		driver.send(tea.PasteMsg{Content: "dq"})

		// then
		Expect(driver.view()).NotTo(ContainSubstring("Remove"))
		Expect(driver.r.commandLines()).To(HaveLen(2))
	})

	DescribeTable("never draws past the terminal's last row",
		func(width, height int, open func(driver *harness), visible string) {
			// given
			driver.loaded(twoProjects, validToken)
			open(driver)
			driver.send(tea.WindowSizeMsg{Width: width, Height: height})

			// when
			content := driver.m.View().Content

			// then
			Expect(strings.Count(content, "\n") + 1).To(BeNumerically("<=", height))
			Expect(driver.view()).To(ContainSubstring(visible))
		},
		Entry("the list, one row", 80, 1, func(*harness) {}, "? all keys"),
		Entry("the list, three rows", 80, 3, func(*harness) {}, "? all keys"),
		Entry("the list, with a row for the tabs", 80, 5, func(*harness) {}, "1 Projects"),
		Entry("the list with the panel open", 80, 7, func(driver *harness) { driver.press("i") }, "Commands"),
		Entry("a dialog on a short terminal", 40, 9, func(driver *harness) { driver.press("r") }, "Make staging"),
		Entry("the panel on a narrow one", 12, 20, func(driver *harness) { driver.press("i") }, "Comm"),
	)

	Describe("copying the equivalent command", func() {
		It("puts the focused action's command on the clipboard and says so", func() {
			// given
			driver.loaded(twoProjects, validToken)

			// when
			copied := clipboard(driver.press("y"))

			// then
			Expect(copied).To(Equal("fft project use staging"))
			Expect(driver.view()).To(ContainSubstring("Copied: fft project use staging"))
		})

		It("refuses to copy a command no shell quoting keeps intact, and marks it", func() {
			// given
			driver.loaded(`[{"name":"it's","active":true,"baseUrl":"https://a.example.com","credential":"keyring"}]`,
				`{"project":"it's","store":"keyring","signIn":"password","token":"valid","expiresAt":"2026-07-12T12:42:00Z"}`)

			// when / then
			Expect(driver.view()).To(ContainSubstring(`$ fft project use 'it'\''s'  (cannot be copied safely)`))
			Expect(clipboard(driver.press("y"))).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("This command cannot be copied safely"))
		})

		It("says when there is nothing to copy", func() {
			// given
			// The Request screen, before an operation has been chosen.
			driver.press("3")

			// when
			copied := clipboard(driver.press("y"))

			// then
			Expect(copied).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("Nothing to copy here."))
		})
	})

	Describe("quitting", func() {
		It("quits at once when nothing is running", func() {
			// given
			driver.loaded(twoProjects, validToken)

			// when
			quit := quits(driver.press("q"))

			// then
			Expect(quit).To(BeTrue())
		})

		When("commands are still running", func() {
			It("asks first, and stays on no", func() {
				// when / then
				Expect(quits(driver.press("q"))).To(BeFalse())
				Expect(driver.view()).To(ContainSubstring("2 commands are still running. Quit and cancel them?"))

				Expect(quits(driver.press("n"))).To(BeFalse())
				Expect(driver.view()).NotTo(ContainSubstring("still running"))
			})

			It("quits on yes", func() {
				// given
				driver.press("q")

				// when
				quit := quits(driver.press("y"))

				// then
				Expect(quit).To(BeTrue())
			})

			It("quits on a second ctrl+c", func() {
				// when / then
				Expect(quits(driver.press("ctrl+c"))).To(BeFalse())
				Expect(quits(driver.press("ctrl+c"))).To(BeTrue())
			})
		})

		It("leaves a q typed into a form in the form, and still quits on ctrl+c", func() {
			// given
			driver.loaded(twoProjects, validToken)
			driver.press("a")

			// when / then
			Expect(quits(driver.press("q"))).To(BeFalse())
			Expect(driver.view()).To(MatchRegexp(`Name\s+q`))
			Expect(quits(driver.press("ctrl+c"))).To(BeTrue())
		})
	})

	It("waits for the next event after each one", func() {
		// when
		cmd := driver.send(runEventMsg{ID: 1, State: RunRunning, At: driver.now})

		// then
		Expect(cmd).NotTo(BeNil())
		Expect(driver.m.s.runs.byID[1].state).To(Equal(RunRunning))
	})

	It("stops waiting once the runner has shut down", func() {
		// given
		driver.loaded(twoProjects, validToken)

		// when
		next := driver.send(runnerClosedMsg{})

		// then
		Expect(next).To(BeNil())
	})
})
