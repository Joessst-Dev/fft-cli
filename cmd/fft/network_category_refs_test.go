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

// Placeholder platform ids of two item categories; their tenant ids are
// dangerous-goods and bulky-goods.
const (
	hazmatID = "0190d6e8-7f1a-4c55-9a2b-3c4d5e6f7a81"
	bulkyID  = "0190d6e8-7f1a-4c55-9a2b-3c4d5e6f7a82"
)

// categorySnapshot is a hub whose only connection to its store is limited to
// hazardous goods, with the tenant's item categories read.
func categorySnapshot(read bool) *network.Snapshot {
	s := &network.Snapshot{
		SchemaVersion: network.SchemaVersion,
		Facilities: []network.Facility{
			{ID: "id-HUB-01", TenantFacilityID: "HUB-01", Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"},
			{ID: "id-BER-01", TenantFacilityID: "BER-01", Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"},
		},
		ValueSets: [][]string{{hazmatID}},
		Edges: []network.Edge{
			{ID: "hazmat", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged, FacilityRef: "id-BER-01"},
				Context: []network.ContextEntry{{Type: network.ContextCategory, Values: 0}}, Transit: &network.Transit{Min: 1, Max: 1}},
		},
	}
	if read {
		s.ItemCategoriesRead = true
		s.ItemCategories = []network.ItemCategory{{ID: hazmatID, TenantID: "dangerous-goods"}, {ID: bulkyID, TenantID: "bulky-goods"}}
	}
	return s
}

var _ = Describe("fft network: a category named by its tenantCategoryId", func() {
	var (
		c        *cli
		dir      string
		snapshot string
	)

	BeforeEach(func() {
		c = newCLI()
		dir = GinkgoT().TempDir()
		snapshot = filepath.Join(dir, "s.json.gz")
		Expect(network.Save(snapshot, categorySnapshot(true))).To(Succeed())
	})

	// write is a config declaring a hazmat and a bulky profile, the categories
	// written as given, and expecting the store to be reached for each.
	write := func(name, hazmat, bulky string) string {
		GinkgoHelper()
		path := filepath.Join(dir, name)
		Expect(os.WriteFile(path, []byte("version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n"+
			"profiles:\n  from: declared\n  declared:\n"+
			"    - {name: Hazmat, categories: ["+hazmat+"]}\n"+
			"    - {name: Bulky, categories: ["+bulky+"]}\n"+
			"expect:\n  - name: reached\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 1}\n"), 0o600)).To(Succeed())
		return path
	}

	It("checks exactly as the platform id does", func() {
		byID := write("by-id.yaml", hazmatID, bulkyID)
		byRef := write("by-ref.yaml", "tenant:dangerous-goods", "{tenantCategoryId: bulky-goods}")

		Expect(c.run("network", "check", "--snapshot", snapshot, "--config", byID, "--rule", "expect")).To(Equal(exitcode.ProblemsFound))
		want := c.out()
		Expect(want).To(ContainSubstring("BER-01"))
		Expect(want).To(ContainSubstring("Bulky"))

		c = newCLI()
		Expect(c.run("network", "check", "--snapshot", snapshot, "--config", byRef, "--rule", "expect")).To(Equal(exitcode.ProblemsFound))
		Expect(c.out()).To(Equal(want))
	})

	It("refuses to check, and exits 3, when a reference matches no item category", func() {
		config := write("typo.yaml", "tenant:dangerous-good", "tenant:bulky-goods")

		Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config)).To(Equal(exitcode.Config))

		Expect(c.out()).To(BeEmpty())
		Expect(c.errOut()).To(ContainSubstring("line 8: profiles.declared[0].categories[0]: " +
			"no item category in the snapshot has the tenantCategoryId dangerous-good"))
	})

	It("refuses to check against a snapshot that has no item categories, and says how to get them", func() {
		Expect(network.Save(snapshot, categorySnapshot(false))).To(Succeed())
		config := write("refs.yaml", "tenant:dangerous-goods", "tenant:bulky-goods")

		Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config)).To(Equal(exitcode.Config))

		Expect(c.errOut()).To(ContainSubstring("take a new one with fft network snapshot"))
	})

	It("is resolved by validate against a snapshot, which lists what does not resolve with its line", func() {
		config := write("typo.yaml", "tenant:dangerous-goods", "tenant:bulky-good")

		Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)).To(Equal(exitcode.Config))

		Expect(c.out()).To(MatchRegexp(`(?m)^9\s+profiles\.declared\[1\]\.categories\[0\]\s+no item category in the snapshot has the tenantCategoryId bulky-good$`))
		Expect(c.out()).NotTo(ContainSubstring("CATEGORY entry"))
	})

	Context("in a report", func() {
		// reportProfile is the report's column for the declared profile named.
		reportProfile := func(config, name string) network.ViewProfile {
			GinkgoHelper()
			Expect(c.run("network", "report", "--snapshot", snapshot, "--config", config, "-o", "json")).To(Equal(exitcode.OK))
			var v network.View
			Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
			for _, p := range v.Profiles {
				if p.Alias == name {
					return p
				}
			}
			Fail("no column " + name)
			return network.ViewProfile{}
		}

		It("spells the category as the config writes it, whichever form the config used", func() {
			p := reportProfile(write("by-id.yaml", hazmatID, bulkyID), "Hazmat")

			Expect(p.Name).To(Equal("category=" + hazmatID))
			Expect(p.Written).To(Equal("category=tenant:dangerous-goods"))
			Expect(p.CategoryRefs).To(Equal([]network.ViewCategory{{ID: hazmatID, Ref: "tenant:dangerous-goods"}}))
		})

		It("offers a reach command that works: reach --category takes the platform id", func() {
			p := reportProfile(write("by-ref.yaml", "tenant:dangerous-goods", "tenant:bulky-goods"), "Hazmat")
			Expect(p.ReachFlags).To(Equal(" --category '" + hazmatID + "'"))

			c = newCLI()
			Expect(c.run("network", "reach", "--snapshot", snapshot, "--to", "BER-01", "--category", hazmatID, "-o", "json")).To(Equal(exitcode.OK))
			Expect(c.out()).To(ContainSubstring(`"result": "applies"`))
		})
	})

	It("is valid without a snapshot, which says it was not resolved", func() {
		config := write("refs.yaml", "tenant:dangerous-goods", "tenant:bulky-good")

		Expect(c.run("network", "config", "validate", "--config", config)).To(Equal(exitcode.OK))

		Expect(c.errOut()).To(ContainSubstring("Nor are the categories it names by tenantCategoryId resolved."))
	})
})
