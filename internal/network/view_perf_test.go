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
		// given
		DeferCleanup(network.SetWorkers(1))
		_, _, serial := viewOf(midShape)
		restore := network.SetWorkers(max(4, runtime.GOMAXPROCS(0)))
		DeferCleanup(restore)

		// when
		_, _, parallel := viewOf(midShape)

		// then
		Expect(serial.Neighbourhoods).NotTo(BeEmpty())
		Expect(digest(parallel)).To(Equal(digest(serial)))
	})

	It("is the same bytes when the transit walks run in batches smaller than the transit times", func() {
		// given
		DeferCleanup(network.SetWorkers(1))
		_, _, serial := viewOf(midShape)
		// Two at a time: the walks at the transit times need several batches,
		// each folded before the next, so a batch boundary must not show.
		restore := network.SetWorkers(2)
		DeferCleanup(restore)

		// when
		_, _, batched := viewOf(midShape)

		// then
		Expect(digest(batched)).To(Equal(digest(serial)))
	})

	It("is the same bytes every time", func() {
		// given
		_, _, first := viewOf(midShape)

		// when
		_, _, second := viewOf(midShape)

		// then
		Expect(digest(second)).To(Equal(digest(first)))
	})

	It("adds up to what reach lists for every neighbourhood and kind of order, however connections exclude", func() {
		// given
		dimensions := largeShape{suppliers: 250, hubs: 2, stores: 40, profiles: 9, patterns: 12}
		captured, config := largeNetwork(dimensions)
		graph := network.New(captured)

		// when
		// Base's order on one graph: View first, on cold caches, so its concurrent
		// path has to warm them; then reach on the same graph, which also proves
		// View left it intact for whoever is next.
		view := graph.View(config, network.ViewOptions{FFTVersion: "1.2.3"})
		report := graph.Check(config)
		reached := viewSpecReachedTallies(graph, report)

		// then
		Expect(view.Neighbourhoods).NotTo(BeEmpty())
		for label := range view.Neighbourhoods {
			i, ok := graph.Locate(label)
			Expect(ok).To(BeTrue())
			for profileIndex, counted := range report.Profiles {
				viewPerfSpecExpectBundles(view, label, profileIndex, counted.Profile, reached[i][profileIndex])
			}
		}
	})
})

var _ = Describe("a bundle's reason", func() {
	position := regexp.MustCompile(`^context\[\d+\] `)

	DescribeTable("drops the position of the context entry it is about, and nothing else",
		func(why string) {
			// when
			reason := network.BundleReason(why)

			// then
			Expect(reason).To(Equal(position.ReplaceAllString(why, "")))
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

// viewPerfSpecKey tells a neighbourhood's bundles apart.
type viewPerfSpecKey struct {
	kind           network.Kind
	result, reason string
}

// viewPerfSpecTally is what reach lists under one bundle's key.
type viewPerfSpecTally struct {
	count   int
	sources map[string]bool
	transit *network.Transit
}

// viewPerfSpecReached is what reach lists into one facility for one kind of
// order, added up by the key the view bundles it under.
func viewPerfSpecReached(graph *network.Network, report network.Report, facility int, orderProfile network.Profile) map[viewPerfSpecKey]*viewPerfSpecTally {
	want := map[viewPerfSpecKey]*viewPerfSpecTally{}
	for _, row := range graph.ReachTo(facility, orderProfile, report.Roles) {
		bundleKey := viewPerfSpecKey{row.Kind, row.Result, network.BundleReason(row.Reason)}
		expected := want[bundleKey]
		if expected == nil {
			expected = &viewPerfSpecTally{sources: map[string]bool{}}
			want[bundleKey] = expected
		}
		expected.count++
		expected.sources[row.Source] = true
		viewPerfSpecWiden(expected, row.Transit)
	}
	return want
}

// viewPerfSpecWiden stretches a tally's transit range to take in a row's.
func viewPerfSpecWiden(expected *viewPerfSpecTally, transit *network.Transit) {
	if transit == nil {
		return
	}
	if expected.transit == nil {
		expected.transit = &network.Transit{Min: transit.Min, Max: transit.Max}
	}
	expected.transit.Min = min(expected.transit.Min, transit.Min)
	expected.transit.Max = max(expected.transit.Max, transit.Max)
}

// viewPerfSpecExpectBundles holds one neighbourhood's bundles for one kind of
// order to what reach lists.
func viewPerfSpecExpectBundles(view network.View, label string, profileIndex int, orderProfile network.Profile,
	want map[viewPerfSpecKey]*viewPerfSpecTally) {
	GinkgoHelper()
	got := map[viewPerfSpecKey]network.Bundle{}
	for _, bundle := range view.Neighbourhoods[label].Bundles(profileIndex) {
		got[viewPerfSpecKey{bundle.Kind, bundle.Result, bundle.Reason}] = bundle
	}
	Expect(got).To(HaveLen(len(want)), "%s for %s", label, orderProfile)
	for bundleKey, expected := range want {
		Expect(got).To(HaveKey(bundleKey), "%s for %s", label, orderProfile)
		Expect(got[bundleKey].Count).To(Equal(expected.count), "%s for %s: %v", label, orderProfile, bundleKey)
		Expect(got[bundleKey].SourceCount).To(Equal(len(expected.sources)), "%s for %s: %v", label, orderProfile, bundleKey)
		Expect(got[bundleKey].Transit).To(Equal(expected.transit), "%s for %s: %v", label, orderProfile, bundleKey)
	}
}
