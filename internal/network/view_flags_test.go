package network_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// twoSources is the shape of issue #403: forty Swiss stores an expectation
// wants reached by both HUB-01 and the supplier DC-CH, where HUB-01 leaves out
// CH-36 to CH-40. Only the expectation reports those five: 35 of 40 is below
// the peer share, so no peer-coverage finding names them, and DC-CH reaches
// them, so no-source does not either.
//
// HUB-02 serves the German and Austrian stores only. DE-20 is reached by no hub,
// which both peer-coverage and an expectation report; AT-10 by no hub either,
// which only peer-coverage reports. SUP-01 reaches those two, so that no-source
// stays out of it.
func twoSources() (*world, network.Config) {
	fixture := newWorld().hub("HUB-01").hub("HUB-02").supplier("DC-CH").supplier("SUP-01").
		stores("CH", "CH", 40).stores("DE", "DE", 20).stores("AT", "AT", 10)
	var swiss []string
	for i := 1; i <= 40; i++ {
		swiss = append(swiss, fmt.Sprintf("CH-%02d", i))
	}
	nonSwiss := []string{"DE-20", "AT-10"}
	for i := 1; i <= 20; i++ {
		nonSwiss = append(nonSwiss, fmt.Sprintf("DE-%02d", i))
	}
	for i := 1; i <= 10; i++ {
		nonSwiss = append(nonSwiss, fmt.Sprintf("AT-%02d", i))
	}
	fixture.edge("h1", "HUB-01", except(network.TypeManaged, "CH-36", "CH-37", "CH-38", "CH-39", "CH-40", "DE-20", "AT-10")).
		edge("h2", "HUB-02", except(network.TypeManaged, append(swiss, "DE-20", "AT-10")...)).
		edge("dc", "DC-CH", except(network.TypeManaged, nonSwiss...)).
		edge("s1", "SUP-01", to(id("DE-20"))).
		edge("s2", "SUP-01", to(id("AT-10")))

	config := network.DefaultConfig()
	config.Expect = []network.Expectation{
		{Name: "two-sources-ch",
			For:           network.ExpectFor{Role: string(network.KindStore), Where: map[string]string{"address.country": "CH"}},
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"HUB-01", "DC-CH"}, AtLeast: 2}},
		{Name: "hub-de",
			For:           network.ExpectFor{Role: string(network.KindStore), Where: map[string]string{"address.country": "DE"}},
			ReachableFrom: &network.ExpectFrom{Role: string(network.KindHub), AtLeast: 1}},
	}
	return fixture, config
}

func flagView() network.View {
	GinkgoHelper()
	fixture, config := twoSources()
	view := network.New(&fixture.s).View(config, network.ViewOptions{})
	Expect(view.Decided.Hubs).To(Equal([]string{"HUB-01", "HUB-02"}))
	Expect(view.Peers).To(Equal([]network.ViewPeer{{Key: "CH", Size: 40}, {Key: "DE", Size: 20}, {Key: "AT", Size: 10}}))
	Expect(view.Findings).To(Equal(map[string]int{network.RuleExpect: 6, network.RulePeerCoverage: 2}))
	return view
}

var _ = Describe("a heatmap cell's flag", func() {
	const swissRow, germanRow, austrianRow = 0, 1, 2

	It("counts the missing stores only an expectation reports", func() {
		// when
		cell := matrixOf(flagView(), network.KindHub).Cells[swissRow][0]

		// then
		Expect(cell.Have).To(Equal(35))
		Expect(cell.Flagged).To(Equal(5))
		Expect(cell.FlaggedBy).To(Equal(map[string]int{network.RuleExpect: 5}))
	})

	It("counts them in the matrix of a hub the expectation names", func() {
		// when
		cell := sourceMatrix(flagView(), "hub:HUB-01").Cells[swissRow][0]

		// then
		Expect(cell.Missing).To(Equal([]string{"CH-36", "CH-37", "CH-38", "CH-39", "CH-40"}))
		Expect(cell.Flagged).To(Equal(5))
		Expect(cell.FlaggedBy).To(Equal(map[string]int{network.RuleExpect: 5}))
	})

	It("does not count them in the matrix of a hub the expectation does not name", func() {
		// when
		cell := sourceMatrix(flagView(), "hub:HUB-02").Cells[swissRow][0]

		// then
		Expect(cell.Have).To(BeZero(), "HUB-02 reaches no Swiss store")
		Expect(cell.Flagged).To(BeZero())
		Expect(cell.FlaggedBy).To(BeEmpty())
	})

	It("keeps counting a store that only peer-coverage reports", func() {
		// when
		cell := matrixOf(flagView(), network.KindHub).Cells[austrianRow][0]

		// then
		Expect(cell.Missing).To(Equal([]string{"AT-10"}))
		Expect(cell.Flagged).To(Equal(1))
		Expect(cell.FlaggedBy).To(Equal(map[string]int{network.RulePeerCoverage: 1}))
	})

	It("counts a store two rules report once, and names both rules", func() {
		// when
		cell := matrixOf(flagView(), network.KindHub).Cells[germanRow][0]

		// then
		Expect(cell.Missing).To(Equal([]string{"DE-20"}))
		Expect(cell.Flagged).To(Equal(1))
		Expect(cell.FlaggedBy).To(Equal(map[string]int{network.RuleExpect: 1, network.RulePeerCoverage: 1}))
	})

	It("counts the stores an expectation's offline set cannot reach in that set's matrix", func() {
		// given
		fixture := newWorld().hub("HUB-01").hub("HUB-02").
			facility("DC-OFF", network.TypeSupplier, "OFFLINE", "DE").stores("PAR", "FR", 12).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
			edge("h2", "HUB-02", network.Target{Type: network.TypeManaged})
		config := network.DefaultConfig()
		config.Expect = []network.Expectation{{Name: "dc-off",
			For:           network.ExpectFor{Role: string(network.KindStore)},
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"DC-OFF"}, AtLeast: 1}}}

		// when
		view := network.New(&fixture.s).View(config, network.ViewOptions{})

		// then
		cell := sourceMatrix(view, "expect:dc-off").Cells[0][0]
		Expect(cell.Have).To(BeZero())
		Expect(cell.Flagged).To(Equal(12))
		Expect(cell.FlaggedBy).To(Equal(map[string]int{network.RuleExpect: 12}))
		Expect(matrixOf(view, network.KindHub).Cells[0][0].Flagged).To(BeZero(), "the hubs reach every store")
	})

	It("counts each expectation's stores in the one matrix their offline sets share", func() {
		// given
		// Both sets are all-offline, so both have the empty set key and merge
		// into one matrix, "expect:dc-off-fr"; the second is matched by alias only.
		fixture := newWorld().hub("HUB-01").
			facility("DC-OFF-1", network.TypeSupplier, "OFFLINE", "DE").
			facility("DC-OFF-2", network.TypeSupplier, "OFFLINE", "DE").
			stores("PAR", "FR", 12).stores("BER", "DE", 8).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged})
		config := network.DefaultConfig()
		config.Expect = []network.Expectation{
			{Name: "dc-off-fr",
				For:           network.ExpectFor{Role: string(network.KindStore), Where: map[string]string{"address.country": "FR"}},
				ReachableFrom: &network.ExpectFrom{Facilities: []string{"DC-OFF-1"}, AtLeast: 1}},
			{Name: "dc-off-de",
				For:           network.ExpectFor{Role: string(network.KindStore), Where: map[string]string{"address.country": "DE"}},
				ReachableFrom: &network.ExpectFrom{Facilities: []string{"DC-OFF-2"}, AtLeast: 1}},
		}

		// when
		view := network.New(&fixture.s).View(config, network.ViewOptions{})

		// then
		matrix := sourceMatrix(view, "expect:dc-off-fr")
		Expect(matrix.Label).To(Equal("dc-off-fr, dc-off-de"))
		Expect(viewFlagsSpecFlaggedByPeer(view, matrix)).To(Equal(map[string]int{"FR": 12, "DE": 8}),
			"the second expectation's stores are flagged in the shared matrix too")
	})

	It("counts the stores an all-offline custom role cannot reach in that role's matrix", func() {
		// given
		fixture := newWorld().hub("HUB-01").hub("HUB-02").stores("PAR", "FR", 12).
			facility("WEB-OFF", network.TypeManaged, "OFFLINE", "DE").attrs("WEB-OFF", `{"kind":"online"}`).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
			edge("h2", "HUB-02", network.Target{Type: network.TypeManaged})
		loaded, err := parse(`version: 1
roles:
  webshop: {type: MANAGED_FACILITY, where: {customAttributes.kind: online}}
expect:
  - name: webshop-reaches
    for: {role: store}
    reachableFrom: {role: webshop, atLeast: 1}
`)
		Expect(err).NotTo(HaveOccurred())

		// when
		view := network.New(&fixture.s).View(loaded.Settings(today), network.ViewOptions{})

		// then
		cell := sourceMatrix(view, "role:webshop").Cells[0][0]
		Expect(cell.Have).To(BeZero())
		Expect(cell.Flagged).To(Equal(12))
		Expect(cell.FlaggedBy).To(Equal(map[string]int{network.RuleExpect: 12}))
		Expect(matrixOf(view, network.KindHub).Cells[0][0].Flagged).To(BeZero(), "the hubs reach every store")
	})

	It("counts a store no source reaches in every matrix that misses it", func() {
		// given
		fixture := newWorld().hub("HUB-01").hub("HUB-02").stores("PAR", "FR", 12).
			edge("h1", "HUB-01", except(network.TypeManaged, "PAR-12")).
			edge("h2", "HUB-02", except(network.TypeManaged, "PAR-12"))

		// when
		view := fixture.view()

		// then
		for _, source := range []string{"kind:hub", "kind:any", "hub:HUB-01", "hub:HUB-02"} {
			cell := sourceMatrix(view, source).Cells[0][0]
			Expect(cell.Missing).To(Equal([]string{"PAR-12"}), source)
			Expect(cell.FlaggedBy).To(HaveKeyWithValue(network.RuleNoSource, 1), source)
			Expect(cell.Flagged).To(Equal(1), source)
		}
	})

	It("keeps apart columns whose flags differ only in the rules that flag them", func() {
		// given
		// PAR-12 is missed by both hubs for either kind of order, and
		// peer-coverage reports it for both; an expectation scoped to bulky
		// orders reports it for those only. Each column flags one store, by
		// different rules: folding them would lose the split. HUB-02 turns bulky
		// orders away, which HUB-01 still serves, so the hubs reach the same
		// stores in both columns.
		fixture := newWorld().hub("HUB-01").hub("HUB-02").supplier("SUP-01").stores("PAR", "FR", 12).
			edge("h1", "HUB-01", except(network.TypeManaged, "PAR-12")).
			edge("h2", "HUB-02", except(network.TypeManaged, "PAR-12"), not(network.ContextTag, "bulky")).
			edge("s1", "SUP-01", to(id("PAR-12")))
		fixture.s.OrderProfiles = []network.OrderProfile{
			{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
			{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 2},
		}
		config := network.DefaultConfig()
		config.Expect = []network.Expectation{{Name: "hub-bulky",
			For:           network.ExpectFor{Role: string(network.KindStore)},
			ReachableFrom: &network.ExpectFrom{Role: string(network.KindHub), AtLeast: 1},
			Profiles:      []network.ProfileMatcher{{Tags: map[string]network.OneOrMany{"orderType": {"bulky"}}}}}}

		// when
		view := network.New(&fixture.s).View(config, network.ViewOptions{})

		// then
		hubs := matrixOf(view, network.KindHub)
		Expect(view.Profiles[1].Name).To(Equal("orderType=bulky"))
		Expect(hubs.Cells[0][0].FlaggedBy).To(Equal(map[string]int{network.RulePeerCoverage: 1}))
		Expect(hubs.Cells[0][1].FlaggedBy).To(Equal(map[string]int{network.RuleExpect: 1, network.RulePeerCoverage: 1}))
		Expect(hubs.Cells[0][0].Flagged).To(Equal(hubs.Cells[0][1].Flagged))
		Expect(hubs.Folds).To(Equal([][]int{{0}, {1}}))
	})
})

// viewFlagsSpecFlaggedByPeer is the flag of a matrix's first column, by peer
// group.
func viewFlagsSpecFlaggedByPeer(view network.View, matrix network.CoverageMatrix) map[string]int {
	counts := map[string]int{}
	for groupIndex, peer := range view.Peers {
		counts[peer.Key] = matrix.Cells[groupIndex][0].Flagged
	}
	return counts
}
