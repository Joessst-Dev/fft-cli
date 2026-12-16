package network_test

import (
	"encoding/json"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// A page carries each distinct set of bundles once; '-o json' prints the View
// itself. These specs hold the page's table to the View it was drawn from: put
// back, the neighbourhoods are the View's own.
var _ = Describe("a report page's neighbourhoods", func() {
	bundle := func(reason string, count int) network.Bundle {
		return network.Bundle{Kind: network.KindHub, Result: "excluded", Reason: reason, Count: count,
			Sources: []string{"HUB-01", "HUB-02"}, SourceCount: 2}
	}
	shared := func() []network.Bundle { return []network.Bundle{bundle("excluded by CON-1", 3), bundle("applies", 5)} }

	// pageOf decodes what the page embeds, with the table and the indexes
	// as they are in the file.
	type embedded struct {
		BundleSets     [][]network.Bundle `json:"bundleSets"`
		Neighbourhoods map[string]struct {
			Sets     []int `json:"sets"`
			Profiles []int `json:"profiles"`
		} `json:"neighbourhoods"`
	}
	pageOf := func(view network.View) embedded {
		GinkgoHelper()
		var page embedded
		Expect(json.Unmarshal([]byte(viewData.FindStringSubmatch(render(view))[1]), &page)).To(Succeed())
		return page
	}

	// view is count neighbourhoods that share one set and each have a set of
	// their own, in different local positions.
	view := func(count int) network.View {
		built := network.View{Neighbourhoods: map[string]network.Neighbourhood{}}
		for i := range count {
			own := []network.Bundle{bundle(fmt.Sprintf("only for store %d", i), i+1)}
			sets := [][]network.Bundle{shared(), own}
			if i%2 == 1 {
				sets = [][]network.Bundle{own, shared()}
			}
			built.Neighbourhoods[fmt.Sprintf("BER-%02d", i)] = network.Neighbourhood{
				Role: network.KindStore, Sets: sets, Profiles: []int{0, 1, 0},
			}
		}
		return built
	}

	It("stores a set that neighbourhoods share once, and each neighbourhood names it by index", func() {
		// when
		page := pageOf(view(6))

		// then
		Expect(page.BundleSets).To(HaveLen(1+6), "the shared set, and one of each store's own")
		for label, neighbourhood := range page.Neighbourhoods {
			Expect(neighbourhood.Sets).To(HaveLen(2), label)
			Expect(neighbourhood.Sets[0]).NotTo(Equal(neighbourhood.Sets[1]), label)
		}
		Expect(page.Neighbourhoods["BER-00"].Sets[0]).To(Equal(page.Neighbourhoods["BER-02"].Sets[0]))
		Expect(page.Neighbourhoods["BER-01"].Sets[1]).To(Equal(page.Neighbourhoods["BER-00"].Sets[0]),
			"the shared set is one entry whichever position a neighbourhood has it at")
	})

	It("keeps each neighbourhood's own sets in their order, so profiles still index them", func() {
		// given
		sample := view(4)

		// when
		page := pageOf(sample)

		// then
		for label, want := range sample.Neighbourhoods {
			got := page.Neighbourhoods[label]
			Expect(got.Profiles).To(Equal(want.Profiles), label)
			Expect(reportInternSpecExpand(page.BundleSets, got.Sets)).To(Equal(want.Sets), "%s with the table put back", label)
		}
	})

	It("numbers the table the same way every time, so one view gives one page", func() {
		// given
		sample := view(8)

		// when
		first := render(sample)
		second := render(sample)

		// then
		Expect(first).To(Equal(second))
	})

	It("tells sets apart by every field of their bundles", func() {
		// given
		first, second := shared(), shared()
		second[1].SourceCount++
		sample := network.View{Neighbourhoods: map[string]network.Neighbourhood{
			"A": {Sets: [][]network.Bundle{first}, Profiles: []int{0}},
			"B": {Sets: [][]network.Bundle{second}, Profiles: []int{0}},
		}}

		// when
		page := pageOf(sample)

		// then
		Expect(page.BundleSets).To(HaveLen(2))
	})

	It("leaves the view it was given as it was", func() {
		// given
		sample := view(3)

		// when
		render(sample)

		// then
		Expect(sample.Neighbourhoods["BER-01"].Sets).To(Equal([][]network.Bundle{{bundle("only for store 1", 2)}, shared()}))
	})

	It("keeps '-o json' expanded: the View marshals with each neighbourhood's sets in full and no table", func() {
		// when
		raw, err := json.Marshal(view(2))

		// then
		Expect(err).NotTo(HaveOccurred())

		var got struct {
			BundleSets *json.RawMessage `json:"bundleSets"`
			Nbs        map[string]struct {
				Sets [][]network.Bundle `json:"sets"`
			} `json:"neighbourhoods"`
		}
		Expect(json.Unmarshal(raw, &got)).To(Succeed())
		Expect(got.BundleSets).To(BeNil())
		Expect(got.Nbs["BER-00"].Sets).To(Equal([][]network.Bundle{shared(), {bundle("only for store 0", 1)}}))
	})

	It("is smaller than the same neighbourhoods stored in full", func() {
		// given
		sample := view(60)
		full, err := json.Marshal(sample)
		Expect(err).NotTo(HaveOccurred())

		// when
		page := render(sample)

		// then
		Expect(len(viewData.FindStringSubmatch(page)[1])).To(BeNumerically("<", len(full)))
	})
})

// reportInternSpecExpand puts a neighbourhood's sets back from the page's
// table, by the indexes the neighbourhood holds.
func reportInternSpecExpand(bundleSets [][]network.Bundle, sets []int) [][]network.Bundle {
	expanded := make([][]network.Bundle, len(sets))
	for i, set := range sets {
		expanded[i] = bundleSets[set]
	}
	return expanded
}
