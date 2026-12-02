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
	pageOf := func(v network.View) embedded {
		GinkgoHelper()
		var e embedded
		Expect(json.Unmarshal([]byte(viewData.FindStringSubmatch(render(v))[1]), &e)).To(Succeed())
		return e
	}

	// view is n neighbourhoods that share one set and each have a set of
	// their own, in different local positions.
	view := func(n int) network.View {
		v := network.View{Neighbourhoods: map[string]network.Neighbourhood{}}
		for i := range n {
			own := []network.Bundle{bundle(fmt.Sprintf("only for store %d", i), i+1)}
			sets := [][]network.Bundle{shared(), own}
			if i%2 == 1 {
				sets = [][]network.Bundle{own, shared()}
			}
			v.Neighbourhoods[fmt.Sprintf("BER-%02d", i)] = network.Neighbourhood{
				Role: network.KindStore, Sets: sets, Profiles: []int{0, 1, 0},
			}
		}
		return v
	}

	It("stores a set that neighbourhoods share once, and each neighbourhood names it by index", func() {
		e := pageOf(view(6))

		Expect(e.BundleSets).To(HaveLen(1+6), "the shared set, and one of each store's own")
		for label, n := range e.Neighbourhoods {
			Expect(n.Sets).To(HaveLen(2), label)
			Expect(n.Sets[0]).NotTo(Equal(n.Sets[1]), label)
		}
		Expect(e.Neighbourhoods["BER-00"].Sets[0]).To(Equal(e.Neighbourhoods["BER-02"].Sets[0]))
		Expect(e.Neighbourhoods["BER-01"].Sets[1]).To(Equal(e.Neighbourhoods["BER-00"].Sets[0]),
			"the shared set is one entry whichever position a neighbourhood has it at")
	})

	It("keeps each neighbourhood's own sets in their order, so profiles still index them", func() {
		v := view(4)
		e := pageOf(v)

		for label, want := range v.Neighbourhoods {
			got := e.Neighbourhoods[label]
			Expect(got.Profiles).To(Equal(want.Profiles), label)
			expanded := make([][]network.Bundle, len(got.Sets))
			for i, k := range got.Sets {
				expanded[i] = e.BundleSets[k]
			}
			Expect(expanded).To(Equal(want.Sets), "%s with the table put back", label)
		}
	})

	It("numbers the table the same way every time, so one view gives one page", func() {
		v := view(8)

		Expect(render(v)).To(Equal(render(v)))
	})

	It("tells sets apart by every field of their bundles", func() {
		a, b := shared(), shared()
		b[1].SourceCount++
		v := network.View{Neighbourhoods: map[string]network.Neighbourhood{
			"A": {Sets: [][]network.Bundle{a}, Profiles: []int{0}},
			"B": {Sets: [][]network.Bundle{b}, Profiles: []int{0}},
		}}

		Expect(pageOf(v).BundleSets).To(HaveLen(2))
	})

	It("leaves the view it was given as it was", func() {
		v := view(3)
		render(v)

		Expect(v.Neighbourhoods["BER-01"].Sets).To(Equal([][]network.Bundle{{bundle("only for store 1", 2)}, shared()}))
	})

	It("keeps '-o json' expanded: the View marshals with each neighbourhood's sets in full and no table", func() {
		raw, err := json.Marshal(view(2))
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
		v := view(60)
		full, err := json.Marshal(v.Neighbourhoods)
		Expect(err).NotTo(HaveOccurred())
		e, err := json.Marshal(pageOf(v))
		Expect(err).NotTo(HaveOccurred())

		Expect(len(e)).To(BeNumerically("<", len(full)))
	})
})
