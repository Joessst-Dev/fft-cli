package tui

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// twoComponents is `fft component list` with the emulator not yet installed.
const twoComponents = `[
  {"name":"emulator","kind":"command","status":"available","origin":"first-party",
   "source":"Joessst-Dev/fft-cli","description":"Run a local offline fulfillmenttools API emulator",
   "commands":["fft emulator"]},
  {"name":"shipper","kind":"transport","version":"1.2.0","status":"installed","origin":"community",
   "source":"acme/fft-shipper","targets":["WEBHOOK"]}
]`

var _ = Describe("the Components screen", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{})
		driver.loaded(twoProjects, validToken)
	})

	listRuns := func() int {
		return strings.Count(strings.Join(driver.r.commandLines(), "\n"), "component list")
	}

	It("reads the list only once somebody looks at it", func() {
		// when / then
		Expect(listRuns()).To(BeZero())

		driver.press("8")
		id := driver.lookup("component", "list")
		Expect(driver.r.invocation(id).Background).To(BeTrue(), "a read nobody asked for stays out of the history")
		Expect(driver.view()).To(ContainSubstring("Loading components…"))

		driver.finishID(id, ok(twoComponents))
		Expect(driver.view()).To(ContainSubstring("NAME"))
		Expect(driver.view()).To(ContainSubstring("emulator"))
		Expect(driver.view()).To(ContainSubstring("available"))
		Expect(driver.view()).To(ContainSubstring("shipper"))
		Expect(driver.view()).To(ContainSubstring("installed"))
	})

	It("shows everything the manifest says, without a second run", func() {
		// given
		driver.press("8")
		driver.finish(ok(twoComponents), "component", "list")

		before := len(driver.r.started)

		// when / then
		driver.press("enter")
		Expect(len(driver.r.started)).To(Equal(before), "the list row is the info document")
		Expect(driver.view()).To(ContainSubstring("Run a local offline fulfillmenttools API emulator"))
		Expect(driver.view()).To(ContainSubstring("Commands: fft emulator"))
		Expect(driver.view()).To(ContainSubstring("Not installed."))
		Expect(driver.view()).To(ContainSubstring("$ fft component info emulator"))

		driver.press("esc")
		Expect(driver.view()).To(ContainSubstring("NAME"))
	})

	Describe("installing", func() {
		BeforeEach(func() {
			driver.press("8")
			driver.finish(ok(twoComponents), "component", "list")
		})

		It("opens on the selected component when it is one that is not installed", func() {
			// when
			driver.press("a")

			// then
			Expect(driver.view()).To(ContainSubstring("Install a component"))
			Expect(driver.view()).To(ContainSubstring("emulator"))
			Expect(driver.m.components.equivalent().line).To(Equal("fft component install emulator"))
		})

		It("sends the install without --yes, and lets the command ask its own question", func() {
			// when / then
			driver.press("a", "enter")
			id := driver.lookup("component", "install", "emulator")
			Expect(driver.r.args(id)).NotTo(ContainElement("--yes"))

			driver.ask(id, "Install emulator from Joessst-Dev/fft-cli? It runs as you.", "")
			driver.wait()
			Expect(driver.view()).To(ContainSubstring("It runs as you."))

			driver.press("y")
			Expect(driver.r.answers).To(HaveLen(1))
			Expect(driver.r.answers[0].yes).To(BeTrue())

			driver.finishID(id, ok(""))
			Expect(driver.view()).To(ContainSubstring("Installed emulator."))
			Expect(listRuns()).To(Equal(2), "the list is read again")
		})

		It("says nothing was installed when the command's question is answered no", func() {
			// given
			driver.press("a", "enter")
			id := driver.lookup("component", "install", "emulator")
			driver.ask(id, "Install emulator?", "")
			driver.wait()
			driver.press("n")

			// when
			driver.finishID(id, Result{ExitCode: exitcode.Interrupted})

			// then
			Expect(driver.view()).To(ContainSubstring("Nothing was installed."))
		})

		It("shows why when the install fails, back on the list", func() {
			// given
			driver.press("a", "enter")

			// when
			driver.finish(failed(exitcode.Unavailable, "github.com: connection refused"), "component", "install", "emulator")

			// then
			Expect(driver.view()).NotTo(ContainSubstring("Install a component"))
			Expect(driver.view()).To(ContainSubstring("installing emulator failed: exit 9"))
			Expect(driver.view()).To(ContainSubstring("connection refused"))
		})

		It("spells a directory as --path, and anything else as the argument", func() {
			// when / then
			Expect(installArgs("emulator")).To(Equal([]string{"component", "install", "emulator"}))
			Expect(installArgs("acme/fft-shipper@v1.2.3")).
				To(Equal([]string{"component", "install", "acme/fft-shipper@v1.2.3"}))
			Expect(installArgs("./my-component")).To(Equal([]string{"component", "install", "--path", "./my-component"}))
			Expect(installArgs("/tmp/x")).To(Equal([]string{"component", "install", "--path", "/tmp/x"}))
			Expect(installArgs("~/x")).To(Equal([]string{"component", "install", "--path", "~/x"}))
		})

		It("cancels with esc, sending nothing", func() {
			// given
			before := len(driver.r.started)

			// when
			driver.press("a", "esc")

			// then
			Expect(len(driver.r.started)).To(Equal(before))
			Expect(driver.view()).To(ContainSubstring("NAME"))
		})
	})

	Describe("upgrading and removing", func() {
		BeforeEach(func() {
			driver.press("8")
			driver.finish(ok(twoComponents), "component", "list")
		})

		It("refuses on a component that is not installed, and sends nothing", func() {
			// given
			before := len(driver.r.started)

			// when
			driver.press("u")

			// then
			Expect(len(driver.r.started)).To(Equal(before))
			Expect(driver.view()).To(ContainSubstring("emulator is not installed"))
		})

		It("upgrades the selected component without --yes", func() {
			// when / then
			driver.press("down", "u")
			id := driver.lookup("component", "upgrade", "shipper")
			Expect(driver.r.args(id)).NotTo(ContainElement("--yes"))
			driver.finishID(id, ok(""))
			Expect(driver.view()).To(ContainSubstring("Upgraded shipper."))
		})

		It("removes the selected component, and reads the list again either way", func() {
			// given
			driver.press("down", "d")
			id := driver.lookup("component", "remove", "shipper")

			// when
			driver.finishID(id, failed(exitcode.NotFound, "no such component"))

			// then
			Expect(driver.view()).To(ContainSubstring("removing shipper failed"))
			Expect(listRuns()).To(Equal(2))
		})
	})

	It("says so when the list cannot be read", func() {
		// given
		driver.press("8")

		// when
		driver.finish(failed(exitcode.Usage, "components are disabled: FFT_COMPONENT_DIR is set to the empty string"),
			"component", "list")

		// then
		Expect(driver.view()).To(ContainSubstring("listing the components failed: exit 2"))
		Expect(driver.view()).To(ContainSubstring("components are disabled"))
	})
})
