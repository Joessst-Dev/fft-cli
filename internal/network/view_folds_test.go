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
	fixture := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 5).
		edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
		edge("h2", "HUB-02", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express"))
	fixture.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
		{Tags: []network.TagValue{{ID: "orderType", Value: "express"}}, Orders: 2},
	}
	return fixture
}

var _ = Describe("a view's folded columns", func() {
	It("folds every kind of order into one column where each reaches the same stores in every group", func() {
		// when
		view := expressWorld().view()

		// then
		Expect(view.Profiles).To(HaveLen(2))
		Expect(matrixOf(view, network.KindHub).Folds).To(Equal([][]int{{0, 1}}))
		Expect(matrixOf(view, network.KindAny).Folds).To(Equal([][]int{{0, 1}}))
	})

	It("keeps apart the kinds of order whose columns differ, per matrix", func() {
		// when
		view := expressWorld().view()

		// then
		Expect(sourceMatrix(view, "hub:HUB-01").Folds).To(Equal([][]int{{0, 1}}))
		Expect(sourceMatrix(view, "hub:HUB-02").Folds).To(Equal([][]int{{0}, {1}}),
			"HUB-02 reaches the stores for an express order only")
	})

	It("keeps a column apart where one group differs, however many agree", func() {
		// when
		view := europe().view()

		// then
		Expect(matrixOf(view, network.KindHub).Folds).To(Equal([][]int{{0}, {1}}),
			"a bulky order leaves BER-11 without a hub; every Vienna cell is the same")
		Expect(matrixOf(view, network.KindSupplier).Folds).To(Equal([][]int{{0, 1}}))
	})

	It("keeps apart columns whose missing stores differ past the names a cell holds", func() {
		// given
		fixture := newWorld().hub("HUB-01").stores("PAR", "FR", network.MaxMissing+5).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("PAR-204")},
				not(network.ContextTag, "bulky")).
			edge("h2", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("PAR-205")},
				in(network.ContextTag, "bulky"))
		fixture.s.OrderProfiles = []network.OrderProfile{
			{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
			{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 2},
		}

		// when
		view := fixture.view()

		// then
		matrix := matrixOf(view, network.KindAny)
		standard, bulky := matrix.Cells[0][0], matrix.Cells[0][1]
		Expect(standard.Have).To(Equal(bulky.Have))
		Expect(standard.Missing).To(Equal(bulky.Missing), "the first MaxMissing stores both miss")
		Expect(standard.More).To(Equal(bulky.More))
		Expect(matrix.Folds).To(Equal([][]int{{0}, {1}}), "standard misses PAR-205, bulky PAR-204")
	})

	It("names each kind of order in exactly one fold, the folds in the profiles' order", func() {
		// when
		view := europe().view()

		// then
		Expect(view.Coverage).NotTo(BeEmpty())
		for _, matrix := range view.Coverage {
			Expect(viewFoldsSpecProfiles(matrix)).To(Equal([]int{0, 1}), matrix.Source)
		}
	})
})

// viewFoldsSpecProfiles is every kind of order a matrix's folds name, sorted,
// once it has held each fold sorted and the folds in the profiles' order.
func viewFoldsSpecProfiles(matrix network.CoverageMatrix) []int {
	GinkgoHelper()
	var all []int
	for foldIndex, fold := range matrix.Folds {
		Expect(slices.IsSorted(fold)).To(BeTrue(), matrix.Source)
		if foldIndex > 0 {
			Expect(fold[0]).To(BeNumerically(">", matrix.Folds[foldIndex-1][0]), matrix.Source)
		}
		all = append(all, fold...)
	}
	slices.Sort(all)
	return all
}
