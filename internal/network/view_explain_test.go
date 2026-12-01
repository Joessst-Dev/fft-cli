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
		w := europe()
		for i := 1; i <= 10; i++ {
			for e := range 2 {
				t := &w.s.Edges[e].Target
				t.ExcludedFacilities = append(t.ExcludedFacilities, id(fmt.Sprintf("VIE-%02d", i)))
			}
		}
		return w
	}

	It("counts the facilities a finding names apart from the stores only a cell lists", func() {
		// HUB-01's own heatmap misses every store for a bulky order; only
		// BER-11, which HUB-02 misses too, is a finding.
		v := europe().view()

		Expect(v.Explained).To(Equal(network.ViewExplained{Findings: 1, Cells: 20}))
	})

	It("counts the stores a coverage cell lists that no finding names", func() {
		v := hubless().view()

		Expect(v.Explained).To(Equal(network.ViewExplained{Findings: 1, Cells: 20}))
		Expect(v.Neighbourhoods).To(HaveKey("VIE-01"))
	})

	It("counts a facility once, under the first reason it is chosen for, so the counts add up", func() {
		w := hubless()
		n := network.New(&w.s)
		ber11, _ := n.Locate("BER-11")
		vie1, _ := n.Locate("VIE-01")
		hub, _ := n.Locate("HUB-01")
		v := n.View(network.DefaultConfig(), network.ViewOptions{Facilities: []int{ber11, vie1, hub}})

		Expect(v.Explained).To(Equal(network.ViewExplained{Asked: 3, Cells: 19}))
		e := v.Explained
		Expect(e.Asked + e.Findings + e.Cells).To(Equal(len(v.Neighbourhoods)))
	})

	It("counts only what the cap keeps, and the rest as omitted", func() {
		w := hubless()
		n := network.New(&w.s)
		hub, _ := n.Locate("HUB-01")
		v := n.View(network.DefaultConfig(), network.ViewOptions{Facilities: []int{hub}, MaxFacilities: 2})

		Expect(v.Explained).To(Equal(network.ViewExplained{Asked: 1, Findings: 1}))
		Expect(v.Omitted).To(Equal(20))
	})
})

var _ = Describe("the facilities a selector picks", func() {
	selected := func(w *world, end network.ConnectionEnd) ([]string, error) {
		GinkgoHelper()
		n := network.New(&w.s)
		idx, err := n.Selected(network.DefaultConfig(), end)
		out := make([]string, len(idx))
		for k, i := range idx {
			out[k] = n.Facility(i).Label()
		}
		return out, err
	}

	It("are the members of a role", func() {
		Expect(selected(europe(), network.ConnectionEnd{Role: "hub"})).To(Equal([]string{"HUB-01", "HUB-02"}))
	})

	It("are what a selector's fields all match, offline ones included", func() {
		w := europe().facility("OLD-01", network.TypeSupplier, "OFFLINE", "DE")

		Expect(selected(w, network.ConnectionEnd{Type: network.TypeSupplier})).To(Equal([]string{"SUP-01", "OLD-01"}))
	})

	DescribeTable("refuses a selector as coverage's --from does",
		func(end network.ConnectionEnd, says string) {
			_, err := selected(europe(), end)

			Expect(errors.Is(err, network.ErrBadQuery)).To(BeTrue(), "%v", err)
			Expect(err).To(MatchError(ContainSubstring(says)))
		},
		Entry("a role and a selector", network.ConnectionEnd{Role: "hub", Type: network.TypeSupplier}, "not both"),
		Entry("a role nobody defined", network.ConnectionEnd{Role: "depot"}, `"depot" is neither a built-in role`),
		Entry("a type there is none of", network.ConnectionEnd{Type: "STORE"}, "type must be"),
		Entry("nothing at all", network.ConnectionEnd{}, "name the sources"),
	)
})
