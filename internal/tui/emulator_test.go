package tui

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// emulatorInstalled is `fft component list` with the emulator present.
const emulatorInstalled = `[
  {"name":"emulator","kind":"command","version":"1.4.0","status":"installed","origin":"first-party",
   "source":"Joessst-Dev/fft-cli","commands":["fft emulator"]}
]`

var _ = Describe("the emulator pane", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{})
		driver.loaded(twoProjects, validToken)
	})

	// open shows the pane and answers the component read it starts.
	open := func(components string) {
		GinkgoHelper()
		driver.press("e")
		driver.finish(ok(components), "component", "list")
	}

	It("opens from the Projects screen and says how to point a shell at it", func() {
		// when
		open(emulatorInstalled)

		// then
		Expect(driver.view()).To(ContainSubstring("Emulator"))
		Expect(driver.view()).To(ContainSubstring("Status: stopped"))
		Expect(driver.view()).To(ContainSubstring("Component: installed"))
		Expect(driver.view()).To(ContainSubstring("export FFT_BASE_URL=http://localhost:8080"))
		Expect(driver.view()).To(ContainSubstring("export FFT_ID_TOKEN=emulator-token"))
		Expect(driver.view()).To(ContainSubstring("$ fft emulator --port 8080"))
	})

	It("leaves the project list alone while it is open", func() {
		// given
		open(emulatorInstalled)
		before := len(driver.r.started)

		// when / then
		// a would open the add form, d the remove dialog, on the list underneath.
		driver.press("a", "d")
		Expect(len(driver.r.started)).To(Equal(before))
		Expect(driver.view()).To(ContainSubstring("Status: stopped"))

		driver.press("esc")
		Expect(driver.view()).To(ContainSubstring("BASE URL"))
	})

	It("copies the recipe with c, which is not an fft command", func() {
		// given
		open(emulatorInstalled)

		// when
		copied := clipboard(driver.press("c"))

		// then
		Expect(copied).To(ContainSubstring("export FFT_FIREBASE_API_KEY=emulator"))
	})

	Describe("running it", func() {
		It("starts a streaming run, and reports it listening once it says so", func() {
			// given
			open(emulatorInstalled)

			// when / then
			driver.press("s")

			id := driver.lookup("emulator", "--port", "8080")
			inv := driver.r.invocation(id)
			Expect(inv.Stream).To(BeTrue(), "a server that never ends must report as it goes")
			Expect(inv.Background).To(BeFalse(), "the user asked for it")
			Expect(driver.view()).To(ContainSubstring("Status: starting"))

			driver.chunk(id, "fft emulator listening on http://localhost:8080\n\nPoint fft at it:\n")
			Expect(driver.view()).To(ContainSubstring("Status: running"))
			Expect(driver.view()).To(ContainSubstring("The emulator is listening on http://localhost:8080."))
			Expect(driver.view()).To(ContainSubstring("fft emulator listening on http://localhost:8080"))
		})

		It("holds back a line until it is whole", func() {
			// given
			open(emulatorInstalled)
			driver.press("s")
			id := driver.lookup("emulator", "--port", "8080")

			// when / then
			driver.chunk(id, "GET /api/facilities -> ")
			Expect(driver.view()).NotTo(ContainSubstring("GET /api/facilities"))
			driver.chunk(id, "200 (0 bytes in)\n")
			Expect(driver.view()).To(ContainSubstring("GET /api/facilities -> 200 (0 bytes in)"))
		})

		It("says when output was dropped rather than pretending it arrived", func() {
			// given
			open(emulatorInstalled)
			driver.press("s")
			id := driver.lookup("emulator", "--port", "8080")

			// when
			driver.send(runEventMsg{ID: id, State: RunRunning, Invocation: driver.r.invocation(id), At: driver.now,
				Chunk: &Chunk{Stderr: true, Bytes: []byte("later\n"), Dropped: true}})

			// then
			Expect(driver.view()).To(ContainSubstring("some output was dropped"))
			Expect(driver.view()).To(ContainSubstring("later"))
		})

		It("stops the run it started, and reports an interrupt as a clean stop", func() {
			// given
			open(emulatorInstalled)
			driver.press("s")
			id := driver.lookup("emulator", "--port", "8080")
			driver.chunk(id, "fft emulator listening on http://localhost:8080\n")

			// when / then
			driver.press("s")
			Expect(driver.r.cancelled).To(ContainElement(id))

			driver.finishID(id, Result{ExitCode: exitcode.Interrupted})
			Expect(driver.view()).To(ContainSubstring("Status: stopped"))
			Expect(driver.view()).To(ContainSubstring("The emulator has stopped."))
		})

		It("reports a failure to start as one", func() {
			// given
			open(emulatorInstalled)
			driver.press("s")

			// when
			driver.finish(failed(exitcode.General, "listen tcp 127.0.0.1:8080: address already in use"),
				"emulator", "--port", "8080")

			// then
			Expect(driver.view()).To(ContainSubstring("Status: failed"))
			Expect(driver.view()).To(ContainSubstring("running the emulator failed: exit 1"))
			Expect(driver.view()).To(ContainSubstring("address already in use"))
		})

		It("does not start a second one while the first is running", func() {
			// given
			open(emulatorInstalled)
			driver.press("s")
			id := driver.lookup("emulator", "--port", "8080")
			started := len(driver.r.started)

			// when
			driver.press("s")

			// then
			Expect(len(driver.r.started)).To(Equal(started), "the second s stops it rather than starting another")
			Expect(driver.r.cancelled).To(ContainElement(id))
		})
	})

	Describe("pointing the session at it", func() {
		// selectEmulatorRow puts the cursor on the emulator row, which is last: the
		// two configured projects come from `project list`, and the UI adds this one.
		selectEmulatorRow := func() {
			GinkgoHelper()
			driver.press("down", "down")
			// The row carries a * of its own once the session is using it.
			Expect(driver.view()).To(MatchRegexp(`>\s+\*?\s*emulator`))
		}

		It("starts the emulator first, and points the session only once it is listening", func() {
			// given
			open(emulatorInstalled)
			driver.press("esc")
			selectEmulatorRow()

			// when / then
			driver.press("enter")

			id := driver.lookup("emulator", "--port", "8080")
			Expect(driver.r.invocation(id).Stream).To(BeTrue())
			Expect(driver.r.emulators).To(BeEmpty(), "pointed at a port that is not answering yet")
			// The pane is where the output goes, so it is what the row hands over to.
			Expect(driver.view()).To(ContainSubstring("Status: starting"))
			Expect(driver.view()).To(ContainSubstring("Session: not using it"))

			driver.chunk(id, "fft emulator listening on http://localhost:8080\n")

			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080"}))
			Expect(driver.view()).To(ContainSubstring("this session is using it"))
			Expect(driver.view()).To(ContainSubstring("fft · emulator (http://localhost:8080)"))
			// The credential state is read again: it is the environment's now.
			driver.lookup("auth", "status")

			driver.press("esc")
			Expect(driver.view()).To(ContainSubstring("Now using the emulator at http://localhost:8080."))
			Expect(driver.view()).To(MatchRegexp(`\* emulator`))
		})

		It("points the session at once when it is already listening", func() {
			// given
			open(emulatorInstalled)
			driver.press("s")

			// when / then
			driver.chunk(driver.lookup("emulator", "--port", "8080"), "fft emulator listening on http://localhost:8080\n")
			Expect(driver.r.emulators).To(BeEmpty(), "s runs it; it does not point the session")

			driver.press("esc")
			selectEmulatorRow()
			driver.press("enter")

			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080"}))
			Expect(driver.view()).To(ContainSubstring("Now using the emulator at http://localhost:8080."))
		})

		It("points nothing when the component is missing, and says where to install it", func() {
			// given
			open(twoComponents)
			driver.press("esc")
			selectEmulatorRow()

			before := len(driver.r.started)

			// when
			driver.press("enter")

			// then
			Expect(len(driver.r.started)).To(Equal(before), "nothing to run, so nothing was run")
			Expect(driver.r.emulators).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("The emulator is not installed. Press 8 for Components"))
		})

		It("stays pointed at an emulator that stops, and says so rather than moving the session", func() {
			// given
			open(emulatorInstalled)
			driver.press("esc")
			selectEmulatorRow()
			driver.press("enter")
			id := driver.lookup("emulator", "--port", "8080")
			driver.chunk(id, "fft emulator listening on http://localhost:8080\n")

			// when / then
			driver.finishID(id, Result{ExitCode: exitcode.Interrupted})

			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080"}), "the session was moved on its own")
			Expect(driver.view()).To(ContainSubstring("fft · emulator (http://localhost:8080)"))
			Expect(driver.view()).To(ContainSubstring("The emulator has stopped, and this session is still pointed at it"))

			driver.press("esc")
			Expect(driver.view()).To(ContainSubstring("Using the emulator, which is not running"))
		})

		It("goes back to a configured project, and stops pointing at the emulator", func() {
			// given
			open(emulatorInstalled)
			driver.press("esc")
			selectEmulatorRow()
			driver.press("enter")
			driver.chunk(driver.lookup("emulator", "--port", "8080"), "fft emulator listening on http://localhost:8080\n")

			driver.press("esc", "up", "up")
			driver.press("enter")

			// when
			driver.finish(ok(`{}`), "project", "use", "staging")

			// then
			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080", ""}))
			Expect(driver.view()).To(ContainSubstring("Now using staging."))
			Expect(driver.view()).To(ContainSubstring("fft · staging"))
		})

		It("leaves the session alone when a project is chosen while it is still starting", func() {
			// given
			open(emulatorInstalled)
			driver.press("esc")
			selectEmulatorRow()
			driver.press("enter")
			id := driver.lookup("emulator", "--port", "8080")

			// Changed their mind before the port was bound.
			driver.press("esc", "up", "up")
			driver.press("enter")

			// when / then
			driver.finish(ok(`{}`), "project", "use", "staging")
			Expect(driver.r.emulators).To(BeEmpty())

			// The ready line arrives after, and must not overrule what was asked for
			// last: the session stays on the project.
			driver.chunk(id, "fft emulator listening on http://localhost:8080\n")
			Expect(driver.r.emulators).To(BeEmpty(), "the session was moved after the user chose a project")
			Expect(driver.view()).To(ContainSubstring("fft · staging"))
		})

		It("still points the session at it once ready, when an unrelated project removal invalidated the current project's cache while it was starting", func() {
			// given
			open(emulatorInstalled)
			driver.press("esc")
			selectEmulatorRow()
			driver.press("enter")
			id := driver.lookup("emulator", "--port", "8080")

			// Still binding the port. staging is the project the session would go
			// back to, and removing it invalidates the cached current-project state
			// (session.switches) exactly the way a competing selection does — but the
			// user has not chosen anything else, and the pending arm must survive it.
			driver.press("esc", "up", "up")
			driver.press("d")
			driver.wait()
			driver.typeText("staging")
			driver.press("enter")

			// when / then
			driver.finish(ok(`{}`), "project", "remove", "staging", "--yes")
			Expect(driver.r.emulators).To(BeEmpty(), "the emulator has not reported ready yet")

			driver.chunk(id, "fft emulator listening on http://localhost:8080\n")
			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080"}),
				"an unrelated project removal silently cancelled the pending arm")
		})

		It("starts it again when the session is pointed at one that has stopped", func() {
			// given
			open(emulatorInstalled)
			driver.press("esc")
			selectEmulatorRow()
			driver.press("enter")
			first := driver.lookup("emulator", "--port", "8080")
			driver.chunk(first, "fft emulator listening on http://localhost:8080\n")

			// when / then
			driver.finishID(first, Result{ExitCode: exitcode.Interrupted})
			Expect(driver.m.s.usingEmulator()).To(BeTrue(), "stopping it does not move the session")

			driver.press("esc")
			selectEmulatorRow()
			started := len(driver.r.started)
			driver.press("enter")

			Expect(len(driver.r.started)).To(BeNumerically(">", started),
				"enter on a session pointed at a stopped emulator must start it again")
			driver.lookup("emulator", "--port", "8080")
			Expect(driver.view()).To(ContainSubstring("Status: starting"))
		})

		It("keeps working against the emulator when the project behind it is removed", func() {
			// given
			open(emulatorInstalled)
			driver.press("esc")
			selectEmulatorRow()
			driver.press("enter")

			// when / then
			driver.chunk(driver.lookup("emulator", "--port", "8080"), "fft emulator listening on http://localhost:8080\n")
			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080"}))

			// staging is the project the session would go back to, and it is removed.
			driver.press("esc", "up", "up")
			driver.press("d")
			driver.wait()
			driver.typeText("staging")
			driver.press("enter")
			driver.finish(ok(`{}`), "project", "remove", "staging", "--yes")

			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080"}),
				"removing a project is not a request to stop using the emulator")
			Expect(driver.m.s.usingEmulator()).To(BeTrue())
		})

		It("keeps using the emulator when the first project is added, and offers the switch", func() {
			// given
			// A first run: nothing configured, working against the emulator. fft makes
			// the added project active, and the UI must not follow that onto a tenant.
			driver = newHarness(Options{})
			driver.loaded(`[]`, `{"project":"","store":"keyring","signIn":"none","token":"none"}`)
			driver.press("e")
			driver.finish(ok(emulatorInstalled), "component", "list")
			driver.press("s")
			driver.chunk(driver.lookup("emulator", "--port", "8080"), "fft emulator listening on http://localhost:8080\n")
			driver.press("esc")

			// when / then
			driver.press("enter")
			Expect(driver.m.s.usingEmulator()).To(BeTrue())

			driver.press("a")
			driver.typeText("demo")
			driver.press("tab")
			driver.typeText("https://demo.example.com")
			driver.press("tab")
			driver.typeText("AIzaSyKey")
			driver.press("tab", "tab")
			driver.typeText("bot")
			driver.press("tab")
			driver.typeText("acme")
			driver.press("tab")
			driver.typeText("pre")
			driver.press("tab", "tab")
			driver.typeText("secret")
			driver.press("ctrl+s")
			driver.finishID(RunID(len(driver.r.started)), Result{ExitCode: 0, Stdout: []byte(`{"name":"demo","active":true}`)})

			Expect(driver.m.s.usingEmulator()).To(BeTrue(), "adding a project moved the session off the emulator")
			// Offered, not taken: the switch is a question, and it says what it costs.
			Expect(driver.view()).To(ContainSubstring("Switch to demo now?"))
			Expect(driver.view()).To(ContainSubstring("This session stops using the emulator"))

			driver.wait()
			driver.press("n")
			Expect(driver.m.s.usingEmulator()).To(BeTrue())
			Expect(driver.view()).To(ContainSubstring("but this session is still using the emulator"))
			Expect(driver.r.emulators).To(Equal([]string{"http://localhost:8080"}))
		})

		It("says why a restart could not bind, rather than that it stopped", func() {
			// given
			open(emulatorInstalled)
			driver.press("esc")
			selectEmulatorRow()
			driver.press("enter")
			first := driver.lookup("emulator", "--port", "8080")
			driver.chunk(first, "fft emulator listening on http://localhost:8080\n")

			// when / then
			driver.finishID(first, Result{ExitCode: exitcode.Interrupted})
			Expect(driver.view()).To(ContainSubstring("still pointed at it"))

			driver.press("esc")
			selectEmulatorRow()
			driver.press("enter")
			driver.finish(failed(exitcode.General, "listen tcp 127.0.0.1:8080: address already in use"),
				"emulator", "--port", "8080")

			Expect(driver.view()).To(ContainSubstring("running the emulator failed: exit 1"))
			Expect(driver.view()).To(ContainSubstring("address already in use"))
			Expect(driver.view()).NotTo(ContainSubstring("The emulator has stopped"),
				"the real failure was overwritten by the stopped notice")
		})

		It("drops a pending arm when the project already in use is chosen again", func() {
			// given
			open(emulatorInstalled)
			driver.press("esc")
			selectEmulatorRow()
			driver.press("enter")
			id := driver.lookup("emulator", "--port", "8080")

			// staging is already the current project, so this changes nothing about the
			// session — but it is still the user contradicting the arm.
			driver.press("esc", "up", "up")
			driver.press("enter")
			driver.finish(ok(`{}`), "project", "use", "staging")

			// when
			driver.chunk(id, "fft emulator listening on http://localhost:8080\n")

			// then
			Expect(driver.r.emulators).To(BeEmpty(), "the arm survived a competing selection")
		})

		It("refuses to protect or remove a row that is not in the config file", func() {
			// given
			open(emulatorInstalled)
			driver.press("esc")
			selectEmulatorRow()

			before := len(driver.r.started)

			// when / then
			driver.press("r")
			Expect(driver.view()).To(ContainSubstring("Nothing was sent: the emulator is not a configured project"))
			driver.press("d")
			Expect(driver.view()).To(ContainSubstring("Nothing was sent: the emulator is not a configured project"))
			Expect(len(driver.r.started)).To(Equal(before))
		})
	})

	It("sends nothing and says where to install when the component is missing", func() {
		// when / then
		open(twoComponents)
		Expect(driver.view()).To(ContainSubstring("Component: not installed"))

		before := len(driver.r.started)
		driver.press("s")
		Expect(len(driver.r.started)).To(Equal(before))
		Expect(driver.view()).To(ContainSubstring("press 8 for Components"))
	})
})
