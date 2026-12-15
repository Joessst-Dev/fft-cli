package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"image/color"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// hintRows is the hint block at the bottom of the view: its last rows, as many as
// the hint takes.
func (h *harness) hintRows() []string {
	GinkgoHelper()
	lines := strings.Split(h.view(), "\n")
	lineCount := len(strings.Split(ansi.Strip(h.m.hintLine()), "\n"))
	Expect(len(lines)).To(BeNumerically(">=", lineCount))
	return lines[len(lines)-lineCount:]
}

// shortHelp is each key the hint offers right now, as the hint spells it.
func (h *harness) shortHelp() []string {
	offered := h.m.bindings()
	var items []string
	for _, binding := range slices.Concat(offered.local, offered.global) {
		if help := binding.Help(); help.Key != "" {
			items = append(items, help.Key+" "+help.Desc)
		}
	}
	return items
}

var _ = Describe("the key hint", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{})
		driver.loaded(twoProjects, validToken)
	})

	DescribeTable("shows every key that works, whole, and always the way to the legend",
		func(width, height int, open func(driver *harness)) {
			// given
			open(driver)
			driver.send(tea.WindowSizeMsg{Width: width, Height: height})

			// when
			rows := driver.hintRows()

			// then
			Expect(rows[len(rows)-1]).To(HaveSuffix("? all keys"))
			for _, item := range driver.shortHelp() {
				Expect(rows).To(ContainElement(ContainSubstring(item)), "the hint lost or split %q", item)
			}
			for _, row := range rows {
				Expect(row).NotTo(ContainSubstring("…"))
				Expect(ansi.StringWidth(row)).To(BeNumerically("<=", width))
			}
			Expect(strings.Count(driver.m.View().Content, "\n") + 1).To(BeNumerically("<=", height))
		},
		Entry("on Projects at 120 columns", 120, 30, func(*harness) {}),
		Entry("on Projects at 80 columns", 80, 30, func(*harness) {}),
		Entry("on Request at 120 columns", 120, 30, func(driver *harness) { driver.request(opReplaceFacility) }),
		Entry("on Request at 80 columns", 80, 30, func(driver *harness) { driver.request(opReplaceFacility) }),
		Entry("on Request at 40 columns", 40, 30, func(driver *harness) { driver.request(opReplaceFacility) }),
		Entry("with the panel open at 80 columns", 80, 30, func(driver *harness) { driver.press("i") }),
		Entry("on Request at 20x12, where the hint leaves no row for the tabs", 20, 12, func(driver *harness) { driver.request(opReplaceFacility) }),
		Entry("on Projects at 20x12", 20, 12, func(*harness) {}),
		Entry("on Request at 30x8", 30, 8, func(driver *harness) { driver.request(opReplaceFacility) }),
	)

	DescribeTable("keeps the way to the legend on a terminal too short for the whole hint",
		func(width, height int, open func(driver *harness)) {
			// given
			open(driver)
			driver.send(tea.WindowSizeMsg{Width: width, Height: height})

			// when
			lines := strings.Split(driver.view(), "\n")

			// then
			Expect(len(lines)).To(BeNumerically("<=", height))
			Expect(lines[len(lines)-1]).To(HaveSuffix("? all keys"))
			for _, line := range strings.Split(driver.m.View().Content, "\n") {
				Expect(ansi.StringWidth(line)).To(BeNumerically("<=", width))
			}
		},
		Entry("on Request at 20x6", 20, 6, func(driver *harness) { driver.request(opReplaceFacility) }),
		Entry("on Request at 20x3", 20, 3, func(driver *harness) { driver.request(opReplaceFacility) }),
		Entry("on Projects at 20x10", 20, 10, func(*harness) {}),
		Entry("on Projects at 12x4", 12, 4, func(*harness) {}),
		Entry("on Projects with one row", 80, 1, func(*harness) {}),
	)

	It("puts the screen's keys and the global ones on rows of their own", func() {
		// when
		driver.send(tea.WindowSizeMsg{Width: 120, Height: 30})

		// then
		Expect(driver.hintRows()).To(Equal([]string{
			strings.Repeat("─", 120),
			"↑/↓ select • enter use • r read-only on/off • d remove • R refresh token • a add • ctrl+r reload • e emulator",
			"1-9/tab screens • ctrl+p project • i running • y copy • q quit • ? all keys",
		}))
	})

	It("gives the body the rows the hint does not take", func() {
		// when / then
		driver.request(opReplaceFacility)
		for _, width := range []int{120, 60, 30} {
			driver.send(tea.WindowSizeMsg{Width: width, Height: 30})
			rows := len(driver.hintRows())
			Expect(driver.m.bodyHeight(driver.m.hintLine())).To(Equal(30 - 3 - rows))
			Expect(strings.Count(driver.m.View().Content, "\n") + 1).To(Equal(30))
		}
	})

	It("sets itself apart with a rule, which a short terminal gives to the body instead", func() {
		// when / then
		driver.send(tea.WindowSizeMsg{Width: 60, Height: 30})
		rule := strings.Repeat("─", 60)
		Expect(driver.hintRows()[0]).To(Equal(rule))
		Expect(driver.view()).To(ContainSubstring(" fft · staging · token 42m left"))

		driver.send(tea.WindowSizeMsg{Width: 60, Height: 12})
		rows := driver.hintRows()
		Expect(driver.view()).NotTo(ContainSubstring(rule))
		Expect(driver.m.bodyHeight(driver.m.hintLine())).To(Equal(12 - 3 - len(rows)))
		Expect(rows[0]).To(HavePrefix("↑/↓ select"))
		Expect(rows[len(rows)-1]).To(HaveSuffix("? all keys"))
	})

	It("draws its keys for the terminal's background once the terminal says what it is", func() {
		// given
		coloured := newHarness(Options{Color: true})
		coloured.loaded(twoProjects, validToken)
		dark := coloured.m.hintLine()

		// when / then
		coloured.send(tea.BackgroundColorMsg{Color: color.White})
		light := coloured.m.hintLine()
		Expect(light).NotTo(Equal(dark))
		Expect(ansi.Strip(light)).To(Equal(ansi.Strip(dark)))

		coloured.send(tea.BackgroundColorMsg{Color: color.Black})
		Expect(coloured.m.hintLine()).To(Equal(dark))

		// Without colour there is nothing to pick.
		before := driver.m.hintLine()
		driver.send(tea.BackgroundColorMsg{Color: color.White})
		Expect(driver.m.hintLine()).To(Equal(before))
		Expect(before).To(Equal(ansi.Strip(before)))
	})

	It("does not offer the legend while a field has the keyboard, where ? is typed", func() {
		// when
		driver.press("2", "/", "?")

		// then
		Expect(driver.m.legendOpen).To(BeFalse())
		Expect(driver.view()).To(ContainSubstring("Search: ?"))
		Expect(driver.view()).NotTo(ContainSubstring("all keys"))
	})

	It("draws the keys plainly without colour, and within the terminal with it", func() {
		// when / then
		Expect(driver.m.View().Content).To(Equal(driver.view()), "no escape sequences without colour")
		Expect(driver.view()).To(ContainSubstring("1-9/tab screens • ctrl+p project"))

		coloured := newHarness(Options{Color: true})
		coloured.loaded(twoProjects, validToken)
		coloured.request(opReplaceFacility)
		coloured.send(tea.WindowSizeMsg{Width: 80, Height: 20})

		content := coloured.m.View().Content
		Expect(content).NotTo(Equal(coloured.view()))
		lines := strings.Split(content, "\n")
		Expect(lines).To(HaveLen(20))
		for _, line := range lines {
			Expect(ansi.StringWidth(line)).To(BeNumerically("<=", 80))
		}
		Expect(coloured.view()).To(ContainSubstring("? all keys"))
	})
})

var _ = Describe("the key legend", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{})
		driver.loaded(twoProjects, validToken)
		driver.send(tea.WindowSizeMsg{Width: 120, Height: 60})
	})

	It("replaces the screen with every key of it, its modes, and the global keys", func() {
		// given
		driver.request(opReplaceFacility)

		// when
		driver.press("?")
		view := driver.view()

		// then
		Expect(view).NotTo(ContainSubstring("Replace a facility"), "the form is still drawn")
		Expect(view).To(ContainSubstring("Keys · Request"))
		Expect(view).To(MatchRegexp(`(?m)^  ↑/↓\s+select a field$`))
		Expect(view).To(MatchRegexp(`(?m)^  s, ctrl\+s\s+send the request$`))
		Expect(view).To(MatchRegexp(`(?m)^  esc\s+back to Operations$`))
		Expect(view).To(ContainSubstring(" While typing in a field\n" +
			"  enter done · tab/shift+tab next/previous field · esc undo · ctrl+s send"))
		Expect(view).To(MatchRegexp(`(?m)^ Everywhere\n  1-9, tab\s+switch screen\s+shift\+tab\s+previous screen$`))
		Expect(view).To(MatchRegexp(`(?m)^  y\s+copy the fft command\s+q, ctrl\+c\s+quit$`))
		Expect(view).To(MatchRegexp(`(?m)^  \?\s+open or close this legend$`))
		Expect(view).To(ContainSubstring("n/esc no · enter no on a yes/no question; confirms a typed name or value"))
		Expect(view).To(ContainSubstring("↑/↓, j/k, pgup/pgdn scroll"))
		Expect(view).To(ContainSubstring("In the running commands panel (i)"))
		Expect(view).To(ContainSubstring("In a question"))
	})

	It("lists the body keys even for an operation without a body, and says they do nothing", func() {
		// given
		driver.request(opListFacilities)

		// when
		driver.press("?")

		// then
		Expect(driver.view()).To(MatchRegexp(`(?m)^  e\s+edit the body`))
		Expect(driver.view()).To(ContainSubstring("This operation takes no body, so e and t do nothing here."))
	})

	DescribeTable("names the screen it is about",
		func(tab, title string, keyLine string) {
			// when
			driver.press(tab, "?")

			// then
			Expect(driver.view()).To(ContainSubstring("Keys · " + title))
			Expect(driver.view()).To(MatchRegexp(keyLine))
		},
		Entry(nil, "1", "Projects", `(?m)^  enter, u\s+use it`),
		Entry(nil, "2", "Operations", `(?m)^  D\s+describe it`),
		Entry(nil, "3", "Request", `(?m)^  x\s+clear the field`),
		Entry(nil, "4", "Response", `(?m)^  r\s+send the same request again`),
		Entry(nil, "5", "Templates", `(?m)^  S\s+render it and send the body`),
		Entry(nil, "6", "History", `(?m)^  t\s+switch between recent and most used`),
		Entry(nil, "7", "Roles", `(?m)^  r\s+read your roles again`),
	)

	DescribeTable("closes with ? or esc, and leaves the screen as it was",
		func(closeKey string) {
			// given
			driver.request(opListFacilities)

			// when / then
			driver.press("?")
			Expect(driver.m.legendOpen).To(BeTrue())

			driver.press(closeKey)
			Expect(driver.m.legendOpen).To(BeFalse())
			Expect(driver.m.current).To(Equal(tabRequest))
			Expect(driver.view()).To(ContainSubstring("Search facilities"))
		},
		Entry("?", "?"),
		Entry("esc", "esc"),
	)

	It("lets no other key act on the screen underneath", func() {
		// given
		driver.request(opListFacilities)
		started := len(driver.r.started)
		driver.press("?")

		// when / then
		driver.press("s", "ctrl+s", "enter", "x", "e", "t", "2", "tab", "i", "y", "ctrl+p")
		Expect(driver.r.started).To(HaveLen(started), "a key sent the request")
		Expect(driver.m.legendOpen).To(BeTrue())
		Expect(driver.m.current).To(Equal(tabRequest))
		Expect(driver.m.showPanel).To(BeFalse())
		Expect(driver.m.request.editing).To(BeFalse())

		driver.press("esc")
		Expect(driver.view()).NotTo(ContainSubstring("Nothing to copy"))
	})

	It("types nothing pasted into a question waiting behind it", func() {
		// given
		driver.press("enter", "?")
		id := driver.lookup("project", "use", "staging")
		driver.ask(id, "Purge the listing?", "purge")

		// Long enough that the question would take it, were it in front.
		driver.wait()
		driver.send(tea.PasteMsg{Content: "purge"})
		driver.press("esc")

		// when / then
		driver.wait()
		Expect(driver.view()).To(ContainSubstring("Purge the listing?"))
		Expect(driver.view()).NotTo(ContainSubstring("> purge"))

		driver.press("enter")
		Expect(driver.r.answers).To(BeEmpty(), "the pasted verb answered the question")
	})

	It("offers only its own keys, and no command to copy", func() {
		// when
		driver.press("?")

		// then
		Expect(driver.hintRows()).To(Equal([]string{strings.Repeat("─", 120), "q quit • ?/esc close"}))
		Expect(driver.view()).NotTo(ContainSubstring("$ fft"))
	})

	It("offers to scroll only when it does not fit, as its title does", func() {
		// when / then
		driver.press("?")
		Expect(driver.view()).NotTo(ContainSubstring("↑/↓ scroll"))

		seen := map[bool]bool{}
		for height := 44; height >= 10; height-- {
			driver.send(tea.WindowSizeMsg{Width: 120, Height: height})
			scrolls := strings.Contains(driver.view(), "↓ more")
			seen[scrolls] = true
			keys := slices.DeleteFunc(driver.hintRows(), func(row string) bool { return strings.HasPrefix(row, "─") })
			want := []string{"q quit • ?/esc close"}
			if scrolls {
				want = []string{"↑/↓ scroll", "q quit • ?/esc close"}
			}
			Expect(keys).To(Equal(want), "at %d rows", height)
			Expect(strings.Contains(driver.view(), "↑/↓ scroll · ? or esc closes")).To(Equal(scrolls), "at %d rows", height)
		}
		Expect(seen).To(HaveKey(true))
		Expect(seen).To(HaveKey(false))
	})

	It("draws its keys in the hint's colour, which follows the terminal's background", func() {
		// given
		coloured := newHarness(Options{Color: true})
		darkKey := newHintStyles(true, true).key.Render("?")

		// when
		// The background is answered first, as a terminal answers it at start-up;
		// the rest only puts the legend on the screen.
		coloured.send(tea.BackgroundColorMsg{Color: color.White})
		coloured.loaded(twoProjects, validToken)
		coloured.send(tea.WindowSizeMsg{Width: 120, Height: 60})
		coloured.press("?")

		// then
		light := coloured.m.st.hint.key.Render("?")
		Expect(light).NotTo(Equal(darkKey))
		Expect(coloured.m.View().Content).To(MatchRegexp(`(?m)^  ` + regexp.QuoteMeta(light) + ` +open or close this legend$`))
	})

	It("leaves out the add form when the projects come from the environment", func() {
		// given
		headless := newHarness(Options{Headless: true})
		headless.send(tea.WindowSizeMsg{Width: 120, Height: 60})

		// when / then
		headless.press("?")
		Expect(headless.view()).To(ContainSubstring("Running from the environment"))
		Expect(headless.view()).NotTo(ContainSubstring("In the add form"))

		driver.press("?")
		Expect(driver.view()).To(ContainSubstring("In the add form"))
	})

	It("quits at once when nothing is running", func() {
		// given
		driver.press("?")

		// when
		quit := quits(driver.press("q"))

		// then
		Expect(quit).To(BeTrue())
	})

	It("asks before quitting while a command runs, and is still open after a no", func() {
		// when / then
		driver.press("enter", "?")
		Expect(quits(driver.press("q"))).To(BeFalse())
		Expect(driver.view()).To(ContainSubstring("still running. Quit and cancel them?"))

		driver.press("n")
		Expect(driver.view()).To(ContainSubstring("Keys · Projects"))
	})

	It("opens from the command panel, and gives the panel back when it closes", func() {
		// when / then
		driver.press("i", "?")
		Expect(driver.view()).To(ContainSubstring("Keys · Projects"))
		Expect(driver.view()).NotTo(ContainSubstring("Commands —"))

		driver.press("esc")
		Expect(driver.m.showPanel).To(BeTrue())
		Expect(driver.view()).To(ContainSubstring("Commands —"))
	})

	It("keeps a command's question waiting until it is closed", func() {
		// given
		driver.press("enter", "?")

		// when / then
		driver.ask(driver.lookup("project", "use", "staging"), "Delete it?", "")

		Expect(driver.view()).To(ContainSubstring("Keys · Projects"))
		driver.press("esc")
		Expect(driver.view()).To(ContainSubstring("Delete it?"))
	})

	Describe("on a short terminal", func() {
		BeforeEach(func() {
			driver.request(opReplaceFacility)
			driver.send(tea.WindowSizeMsg{Width: 120, Height: 16})
			driver.press("?")
		})

		It("scrolls, and says there is more", func() {
			// when / then
			Expect(driver.view()).To(ContainSubstring("↑/↓ scroll · ? or esc closes"))
			Expect(driver.view()).To(ContainSubstring("↓ more"))
			Expect(driver.view()).NotTo(ContainSubstring("In this legend"))

			for range 50 {
				driver.press("down")
			}
			Expect(driver.view()).To(ContainSubstring("In this legend"))
			Expect(driver.view()).NotTo(ContainSubstring("↓ more"))
			Expect(driver.view()).NotTo(ContainSubstring("select a field"))

			driver.send(keyPress("up"))
			driver.send(tea.KeyPressMsg{Code: tea.KeyPgUp})
			driver.send(tea.KeyPressMsg{Code: tea.KeyPgUp})
			driver.send(tea.KeyPressMsg{Code: tea.KeyPgUp})
			Expect(driver.view()).To(ContainSubstring("select a field"))
			Expect(driver.m.legendScroll).To(BeZero())
		})

		It("scrolls no further than its last line", func() {
			// given
			for range 50 {
				driver.press("down")
			}
			bottom := driver.m.legendScroll

			// when / then
			driver.press("down")
			Expect(driver.m.legendScroll).To(Equal(bottom))
			driver.press("up")
			Expect(driver.m.legendScroll).To(Equal(bottom - 1))
		})
	})

	It("does not scroll while the terminal's height is unknown, since all of it is drawn", func() {
		// given
		driver.request(opReplaceFacility)
		driver.send(tea.WindowSizeMsg{Width: 120})
		driver.press("?")

		// when
		for range 100 {
			driver.press("down")
		}

		// then
		Expect(driver.m.legendScroll).To(BeZero())
		Expect(driver.view()).To(ContainSubstring("select a field"))
	})

	DescribeTable("never draws past the terminal's last row",
		func(width, height int) {
			// given
			driver.request(opReplaceFacility)
			driver.press("?")
			driver.send(tea.WindowSizeMsg{Width: width, Height: height})

			// when
			lines := strings.Split(driver.m.View().Content, "\n")

			// then
			Expect(len(lines)).To(BeNumerically("<=", height))
			for _, line := range lines {
				Expect(ansi.StringWidth(line)).To(BeNumerically("<=", width))
			}
			Expect(driver.view()).To(ContainSubstring("Keys"), "the legend's title is cut")
		},
		Entry("one row", 80, 1),
		Entry("three rows", 80, 3),
		Entry("too few for the chrome and a legend", 80, 8),
		Entry("just enough", 80, 9),
		Entry("narrow", 20, 24),
		Entry("roomy", 200, 80),
	)

	It("takes the whole of a terminal too short for it beside the chrome, and says how to close", func() {
		// given
		driver.request(opReplaceFacility)
		driver.press("?")

		// when
		driver.send(tea.WindowSizeMsg{Width: 80, Height: 6})
		view := driver.view()

		// then
		Expect(view).To(HavePrefix(" Keys · Request"))
		Expect(view).To(ContainSubstring("? or esc closes"))
		Expect(strings.Count(view, "\n") + 1).To(Equal(6))
	})

	Describe("the keys it names for a component the screen hands keys to", func() {
		It("scroll the response", func() {
			// given
			id := driver.sent(opGetPickJob, "pj-1")
			driver.finishID(id, ok("["+strings.Repeat(`"line",`, 200)+`"end"]`))
			driver.send(tea.WindowSizeMsg{Width: 80, Height: 30})

			// when / then
			driver.view()
			offset := func() int { return driver.m.response.vp.YOffset() }

			steps := []struct {
				key  tea.KeyPressMsg
				down bool
			}{
				{tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, true},
				{tea.KeyPressMsg{Code: 'f', Text: "f"}, true},
				{tea.KeyPressMsg{Code: 'b', Text: "b"}, false},
				{tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}, true},
				{tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}, false},
				{tea.KeyPressMsg{Code: 'd', Text: "d"}, true},
				{tea.KeyPressMsg{Code: 'u', Text: "u"}, false},
			}
			for _, step := range steps {
				before := offset()
				driver.send(step.key)
				if step.down {
					Expect(offset()).To(BeNumerically(">", before), "%s did not scroll down", step.key)
				} else {
					Expect(offset()).To(BeNumerically("<", before), "%s did not scroll up", step.key)
				}
			}
		})

		It("page the operations", func() {
			// given
			driver.press("2")

			// when / then
			driver.send(tea.WindowSizeMsg{Width: 80, Height: 12})
			Expect(driver.m.operations.list.Paginator.TotalPages).To(BeNumerically(">", 3))
			page := func() int { return driver.m.operations.list.Paginator.Page }

			for _, name := range []string{"l", "f", "d"} {
				before := page()
				driver.press(name)
				Expect(page()).To(Equal(before+1), "%s did not turn the page", name)
			}
			for _, name := range []string{"h", "b", "u"} {
				before := page()
				driver.press(name)
				Expect(page()).To(Equal(before-1), "%s did not turn the page back", name)
			}
		})
	})

	Describe("as the screens declare it", func() {
		// legendOf is the legend section that lists an owner's bindings: the screen
		// its keys belong to, or the shared section for keys that work on every
		// screen. An owner is a keys struct type, or a package-level binding's name.
		legendOf := map[string]func(model *app) []legendSection{
			"globalKeys":    func(model *app) []legendSection { return []legendSection{model.keys.legend()} },
			"legendKeys":    func(model *app) []legendSection { return []legendSection{model.legendKeys.legend()} },
			"runsKeys":      func(model *app) []legendSection { return []legendSection{model.panel.legend()} },
			"yesKey":        func(*app) []legendSection { return []legendSection{questionLegend()} },
			"noKey":         func(*app) []legendSection { return []legendSection{questionLegend()} },
			"submitKey":     func(*app) []legendSection { return []legendSection{questionLegend()} },
			"cancelKey":     func(*app) []legendSection { return []legendSection{questionLegend()} },
			"projectKeys":   func(model *app) []legendSection { return model.projects.legend() },
			"formKeys":      func(model *app) []legendSection { return model.projects.legend() },
			"operationKeys": func(model *app) []legendSection { return model.operations.legend() },
			"requestKeys":   func(model *app) []legendSection { return model.request.legend() },
			"responseKeys":  func(model *app) []legendSection { return model.response.legend() },
			"templateKeys":  func(model *app) []legendSection { return model.templates.legend() },
			"historyKeys":   func(model *app) []legendSection { return model.history.legend() },
			"roleKeys":      func(model *app) []legendSection { return model.roles.legend() },
			"componentKeys": func(model *app) []legendSection { return model.components.legend() },
			"installPromptKeys": func(model *app) []legendSection {
				return model.components.legend()
			},
			"emulatorKeys": func(model *app) []legendSection { return model.projects.legend() },
			"networkKeys":  func(model *app) []legendSection { return model.network.legend() },
		}

		It("lists every key a screen gives help text for, in that screen's own legend", func() {
			// when
			declared := helpBindings()

			// then
			Expect(declared).NotTo(BeEmpty())
			for owner, bindings := range declared {
				sections, known := legendOf[owner]
				Expect(known).To(BeTrue(), "%s declares keys with help, but no legend is known to list them: add it to legendOf", owner)

				expectListed(owner, bindings, sections(driver.m))
			}
		})

		It("spells and explains every entry", func() {
			// when / then
			for tab := range screenNames {
				driver.m.current = tab
				expectExplained(driver.m.legendSections(), screenNames[tab])
			}
		})
	})
})

// expectListed checks that the legend sections list each of an owner's bindings,
// each told apart from the others.
func expectListed(owner string, bindings []declaredBinding, sections []legendSection) {
	GinkgoHelper()
	listed := legendBindings(sections)
	for _, binding := range bindings {
		// Keys and help together tell the fields of one owner apart, so that
		// esc to go back is not taken as listed because esc to undo is.
		Expect(slices.ContainsFunc(bindings, func(other declaredBinding) bool { return other.field != binding.field && other.same(binding) })).
			To(BeFalse(), "%s.%s has the keys and help of another field, so the legend cannot tell them apart", owner, binding.field)
		Expect(slices.ContainsFunc(listed, binding.same)).
			To(BeTrue(), "the legend does not list %s.%s (%s)", owner, binding.field, strings.Join(binding.keys, ", "))
	}
}

// legendBindings is every binding the legend sections list.
func legendBindings(sections []legendSection) []declaredBinding {
	var listed []declaredBinding
	for _, section := range sections {
		for _, entry := range section.entries {
			listed = append(listed, declaredBinding{keys: entry.of.Keys(), help: entry.of.Help()})
		}
	}
	return listed
}

// expectExplained checks that every entry of a screen's legend has keys and says
// what they do.
func expectExplained(sections []legendSection, screen string) {
	GinkgoHelper()
	for _, section := range sections {
		for _, entry := range section.entries {
			expectEntryExplained(entry, screen)
		}
	}
}

func expectEntryExplained(entry legendEntry, screen string) {
	GinkgoHelper()
	Expect(entry.label()).NotTo(BeEmpty(), "an entry on %s has no keys", screen)
	Expect(entry.desc).NotTo(BeEmpty(), "%s on %s says nothing", entry.label(), screen)
	if len(entry.of.Keys()) == 0 {
		Expect(entry.keys).NotTo(BeEmpty())
	}
}

// declaredBinding is a key.Binding the package's source builds with help text.
type declaredBinding struct {
	field string
	keys  []string
	help  key.Help
}

func (b declaredBinding) same(other declaredBinding) bool {
	return slices.Equal(b.keys, other.keys) && b.help == other.help
}

// helpBindings reads the package's source for the bindings built with
// key.WithHelp, and returns them by owner: the fields of a keys struct literal by
// the struct's type, and a package-level binding (yesKey and the other question
// keys in dialog.go) by its own name. The source is read rather than the values
// because the fields are unexported, and a binding added to a struct is exactly
// what a hand-kept list would miss. A binding built anywhere else, such as inside
// a function body, is not scanned.
func helpBindings() map[string][]declaredBinding {
	GinkgoHelper()
	files, err := filepath.Glob("*.go")
	Expect(err).NotTo(HaveOccurred())

	found := map[string][]declaredBinding{}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		Expect(err).NotTo(HaveOccurred())
		addVarBindings(found, file)
		addLiteralBindings(found, file)
	}
	return found
}

// addVarBindings adds the package-level bindings of file, by their own names.
func addVarBindings(found map[string][]declaredBinding, file *ast.File) {
	GinkgoHelper()
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			addSpecBindings(found, spec.(*ast.ValueSpec))
		}
	}
}

func addSpecBindings(found map[string][]declaredBinding, valueSpec *ast.ValueSpec) {
	GinkgoHelper()
	for i, value := range valueSpec.Values {
		if binding, withHelp := readBinding(value); withHelp {
			binding.field = valueSpec.Names[i].Name
			found[binding.field] = append(found[binding.field], binding)
		}
	}
}

// addLiteralBindings adds the bindings of every keys struct literal in file, by
// the struct's type.
func addLiteralBindings(found map[string][]declaredBinding, file *ast.File) {
	GinkgoHelper()
	ast.Inspect(file, func(node ast.Node) bool {
		lit, ok := node.(*ast.CompositeLit)
		if !ok {
			return true
		}
		typ, ok := lit.Type.(*ast.Ident)
		if !ok || !strings.HasSuffix(typ.Name, "Keys") {
			return true
		}
		for _, elt := range lit.Elts {
			pair, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			if binding, withHelp := readBinding(pair.Value); withHelp {
				binding.field = pair.Key.(*ast.Ident).Name
				found[typ.Name] = append(found[typ.Name], binding)
			}
		}
		return true
	})
}

// readBinding reads a key.NewBinding call: the keys and help it is built with,
// and whether it has help at all.
func readBinding(expr ast.Expr) (binding declaredBinding, withHelp bool) {
	call, ok := expr.(*ast.CallExpr)
	if !ok || !isCallTo(call, "NewBinding") {
		return binding, false
	}
	for _, arg := range call.Args {
		opt, ok := arg.(*ast.CallExpr)
		if !ok {
			continue
		}
		switch {
		case isCallTo(opt, "WithHelp"):
			withHelp = true
			Expect(opt.Args).To(HaveLen(2))
			binding.help = key.Help{Key: stringLit(opt.Args[0]), Desc: stringLit(opt.Args[1])}
		case isCallTo(opt, "WithKeys"):
			binding.keys = append(binding.keys, stringLits(opt.Args)...)
		}
	}
	return binding, withHelp
}

func stringLits(exprs []ast.Expr) []string {
	GinkgoHelper()
	var texts []string
	for _, expr := range exprs {
		texts = append(texts, stringLit(expr))
	}
	return texts
}

func stringLit(expr ast.Expr) string {
	GinkgoHelper()
	lit, ok := expr.(*ast.BasicLit)
	Expect(ok).To(BeTrue(), "a key or its help built from something other than a literal")
	text, err := strconv.Unquote(lit.Value)
	Expect(err).NotTo(HaveOccurred())
	return text
}

func isCallTo(call *ast.CallExpr, name string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "key"
}
