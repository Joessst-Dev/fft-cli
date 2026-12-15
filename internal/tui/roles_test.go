package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// opCreateFacility is a write that accepts either of two permissions, and whose
// command asks no question of its own.
var opCreateFacility = Operation{
	ID: "addFacility", Summary: "Create a facility", Method: "POST", Path: "/api/facilities",
	Tag: "Facilities (Core)", Mutates: true, Permissions: []string{"FACILITY_WRITE", "FACILITY_ADMIN"},
	Command: Command{Path: []string{"facility", "create"}, Curated: true, Body: true},
}

// roleCatalog is the fake catalog, and opCreateFacility.
type roleCatalog struct{ fakeCatalog }

func (c roleCatalog) Groups() []OperationGroup {
	return append(c.fakeCatalog.Groups(),
		OperationGroup{Tag: "Facilities (Admin)", Operations: []Operation{opCreateFacility}})
}

// readOnlyRoles is `auth whoami` for a user who may read facilities and nothing else.
const readOnlyRoles = `{"userId":"user-42","email":"bot@ocff-acme-staging.com","roles":[
  {"name":"VIEWER","permissions":["FACILITY_READ","PICKJOB_READ"]},
  {"name":"AUDITOR","permissions":[]}
]}`

// whoamiFor answers `auth whoami` with doc, as the run for project reports it.
func (h *harness) whoamiFor(project, doc string) {
	GinkgoHelper()
	h.finish(Result{ExitCode: exitcode.OK, Stdout: []byte(doc), Project: project}, "auth", "whoami")
}

var _ = Describe("the Roles screen", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{Catalog: roleCatalog{}})
		driver.loaded(twoProjects, validToken)
	})

	whoamiRuns := func() int {
		return strings.Count(strings.Join(driver.r.commandLines(), "\n"), "auth whoami")
	}

	It("reads the roles when it is first shown, for the project on screen", func() {
		// when / then
		Expect(whoamiRuns()).To(BeZero(), "nothing is read before anybody looks")

		driver.press("7")
		id := driver.lookup("auth", "whoami")
		Expect(driver.r.invocation(id).Project).To(Equal("staging"))
		Expect(driver.view()).To(ContainSubstring("Reading your roles…"))
		Expect(driver.view()).To(ContainSubstring("$ fft auth whoami"))

		driver.whoamiFor("staging", readOnlyRoles)
		driver.press("1", "7")
		Expect(whoamiRuns()).To(Equal(1), "shown again, the roles are not read again")
	})

	It("shows each role with its permissions, and the operations they do not permit", func() {
		// given
		driver.press("7")

		// when
		driver.whoamiFor("staging", readOnlyRoles)
		view := driver.view()

		// then
		Expect(view).To(ContainSubstring("Signed in as bot@ocff-acme-staging.com (user user-42) on staging."))
		Expect(view).To(MatchRegexp(`ROLE\s+PERMISSIONS`))
		Expect(view).To(MatchRegexp(`VIEWER\s+FACILITY_READ, PICKJOB_READ`))
		Expect(view).To(MatchRegexp(`AUDITOR\s+none`))

		Expect(view).To(ContainSubstring("You appear to lack the permission for 2 operations"))
		Expect(view).To(MatchRegexp(`deleteFacility\s+DELETE /api/facilities/\{facilityId\}\s+needs FACILITY_WRITE`))
		Expect(view).To(MatchRegexp(`addFacility\s+POST /api/facilities\s+needs any of FACILITY_WRITE, FACILITY_ADMIN`))
		Expect(view).NotTo(ContainSubstring("searchFacility"), "held")
		Expect(view).NotTo(ContainSubstring("replaceFacility"), "documents no permission")
		Expect(view).To(ContainSubstring("Greying is only a hint"))
	})

	It("scrolls what does not fit", func() {
		// given
		driver.send(tea.WindowSizeMsg{Width: 140, Height: 12})
		driver.press("7")

		// when / then
		driver.whoamiFor("staging", readOnlyRoles)
		Expect(driver.view()).NotTo(ContainSubstring("Greying is only a hint"))

		driver.press("down", "down", "down", "down", "down", "down")
		Expect(driver.view()).To(ContainSubstring("Greying is only a hint"))
		Expect(driver.view()).To(ContainSubstring("Signed in as"), "the heading stays")
	})

	It("reads them again with r", func() {
		// given
		driver.press("7")
		driver.whoamiFor("staging", readOnlyRoles)

		// when
		driver.press("r")

		// then
		Expect(whoamiRuns()).To(Equal(2))
	})

	It("reads them in the background, but for an r, which the user asked for", func() {
		// when / then
		driver.press("7")
		Expect(driver.r.invocation(driver.lookup("auth", "whoami")).Background).To(BeTrue(),
			"nobody asked for this request, so history does not keep it")
		driver.whoamiFor("staging", readOnlyRoles)

		driver.press("r")
		Expect(driver.r.invocation(driver.lookup("auth", "whoami")).Background).To(BeFalse(),
			"r is the user's own request, as if they had typed fft auth whoami")
	})

	It("reads them again for the project switched to, and drops the old project's", func() {
		// given
		driver.press("7")

		// when / then
		driver.whoamiFor("staging", readOnlyRoles)
		Expect(driver.m.hint(opDeleteFacility).lacking).NotTo(BeEmpty())

		driver.m.projects.selectProject("prod")
		Expect(driver.m.hint(opDeleteFacility).lacking).To(BeEmpty(), "staging's roles say nothing about prod")

		driver.press("7")
		id := driver.lookup("auth", "whoami")
		Expect(driver.r.invocation(id).Project).To(Equal("prod"))
		Expect(driver.view()).To(ContainSubstring("Reading your roles…"))
		Expect(driver.view()).NotTo(ContainSubstring("VIEWER"))
	})

	It("ignores an answer for a project the UI has left", func() {
		// given
		driver.press("7")
		stale := driver.lookup("auth", "whoami")
		driver.m.projects.selectProject("prod")

		// when
		driver.finishID(stale, Result{ExitCode: exitcode.OK, Stdout: []byte(readOnlyRoles), Project: "staging"})

		// then
		Expect(driver.m.s.grants).To(BeNil())
		Expect(driver.view()).To(ContainSubstring("Reading your roles…"))
		Expect(driver.r.invocation(driver.lookup("auth", "whoami")).Project).To(Equal("prod"))
	})

	It("says a failed read failed, and greys nothing", func() {
		// given
		driver.press("7")

		// when
		driver.finish(failed(exitcode.Auth, "Error: sign-in failed: INVALID_PASSWORD"), "auth", "whoami")

		// then
		Expect(driver.view()).To(ContainSubstring("reading your roles failed: exit 4"))
		Expect(driver.view()).To(ContainSubstring("INVALID_PASSWORD"))
		Expect(driver.view()).To(ContainSubstring("Your roles are unknown, so no operation is greyed."))
		Expect(driver.m.hint(opDeleteFacility).lacking).To(BeEmpty())
	})

	Describe("after a failed read", func() {
		BeforeEach(func() {
			driver.press("7")
			driver.finish(failed(exitcode.Auth, "Error: sign-in failed: INVALID_PASSWORD"), "auth", "whoami")
			Expect(whoamiRuns()).To(Equal(1))
		})

		It("reads them again, in the background, once the credentials check out", func() {
			// given
			driver.press("1", "ctrl+r")
			driver.finish(ok(twoProjects), "project", "list")
			driver.finish(ok(validToken), "auth", "status")

			// when / then
			driver.press("7")

			Expect(whoamiRuns()).To(Equal(2))
			id := driver.lookup("auth", "whoami")
			Expect(driver.r.invocation(id).Background).To(BeTrue())
			driver.whoamiFor("staging", readOnlyRoles)
			Expect(driver.m.hint(opDeleteFacility).lacking).NotTo(BeEmpty())
		})

		It("reads them again once the token was refreshed", func() {
			// given
			driver.press("1", "R")
			driver.finish(ok(""), "auth", "refresh")
			driver.finish(ok(validToken), "auth", "status")

			// when
			driver.press("7")

			// then
			Expect(whoamiRuns()).To(Equal(2))
		})

		It("does not read them again while the credentials still fail", func() {
			// given
			driver.press("1", "ctrl+r")
			driver.finish(ok(twoProjects), "project", "list")
			driver.finish(failed(exitcode.Auth, "Error: no credentials"), "auth", "status")

			// when
			driver.press("7")

			// then
			Expect(whoamiRuns()).To(Equal(1))
			Expect(driver.view()).To(ContainSubstring("Press r to try again."))
		})

		It("does not read them again for another project's credentials", func() {
			// given
			driver.press("1", "ctrl+r")
			driver.finish(ok(twoProjects), "project", "list")
			driver.finish(ok(`{"project":"prod","store":"keyring","signIn":"password","token":"valid"}`), "auth", "status")

			// when
			driver.press("7")

			// then
			Expect(whoamiRuns()).To(Equal(1))
		})

		It("reads them only once, however often the credentials check out meanwhile", func() {
			// given
			driver.press("1", "ctrl+r")
			driver.finish(ok(twoProjects), "project", "list")
			driver.finish(ok(validToken), "auth", "status")
			driver.press("7")
			driver.press("1", "ctrl+r")
			driver.finish(ok(twoProjects), "project", "list")
			driver.finish(ok(validToken), "auth", "status")

			// when
			driver.press("7")

			// then
			Expect(whoamiRuns()).To(Equal(2), "the second read is still on its way")
		})
	})

	Describe("once the current project's name is given to another account", func() {
		// readRoles has the roles read for the project on screen, and goes back to
		// the Projects screen.
		readRoles := func() {
			GinkgoHelper()
			driver.press("7")
			driver.whoamiFor("staging", readOnlyRoles)
			Expect(driver.m.hint(opDeleteFacility).lacking).NotTo(BeEmpty())
			driver.press("1")
		}

		// add submits the add form for name, signing in with an email, replacing a
		// project of that name, and returns the run it started.
		add := func(name string) RunID {
			GinkgoHelper()
			driver.press("a")
			driver.typeText(name)
			driver.press("tab")
			driver.typeText("https://" + name + ".example.com")
			driver.press("tab")
			driver.typeText("AIzaSyOtherKey")
			driver.press("tab", "space", "tab")
			driver.typeText("someone-else@example.com")
			driver.press("tab", "tab", "tab", "tab")
			driver.typeText("hunter2")
			driver.press("tab", "tab", "space", "ctrl+s")
			id := RunID(len(driver.r.started))
			Expect(driver.r.args(id)).To(ContainElements("add", name, "--force"))
			return id
		}

		When("the UI has chosen staging itself", func() {
			BeforeEach(func() {
				driver = newHarness(Options{Catalog: roleCatalog{}, Project: "staging"})
				driver.loaded(twoProjects, validToken)
				readRoles()
			})

			It("forgets the roles of the account a new staging replaced, and reads the new one's", func() {
				// when / then
				driver.finishID(add("staging"), ok(`{"name":"staging","active":true}`))

				Expect(driver.m.hint(opDeleteFacility).lacking).To(BeEmpty(), "those were the old account's roles")
				Expect(driver.view()).NotTo(ContainSubstring("Switch to staging now?"), "it is the project in use")
				Expect(driver.view()).To(ContainSubstring("Replaced staging."))
				warmUp := driver.lookup("auth", "whoami")
				Expect(driver.r.exclusive(warmUp)).To(BeTrue(), "signed in again first, alone, as after a switch")
				driver.finishID(warmUp, ok(`{}`))
				driver.lookup("auth", "status")

				driver.press("7")
				id := driver.lookup("auth", "whoami")
				Expect(driver.r.exclusive(id)).To(BeFalse(), "the roles read, not a sign-in")
				Expect(driver.r.invocation(id).Project).To(Equal("staging"))
			})

			It("keeps them when another project is added", func() {
				// when
				driver.finishID(add("qa"), ok(`{"name":"qa","active":false}`))

				// then
				Expect(driver.m.hint(opDeleteFacility).lacking).NotTo(BeEmpty())
				Expect(driver.view()).To(ContainSubstring("Switch to qa now?"))
			})
		})

		It("forgets the roles of a removed staging at once, before the list says what is current now", func() {
			// given
			readRoles()
			driver.press("d")
			driver.wait()
			driver.typeText("staging")
			driver.press("enter")

			// when
			driver.finish(ok(""), "project", "remove", "staging", "--yes")

			// then
			Expect(driver.m.hint(opDeleteFacility).lacking).To(BeEmpty())
		})

	})

	It("does not read them again after a read that succeeded, when the credentials check out", func() {
		// given
		driver.press("7")
		driver.whoamiFor("staging", readOnlyRoles)
		driver.press("1", "ctrl+r")
		driver.finish(ok(twoProjects), "project", "list")
		driver.finish(ok(validToken), "auth", "status")

		// when
		driver.press("7")

		// then
		Expect(whoamiRuns()).To(Equal(1))
	})

	It("says there is no project rather than failing", func() {
		// given
		driver.press("7")

		// when
		driver.finish(failed(exitcode.Config, "Error: no active project"), "auth", "whoami")

		// then
		Expect(driver.view()).To(ContainSubstring("No project is selected, so there are no roles to show."))
		Expect(driver.view()).NotTo(ContainSubstring("failed"))
	})

	It("says a document it cannot read is one it cannot read", func() {
		// given
		driver.press("7")

		// when
		driver.whoamiFor("staging", `not json`)

		// then
		Expect(driver.view()).To(ContainSubstring("reading your roles failed"))
		Expect(driver.m.s.grants).To(BeNil())
	})

	It("sends nothing, and greys nothing, while the session is using the emulator", func() {
		// given
		// The emulator answers whoami from the spec's own sample, so a read here would
		// show a fixture as the user's roles and go on to grey operations with it.
		driver.m.s.selectEmulator("http://localhost:8080")

		// when / then
		driver.press("7")
		Expect(whoamiRuns()).To(BeZero())
		Expect(driver.view()).To(ContainSubstring("the emulator, which authenticates nobody"))
		Expect(driver.m.s.grants).To(BeNil())
		Expect(driver.m.hint(opDeleteFacility).lacking).To(BeEmpty())

		// And it is read again for the project the session goes back to.
		driver.m.s.selectProject("prod")
		driver.press("1", "7")
		Expect(whoamiRuns()).To(Equal(1))
	})

	It("says the project comes from the environment in headless mode", func() {
		// given
		driver = newHarness(Options{Catalog: roleCatalog{}, Headless: true})
		driver.loaded(`[{"name":"ci","active":true,"ephemeral":true,"baseUrl":"https://ci.example.com"}]`, validToken)

		// when / then
		driver.press("7")
		id := driver.lookup("auth", "whoami")
		Expect(driver.r.invocation(id).Project).To(BeEmpty(), "the environment names the project")
		driver.whoamiFor("ci", readOnlyRoles)

		Expect(driver.view()).To(ContainSubstring("on ci (environment)."))
		Expect(driver.m.hint(opDeleteFacility).lacking).To(Equal([]string{"FACILITY_WRITE"}))
	})
})

var _ = Describe("permission greying", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{Catalog: roleCatalog{}})
		driver.loaded(twoProjects, validToken)
	})

	// knowRoles has the Operations screen read the roles, and answers with doc.
	knowRoles := func(doc string) {
		GinkgoHelper()
		driver.press("2")
		driver.whoamiFor("staging", doc)
	}

	It("has the Operations screen read the roles, and hints at what is lacking", func() {
		// when / then
		driver.press("2")
		Expect(driver.r.commandLines()).To(ContainElement("auth whoami"))
		Expect(driver.m.hint(opDeleteFacility).lacking).To(BeEmpty(), "unknown until whoami answers")

		driver.whoamiFor("staging", readOnlyRoles)
		Expect(driver.m.hint(opDeleteFacility).lacking).To(Equal([]string{"FACILITY_WRITE"}))
		Expect(driver.m.hint(opListFacilities).lacking).To(BeEmpty())
		Expect(driver.m.hint(opReplaceFacility).lacking).To(BeEmpty(), "no permission documented")
	})

	It("draws a lacking operation dimmed, and the others plain", func() {
		// given
		driver = newHarness(Options{Catalog: roleCatalog{}, Color: true})
		// Past the wait for the terminal's background, which takes no keys.
		driver.now = driver.now.Add(backgroundWait)
		driver.loaded(twoProjects, validToken)
		knowRoles(readOnlyRoles)
		// Off the lacking rows, so that the selection's own style is not what is seen.
		driver.m.operations.list.Select(2)

		dim := driver.m.st.dim.Render("x")
		dimStart := dim[:strings.Index(dim, "x")]
		var deleteRow, searchRow string

		// when
		for line := range strings.SplitSeq(driver.m.View().Content, "\n") {
			switch {
			case strings.Contains(line, "deleteFacility"):
				deleteRow = line
			case strings.Contains(line, "searchFacility"):
				searchRow = line
			}
		}

		// then
		Expect(deleteRow).To(HavePrefix(dimStart))
		Expect(searchRow).NotTo(HavePrefix(dimStart))
	})

	Describe("the question before a write", func() {
		It("says what the user appears to lack, and still sends on yes", func() {
			// given
			knowRoles(readOnlyRoles)
			driver.request(opCreateFacility)

			// when / then
			driver.press("s")

			Expect(driver.view()).To(ContainSubstring("Send Create a facility to staging?"))
			Expect(driver.view()).To(ContainSubstring("You appear to lack any of FACILITY_WRITE, FACILITY_ADMIN"))
			driver.wait()
			driver.press("y")
			Expect(driver.last().Args).To(Equal([]string{"facility", "create"}))
		})

		It("says nothing while the roles are unknown", func() {
			// given
			driver.request(opCreateFacility)

			// when
			driver.press("s")

			// then
			Expect(driver.view()).To(ContainSubstring("Send Create a facility to staging?"))
			Expect(driver.view()).NotTo(ContainSubstring("appear to lack"))
		})

		It("says nothing when a role permits it", func() {
			// given
			knowRoles(`{"roles":[{"name":"ADMIN","permissions":["FACILITY_ADMIN"]}]}`)
			driver.request(opCreateFacility)

			// when
			driver.press("s")

			// then
			Expect(driver.view()).NotTo(ContainSubstring("appear to lack"))
		})

		It("is said again when the request is sent again", func() {
			// given
			knowRoles(readOnlyRoles)
			driver.request(opCreateFacility)
			driver.press("s")
			driver.wait()
			driver.press("y")
			driver.finishID(RunID(len(driver.r.started)), Result{ExitCode: exitcode.Forbidden, Project: "staging"})

			// when
			driver.press("r")

			// then
			Expect(driver.view()).To(ContainSubstring("Send Create a facility to staging again?"))
			Expect(driver.view()).To(ContainSubstring("You appear to lack any of FACILITY_WRITE, FACILITY_ADMIN"))
		})

		It("is said under the question a command asks for itself", func() {
			// given
			knowRoles(readOnlyRoles)
			driver.request(opDeleteFacility)
			driver.fill(0, "BER-01")
			driver.press("s")
			id := driver.lookup("facility", "delete", "BER-01")

			// when
			driver.ask(id, "Delete facility BER-01 (Berlin)?", "delete")

			// then
			Expect(driver.view()).To(ContainSubstring("Type delete to confirm."))
			Expect(driver.view()).To(ContainSubstring("You appear to lack FACILITY_WRITE"))
		})
	})

	It("says on the Request screen what a read appears to lack, and sends it without asking", func() {
		// given
		knowRoles(`{"roles":[{"name":"PICKER","permissions":["PICKJOB_READ"]}]}`)

		// when / then
		driver.request(opListFacilities)
		Expect(driver.view()).To(ContainSubstring("You appear to lack FACILITY_READ"))

		driver.press("s")
		Expect(driver.last().Args).To(Equal([]string{"facility", "list"}))
	})
})
