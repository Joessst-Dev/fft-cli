package network_test

import (
	"crypto/sha256"
	"encoding/json"
	"regexp"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// midShape is big enough to have thousands of connections in hundreds of edge
// classes, a restricted fifth of the stores and every kind of context a report
// bundles, and small enough to render in a spec.
var midShape = largeShape{suppliers: 1500, hubs: 3, stores: 90, profiles: 12, patterns: 20}

var _ = Describe("a large network's view", func() {
	viewOf := func(sh largeShape) (*network.Network, network.Config, network.View) {
		GinkgoHelper()
		s, cfg := largeNetwork(sh)
		n := network.New(s)
		return n, cfg, n.View(cfg, network.ViewOptions{FFTVersion: "1.2.3"})
	}
	digest := func(v network.View) [32]byte {
		GinkgoHelper()
		b, err := json.MarshalIndent(v, "", "  ")
		Expect(err).NotTo(HaveOccurred())
		return sha256.Sum256(b)
	}

	It("is the same bytes whether its work is spread over many goroutines or done by one", func() {
		DeferCleanup(network.SetWorkers(1))
		_, _, serial := viewOf(midShape)
		restore := network.SetWorkers(max(4, runtime.GOMAXPROCS(0)))
		DeferCleanup(restore)
		_, _, parallel := viewOf(midShape)

		Expect(serial.Neighbourhoods).NotTo(BeEmpty())
		Expect(digest(parallel)).To(Equal(digest(serial)))
	})

	It("is the same bytes when the transit walks run in batches smaller than the transit times", func() {
		DeferCleanup(network.SetWorkers(1))
		_, _, serial := viewOf(midShape)
		// Two at a time: the walks at the transit times need several batches,
		// each folded before the next, so a batch boundary must not show.
		restore := network.SetWorkers(2)
		DeferCleanup(restore)
		_, _, batched := viewOf(midShape)

		Expect(digest(batched)).To(Equal(digest(serial)))
	})

	It("is the same bytes every time", func() {
		_, _, first := viewOf(midShape)
		_, _, second := viewOf(midShape)

		Expect(digest(second)).To(Equal(digest(first)))
	})

	It("adds up to what reach lists for every neighbourhood and kind of order, however connections exclude", func() {
		sh := largeShape{suppliers: 250, hubs: 2, stores: 40, profiles: 9, patterns: 12}
		n, cfg, v := viewOf(sh)
		r := n.Check(cfg)

		type key struct {
			kind           network.Kind
			result, reason string
		}
		type tally struct {
			count   int
			sources map[string]bool
			transit *network.Transit
		}
		Expect(v.Neighbourhoods).NotTo(BeEmpty())
		for label := range v.Neighbourhoods {
			i, ok := n.Locate(label)
			Expect(ok).To(BeTrue())
			for k, pc := range r.Profiles {
				want := map[key]*tally{}
				for _, row := range n.ReachTo(i, pc.Profile, r.Roles) {
					bk := key{row.Kind, row.Result, network.BundleReason(row.Reason)}
					t := want[bk]
					if t == nil {
						t = &tally{sources: map[string]bool{}}
						want[bk] = t
					}
					t.count++
					t.sources[row.Source] = true
					if row.Transit != nil {
						if t.transit == nil {
							t.transit = &network.Transit{Min: row.Transit.Min, Max: row.Transit.Max}
						}
						t.transit.Min = min(t.transit.Min, row.Transit.Min)
						t.transit.Max = max(t.transit.Max, row.Transit.Max)
					}
				}
				got := map[key]network.Bundle{}
				for _, b := range v.Neighbourhoods[label].Bundles(k) {
					got[key{b.Kind, b.Result, b.Reason}] = b
				}
				Expect(got).To(HaveLen(len(want)), "%s for %s", label, pc.Profile)
				for bk, w := range want {
					Expect(got).To(HaveKey(bk), "%s for %s", label, pc.Profile)
					Expect(got[bk].Count).To(Equal(w.count), "%s for %s: %v", label, pc.Profile, bk)
					Expect(got[bk].SourceCount).To(Equal(len(w.sources)), "%s for %s: %v", label, pc.Profile, bk)
					Expect(got[bk].Transit).To(Equal(w.transit), "%s for %s: %v", label, pc.Profile, bk)
				}
			}
		}
	})
})

var _ = Describe("a bundle's reason", func() {
	position := regexp.MustCompile(`^context\[\d+\] `)

	DescribeTable("drops the position of the context entry it is about, and nothing else",
		func(why string) {
			Expect(network.BundleReason(why)).To(Equal(position.ReplaceAllString(why, "")))
		},
		Entry("an entry", "context[0] TAG_REFERENCE NOT: the order carries bulky"),
		Entry("a late entry", "context[12] CATEGORY: the order line is in category HAZMAT"),
		Entry("no position", "the target's excludedFacilityRefs lists it"),
		Entry("no digits", "context[] oops"),
		Entry("not at the start", "see context[1] oops"),
		Entry("no closing bracket", "context[1 oops"),
		Entry("no space", "context[1]oops"),
		Entry("a position, then another", "context[1] context[2] x"),
		Entry("nothing", ""),
		Entry("only the position", "context[3] "),
	)
})
