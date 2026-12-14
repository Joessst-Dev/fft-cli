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
	viewOf := func(dimensions largeShape) (*network.Network, network.Config, network.View) {
		GinkgoHelper()
		captured, config := largeNetwork(dimensions)
		graph := network.New(captured)
		return graph, config, graph.View(config, network.ViewOptions{FFTVersion: "1.2.3"})
	}
	digest := func(view network.View) [32]byte {
		GinkgoHelper()
		encoded, err := json.MarshalIndent(view, "", "  ")
		Expect(err).NotTo(HaveOccurred())
		return sha256.Sum256(encoded)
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
		dimensions := largeShape{suppliers: 250, hubs: 2, stores: 40, profiles: 9, patterns: 12}
		graph, config, view := viewOf(dimensions)
		report := graph.Check(config)

		type key struct {
			kind           network.Kind
			result, reason string
		}
		type tally struct {
			count   int
			sources map[string]bool
			transit *network.Transit
		}
		Expect(view.Neighbourhoods).NotTo(BeEmpty())
		for label := range view.Neighbourhoods {
			i, ok := graph.Locate(label)
			Expect(ok).To(BeTrue())
			for profileIndex, counted := range report.Profiles {
				want := map[key]*tally{}
				for _, row := range graph.ReachTo(i, counted.Profile, report.Roles) {
					bundleKey := key{row.Kind, row.Result, network.BundleReason(row.Reason)}
					expected := want[bundleKey]
					if expected == nil {
						expected = &tally{sources: map[string]bool{}}
						want[bundleKey] = expected
					}
					expected.count++
					expected.sources[row.Source] = true
					if row.Transit != nil {
						if expected.transit == nil {
							expected.transit = &network.Transit{Min: row.Transit.Min, Max: row.Transit.Max}
						}
						expected.transit.Min = min(expected.transit.Min, row.Transit.Min)
						expected.transit.Max = max(expected.transit.Max, row.Transit.Max)
					}
				}
				got := map[key]network.Bundle{}
				for _, bundle := range view.Neighbourhoods[label].Bundles(profileIndex) {
					got[key{bundle.Kind, bundle.Result, bundle.Reason}] = bundle
				}
				Expect(got).To(HaveLen(len(want)), "%s for %s", label, counted.Profile)
				for bundleKey, expected := range want {
					Expect(got).To(HaveKey(bundleKey), "%s for %s", label, counted.Profile)
					Expect(got[bundleKey].Count).To(Equal(expected.count), "%s for %s: %v", label, counted.Profile, bundleKey)
					Expect(got[bundleKey].SourceCount).To(Equal(len(expected.sources)), "%s for %s: %v", label, counted.Profile, bundleKey)
					Expect(got[bundleKey].Transit).To(Equal(expected.transit), "%s for %s: %v", label, counted.Profile, bundleKey)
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
