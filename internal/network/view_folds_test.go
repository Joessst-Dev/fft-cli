package network_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// expressWorld is two hubs and five Berlin stores. HUB-01 serves every store;
// HUB-02 serves them only for an express order. So the hubs between them
// reach every store for either kind of order, and HUB-02 on its own does not.
func expressWorld() *world {
	w := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 5).
		edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
		edge("h2", "HUB-02", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express"))
	w.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
		{Tags: []network.TagValue{{ID: "orderType", Value: "express"}}, Orders: 2},
	}
	return w
}

var _ = Describe("a view's folded columns", func() {
	It("folds every kind of order into one column where each reaches the same stores in every group", func() {
		v := expressWorld().view()

		Expect(v.Profiles).To(HaveLen(2))
		Expect(matrixOf(v, network.KindHub).Folds).To(Equal([][]int{{0, 1}}))
		Expect(matrixOf(v, network.KindAny).Folds).To(Equal([][]int{{0, 1}}))
	})

	It("keeps apart the kinds of order whose columns differ, per matrix", func() {
		v := expressWorld().view()

		Expect(sourceMatrix(v, "hub:HUB-01").Folds).To(Equal([][]int{{0, 1}}))
		Expect(sourceMatrix(v, "hub:HUB-02").Folds).To(Equal([][]int{{0}, {1}}),
			"HUB-02 reaches the stores for an express order only")
	})

	It("keeps a column apart where one group differs, however many agree", func() {
		v := europe().view()

		Expect(matrixOf(v, network.KindHub).Folds).To(Equal([][]int{{0}, {1}}),
			"a bulky order leaves BER-11 without a hub; every Vienna cell is the same")
		Expect(matrixOf(v, network.KindSupplier).Folds).To(Equal([][]int{{0, 1}}))
	})

	It("keeps apart columns whose missing stores differ past the names a cell holds", func() {
		w := newWorld().hub("HUB-01").stores("PAR", "FR", network.MaxMissing+5).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("PAR-204")},
				not(network.ContextTag, "bulky")).
			edge("h2", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("PAR-205")},
				in(network.ContextTag, "bulky"))
		w.s.OrderProfiles = []network.OrderProfile{
			{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
			{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 2},
		}
		m := matrixOf(w.view(), network.KindAny)
		standard, bulky := m.Cells[0][0], m.Cells[0][1]

		Expect(standard.Have).To(Equal(bulky.Have))
		Expect(standard.Missing).To(Equal(bulky.Missing), "the first MaxMissing stores both miss")
		Expect(standard.More).To(Equal(bulky.More))
		Expect(m.Folds).To(Equal([][]int{{0}, {1}}), "standard misses PAR-205, bulky PAR-204")
	})

	It("names each kind of order in exactly one fold, the folds in the profiles' order", func() {
		v := europe().view()

		Expect(v.Coverage).NotTo(BeEmpty())
		for _, m := range v.Coverage {
			var all []int
			for k, fold := range m.Folds {
				Expect(slices.IsSorted(fold)).To(BeTrue(), m.Source)
				if k > 0 {
					Expect(fold[0]).To(BeNumerically(">", m.Folds[k-1][0]), m.Source)
				}
				all = append(all, fold...)
			}
			slices.Sort(all)
			Expect(all).To(Equal([]int{0, 1}), m.Source)
		}
	})
})
