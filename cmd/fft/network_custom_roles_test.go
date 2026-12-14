package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// webshopSnapshot is gappySnapshot with two of its facilities marked as
// webshops by a custom attribute. HUB-01 reaches every online store but
// BER-11, so BER-11 is the one webshop no hub reaches.
func webshopSnapshot() *network.Snapshot {
	snapshot := gappySnapshot()
	for i := range snapshot.Facilities {
		switch snapshot.Facilities[i].TenantFacilityID {
		case "BER-10", "BER-11":
			snapshot.Facilities[i].CustomAttributes = json.RawMessage(`{"kind":"online"}`)
		}
	}
	return snapshot
}

var _ = Describe("fft network with roles of the user's own", func() {
	var (
		harness  *cli
		dir      string
		snapshot string
		config   string
	)

	BeforeEach(func() {
		harness = newCLI()
		dir = GinkgoT().TempDir()
		snapshot = filepath.Join(dir, "s.json.gz")
		config = filepath.Join(dir, network.DefaultConfigFile)
		Expect(network.Save(snapshot, webshopSnapshot())).To(Succeed())
	})

	write := func(text string) {
		GinkgoHelper()
		Expect(os.WriteFile(config, []byte(text), 0o600)).To(Succeed())
	}

	const webshops = "version: 1\nroles:\n  webshop: {type: MANAGED_FACILITY, where: {customAttributes.kind: online}}\n"
	const reachable = "expect:\n  - name: webshops-reachable\n    for: {role: webshop}\n    reachableFrom: {role: hub, atLeast: 1}\n"

	Describe("check", func() {
		It("reports the webshop no hub reaches, as an expect finding", func() {
			// given
			write(webshops + reachable)

			// when
			exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.ProblemsFound))
			var findings []map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &findings)).To(Succeed())
			Expect(findings).To(HaveLen(1))
			Expect(findings[0]).To(HaveKeyWithValue("rule", "expect"))
			Expect(findings[0]).To(HaveKeyWithValue("subject", "BER-11"))
			Expect(findings[0]).To(HaveKeyWithValue("detail", "webshops-reachable: 0 hubs reach it, and at least 1 should"))
		})

		It("lists each custom role and its count on stderr after the built-in ones, and nothing of it on stdout", func() {
			// given
			write(webshops + "  outlet: {where: {customAttributes.kind: outlet}}\n  depot: {type: SUPPLIER}\n")

			// when
			harness.run("network", "check", "--snapshot", snapshot, "--config", config)

			// then
			Expect(harness.errOut()).To(MatchRegexp(`Stores: \d+\. Suppliers: \d+\.\nCustom role depot: 1\.\nCustom role outlet: 0\.\nCustom role webshop: 2\.\n`))
			Expect(harness.out()).NotTo(ContainSubstring("Custom role"))
		})

		It("says nothing about custom roles when the file defines none", func() {
			// given
			write("version: 1\n")

			// when
			harness.run("network", "check", "--snapshot", snapshot, "--config", config)

			// then
			Expect(harness.errOut()).NotTo(ContainSubstring("Custom role"))
		})

		It("warns, with the snapshot, about a custom role that selects no facility", func() {
			// given
			write(webshops + "  outlet: {where: {customAttributes.kind: outlet}}\n")

			// when
			harness.run("network", "check", "--snapshot", snapshot, "--config", config)

			// then
			Expect(harness.errOut()).To(ContainSubstring("roles.outlet: selects no facility in the snapshot"))
		})

		It("finds the same gaps with a custom role defined as without", func() {
			// given
			write("version: 1\n")
			harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "no-source", "--rule", "peer-coverage", "-o", "json")
			plain := harness.out()
			Expect(plain).To(ContainSubstring("BER-11"), "there is a gap to compare")

			configured := newCLI()
			write(webshops + reachable)

			// when
			configured.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "no-source", "--rule", "peer-coverage", "-o", "json")

			// then
			Expect(configured.out()).To(Equal(plain))
		})
	})

	Describe("reach", func() {
		It("lists the custom roles on stderr, and keeps stdout to the connections", func() {
			// given
			write(webshops)

			// when
			exit := harness.run("network", "reach", "--to", "BER-01", "--snapshot", snapshot, "--config", config)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("Custom role webshop: 2."))
			Expect(harness.out()).NotTo(ContainSubstring("Custom role"))
			Expect(strings.Fields(strings.SplitN(harness.out(), "\n", 2)[0])).To(HaveExactElements("CONNECTION", "SOURCE", "KIND", "RESULT", "TRANSIT", "REASON"))
		})
	})

	Describe("config validate", func() {
		It("refuses an expectation naming a role nobody defined, and lists the roles it could name", func() {
			// given
			write(webshops + "expect:\n  - name: x\n    for: {role: outlet}\n    reachableFrom: {role: hub, atLeast: 1}\n")

			// when
			exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.out()).To(ContainSubstring(`must be one of hub, store, supplier, webshop, not "outlet"`))
		})

		It("refuses a custom role named like a built-in", func() {
			// given
			write("version: 1\nroles:\n  Store: {type: MANAGED_FACILITY}\n")

			// when
			exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.out()).To(ContainSubstring(`role names are lower case, and "Store" would not name the built-in "store"`))
		})

		It("refuses a mistyped built-in instead of reading it as a role of its own", func() {
			// given
			write("version: 1\nroles:\n  stroe: {type: MANAGED_FACILITY}\n")

			// when
			exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.out()).To(ContainSubstring(`one typo away from the built-in role "store"`))
		})

		It("lists a role that matches no facility in the snapshot, with its line", func() {
			// given
			write(webshops + "  outlet: {where: {customAttributes.kind: outlet}}\n")

			// when
			exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.Config))
			var got []map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &got)).To(Succeed())
			Expect(got).To(ConsistOf(And(
				HaveKeyWithValue("path", "roles.outlet"),
				HaveKeyWithValue("line", BeNumerically("==", 4)),
				HaveKeyWithValue("message", "selects no facility in the snapshot"))))
		})

		It("accepts a file whose custom roles all select a facility", func() {
			// given
			write(webshops + reachable)

			// when
			exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)

			// then
			Expect(exit).To(Equal(exitcode.OK))
		})
	})
})
