package network_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// group adds a facility group holding the named facilities.
func (w *world) group(tenantID string, labels ...string) *world {
	ids := make([]string, len(labels))
	for i, label := range labels {
		ids[i] = id(label)
	}
	w.s.Groups = append(w.s.Groups, network.Group{ID: id(tenantID), TenantID: tenantID, Members: ids})
	return w
}

// groupedGermany is germany() with GRP-DE holding BER-01 to BER-10, so BER-11 is
// the one store of its country in no group. HUB-01 now reaches the group only,
// which leaves HUB-01 and HUB-02 the hubs and SUP-01 the supplier.
func groupedGermany() *world {
	fixture := germany()
	var labels []string
	for i := 1; i <= 10; i++ {
		labels = append(labels, fmt.Sprintf("BER-%02d", i))
	}
	fixture.group("GRP-DE", labels...)
	fixture.s.Edges[0].Target = network.Target{Type: network.TypeManaged}
	fixture.s.Edges[0].Context = []network.ContextEntry{{Type: network.ContextFacilityGroup, Values: len(fixture.s.ValueSets)}}
	fixture.s.ValueSets = append(fixture.s.ValueSets, []string{id("GRP-DE")})
	return fixture
}

var _ = Describe("facility-ungrouped", func() {
	Context("when one store is in no group and the rest of its country is", func() {
		It("reports that store once, beside its peer-coverage finding", func() {
			// when
			report := groupedGermany().check()

			// then
			Expect(subjects(report, network.RuleFacilityUngrouped)).To(Equal([]string{"BER-11"}))
			Expect(subjects(report, network.RulePeerCoverage)).To(Equal([]string{"BER-11"}))
		})

		It("says which groups its peers are in, and that it is in none", func() {
			// when
			report := groupedGermany().group("GRP-NORTH", "BER-01", "BER-02", "BER-03").check(network.RuleFacilityUngrouped)

			// then
			issue := finding(report, network.RuleFacilityUngrouped, "BER-11")
			Expect(issue.Facilities).To(Equal([]string{"BER-11"}))
			Expect(issue.Detail).To(Equal("it is in no facility group, though 90% of its peers in DE are in one"))
			Expect(issue.Evidence).To(Equal(map[string]any{
				"peerGroup":     "DE",
				"peerShare":     "90%",
				"groups":        []string{},
				"peersInGroups": map[string]int{"GRP-DE": 10, "GRP-NORTH": 3},
			}))
			Expect(issue.Next).To(Equal("Add it to a group its peers are in (see peersInGroups), or confirm it is kept out on purpose: " +
				"membership is the facility group's facilityRefs, changed with `fft api facilityGroupAction`, " +
				"never by updating the facility."))
		})

		It("judges only online stores: an ungrouped hub, supplier or offline store is not reported", func() {
			// given
			fixture := groupedGermany().facility("BER-12", network.TypeManaged, "OFFLINE", "DE")

			// when
			report := fixture.check()

			// then
			// HUB-01, HUB-02 and SUP-01 are in no group either.
			Expect(subjects(report, network.RuleFacilityUngrouped)).To(Equal([]string{"BER-11"}))
		})
	})

	Context("when every store of a peer group is ungrouped", func() {
		It("reports nothing, having nothing to compare with", func() {
			// when
			report := germany().check()

			// then
			Expect(subjects(report, network.RuleFacilityUngrouped)).To(BeEmpty())
		})
	})

	Context("when fewer than peers.share of the peer group are in a group", func() {
		It("reports none of the ungrouped stores", func() {
			// given
			fixture := germany().group("GRP-SOME", "BER-01", "BER-02", "BER-03", "BER-04", "BER-05")

			// when
			report := fixture.check()

			// then
			Expect(subjects(report, network.RuleFacilityUngrouped)).To(BeEmpty())
		})
	})

	Context("when the peer group is smaller than peers.minSize", func() {
		It("compares no store", func() {
			// given
			fixture := groupedGermany()
			config := network.DefaultConfig()
			config.PeerMinSize = 12

			// when
			report := network.New(&fixture.s).Check(config)

			// then
			Expect(subjects(report, network.RuleFacilityUngrouped)).To(BeEmpty())
		})
	})

	Context("with a suppression in fft-network.yaml", func() {
		check := func(suppression string) network.Report {
			GinkgoHelper()
			loaded, err := parse("version: 1\nsuppress:\n  - rule: facility-ungrouped\n" + suppression +
				"    reason: kept out of every group on purpose\n    until: 2027-01-01\n")
			Expect(err).NotTo(HaveOccurred())
			fixture := groupedGermany()
			return network.New(&fixture.s).Check(loaded.Settings(today))
		}

		It("accepts the finding by the facility's tenant id", func() {
			// when
			report := check("    facility: BER-11\n")

			// then
			Expect(subjects(report, network.RuleFacilityUngrouped)).To(BeEmpty())
			Expect(report.Suppressed).To(HaveLen(1))
			Expect(report.Suppressed[0].Rule).To(Equal(network.RuleFacilityUngrouped))
		})

		It("accepts the finding by where", func() {
			// when
			report := check("    where: {address.country: DE}\n")

			// then
			Expect(subjects(report, network.RuleFacilityUngrouped)).To(BeEmpty())
			Expect(report.Suppressed).To(HaveLen(1))
		})
	})
})
