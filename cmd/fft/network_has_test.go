package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// crossdockSnapshot is a hub and three stores, two of which take part in a
// crossdock: BER-01 lists XD-01 among its suppliers, BER-02 lists another.
func crossdockSnapshot() *network.Snapshot {
	s := &network.Snapshot{SchemaVersion: network.SchemaVersion}
	add := func(label, attrs string) {
		f := network.Facility{ID: "id-" + label, TenantFacilityID: label, Type: network.TypeManaged,
			Status: network.StatusOnline, Country: "DE"}
		if attrs != "" {
			f.CustomAttributes = []byte(attrs)
		}
		s.Facilities = append(s.Facilities, f)
	}
	add("HUB-01", "")
	add("BER-01", `{"crossdockEnabled":true,"suppliers":[{"tenantFacilityId":"XD-01"}]}`)
	add("BER-02", `{"crossdockEnabled":true,"suppliers":[{"tenantFacilityId":"SUP-01"}]}`)
	add("BER-03", `{"crossdockEnabled":false}`)
	s.Edges = []network.Edge{{ID: "h1", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged}}}
	return s
}

const crossdockConfig = `version: 1
roles:
  hub: {facilities: [HUB-01]}
expect:
  - name: crossdock-supplier-listed
    for: {role: store, where: {customAttributes.crossdockEnabled: true}}
    has:
      customAttributes.suppliers[].tenantFacilityId: {contains: XD-01}
`

var _ = Describe("fft network check with an expectation on facility data", func() {
	var (
		c        *cli
		snapshot string
		config   string
	)

	BeforeEach(func() {
		c = newCLI()
		dir := GinkgoT().TempDir()
		snapshot = filepath.Join(dir, "s.json.gz")
		config = filepath.Join(dir, network.DefaultConfigFile)
		Expect(network.Save(snapshot, crossdockSnapshot())).To(Succeed())
	})

	write := func(text string) {
		GinkgoHelper()
		Expect(os.WriteFile(config, []byte(text), 0o600)).To(Succeed())
	}

	It("exits 11 with the store whose field lacks the value, its field and value in the JSON evidence", func() {
		write(crossdockConfig)

		Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect", "-o", "json")).
			To(Equal(exitcode.ProblemsFound))

		var got []map[string]any
		Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
		Expect(got).To(HaveLen(1))
		Expect(got[0]).To(HaveKeyWithValue("subject", "BER-02"))
		Expect(got[0]).To(HaveKeyWithValue("detail",
			"crossdock-supplier-listed: customAttributes.suppliers[].tenantFacilityId is [SUP-01], and should contain XD-01"))
		Expect(got[0]["evidence"]).To(HaveKeyWithValue("has", ConsistOf(map[string]any{
			"field": "customAttributes.suppliers[].tenantFacilityId", "predicate": "contains",
			"want": "XD-01", "value": []any{"SUP-01"},
		})))
	})

	Describe("config validate", func() {
		It("refuses an unknown predicate, naming its line, and exits 3", func() {
			write("version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    has:\n      customAttributes.k: {includes: XD-01}\n")

			Expect(c.run("network", "config", "validate", "--config", config, "-o", "json")).To(Equal(exitcode.Config))

			var got []map[string]any
			Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0]).To(HaveKeyWithValue("line", BeNumerically("==", 6)))
			Expect(got[0]["message"]).To(Equal(`unknown predicate "includes": want equals, contains, in, exists or notExists`))
		})

		It("reports a has field no facility carries, given a snapshot", func() {
			write("version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    has:\n      customAttributes.supplier[].tenantFacilityId: {contains: XD-01}\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot, "-o", "json")).
				To(Equal(exitcode.Config))

			var got []map[string]any
			Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0]).To(HaveKeyWithValue("path", "expect[0].has.customAttributes.supplier[].tenantFacilityId"))
			Expect(got[0]).To(HaveKeyWithValue("line", BeNumerically("==", 6)))
			Expect(got[0]["message"]).To(ContainSubstring("no facility in the snapshot carries customAttributes.supplier[].tenantFacilityId"))
		})

		It("accepts a has field some facility carries", func() {
			write(crossdockConfig)

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)).To(Equal(exitcode.OK))
		})
	})
})
