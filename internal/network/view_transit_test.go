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
	fixture := newWorld().hub("HUB-01").hub("HUB-02").
		stores("BER", "DE", 5).stores("VIE", "AT", 4).
		edge("h1", "HUB-01", except(network.TypeManaged, vienna...)).
		edge("h1-s1", "HUB-01", to(id("VIE-01")), onlyFor("standard")).
		edge("h1-s2", "HUB-01", to(id("VIE-02")), onlyFor("standard")).
		edge("h1-b1", "HUB-01", to(id("VIE-01")), onlyFor("bulky")).
		edge("h1-b2", "HUB-01", to(id("VIE-02")), onlyFor("bulky")).
		edge("h2", "HUB-02", except(network.TypeManaged, append([]string{"BER-05"}, vienna...)...)).
		edge("h2-v", "HUB-02", except(network.TypeManaged, "BER-01", "BER-02", "BER-03", "BER-04", "BER-05", "VIE-01", "VIE-02"))
	fixture.timed("h1", 1).timed("h1-s1", 4).timed("h1-s2", 5).timed("h1-b1", 5).timed("h1-b2", 4).timed("h2", 2)
	fixture.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
		{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 2},
	}
	return fixture
}

// promiseConfig guards a four-day promise from the hubs, a limit the defaults
// do not offer.
func promiseConfig(maxDays ...float64) network.Config {
	config := network.DefaultConfig()
	for i, limit := range maxDays {
		config.Expect = append(config.Expect, network.Expectation{Name: fmt.Sprintf("promise-%d", i),
			For:           network.ExpectFor{Role: string(network.KindStore)},
			ReachableFrom: &network.ExpectFrom{Role: string(network.KindHub), AtLeast: 1, MaxTransitDays: days(limit)}})
	}
	return config
}

func beyondStores(cell network.Cell, within int) []string {
	out := []string{}
	for _, beyond := range cell.BeyondAt(within) {
		out = append(out, beyond.Store)
	}
	return out
}

var _ = Describe("a view's transit filter", func() {
	var (
		fixture *world
		graph   *network.Network
		config  network.Config
		view    network.View
	)
	BeforeEach(func() {
		fixture = promise()
		graph = network.New(&fixture.s)
		config = promiseConfig(4)
		view = graph.View(config, network.ViewOptions{})
	})
	limit := func(maxDays float64) int {
		GinkgoHelper()
		limitIndex := slices.Index(view.TransitLimits, maxDays)
		Expect(limitIndex).To(BeNumerically(">=", 0), "no limit %g", maxDays)
		return limitIndex
	}

	It("offers the default limits and every maxTransitDays the expectations use", func() {
		// when / then
		Expect(view.TransitLimits).To(Equal([]float64{1, 2, 3, 4, 5}))
		Expect(view.TransitLimitsLeftOut).To(BeEmpty())
		for _, matrix := range view.Coverage {
			Expect(matrix.Within).To(HaveLen(len(view.TransitLimits)), matrix.Source)
		}
	})

	It("keeps the expectations' limits first when there are more than it offers, and names the ones left out", func() {
		// when
		view := graph.View(promiseConfig(12, 0.5, 4, 6, 7, 8, 9, 10, 11), network.ViewOptions{})

		// then
		Expect(view.TransitLimits).To(Equal([]float64{0.5, 4, 6, 7, 8, 9, 10, 11}))
		Expect(view.TransitLimitsLeftOut).To(Equal([]float64{12}))
	})

	It("fills the limits up with the defaults as far as there is room", func() {
		// when
		view := graph.View(promiseConfig(4, 6, 7, 8, 9, 10), network.ViewOptions{})

		// then
		Expect(view.TransitLimits).To(Equal([]float64{1, 2, 4, 6, 7, 8, 9, 10}))
	})

	It("offers no limit when no connection has a transit time", func() {
		// when
		view := perHub().view()

		// then
		Expect(view.TransitLimits).To(BeNil())
		for _, matrix := range view.Coverage {
			Expect(matrix.Within).To(BeNil(), matrix.Source)
			viewTransitSpecExpectUntimed(matrix)
		}
	})

	It("counts each hub at each limit as 'fft network coverage --max-transit-days' does, cell for cell", func() {
		// when / then
		for _, hub := range []string{"HUB-01", "HUB-02"} {
			matrix := sourceMatrix(view, "hub:"+hub)
			for limitIndex, transitLimit := range view.TransitLimits {
				viewTransitSpecExpectWithin(graph, config, view, matrix, hub, limitIndex, transitLimit)
			}
		}
	})

	It("counts the hubs' matrix at a limit as the hubs' coverage rows add up: a store some hub reaches within it", func() {
		// when / then
		matrix := matrixOf(view, network.KindHub)
		for limitIndex, transitLimit := range view.TransitLimits {
			table, err := graph.MeasureCoverage(config, network.CoverageQuery{
				From: network.ConnectionEnd{Role: string(network.KindHub)}, MaxTransitDays: days(transitLimit)})
			Expect(err).NotTo(HaveOccurred())
			best := map[[2]int]int{}
			for _, row := range table.Rows {
				cellKey := [2]int{indexOfPeer(view, row.Group), indexOfProfile(view, row.Profile)}
				best[cellKey] = max(best[cellKey], row.Reached)
			}
			// Here one hub's reach holds the other's in every cell, so the
			// union is the larger.
			for cellKey, reached := range best {
				Expect(matrix.Within[limitIndex].Have[cellKey[0]][cellKey[1]]).To(Equal(reached), "within %g %v", transitLimit, cellKey)
			}
		}
	})

	It("gives each cell the transit range and untimed count 'fft network coverage' gives the row", func() {
		// when / then
		for _, hub := range []string{"HUB-01", "HUB-02"} {
			table, err := graph.MeasureCoverage(config, network.CoverageQuery{From: network.ConnectionEnd{Facilities: []string{hub}}})
			Expect(err).NotTo(HaveOccurred())
			matrix := sourceMatrix(view, "hub:"+hub)
			for _, row := range table.Rows {
				cell := matrix.Cells[indexOfPeer(view, row.Group)][indexOfProfile(view, row.Profile)]
				Expect(cell.Transit).To(Equal(row.Transit), "%s %s %s", hub, row.Group, row.Profile)
				Expect(cell.Untimed).To(Equal(row.Untimed), "%s %s %s", hub, row.Group, row.Profile)
			}
		}
		viennaCell := sourceMatrix(view, "hub:HUB-01").Cells[indexOfPeer(view, "AT")][0]
		Expect(viennaCell.Transit).To(Equal(&network.Transit{Min: 4, Max: 5}))
	})

	It("lists the stores reached only beyond a limit apart from the ones not reached, slowest first", func() {
		// when / then
		firstHub := sourceMatrix(view, "hub:HUB-01")
		austria, standard := indexOfPeer(view, "AT"), indexOfProfile(view, "orderType=standard")
		cell := firstHub.Cells[austria][standard]
		Expect(cell.Missing).To(Equal([]string{"VIE-03", "VIE-04"}))
		Expect(cell.Beyond).To(Equal([]network.BeyondStore{{Store: "VIE-02", Days: 5}, {Store: "VIE-01", Days: 4}}))
		Expect(firstHub.Within[limit(2)].Have[austria][standard]).To(Equal(0))
		Expect(beyondStores(cell, firstHub.Within[limit(2)].Have[austria][standard])).To(Equal([]string{"VIE-02", "VIE-01"}))
		Expect(beyondStores(cell, firstHub.Within[limit(4)].Have[austria][standard])).To(Equal([]string{"VIE-02"}))
		Expect(beyondStores(cell, firstHub.Within[limit(5)].Have[austria][standard])).To(BeEmpty())
		Expect(view.Facilities).To(HaveKey("VIE-01"))

		// A store only a connection without a transit time reaches no limit
		// counts: such stores are counted, and the list skips them.
		hubs := matrixOf(view, network.KindHub)
		viennaCell := hubs.Cells[austria][standard]
		Expect(viennaCell.Have).To(Equal(4))
		Expect(viennaCell.Untimed).To(Equal(2))
		Expect(viennaCell.Transit).To(Equal(&network.Transit{Min: 4, Max: 5}))
		Expect(viennaCell.Beyond).To(Equal([]network.BeyondStore{{Store: "VIE-02", Days: 5}, {Store: "VIE-01", Days: 4}}))
		Expect(hubs.Within[limit(4)].Have[austria][standard]).To(Equal(1))
		Expect(beyondStores(viennaCell, hubs.Within[limit(4)].Have[austria][standard])).To(Equal([]string{"VIE-02"}))

		// Stores as slow as each other in the order of their ids.
		secondHubCell := sourceMatrix(view, "hub:HUB-02").Cells[indexOfPeer(view, "DE")][standard]
		Expect(secondHubCell.Beyond).To(Equal([]network.BeyondStore{{Store: "BER-01", Days: 2}, {Store: "BER-02", Days: 2},
			{Store: "BER-03", Days: 2}, {Store: "BER-04", Days: 2}}))
	})

	It("flags no store a limit drops, even one an expectation with that maxTransitDays reports", func() {
		// given
		reported := []string{}
		for _, issue := range graph.Check(config).Findings {
			if issue.Rule == network.RuleExpect && issue.Subject == "VIE-02" {
				reported = append(reported, issue.Subject)
			}
		}
		Expect(reported).NotTo(BeEmpty(), "the 4-day expectation reports a store only reached beyond 4 days")

		// when / then
		hubs := matrixOf(view, network.KindHub)
		austria, standard := indexOfPeer(view, "AT"), indexOfProfile(view, "orderType=standard")
		cell := hubs.Cells[austria][standard]
		Expect(beyondStores(cell, hubs.Within[limit(4)].Have[austria][standard])).To(Equal([]string{"VIE-02"}))
		Expect(cell.Flagged).To(BeZero())
	})

	It("drops none of a cell's stores at a count above what it reaches at all", func() {
		// given
		cell := network.Cell{Have: 2, Beyond: []network.BeyondStore{{Store: "VIE-02", Days: 5}}}

		// when / then
		Expect(cell.BeyondAt(0)).To(HaveLen(1))
		Expect(cell.BeyondAt(3)).To(BeEmpty())
	})

	It("lists no store whose transit is within every limit", func() {
		// when
		ber := sourceMatrix(view, "hub:HUB-01").Cells[indexOfPeer(view, "DE")][0]

		// then
		Expect(ber.Have).To(Equal(5))
		Expect(ber.Transit).To(Equal(&network.Transit{Min: 1, Max: 1}))
		Expect(ber.Beyond).To(BeNil())
		// HUB-01's connection to every managed facility reaches HUB-02 as well,
		// which is no store, and no cell's.
		hubs := matrixOf(view, network.KindHub).Cells[indexOfPeer(view, "DE")][0]
		Expect(hubs.Untimed).To(BeZero())
		Expect(hubs.Beyond).To(BeNil())
	})

	It("folds the columns at a limit only where the stores reached within it and their transit agree", func() {
		// when
		firstHub := sourceMatrix(view, "hub:HUB-01")

		// then
		Expect(firstHub.Folds).To(Equal([][]int{{0, 1}}), "the same stores, in the same 4 to 5 days")
		Expect(firstHub.Within[limit(2)].Folds).To(Equal([][]int{{0}, {1}}),
			"VIE-01 and VIE-02 are both beyond, but in four days for one kind of order and five for the other")
		Expect(firstHub.Within[limit(4)].Folds).To(Equal([][]int{{0}, {1}}), "VIE-01 within four days for one, VIE-02 for the other")
		Expect(firstHub.Within[limit(5)].Folds).To(Equal([][]int{{0, 1}}))
	})

	It("does not fold at a limit columns that differ in stores the capped list leaves out", func() {
		// given
		// 25 stores reached in four days but one in a day, a different one for
		// each kind of order: the slowest MaxBeyond are the same 20.
		fixture := newWorld().hub("HUB-01").stores("BER", "DE", network.MaxBeyond+5).
			edge("s", "HUB-01", except(network.TypeManaged, "BER-25"), onlyFor("standard")).
			edge("s-fast", "HUB-01", to(id("BER-25")), onlyFor("standard")).
			edge("b", "HUB-01", except(network.TypeManaged, "BER-24"), onlyFor("bulky")).
			edge("b-fast", "HUB-01", to(id("BER-24")), onlyFor("bulky"))
		fixture.timed("s", 4).timed("s-fast", 1).timed("b", 4).timed("b-fast", 1)
		fixture.s.OrderProfiles = promise().s.OrderProfiles

		// when
		view := fixture.view()

		// then
		matrix := matrixOf(view, network.KindHub)
		Expect(matrix.Cells[0][0].Beyond).To(HaveLen(network.MaxBeyond))
		Expect(matrix.Cells[0][0].Beyond).To(Equal(matrix.Cells[0][1].Beyond))
		Expect(matrix.Folds).To(Equal([][]int{{0, 1}}))
		limitIndex := slices.Index(view.TransitLimits, 2)
		Expect(matrix.Within[limitIndex].Have).To(Equal([][]int{{1, 1}}))
		Expect(matrix.Within[limitIndex].Folds).To(Equal([][]int{{0}, {1}}))
	})

	// Each kind of order reaches BER-01 to BER-03 in the days given, the rest
	// of Berlin in a day: the same stores, in the same 4 to 5 days.
	DescribeTable("does not fold at a limit columns whose slow stores differ",
		func(standard, bulky [3]float64, why string) {
			// given
			fixture := newWorld().hub("HUB-01").stores("BER", "DE", 5).
				edge("rest", "HUB-01", except(network.TypeManaged, "BER-01", "BER-02", "BER-03"))
			fixture.timed("rest", 1)
			for i := range 3 {
				store := fmt.Sprintf("BER-%02d", i+1)
				fixture.edge("s"+store, "HUB-01", to(id(store)), onlyFor("standard")).timed("s"+store, standard[i])
				fixture.edge("b"+store, "HUB-01", to(id(store)), onlyFor("bulky")).timed("b"+store, bulky[i])
			}
			fixture.s.OrderProfiles = promise().s.OrderProfiles

			// when
			view := fixture.view()

			// then
			matrix := matrixOf(view, network.KindHub)
			Expect(matrix.Folds).To(Equal([][]int{{0, 1}}))
			Expect(matrix.Within[slices.Index(view.TransitLimits, 2)].Folds).To(Equal([][]int{{0}, {1}}), why)
			Expect(matrix.Within[slices.Index(view.TransitLimits, 5)].Folds).To(Equal([][]int{{0, 1}}))
		},
		Entry("which store is the slow one", [3]float64{4, 5, 1}, [3]float64{5, 4, 1},
			"BER-02 then BER-01 against BER-01 then BER-02"),
		Entry("how slow the same store is", [3]float64{5, 4, 4}, [3]float64{5, 5, 4},
			"BER-02 in four days against five"),
	)

	DescribeTable("does not fold columns that reach the same stores in different times",
		func(bulkyDays *float64, why string) {
			// given
			fixture := newWorld().hub("HUB-01").stores("BER", "DE", 5).
				edge("one", "HUB-01", except(network.TypeManaged, "BER-02")).
				edge("s-two", "HUB-01", to(id("BER-02")), onlyFor("standard")).
				edge("b-two", "HUB-01", to(id("BER-02")), onlyFor("bulky"))
			fixture.timed("one", 1).timed("s-two", 1)
			if bulkyDays != nil {
				fixture.timed("b-two", *bulkyDays)
			}
			fixture.s.OrderProfiles = promise().s.OrderProfiles

			// when
			matrix := matrixOf(fixture.view(), network.KindHub)

			// then
			Expect(matrix.Cells[0][0].Have).To(Equal(matrix.Cells[0][1].Have), "the same stores")
			Expect(matrix.Folds).To(Equal([][]int{{0}, {1}}), why)
		},
		Entry("a slower transit", days(2), "1 day against 1 to 2 days"),
		Entry("a store only an untimed connection reaches", nil, "the same 1 day, but one store untimed"),
	)
})

var _ = Describe("a rendered report's transit filter", func() {
	It("carries the limits and each matrix's counts at them to the page", func() {
		// given
		view := promise().with(promiseConfig(4))

		// when
		page := render(view)

		// then
		data := viewData.FindStringSubmatch(page)[1]
		Expect(data).To(ContainSubstring(`"transitLimits":[1,2,3,4,5]`))
		Expect(data).To(ContainSubstring(`"within":[{"have":`))
		Expect(page).To(ContainSubstring(`"Reached within"`))
	})
})

func (w *world) with(config network.Config) network.View {
	return network.New(&w.s).View(config, network.ViewOptions{})
}

// viewTransitSpecExpectWithin holds one hub's matrix at one limit to the rows
// 'fft network coverage --max-transit-days' gives at that limit.
func viewTransitSpecExpectWithin(graph *network.Network, config network.Config, view network.View,
	matrix network.CoverageMatrix, hub string, limitIndex int, transitLimit float64) {
	GinkgoHelper()
	table, err := graph.MeasureCoverage(config, network.CoverageQuery{
		From: network.ConnectionEnd{Facilities: []string{hub}}, MaxTransitDays: days(transitLimit), Missing: true})
	Expect(err).NotTo(HaveOccurred())
	Expect(table.Rows).To(HaveLen(len(view.Peers) * len(view.Profiles)))
	for _, row := range table.Rows {
		groupIndex, profileIndex := indexOfPeer(view, row.Group), indexOfProfile(view, row.Profile)
		label := fmt.Sprintf("%s within %g, %s %s", hub, transitLimit, row.Group, row.Profile)
		cell := matrix.Cells[groupIndex][profileIndex]
		Expect(matrix.Within[limitIndex].Have[groupIndex][profileIndex]).To(Equal(row.Reached), label)
		// Not reached within the limit: not reached at all, reached
		// only through untimed connections, or only beyond it. The
		// untimed ones are counted, not named.
		named := append(slices.Clone(cell.Missing), beyondStores(cell, matrix.Within[limitIndex].Have[groupIndex][profileIndex])...)
		Expect(row.Missing).To(ContainElements(named), label)
		Expect(row.Missing).To(HaveLen(len(named)+cell.Untimed), label)
	}
}

// viewTransitSpecExpectUntimed holds every cell of a matrix to having no
// transit range and no store beyond a limit.
func viewTransitSpecExpectUntimed(matrix network.CoverageMatrix) {
	GinkgoHelper()
	for _, row := range matrix.Cells {
		for _, cell := range row {
			Expect(cell.Transit).To(BeNil())
			Expect(cell.Beyond).To(BeNil())
		}
	}
}
