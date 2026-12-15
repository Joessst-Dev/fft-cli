package network_test

import (
	"encoding/json"
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// unreached is two hubs over eleven Berlin and ten Vienna stores, both of which
// leave BER-11 out, each in its own way: HUB-01 names every other store and has
// no connection that could lead to BER-11 at all, and HUB-02's one wildcard
// connection carries a FACILITY NOT entry that lists it.
func unreached() *world {
	fixture := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 11).stores("VIE", "AT", 10)
	for _, store := range fixture.s.Facilities[2:] {
		if store.TenantFacilityID != "BER-11" {
			fixture.edge("h1-"+store.TenantFacilityID, "HUB-01", to(store.ID))
		}
	}
	fixture.edge("h2", "HUB-02", network.Target{Type: network.TypeManaged}, not(network.ContextFacility, id("BER-11")))
	fixture.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
	}
	return fixture
}

// reasonsOf is what a neighbourhood says of a source for one set: the result
// and reason of each bundle its connections are in.
func reasonsOf(neighbourhood network.Neighbourhood, source string, set int) []string {
	GinkgoHelper()
	Expect(neighbourhood.BySource).To(HaveKey(source))
	Expect(neighbourhood.BySource[source][set]).NotTo(BeNil(), "%s has reasons for set %d", source, set)
	out := []string{}
	for _, bundleIndex := range neighbourhood.BySource[source][set] {
		out = append(out, neighbourhood.Sets[set][bundleIndex].Result+": "+neighbourhood.Sets[set][bundleIndex].Reason)
	}
	return out
}

// reachSays is what 'fft network reach --to' lists for each source, as the
// same result-and-reason strings, without repeats: a source with two
// connections excluded for the same reason is one bundle.
func reachSays(graph *network.Network, report network.Report, label string, profileIndex int) map[string][]string {
	GinkgoHelper()
	i, ok := graph.Locate(label)
	Expect(ok).To(BeTrue())
	out := map[string][]string{}
	for _, row := range graph.ReachTo(i, report.Profiles[profileIndex].Profile, report.Roles) {
		out[row.Source] = append(out[row.Source], row.Result+": "+network.BundleReason(row.Reason))
	}
	for source, reasons := range out {
		slices.Sort(reasons)
		out[source] = slices.Compact(reasons)
	}
	return out
}

var _ = Describe("why a view's cells miss a store", func() {
	It("says, for each source of a hub's matrix, why it does not reach the store, as reach does", func() {
		// given
		fixture := unreached()
		graph := network.New(&fixture.s)
		config := network.DefaultConfig()
		report := graph.Check(config)

		// when
		// The check, the view, then reach, all on one graph: the view must agree
		// with reach asked after it has run, not before it.
		neighbourhood := graph.View(config, network.ViewOptions{}).Neighbourhoods["BER-11"]
		reach := reachSays(graph, report, "BER-11", 0)

		// then
		Expect(reach).To(Equal(map[string][]string{"HUB-02": {"excluded: FACILITY NOT lists it"}}))
		set := neighbourhood.Profiles[0]
		Expect(neighbourhood.Missed["kind:hub"]).To(Equal(network.MissedBy{Sources: []string{"HUB-01", "HUB-02"}}))
		Expect(neighbourhood.Missed["hub:HUB-01"]).To(Equal(network.MissedBy{Sources: []string{"HUB-01"}}))
		Expect(neighbourhood.Missed["hub:HUB-02"]).To(Equal(network.MissedBy{Sources: []string{"HUB-02"}}))
		// HUB-01 has no row in reach: none of its connections could lead here.
		Expect(reasonsOf(neighbourhood, "HUB-01", set)).To(BeEmpty())
		Expect(reasonsOf(neighbourhood, "HUB-02", set)).To(Equal(reach["HUB-02"]))
	})

	It("agrees with reach for every source a matrix names on a line of its own", func() {
		// given
		fixture := perHub()
		graph := network.New(&fixture.s)
		config := laneConfig()
		report := graph.Check(config)

		// when
		view := graph.View(config, network.ViewOptions{})
		reach := viewMissedSpecReachByLabel(graph, report, view)

		// then
		Expect(viewMissedSpecAgreeWithReach(report, view, reach)).To(BeNumerically(">", 10))
	})

	It("explains a store only for the matrices whose cells name it", func() {
		// when
		view := unreached().view()

		// then
		Expect(view.Neighbourhoods["BER-11"].Missed).To(HaveLen(4))
		Expect(view.Neighbourhoods["BER-11"].Missed).To(HaveKey("kind:any"))
		// VIE-01 is reached by HUB-01 and HUB-02 alike: no cell names it.
		Expect(view.Neighbourhoods).NotTo(HaveKey("VIE-01"))
	})

	It("bundles the sources of a large matrix by what their connections do, largest bundle first", func() {
		// when
		neighbourhood := unreached().view().Neighbourhoods["BER-11"]

		// then
		set := neighbourhood.Profiles[0]

		// Any source is two hubs and twenty-one stores, too many for a line each.
		by := neighbourhood.Missed["kind:any"]
		Expect(by.Sources).To(BeEmpty())
		lines := by.Bundled[set]
		Expect(lines.More).To(BeZero())
		Expect(lines.Lines).To(HaveLen(2))
		// HUB-01 and the twenty other stores have no connection that could lead
		// there; BER-11 itself is left out, being no news among so many.
		Expect(lines.Lines[0]).To(Equal(network.MissedLine{
			Sources: []string{"BER-01", "BER-02", "BER-03"}, Count: 21, Bundles: []int{}}))
		Expect(lines.Lines[1].Sources).To(Equal([]string{"HUB-02"}))
		Expect(lines.Lines[1].Count).To(Equal(1))
		Expect(lines.Lines[1].Bundles).To(HaveLen(1))
		Expect(neighbourhood.Sets[set][lines.Lines[1].Bundles[0]].Reason).To(Equal("FACILITY NOT lists it"))
	})

	It("shows at most MaxMissedLines bundles of a large matrix, and counts the sources of the rest", func() {
		// given
		fixture := unreached()
		// Seven stores each try BER-11 directly, each stopped by a tag of its
		// own: seven bundles of one source apiece, besides the hubs'.
		for number := 1; number <= 7; number++ {
			source := fmt.Sprintf("VIE-%02d", number)
			fixture.edge("v"+source, source, to(id("BER-11")), in(network.ContextTag, fmt.Sprintf("lane-%d", number)))
		}

		// when
		neighbourhood := fixture.view().Neighbourhoods["BER-11"]

		// then
		lines := neighbourhood.Missed["kind:any"].Bundled[neighbourhood.Profiles[0]]
		Expect(lines.Lines).To(HaveLen(network.MaxMissedLines))
		Expect(lines.Lines[0].Count).To(Equal(14))
		Expect(viewMissedSpecSources(lines)).To(Equal(22), "every source but BER-11, once")
		Expect(lines.More).To(Equal(4))
	})

	It("says a set's own member is not its own source", func() {
		// given
		fixture := unreached()
		config := network.DefaultConfig()
		stores := network.ExpectFor{Role: string(network.KindStore)}
		config.Expect = []network.Expectation{{Name: "berlin-pair", For: stores,
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"HUB-01", "BER-11"}, AtLeast: 1}}}

		// when
		neighbourhood := network.New(&fixture.s).View(config, network.ViewOptions{}).Neighbourhoods["BER-11"]

		// then
		Expect(neighbourhood.Missed["expect:berlin-pair"]).To(Equal(network.MissedBy{Sources: []string{"HUB-01"}, Itself: true}))
	})

	It("keeps an itself-only matrix named on the wire, so the page words it", func() {
		// given
		fixture := unreached()
		config := network.DefaultConfig()
		stores := network.ExpectFor{Role: string(network.KindStore)}
		config.Expect = []network.Expectation{{Name: "just-ber-11", For: stores,
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"BER-11"}, AtLeast: 1}}}
		neighbourhood := network.New(&fixture.s).View(config, network.ViewOptions{}).Neighbourhoods["BER-11"]
		by := neighbourhood.Missed["expect:just-ber-11"]
		// The struct already looks right; omitempty on the wire is what dropped it,
		// and report.js reads the wire.
		Expect(by.Itself).To(BeTrue())
		withNilLine := network.MissedBy{Bundled: []*network.MissedLines{nil}}

		// when
		raw, err := json.Marshal(by)
		bundled, bundledErr := json.Marshal(withNilLine)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(MatchJSON(`{"sources":[],"itself":true}`))
		Expect(bundledErr).NotTo(HaveOccurred())
		Expect(string(bundled)).To(MatchJSON(`{"bundled":[null]}`))
	})

	It("keeps a source's reasons once, however many matrices name it", func() {
		// when
		neighbourhood := unreached().view().Neighbourhoods["BER-11"]

		// then
		// HUB-02 is in the hubs' matrix and in its own: one entry.
		Expect(neighbourhood.BySource).To(HaveLen(2))
		Expect(neighbourhood.BySource).To(HaveKey("HUB-02"))
	})
})

// viewMissedSpecReachByLabel is reachSays for every neighbourhood the view
// drew and every profile the check counted, asked after the view has run.
func viewMissedSpecReachByLabel(graph *network.Network, report network.Report, view network.View) map[string][]map[string][]string {
	GinkgoHelper()
	reach := map[string][]map[string][]string{}
	for label := range view.Neighbourhoods {
		for profileIndex := range report.Profiles {
			reach[label] = append(reach[label], reachSays(graph, report, label, profileIndex))
		}
	}
	return reach
}

// viewMissedSpecAgreeWithReach holds every source a matrix names on a line of
// its own to what reach says of it, and counts the sources it held.
func viewMissedSpecAgreeWithReach(report network.Report, view network.View, reach map[string][]map[string][]string) int {
	GinkgoHelper()
	checked := 0
	for label, neighbourhood := range view.Neighbourhoods {
		for profileIndex := range report.Profiles {
			checked += viewMissedSpecAgreeForSet(neighbourhood, neighbourhood.Profiles[profileIndex], label, reach[label][profileIndex])
		}
	}
	return checked
}

func viewMissedSpecAgreeForSet(neighbourhood network.Neighbourhood, set int, label string, reach map[string][]string) int {
	GinkgoHelper()
	checked := 0
	for _, by := range neighbourhood.Missed {
		checked += viewMissedSpecAgreeForSources(neighbourhood, by.Sources, set, label, reach)
	}
	return checked
}

func viewMissedSpecAgreeForSources(neighbourhood network.Neighbourhood, sources []string, set int, label string, reach map[string][]string) int {
	GinkgoHelper()
	checked := 0
	for _, source := range sources {
		if neighbourhood.BySource[source][set] == nil {
			continue
		}
		Expect(reasonsOf(neighbourhood, source, set)).To(ConsistOf(reach[source]), "%s for %s", source, label)
		checked++
	}
	return checked
}

// viewMissedSpecSources is how many sources a matrix's missed lines stand
// for, the ones it shows and the ones it only counts.
func viewMissedSpecSources(lines *network.MissedLines) int {
	total := lines.More
	for _, line := range lines.Lines {
		total += line.Count
	}
	return total
}
