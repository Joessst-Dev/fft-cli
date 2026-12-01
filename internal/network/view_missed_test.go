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
	w := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 11).stores("VIE", "AT", 10)
	for _, s := range w.s.Facilities[2:] {
		if s.TenantFacilityID != "BER-11" {
			w.edge("h1-"+s.TenantFacilityID, "HUB-01", to(s.ID))
		}
	}
	w.edge("h2", "HUB-02", network.Target{Type: network.TypeManaged}, not(network.ContextFacility, id("BER-11")))
	w.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
	}
	return w
}

// reasonsOf is what a neighbourhood says of a source for one set: the result
// and reason of each bundle its connections are in.
func reasonsOf(nb network.Neighbourhood, source string, set int) []string {
	GinkgoHelper()
	Expect(nb.BySource).To(HaveKey(source))
	Expect(nb.BySource[source][set]).NotTo(BeNil(), "%s has reasons for set %d", source, set)
	out := []string{}
	for _, k := range nb.BySource[source][set] {
		out = append(out, nb.Sets[set][k].Result+": "+nb.Sets[set][k].Reason)
	}
	return out
}

// reachSays is what 'fft network reach --to' lists for each source, as the
// same result-and-reason strings, without repeats: a source with two
// connections excluded for the same reason is one bundle.
func reachSays(n *network.Network, r network.Report, label string, k int) map[string][]string {
	GinkgoHelper()
	i, ok := n.Locate(label)
	Expect(ok).To(BeTrue())
	out := map[string][]string{}
	for _, row := range n.ReachTo(i, r.Profiles[k].Profile, r.Roles) {
		out[row.Source] = append(out[row.Source], row.Result+": "+network.BundleReason(row.Reason))
	}
	for s, reasons := range out {
		slices.Sort(reasons)
		out[s] = slices.Compact(reasons)
	}
	return out
}

var _ = Describe("why a view's cells miss a store", func() {
	It("says, for each source of a hub's matrix, why it does not reach the store, as reach does", func() {
		w := unreached()
		n := network.New(&w.s)
		cfg := network.DefaultConfig()
		r := n.Check(cfg)
		nb := n.View(cfg, network.ViewOptions{}).Neighbourhoods["BER-11"]
		set := nb.Profiles[0]

		reach := reachSays(n, r, "BER-11", 0)
		Expect(reach).To(Equal(map[string][]string{"HUB-02": {"excluded: FACILITY NOT lists it"}}))

		Expect(nb.Missed["kind:hub"]).To(Equal(network.MissedBy{Sources: []string{"HUB-01", "HUB-02"}}))
		Expect(nb.Missed["hub:HUB-01"]).To(Equal(network.MissedBy{Sources: []string{"HUB-01"}}))
		Expect(nb.Missed["hub:HUB-02"]).To(Equal(network.MissedBy{Sources: []string{"HUB-02"}}))
		// HUB-01 has no row in reach: none of its connections could lead here.
		Expect(reasonsOf(nb, "HUB-01", set)).To(BeEmpty())
		Expect(reasonsOf(nb, "HUB-02", set)).To(Equal(reach["HUB-02"]))
	})

	It("agrees with reach for every source a matrix names on a line of its own", func() {
		w := perHub()
		n := network.New(&w.s)
		cfg := laneConfig()
		r := n.Check(cfg)
		v := n.View(cfg, network.ViewOptions{})

		checked := 0
		for label, nb := range v.Neighbourhoods {
			for k := range r.Profiles {
				reach := reachSays(n, r, label, k)
				set := nb.Profiles[k]
				for _, by := range nb.Missed {
					for _, s := range by.Sources {
						if nb.BySource[s][set] == nil {
							continue
						}
						Expect(reasonsOf(nb, s, set)).To(ConsistOf(reach[s]), "%s for %s", s, label)
						checked++
					}
				}
			}
		}
		Expect(checked).To(BeNumerically(">", 10))
	})

	It("explains a store only for the matrices whose cells name it", func() {
		v := unreached().view()

		Expect(v.Neighbourhoods["BER-11"].Missed).To(HaveLen(4))
		Expect(v.Neighbourhoods["BER-11"].Missed).To(HaveKey("kind:any"))
		// VIE-01 is reached by HUB-01 and HUB-02 alike: no cell names it.
		Expect(v.Neighbourhoods).NotTo(HaveKey("VIE-01"))
	})

	It("bundles the sources of a large matrix by what their connections do, largest bundle first", func() {
		nb := unreached().view().Neighbourhoods["BER-11"]
		set := nb.Profiles[0]

		// Any source is two hubs and twenty-one stores, too many for a line each.
		by := nb.Missed["kind:any"]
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
		Expect(nb.Sets[set][lines.Lines[1].Bundles[0]].Reason).To(Equal("FACILITY NOT lists it"))
	})

	It("shows at most MaxMissedLines bundles of a large matrix, and counts the sources of the rest", func() {
		w := unreached()
		// Seven stores each try BER-11 directly, each stopped by a tag of its
		// own: seven bundles of one source apiece, besides the hubs'.
		for k := 1; k <= 7; k++ {
			src := fmt.Sprintf("VIE-%02d", k)
			w.edge("v"+src, src, to(id("BER-11")), in(network.ContextTag, fmt.Sprintf("lane-%d", k)))
		}
		nb := w.view().Neighbourhoods["BER-11"]

		lines := nb.Missed["kind:any"].Bundled[nb.Profiles[0]]
		Expect(lines.Lines).To(HaveLen(network.MaxMissedLines))
		Expect(lines.Lines[0].Count).To(Equal(14))
		total := lines.More
		for _, l := range lines.Lines {
			total += l.Count
		}
		Expect(total).To(Equal(22), "every source but BER-11, once")
		Expect(lines.More).To(Equal(4))
	})

	It("says a set's own member is not its own source", func() {
		w := unreached()
		cfg := network.DefaultConfig()
		stores := network.ExpectFor{Role: string(network.KindStore)}
		cfg.Expect = []network.Expectation{{Name: "berlin-pair", For: stores,
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"HUB-01", "BER-11"}, AtLeast: 1}}}
		nb := network.New(&w.s).View(cfg, network.ViewOptions{}).Neighbourhoods["BER-11"]

		Expect(nb.Missed["expect:berlin-pair"]).To(Equal(network.MissedBy{Sources: []string{"HUB-01"}, Itself: true}))
	})

	It("keeps an itself-only matrix named on the wire, so the page words it", func() {
		w := unreached()
		cfg := network.DefaultConfig()
		stores := network.ExpectFor{Role: string(network.KindStore)}
		cfg.Expect = []network.Expectation{{Name: "just-ber-11", For: stores,
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"BER-11"}, AtLeast: 1}}}
		nb := network.New(&w.s).View(cfg, network.ViewOptions{}).Neighbourhoods["BER-11"]

		by := nb.Missed["expect:just-ber-11"]
		Expect(by.Itself).To(BeTrue())
		// The struct already looks right; omitempty on the wire is what dropped it,
		// and report.js reads the wire.
		raw, err := json.Marshal(by)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(MatchJSON(`{"sources":[],"itself":true}`))

		bundled, err := json.Marshal(network.MissedBy{Bundled: []*network.MissedLines{nil}})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(bundled)).To(MatchJSON(`{"bundled":[null]}`))
	})

	It("keeps a source's reasons once, however many matrices name it", func() {
		nb := unreached().view().Neighbourhoods["BER-11"]

		// HUB-02 is in the hubs' matrix and in its own: one entry.
		Expect(nb.BySource).To(HaveLen(2))
		Expect(nb.BySource).To(HaveKey("HUB-02"))
	})
})
