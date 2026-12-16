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
	snapshot := &network.Snapshot{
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
		snapshot.ItemCategoriesRead = true
		snapshot.ItemCategories = []network.ItemCategory{{ID: hazmatID, TenantID: "dangerous-goods"}, {ID: bulkyID, TenantID: "bulky-goods"}}
	}
	return snapshot
}

var _ = Describe("fft network: a category named by its tenantCategoryId", func() {
	var (
		harness  *cli
		dir      string
		snapshot string
	)

	BeforeEach(func() {
		harness = newCLI()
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
		// given
		byID := write("by-id.yaml", hazmatID, bulkyID)
		byRef := write("by-ref.yaml", "tenant:dangerous-goods", "{tenantCategoryId: bulky-goods}")

		// when / then
		Expect(harness.run("network", "check", "--snapshot", snapshot, "--config", byID, "--rule", "expect")).To(Equal(exitcode.ProblemsFound))
		want := harness.out()
		Expect(want).To(ContainSubstring("BER-01"))
		Expect(want).To(ContainSubstring("Bulky"))

		harness = newCLI()
		Expect(harness.run("network", "check", "--snapshot", snapshot, "--config", byRef, "--rule", "expect")).To(Equal(exitcode.ProblemsFound))
		Expect(harness.out()).To(Equal(want))
	})

	It("refuses to check, and exits 3, when a reference matches no item category", func() {
		// given
		config := write("typo.yaml", "tenant:dangerous-good", "tenant:bulky-goods")

		// when
		exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config)

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("line 8: profiles.declared[0].categories[0]: " +
			"no item category in the snapshot has the tenantCategoryId dangerous-good"))
	})

	It("refuses to check against a snapshot that has no item categories, and says how to get them", func() {
		// given
		Expect(network.Save(snapshot, categorySnapshot(false))).To(Succeed())
		config := write("refs.yaml", "tenant:dangerous-goods", "tenant:bulky-goods")

		// when
		exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config)

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.errOut()).To(ContainSubstring("take a new one with fft network snapshot"))
	})

	It("is resolved by validate against a snapshot, which lists what does not resolve with its line", func() {
		// given
		config := write("typo.yaml", "tenant:dangerous-goods", "tenant:bulky-good")

		// when
		exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(MatchRegexp(`(?m)^9\s+profiles\.declared\[1\]\.categories\[0\]\s+no item category in the snapshot has the tenantCategoryId bulky-good$`))
		Expect(harness.out()).NotTo(ContainSubstring("CATEGORY entry"))
	})

	Context("in a report", func() {
		// reportProfile is the report's column for the declared profile named.
		reportProfile := func(config, name string) network.ViewProfile {
			GinkgoHelper()
			Expect(harness.run("network", "report", "--snapshot", snapshot, "--config", config, "-o", "json")).To(Equal(exitcode.OK))
			var reported network.View
			Expect(json.Unmarshal([]byte(harness.out()), &reported)).To(Succeed())
			for _, profile := range reported.Profiles {
				if profile.Alias == name {
					return profile
				}
			}
			Fail("no column " + name)
			return network.ViewProfile{}
		}

		It("spells the category as the config writes it, whichever form the config used", func() {
			// when
			profile := reportProfile(write("by-id.yaml", hazmatID, bulkyID), "Hazmat")

			// then
			Expect(profile.Name).To(Equal("category=" + hazmatID))
			Expect(profile.Written).To(Equal("category=tenant:dangerous-goods"))
			Expect(profile.CategoryRefs).To(Equal([]network.ViewCategory{{ID: hazmatID, Ref: "tenant:dangerous-goods"}}))
		})

		It("offers a reach command that works: reach --category takes the platform id", func() {
			// when / then
			profile := reportProfile(write("by-ref.yaml", "tenant:dangerous-goods", "tenant:bulky-goods"), "Hazmat")
			Expect(profile.ReachFlags).To(Equal(" --category '" + hazmatID + "'"))

			harness = newCLI()
			Expect(harness.run("network", "reach", "--snapshot", snapshot, "--to", "BER-01", "--category", hazmatID, "-o", "json")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"result": "applies"`))
		})
	})

	It("is valid without a snapshot, which says it was not resolved", func() {
		// given
		config := write("refs.yaml", "tenant:dangerous-goods", "tenant:bulky-good")

		// when
		exit := harness.run("network", "config", "validate", "--config", config)

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("Nor are the categories it names by tenantCategoryId resolved."))
	})
})
