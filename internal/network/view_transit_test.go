package network_test

import (
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// timed gives one connection a transit of days.
func (w *world) timed(edgeID string, days float64) *world {
	w.edgeByID(edgeID).Transit = &network.Transit{Min: days, Max: days}
	return w
}

func onlyFor(value string) entry { return in(network.ContextTag, value) }

// promise is two hubs over five Berlin and four Vienna stores, for standard
// and bulky orders. HUB-01 reaches Berlin in a day and VIE-01 and VIE-02 in
// four and five days, the other way round for a bulky order. HUB-02 reaches
// BER-01 to BER-04 in two days, and VIE-03 and VIE-04 through a connection
// without a transit time.
func promise() *world {
	vienna := []string{"VIE-01", "VIE-02", "VIE-03", "VIE-04"}
	w := newWorld().hub("HUB-01").hub("HUB-02").
		stores("BER", "DE", 5).stores("VIE", "AT", 4).
		edge("h1", "HUB-01", except(network.TypeManaged, vienna...)).
		edge("h1-s1", "HUB-01", to(id("VIE-01")), onlyFor("standard")).
		edge("h1-s2", "HUB-01", to(id("VIE-02")), onlyFor("standard")).
		edge("h1-b1", "HUB-01", to(id("VIE-01")), onlyFor("bulky")).
		edge("h1-b2", "HUB-01", to(id("VIE-02")), onlyFor("bulky")).
		edge("h2", "HUB-02", except(network.TypeManaged, append([]string{"BER-05"}, vienna...)...)).
		edge("h2-v", "HUB-02", except(network.TypeManaged, "BER-01", "BER-02", "BER-03", "BER-04", "BER-05", "VIE-01", "VIE-02"))
	w.timed("h1", 1).timed("h1-s1", 4).timed("h1-s2", 5).timed("h1-b1", 5).timed("h1-b2", 4).timed("h2", 2)
	w.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
		{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 2},
	}
	return w
}

// promiseConfig guards a four-day promise from the hubs, a limit the defaults
// do not offer.
func promiseConfig(maxDays ...float64) network.Config {
	cfg := network.DefaultConfig()
	for k, d := range maxDays {
		cfg.Expect = append(cfg.Expect, network.Expectation{Name: fmt.Sprintf("promise-%d", k),
			For:           network.ExpectFor{Role: string(network.KindStore)},
			ReachableFrom: &network.ExpectFrom{Role: string(network.KindHub), AtLeast: 1, MaxTransitDays: days(d)}})
	}
	return cfg
}

func beyondStores(c network.Cell, within int) []string {
	out := []string{}
	for _, b := range c.BeyondAt(within) {
		out = append(out, b.Store)
	}
	return out
}

var _ = Describe("a view's transit filter", func() {
	var (
		w   *world
		n   *network.Network
		cfg network.Config
		v   network.View
	)
	BeforeEach(func() {
		w = promise()
		n = network.New(&w.s)
		cfg = promiseConfig(4)
		v = n.View(cfg, network.ViewOptions{})
	})
	limit := func(d float64) int {
		GinkgoHelper()
		li := slices.Index(v.TransitLimits, d)
		Expect(li).To(BeNumerically(">=", 0), "no limit %g", d)
		return li
	}

	It("offers the default limits and every maxTransitDays the expectations use", func() {
		Expect(v.TransitLimits).To(Equal([]float64{1, 2, 3, 4, 5}))
		Expect(v.TransitLimitsLeftOut).To(BeEmpty())
		for _, m := range v.Coverage {
			Expect(m.Within).To(HaveLen(len(v.TransitLimits)), m.Source)
		}
	})

	It("keeps the expectations' limits first when there are more than it offers, and names the ones left out", func() {
		v := n.View(promiseConfig(12, 0.5, 4, 6, 7, 8, 9, 10, 11), network.ViewOptions{})

		Expect(v.TransitLimits).To(Equal([]float64{0.5, 4, 6, 7, 8, 9, 10, 11}))
		Expect(v.TransitLimitsLeftOut).To(Equal([]float64{12}))
	})

	It("fills the limits up with the defaults as far as there is room", func() {
		v := n.View(promiseConfig(4, 6, 7, 8, 9, 10), network.ViewOptions{})

		Expect(v.TransitLimits).To(Equal([]float64{1, 2, 4, 6, 7, 8, 9, 10}))
	})

	It("offers no limit when no connection has a transit time", func() {
		v := perHub().view()

		Expect(v.TransitLimits).To(BeNil())
		for _, m := range v.Coverage {
			Expect(m.Within).To(BeNil(), m.Source)
			for _, row := range m.Cells {
				for _, c := range row {
					Expect(c.Transit).To(BeNil())
					Expect(c.Beyond).To(BeNil())
				}
			}
		}
	})

	It("counts each hub at each limit as 'fft network coverage --max-transit-days' does, cell for cell", func() {
		for _, hub := range []string{"HUB-01", "HUB-02"} {
			m := sourceMatrix(v, "hub:"+hub)
			for li, d := range v.TransitLimits {
				table, err := n.MeasureCoverage(cfg, network.CoverageQuery{
					From: network.ConnectionEnd{Facilities: []string{hub}}, MaxTransitDays: days(d), Missing: true})
				Expect(err).NotTo(HaveOccurred())
				Expect(table.Rows).To(HaveLen(len(v.Peers) * len(v.Profiles)))
				for _, row := range table.Rows {
					g, p := indexOfPeer(v, row.Group), indexOfProfile(v, row.Profile)
					at := fmt.Sprintf("%s within %g, %s %s", hub, d, row.Group, row.Profile)
					c := m.Cells[g][p]
					Expect(m.Within[li].Have[g][p]).To(Equal(row.Reached), at)
					// Not reached within the limit: not reached at all, reached
					// only through untimed connections, or only beyond it. The
					// untimed ones are counted, not named.
					named := append(slices.Clone(c.Missing), beyondStores(c, m.Within[li].Have[g][p])...)
					Expect(row.Missing).To(ContainElements(named), at)
					Expect(row.Missing).To(HaveLen(len(named)+c.Untimed), at)
				}
			}
		}
	})

	It("counts the hubs' matrix at a limit as the hubs' coverage rows add up: a store some hub reaches within it", func() {
		m := matrixOf(v, network.KindHub)
		for li, d := range v.TransitLimits {
			table, err := n.MeasureCoverage(cfg, network.CoverageQuery{
				From: network.ConnectionEnd{Role: string(network.KindHub)}, MaxTransitDays: days(d)})
			Expect(err).NotTo(HaveOccurred())
			best := map[[2]int]int{}
			for _, row := range table.Rows {
				k := [2]int{indexOfPeer(v, row.Group), indexOfProfile(v, row.Profile)}
				best[k] = max(best[k], row.Reached)
			}
			// Here one hub's reach holds the other's in every cell, so the
			// union is the larger.
			for k, reached := range best {
				Expect(m.Within[li].Have[k[0]][k[1]]).To(Equal(reached), "within %g %v", d, k)
			}
		}
	})

	It("gives each cell the transit range and untimed count 'fft network coverage' gives the row", func() {
		for _, hub := range []string{"HUB-01", "HUB-02"} {
			table, err := n.MeasureCoverage(cfg, network.CoverageQuery{From: network.ConnectionEnd{Facilities: []string{hub}}})
			Expect(err).NotTo(HaveOccurred())
			m := sourceMatrix(v, "hub:"+hub)
			for _, row := range table.Rows {
				c := m.Cells[indexOfPeer(v, row.Group)][indexOfProfile(v, row.Profile)]
				Expect(c.Transit).To(Equal(row.Transit), "%s %s %s", hub, row.Group, row.Profile)
				Expect(c.Untimed).To(Equal(row.Untimed), "%s %s %s", hub, row.Group, row.Profile)
			}
		}
		vie := sourceMatrix(v, "hub:HUB-01").Cells[indexOfPeer(v, "AT")][0]
		Expect(vie.Transit).To(Equal(&network.Transit{Min: 4, Max: 5}))
	})

	It("lists the stores reached only beyond a limit apart from the ones not reached, slowest first", func() {
		hub1 := sourceMatrix(v, "hub:HUB-01")
		at, std := indexOfPeer(v, "AT"), indexOfProfile(v, "orderType=standard")
		c := hub1.Cells[at][std]
		Expect(c.Missing).To(Equal([]string{"VIE-03", "VIE-04"}))
		Expect(c.Beyond).To(Equal([]network.BeyondStore{{Store: "VIE-02", Days: 5}, {Store: "VIE-01", Days: 4}}))
		Expect(hub1.Within[limit(2)].Have[at][std]).To(Equal(0))
		Expect(beyondStores(c, hub1.Within[limit(2)].Have[at][std])).To(Equal([]string{"VIE-02", "VIE-01"}))
		Expect(beyondStores(c, hub1.Within[limit(4)].Have[at][std])).To(Equal([]string{"VIE-02"}))
		Expect(beyondStores(c, hub1.Within[limit(5)].Have[at][std])).To(BeEmpty())
		Expect(v.Facilities).To(HaveKey("VIE-01"))

		// A store only a connection without a transit time reaches no limit
		// counts: such stores are counted, and the list skips them.
		hubs := matrixOf(v, network.KindHub)
		vie := hubs.Cells[at][std]
		Expect(vie.Have).To(Equal(4))
		Expect(vie.Untimed).To(Equal(2))
		Expect(vie.Transit).To(Equal(&network.Transit{Min: 4, Max: 5}))
		Expect(vie.Beyond).To(Equal([]network.BeyondStore{{Store: "VIE-02", Days: 5}, {Store: "VIE-01", Days: 4}}))
		Expect(hubs.Within[limit(4)].Have[at][std]).To(Equal(1))
		Expect(beyondStores(vie, hubs.Within[limit(4)].Have[at][std])).To(Equal([]string{"VIE-02"}))

		// Stores as slow as each other in the order of their ids.
		hub2 := sourceMatrix(v, "hub:HUB-02").Cells[indexOfPeer(v, "DE")][std]
		Expect(hub2.Beyond).To(Equal([]network.BeyondStore{{Store: "BER-01", Days: 2}, {Store: "BER-02", Days: 2},
			{Store: "BER-03", Days: 2}, {Store: "BER-04", Days: 2}}))
	})

	// The check judges an expectation within its own maxTransitDays, so it
	// reports stores a limit drops (reached, but too slowly). The heatmap
	// flags only stores not reached at all; the docs say so and point to
	// Findings, and this holds that deliberate gap in place.
	It("flags no store a limit drops, though an expectation at that limit reports it", func() {
		at, std := indexOfPeer(v, "AT"), indexOfProfile(v, "orderType=standard")
		hubs := matrixOf(v, network.KindHub)
		cell := hubs.Cells[at][std]
		dropped := beyondStores(cell, hubs.Within[limit(4)].Have[at][std])
		Expect(dropped).To(Equal([]string{"VIE-02"}))

		reported := map[string]bool{}
		for _, f := range v.FindingList {
			if f.Rule == network.RuleExpect && f.Subject == "VIE-02" {
				reported[f.Subject] = true
			}
		}
		Expect(reported).To(HaveKey("VIE-02"), "the 4-day expectation must name the store the limit drops")
		Expect(cell.Flagged).To(BeZero())
		Expect(cell.FlaggedBy).To(BeEmpty())
	})

	It("drops none of a cell's stores at a count above what it reaches at all", func() {
		c := network.Cell{Have: 2, Beyond: []network.BeyondStore{{Store: "VIE-02", Days: 5}}}

		Expect(c.BeyondAt(0)).To(HaveLen(1))
		Expect(c.BeyondAt(3)).To(BeEmpty())
	})

	It("lists no store whose transit is within every limit", func() {
		ber := sourceMatrix(v, "hub:HUB-01").Cells[indexOfPeer(v, "DE")][0]

		Expect(ber.Have).To(Equal(5))
		Expect(ber.Transit).To(Equal(&network.Transit{Min: 1, Max: 1}))
		Expect(ber.Beyond).To(BeNil())
		// HUB-01's connection to every managed facility reaches HUB-02 as well,
		// which is no store, and no cell's.
		hubs := matrixOf(v, network.KindHub).Cells[indexOfPeer(v, "DE")][0]
		Expect(hubs.Untimed).To(BeZero())
		Expect(hubs.Beyond).To(BeNil())
	})

	It("folds the columns at a limit only where the stores reached within it and their transit agree", func() {
		hub1 := sourceMatrix(v, "hub:HUB-01")

		Expect(hub1.Folds).To(Equal([][]int{{0, 1}}), "the same stores, in the same 4 to 5 days")
		Expect(hub1.Within[limit(2)].Folds).To(Equal([][]int{{0}, {1}}),
			"VIE-01 and VIE-02 are both beyond, but in four days for one kind of order and five for the other")
		Expect(hub1.Within[limit(4)].Folds).To(Equal([][]int{{0}, {1}}), "VIE-01 within four days for one, VIE-02 for the other")
		Expect(hub1.Within[limit(5)].Folds).To(Equal([][]int{{0, 1}}))
	})

	It("does not fold at a limit columns that differ in stores the capped list leaves out", func() {
		// 25 stores reached in four days but one in a day, a different one for
		// each kind of order: the slowest MaxBeyond are the same 20.
		w := newWorld().hub("HUB-01").stores("BER", "DE", network.MaxBeyond+5).
			edge("s", "HUB-01", except(network.TypeManaged, "BER-25"), onlyFor("standard")).
			edge("s-fast", "HUB-01", to(id("BER-25")), onlyFor("standard")).
			edge("b", "HUB-01", except(network.TypeManaged, "BER-24"), onlyFor("bulky")).
			edge("b-fast", "HUB-01", to(id("BER-24")), onlyFor("bulky"))
		w.timed("s", 4).timed("s-fast", 1).timed("b", 4).timed("b-fast", 1)
		w.s.OrderProfiles = promise().s.OrderProfiles
		v := w.view()
		m := matrixOf(v, network.KindHub)

		Expect(m.Cells[0][0].Beyond).To(HaveLen(network.MaxBeyond))
		Expect(m.Cells[0][0].Beyond).To(Equal(m.Cells[0][1].Beyond))
		Expect(m.Folds).To(Equal([][]int{{0, 1}}))
		li := slices.Index(v.TransitLimits, 2)
		Expect(m.Within[li].Have).To(Equal([][]int{{1, 1}}))
		Expect(m.Within[li].Folds).To(Equal([][]int{{0}, {1}}))
	})

	// Each kind of order reaches BER-01 to BER-03 in the days given, the rest
	// of Berlin in a day: the same stores, in the same 4 to 5 days.
	DescribeTable("does not fold at a limit columns whose slow stores differ",
		func(standard, bulky [3]float64, why string) {
			w := newWorld().hub("HUB-01").stores("BER", "DE", 5).
				edge("rest", "HUB-01", except(network.TypeManaged, "BER-01", "BER-02", "BER-03"))
			w.timed("rest", 1)
			for k := range 3 {
				store := fmt.Sprintf("BER-%02d", k+1)
				w.edge("s"+store, "HUB-01", to(id(store)), onlyFor("standard")).timed("s"+store, standard[k])
				w.edge("b"+store, "HUB-01", to(id(store)), onlyFor("bulky")).timed("b"+store, bulky[k])
			}
			w.s.OrderProfiles = promise().s.OrderProfiles
			v := w.view()
			m := matrixOf(v, network.KindHub)

			Expect(m.Folds).To(Equal([][]int{{0, 1}}))
			Expect(m.Within[slices.Index(v.TransitLimits, 2)].Folds).To(Equal([][]int{{0}, {1}}), why)
			Expect(m.Within[slices.Index(v.TransitLimits, 5)].Folds).To(Equal([][]int{{0, 1}}))
		},
		Entry("which store is the slow one", [3]float64{4, 5, 1}, [3]float64{5, 4, 1},
			"BER-02 then BER-01 against BER-01 then BER-02"),
		Entry("how slow the same store is", [3]float64{5, 4, 4}, [3]float64{5, 5, 4},
			"BER-02 in four days against five"),
	)

	DescribeTable("does not fold columns that reach the same stores in different times",
		func(bulkyDays *float64, why string) {
			w := newWorld().hub("HUB-01").stores("BER", "DE", 5).
				edge("one", "HUB-01", except(network.TypeManaged, "BER-02")).
				edge("s-two", "HUB-01", to(id("BER-02")), onlyFor("standard")).
				edge("b-two", "HUB-01", to(id("BER-02")), onlyFor("bulky"))
			w.timed("one", 1).timed("s-two", 1)
			if bulkyDays != nil {
				w.timed("b-two", *bulkyDays)
			}
			w.s.OrderProfiles = promise().s.OrderProfiles

			m := matrixOf(w.view(), network.KindHub)
			Expect(m.Cells[0][0].Have).To(Equal(m.Cells[0][1].Have), "the same stores")
			Expect(m.Folds).To(Equal([][]int{{0}, {1}}), why)
		},
		Entry("a slower transit", days(2), "1 day against 1 to 2 days"),
		Entry("a store only an untimed connection reaches", nil, "the same 1 day, but one store untimed"),
	)
})

var _ = Describe("a rendered report's transit filter", func() {
	It("carries the limits and each matrix's counts at them to the page", func() {
		page := render(promise().with(promiseConfig(4)))
		data := viewData.FindStringSubmatch(page)[1]

		Expect(data).To(ContainSubstring(`"transitLimits":[1,2,3,4,5]`))
		Expect(data).To(ContainSubstring(`"within":[{"have":`))
		Expect(page).To(ContainSubstring(`"Reached within"`))
	})
})

func (w *world) with(cfg network.Config) network.View {
	return network.New(&w.s).View(cfg, network.ViewOptions{})
}
