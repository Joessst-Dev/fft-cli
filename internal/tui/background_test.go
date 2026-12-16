package tui

import (
	"image/color"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// isBackgroundQuery matches the message tea.RequestBackgroundColor produces.
var isBackgroundQuery = BeAssignableToTypeOf(tea.RequestBackgroundColor())

// replyTail is the rest of an OSC 11 reply split after its head, as the terminal
// reader decodes it: one key per character, and ESC \ as alt+\.
var replyTail = []tea.KeyPressMsg{
	{Code: 'e', Text: "e"}, {Code: '/', Text: "/"},
	{Code: '1', Text: "1"}, {Code: 'e', Text: "e"}, {Code: '1', Text: "1"}, {Code: 'e', Text: "e"},
	{Code: '/', Text: "/"},
	{Code: '1', Text: "1"}, {Code: 'e', Text: "e"}, {Code: '1', Text: "1"}, {Code: 'e', Text: "e"},
	{Code: '\\', Mod: tea.ModAlt},
}

var _ = Describe("the terminal's background", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{Color: true})
		driver.loaded(twoProjects, validToken)
	})

	It("is asked for when the UI starts in colour, and not without colour", func() {
		// when / then
		Expect(msgsOf(newHarness(Options{Color: true}).m.Init())).To(ContainElement(isBackgroundQuery))
		Expect(msgsOf(newHarness(Options{}).m.Init())).NotTo(ContainElement(isBackgroundQuery))
	})

	Describe("while the answer is awaited", func() {
		It("takes no keys", func() {
			// when
			driver.press("2")

			// then
			Expect(driver.m.current).To(Equal(tabProjects))
		})

		It("takes keys once the terminal has answered", func() {
			// given
			driver.send(tea.BackgroundColorMsg{Color: color.Black})

			// when
			driver.press("2")

			// then
			Expect(driver.m.current).To(Equal(tabOperations))
		})

		It("takes keys once a terminal that never answers has had its moment", func() {
			// given
			driver.now = driver.now.Add(backgroundWait)

			// when
			driver.press("2")

			// then
			Expect(driver.m.current).To(Equal(tabOperations))
		})

		It("still quits on ctrl+c", func() {
			// when
			cmd := driver.press("ctrl+c")

			// then
			Expect(quits(cmd)).To(BeTrue())
		})

		It("waits for nothing without colour", func() {
			// given
			plain := newHarness(Options{})
			plain.loaded(twoProjects, validToken)

			// when
			plain.press("2")

			// then
			Expect(plain.m.current).To(Equal(tabOperations))
		})
	})

	Describe("an answer split in transit", func() {
		BeforeEach(func() {
			// The head comes after the wait, as it does over a slow link.
			driver.now = driver.now.Add(backgroundWait)
			driver.send(uv.UnknownEvent("\x1b]11;rgb:1e"))
		})

		It("is not read as keys, so no screen changes and no dialog opens", func() {
			// given
			driver.press("1", "e")

			// when / then
			driver.press("d")
			for _, tailKey := range replyTail {
				driver.send(tailKey)
			}
			Expect(driver.m.current).To(Equal(tabProjects))
			Expect(driver.m.projects.dialog).To(BeNil())
			Expect(driver.r.commandLines()).To(HaveLen(2), "a key started a command")

			// The user's keys are the user's again after the terminator.
			driver.press("2")
			Expect(driver.m.current).To(Equal(tabOperations))
		})

		DescribeTable("ends at whichever terminator the terminal sends",
			func(end tea.KeyPressMsg) {
				// given
				driver.send(tea.KeyPressMsg{Code: '1', Text: "1"})
				driver.send(end)

				// when
				driver.press("2")

				// then
				Expect(driver.m.current).To(Equal(tabOperations))
			},
			Entry("ST", tea.KeyPressMsg{Code: '\\', Mod: tea.ModAlt}),
			Entry("BEL", tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl}),
			Entry("the backslash of an ST whose ESC came alone", tea.KeyPressMsg{Code: '\\', Text: "\\"}),
			Entry("8-bit ST", tea.KeyPressMsg{Code: '\\', Mod: tea.ModCtrl | tea.ModAlt}),
		)

		It("gives back a key that cannot be part of it", func() {
			// given
			driver.press("1")

			// when
			quit := quits(driver.press("q"))

			// then
			Expect(quit).To(BeTrue())
		})

		It("stops being dropped after a moment, even without its terminator", func() {
			// given
			driver.press("1")
			driver.now = driver.now.Add(replyWait + 1)

			// when
			driver.press("2")

			// then
			Expect(driver.m.current).To(Equal(tabOperations))
		})

		It("drops no more keys than a reply can have", func() {
			// given
			for range replyMaxKeys {
				driver.press("1")
			}

			// when
			driver.press("2")

			// then
			Expect(driver.m.current).To(Equal(tabOperations))
		})

		It("still quits on ctrl+c", func() {
			// when
			cmd := driver.press("ctrl+c")

			// then
			Expect(quits(cmd)).To(BeTrue())
		})
	})

	It("reads a head split right after ESC ] the same way", func() {
		// given
		driver.now = driver.now.Add(backgroundWait)
		driver.send(tea.KeyPressMsg{Code: ']', Mod: tea.ModAlt})
		driver.press("1", "1", "d")

		// when / then
		driver.send(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
		Expect(driver.m.projects.dialog).To(BeNil())

		driver.press("2")
		Expect(driver.m.current).To(Equal(tabOperations))
	})

	It("takes an unknown event that is no answer, or one after the answer, for nothing", func() {
		// given
		driver.send(tea.BackgroundColorMsg{Color: color.Black})
		driver.send(uv.UnknownEvent("\x1b]11;rgb:1e"))

		// when / then
		driver.press("2")
		Expect(driver.m.current).To(Equal(tabOperations))

		other := newHarness(Options{Color: true})
		other.loaded(twoProjects, validToken)
		other.now = other.now.Add(backgroundWait)
		other.send(uv.UnknownEvent("\x1b[99;99X"))
		other.press("2")
		Expect(other.m.current).To(Equal(tabOperations))
	})
})
