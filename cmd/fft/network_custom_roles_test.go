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
	s := gappySnapshot()
	for i := range s.Facilities {
		switch s.Facilities[i].TenantFacilityID {
		case "BER-10", "BER-11":
			s.Facilities[i].CustomAttributes = json.RawMessage(`{"kind":"online"}`)
		}
	}
	return s
}

var _ = Describe("fft network with roles of the user's own", func() {
	var (
		c        *cli
		dir      string
		snapshot string
		config   string
	)

	BeforeEach(func() {
		c = newCLI()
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
			write(webshops + reachable)

			Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect", "-o", "json")).
				To(Equal(exitcode.ProblemsFound))

			var findings []map[string]any
			Expect(json.Unmarshal([]byte(c.out()), &findings)).To(Succeed())
			Expect(findings).To(HaveLen(1))
			Expect(findings[0]).To(HaveKeyWithValue("rule", "expect"))
			Expect(findings[0]).To(HaveKeyWithValue("subject", "BER-11"))
			Expect(findings[0]).To(HaveKeyWithValue("detail", "webshops-reachable: 0 hubs reach it, and at least 1 should"))
		})

		It("lists each custom role and its count on stderr after the built-in ones, and nothing of it on stdout", func() {
			write(webshops + "  outlet: {where: {customAttributes.kind: outlet}}\n  depot: {type: SUPPLIER}\n")

			c.run("network", "check", "--snapshot", snapshot, "--config", config)

			Expect(c.errOut()).To(MatchRegexp(`Stores: \d+\. Suppliers: \d+\.\nCustom role depot: 1\.\nCustom role outlet: 0\.\nCustom role webshop: 2\.\n`))
			Expect(c.out()).NotTo(ContainSubstring("Custom role"))
		})

		It("says nothing about custom roles when the file defines none", func() {
			write("version: 1\n")

			c.run("network", "check", "--snapshot", snapshot, "--config", config)

			Expect(c.errOut()).NotTo(ContainSubstring("Custom role"))
		})

		It("warns, with the snapshot, about a custom role that selects no facility", func() {
			write(webshops + "  outlet: {where: {customAttributes.kind: outlet}}\n")

			c.run("network", "check", "--snapshot", snapshot, "--config", config)

			Expect(c.errOut()).To(ContainSubstring("roles.outlet: selects no facility in the snapshot"))
		})

		It("finds the same gaps with a custom role defined as without", func() {
			write("version: 1\n")
			c.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "no-source", "--rule", "peer-coverage", "-o", "json")
			plain := c.out()
			Expect(plain).To(ContainSubstring("BER-11"), "there is a gap to compare")

			c2 := newCLI()
			write(webshops + reachable)
			c2.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "no-source", "--rule", "peer-coverage", "-o", "json")

			Expect(c2.out()).To(Equal(plain))
		})
	})

	Describe("reach", func() {
		It("lists the custom roles on stderr, and keeps stdout to the connections", func() {
			write(webshops)

			Expect(c.run("network", "reach", "--to", "BER-01", "--snapshot", snapshot, "--config", config)).To(Equal(exitcode.OK))

			Expect(c.errOut()).To(ContainSubstring("Custom role webshop: 2."))
			Expect(c.out()).NotTo(ContainSubstring("Custom role"))
			Expect(strings.Fields(strings.SplitN(c.out(), "\n", 2)[0])).To(HaveExactElements("CONNECTION", "SOURCE", "KIND", "RESULT", "TRANSIT", "REASON"))
		})
	})

	Describe("config validate", func() {
		It("refuses an expectation naming a role nobody defined, and lists the roles it could name", func() {
			write(webshops + "expect:\n  - name: x\n    for: {role: outlet}\n    reachableFrom: {role: hub, atLeast: 1}\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)).To(Equal(exitcode.Config))

			Expect(c.out()).To(ContainSubstring(`must be one of hub, store, supplier, webshop, not "outlet"`))
		})

		It("refuses a custom role named like a built-in", func() {
			write("version: 1\nroles:\n  Store: {type: MANAGED_FACILITY}\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)).To(Equal(exitcode.Config))

			Expect(c.out()).To(ContainSubstring(`role names are lower case, and "Store" would not name the built-in "store"`))
		})

		It("refuses a mistyped built-in instead of reading it as a role of its own", func() {
			write("version: 1\nroles:\n  stroe: {type: MANAGED_FACILITY}\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)).To(Equal(exitcode.Config))

			Expect(c.out()).To(ContainSubstring(`one typo away from the built-in role "store"`))
		})

		It("lists a role that matches no facility in the snapshot, with its line", func() {
			write(webshops + "  outlet: {where: {customAttributes.kind: outlet}}\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot, "-o", "json")).
				To(Equal(exitcode.Config))

			var got []map[string]any
			Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
			Expect(got).To(ConsistOf(And(
				HaveKeyWithValue("path", "roles.outlet"),
				HaveKeyWithValue("line", BeNumerically("==", 4)),
				HaveKeyWithValue("message", "selects no facility in the snapshot"))))
		})

		It("accepts a file whose custom roles all select a facility", func() {
			write(webshops + reachable)

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)).To(Equal(exitcode.OK))
		})
	})
})
