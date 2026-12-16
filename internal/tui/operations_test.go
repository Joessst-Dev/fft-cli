package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// row is the line of the view that lists the operation with id, "" if none does.
func (h *harness) row(id string) string {
	for line := range strings.SplitSeq(h.view(), "\n") {
		if strings.Contains(line, " "+id+" ") {
			return line
		}
	}
	return ""
}

var _ = Describe("the Operations screen", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{})
		driver.loaded(twoProjects, validToken)
		driver.press("2")
	})

	It("sizes its list to the terminal before anything is drawn", func() {
		// when
		driver.send(tea.WindowSizeMsg{Width: 100, Height: 30})

		// then
		Expect(driver.m.operations.list.Width()).To(Equal(100))
		Expect(driver.m.operations.list.Height()).To(Equal(driver.m.bodyHeight(driver.m.hintLine()) - 2))
		Expect(driver.m.operations.list.Height()).To(BeNumerically(">", 0))
	})

	It("lists every operation, naming each group on its first row", func() {
		// when
		view := driver.view()

		// then
		Expect(view).To(ContainSubstring("5 operations"))

		Expect(driver.row("deleteFacility")).To(ContainSubstring("Facilities (Core)"))
		Expect(driver.row("replaceFacility")).NotTo(ContainSubstring("Facilities (Core)"))
		Expect(driver.row("addPickJob")).To(ContainSubstring("Picking (Operations)"))
		Expect(driver.row("getPickJob")).NotTo(ContainSubstring("Picking"))
	})

	It("shows what each operation does and the command that sends it", func() {
		// when / then
		Expect(driver.row("searchFacility")).To(MatchRegexp(`Search facilities\s+fft facility list`))
		Expect(driver.row("addPickJob")).To(ContainSubstring("fft picking add-pick-job"))
	})

	It("marks the writes, and nothing else", func() {
		// when / then
		Expect(driver.row("deleteFacility")).To(MatchRegexp(`\)\s+W\s+deleteFacility`))
		Expect(driver.row("searchFacility")).NotTo(ContainSubstring(" W "))
		Expect(driver.view()).NotTo(ContainSubstring(lockBadge))
	})

	DescribeTable("locks the writes that would be refused",
		func(opts Options) {
			// given
			driver = newHarness(opts)
			driver.loaded(twoProjects, validToken)

			// when
			driver.press("2")

			// then
			Expect(driver.row("deleteFacility")).To(ContainSubstring("W" + lockBadge))
			Expect(driver.row("searchFacility")).NotTo(ContainSubstring(lockBadge))
			Expect(driver.view()).To(ContainSubstring("a write marked " + lockBadge + " would be refused"))
		},
		Entry("on a project configured read-only", Options{Project: "prod"}),
		Entry("in a session started read-only", Options{ReadOnly: true}),
	)

	It("shows the command for the selected operation, with the project the UI chose", func() {
		// given
		driver = newHarness(Options{Project: "staging"})
		driver.loaded(twoProjects, validToken)

		// when / then
		driver.press("2")

		Expect(driver.view()).To(ContainSubstring("$ fft facility delete --project staging"))
		driver.press("down")
		Expect(driver.view()).To(ContainSubstring("$ fft facility update --project staging"))
	})

	Describe("searching", func() {
		It("finds an operation by what it does", func() {
			// when
			driver.search("pick job")

			// then
			Expect(driver.row("addPickJob")).NotTo(BeEmpty())
			Expect(driver.row("getPickJob")).NotTo(BeEmpty())
			Expect(driver.row("deleteFacility")).To(BeEmpty())
		})

		It("finds an operation by its id, and by the command that sends it", func() {
			// when / then
			driver.search("replaceFac")
			Expect(driver.row("replaceFacility")).NotTo(BeEmpty())
			Expect(driver.row("deleteFacility")).To(BeEmpty())

			driver.press("esc")
			driver.search("facility list")
			Expect(driver.row("searchFacility")).To(HavePrefix("> "))
		})

		It("finds an operation by another hand-written command that sends it, but not by fft api", func() {
			// when
			filter := newOpItem(opListFacilities).FilterValue()

			// then
			Expect(filter).To(ContainSubstring("fft facility search"))
			Expect(filter).NotTo(ContainSubstring("fft api"))
		})

		It("takes every key as text while the search is open", func() {
			// when
			driver.search("q2y")

			// then
			Expect(driver.view()).To(ContainSubstring("[2 Operations]"))
			Expect(driver.view()).To(ContainSubstring("Search: q2y"))
			Expect(driver.m.confirmQuit).To(BeFalse())
		})

		It("offers only its own keys while it has the keyboard", func() {
			// when
			driver.search("pick")

			// then
			Expect(driver.view()).To(ContainSubstring("enter done"))
			Expect(driver.view()).NotTo(ContainSubstring("1-8/tab screens"))
			Expect(driver.view()).NotTo(ContainSubstring("$ fft"))
		})

		It("keeps the result once applied, and clears it with esc", func() {
			// given
			driver.search("pick job")

			// when / then
			driver.press("enter")

			Expect(driver.m.owner()).To(Equal(ownerScreen))
			Expect(driver.row("deleteFacility")).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("esc clear search"))

			driver.press("esc")
			Expect(driver.row("deleteFacility")).NotTo(BeEmpty())
		})
	})

	Describe("describing an operation", func() {
		BeforeEach(func() {
			driver.press("down", "down", "down")
			Expect(driver.row("addPickJob")).To(HavePrefix("> "))
			driver.press("D")
		})

		It("shows the whole of it in place of the list", func() {
			// when
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("Create a pick job"))
			Expect(view).To(ContainSubstring("POST /api/pickjobs"))
			Expect(view).To(ContainSubstring("operation  addPickJob"))
			Expect(view).To(ContainSubstring("fft picking add-pick-job (generated"))
			Expect(view).To(ContainSubstring("write — sending it asks first"))
			Expect(view).To(ContainSubstring("permission none documented"))
			Expect(view).To(ContainSubstring("body       required"))
			Expect(view).To(ContainSubstring("Creates a pick job for the given line items."))
			Expect(view).NotTo(ContainSubstring("5 operations"))
		})

		It("lists a command's arguments and flags, with what they take", func() {
			// when / then
			driver.press("esc", "up", "up", "up", "D")
			view := driver.view()
			Expect(view).To(ContainSubstring("Delete a facility"))
			Expect(view).To(ContainSubstring("permission any of FACILITY_WRITE"))
			Expect(view).To(ContainSubstring("<id> (required)"))

			driver.press("esc", "down", "D")
			view = driver.view()
			Expect(view).To(ContainSubstring("Replace a facility"))
			Expect(view).To(ContainSubstring("--kind text"))
			Expect(view).To(ContainSubstring("--if-version integer"))
		})

		It("names the other hand-written commands that send it, and not fft api", func() {
			// when
			driver.press("esc", "up", "D")
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("command    fft facility list (hand-written)"))
			Expect(view).To(ContainSubstring("also       fft facility search (hand-written)"))
			Expect(view).NotTo(ContainSubstring("fft api searchFacility"))
		})

		It("goes back to the list with esc", func() {
			// when
			driver.press("esc")

			// then
			Expect(driver.view()).To(ContainSubstring("5 operations"))
		})

		It("opens the request with enter", func() {
			// when
			driver.press("enter")

			// then
			Expect(driver.view()).To(ContainSubstring("[3 Request]"))
			Expect(driver.view()).To(ContainSubstring("Create a pick job"))
		})
	})

	It("opens the selected operation's request with enter", func() {
		// when
		driver.press("down", "down", "enter")

		// then
		Expect(driver.view()).To(ContainSubstring("[3 Request]"))
		Expect(driver.view()).To(ContainSubstring("Search facilities"))
		Expect(driver.view()).To(ContainSubstring("$ fft facility list"))
	})

	Describe("the hints a later release fills in", func() {
		It("shows how often an operation was used", func() {
			// given
			driver.m.operations.hint = func(operation Operation) opHint {
				if operation.ID == "getPickJob" {
					return opHint{uses: 7}
				}
				return opHint{}
			}

			// when
			usedRow := driver.row("getPickJob")
			unusedRow := driver.row("addPickJob")

			// then
			Expect(usedRow).To(ContainSubstring("★7"))
			Expect(unusedRow).NotTo(ContainSubstring("★"))
		})

		It("keeps an operation the user appears to lack a permission for selectable", func() {
			// given
			driver.m.operations.hint = func(operation Operation) opHint {
				return opHint{lacking: []string{"FACILITY_WRITE"}}
			}

			// when
			driver.press("enter")

			// then
			Expect(driver.view()).To(ContainSubstring("[3 Request]"))
		})
	})
})
