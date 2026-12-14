package network_test

import (
	"errors"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

var _ = Describe("why a view explains a facility", func() {
	// hubless is europe with the hubs kept out of Austria: a gap every Vienna
	// store shares is no outlier, and the supplier still reaches them, so no
	// finding names them, while the hub column's cells list them all.
	hubless := func() *world {
		fixture := europe()
		for i := 1; i <= 10; i++ {
			for edgeIndex := range 2 {
				target := &fixture.s.Edges[edgeIndex].Target
				target.ExcludedFacilities = append(target.ExcludedFacilities, id(fmt.Sprintf("VIE-%02d", i)))
			}
		}
		return fixture
	}

	It("counts the facilities a finding names apart from the stores only a cell lists", func() {
		// when
		// HUB-01's own heatmap misses every store for a bulky order; only
		// BER-11, which HUB-02 misses too, is a finding.
		view := europe().view()

		// then
		Expect(view.Explained).To(Equal(network.ViewExplained{Findings: 1, Cells: 20}))
	})

	It("counts the stores a coverage cell lists that no finding names", func() {
		// when
		view := hubless().view()

		// then
		Expect(view.Explained).To(Equal(network.ViewExplained{Findings: 1, Cells: 20}))
		Expect(view.Neighbourhoods).To(HaveKey("VIE-01"))
	})

	It("counts a facility once, under the first reason it is chosen for, so the counts add up", func() {
		// given
		fixture := hubless()
		graph := network.New(&fixture.s)
		ber11, _ := graph.Locate("BER-11")
		vie1, _ := graph.Locate("VIE-01")
		hub, _ := graph.Locate("HUB-01")

		// when
		view := graph.View(network.DefaultConfig(), network.ViewOptions{Facilities: []int{ber11, vie1, hub}})

		// then
		Expect(view.Explained).To(Equal(network.ViewExplained{Asked: 3, Cells: 19}))
		explained := view.Explained
		Expect(explained.Asked + explained.Findings + explained.Cells).To(Equal(len(view.Neighbourhoods)))
	})

	It("counts only what the cap keeps, and the rest as omitted", func() {
		// given
		fixture := hubless()
		graph := network.New(&fixture.s)
		hub, _ := graph.Locate("HUB-01")

		// when
		view := graph.View(network.DefaultConfig(), network.ViewOptions{Facilities: []int{hub}, MaxFacilities: 2})

		// then
		Expect(view.Explained).To(Equal(network.ViewExplained{Asked: 1, Findings: 1}))
		Expect(view.Omitted).To(Equal(20))
	})
})

var _ = Describe("the facilities a selector picks", func() {
	selected := func(fixture *world, end network.ConnectionEnd) ([]string, error) {
		GinkgoHelper()
		graph := network.New(&fixture.s)
		indices, err := graph.Selected(network.DefaultConfig(), end)
		out := make([]string, len(indices))
		for position, i := range indices {
			out[position] = graph.Facility(i).Label()
		}
		return out, err
	}

	It("are the members of a role", func() {
		// when
		chosen, err := selected(europe(), network.ConnectionEnd{Role: "hub"})

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(chosen).To(Equal([]string{"HUB-01", "HUB-02"}))
	})

	It("are what a selector's fields all match, offline ones included", func() {
		// given
		fixture := europe().facility("OLD-01", network.TypeSupplier, "OFFLINE", "DE")

		// when
		chosen, err := selected(fixture, network.ConnectionEnd{Type: network.TypeSupplier})

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(chosen).To(Equal([]string{"SUP-01", "OLD-01"}))
	})

	DescribeTable("refuses a selector as coverage's --from does",
		func(end network.ConnectionEnd, says string) {
			// when
			_, err := selected(europe(), end)

			// then
			Expect(errors.Is(err, network.ErrBadQuery)).To(BeTrue(), "%v", err)
			Expect(err).To(MatchError(ContainSubstring(says)))
		},
		Entry("a role and a selector", network.ConnectionEnd{Role: "hub", Type: network.TypeSupplier}, "not both"),
		Entry("a role nobody defined", network.ConnectionEnd{Role: "depot"}, `"depot" is neither a built-in role`),
		Entry("a type there is none of", network.ConnectionEnd{Type: "STORE"}, "type must be"),
		Entry("nothing at all", network.ConnectionEnd{}, "name the sources"),
	)
})
