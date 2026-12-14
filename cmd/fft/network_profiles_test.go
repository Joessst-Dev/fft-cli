package main

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// scopedSnapshot is a store a hub reaches within a day for restock orders and
// in three days for online orders, with both kinds of order routed.
func scopedSnapshot() *network.Snapshot {
	tag := func(value string) []network.TagValue { return []network.TagValue{{ID: "orderType", Value: value}} }
	return &network.Snapshot{
		SchemaVersion: network.SchemaVersion,
		Facilities: []network.Facility{
			{ID: "id-HUB-01", TenantFacilityID: "HUB-01", Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"},
			{ID: "id-BER-01", TenantFacilityID: "BER-01", Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"},
		},
		ValueSets: [][]string{{"restock"}, {"online"}},
		Edges: []network.Edge{
			{ID: "restock", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged, FacilityRef: "id-BER-01"},
				Context: []network.ContextEntry{{Type: network.ContextTag, Values: 0}}, Transit: &network.Transit{Min: 1, Max: 1}},
			{ID: "online", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged},
				Context: []network.ContextEntry{{Type: network.ContextTag, Values: 1}}, Transit: &network.Transit{Min: 2, Max: 3}},
		},
		OrderProfiles: []network.OrderProfile{{Tags: tag("restock"), Orders: 8}, {Tags: tag("online"), Orders: 5}},
	}
}

var _ = Describe("fft network: an expectation scoped to some order profiles", func() {
	var (
		harness  *cli
		snapshot string
		config   string
	)

	BeforeEach(func() {
		harness = newCLI()
		dir := GinkgoT().TempDir()
		snapshot = filepath.Join(dir, "s.json.gz")
		config = filepath.Join(dir, network.DefaultConfigFile)
		Expect(network.Save(snapshot, scopedSnapshot())).To(Succeed())
	})

	write := func(profiles string) {
		GinkgoHelper()
		Expect(os.WriteFile(config, []byte("version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n"+
			"expect:\n  - name: one-day\n    for: {role: store}\n"+profiles+
			"    reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 1}\n"), 0o600)).To(Succeed())
	}

	It("passes when it is scoped to the order type the store serves in time", func() {
		// given
		write("    profiles:\n      - {orderType: restock}\n")

		// when
		exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(BeEmpty())
	})

	It("reports the store, naming the profile it failed for, when it is not scoped", func() {
		// given
		write("")

		// when
		exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect")

		// then
		Expect(exit).To(Equal(exitcode.ProblemsFound))
		Expect(harness.out()).To(MatchRegexp(`(?m)^expect\s+BER-01\s+.*one-day: 0 hubs reach it within 1 days, and at least 1 should$`))
		Expect(harness.out()).To(ContainSubstring("orderType=online"))
		Expect(harness.out()).NotTo(ContainSubstring("orderType=restock"))
	})

	It("lists, when validating against a snapshot, an entry that matches no profile, and exits 3", func() {
		// given
		write("    profiles:\n      - {orderType: transfer}\n")

		// when
		exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(MatchRegexp(`(?m)^9\s+expect\[0\]\.profiles\[0\]\s+matches none of the snapshot's profiles, so this expectation never runs$`))
	})

	It("warns on stderr when a check would silently skip the expectation", func() {
		// given
		write("    profiles:\n      - {orderType: transfer}\n")

		// when
		exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("matches none of the snapshot's profiles, so this expectation never runs"))
	})

	It("rejects an empty entry as a config it cannot use, without a snapshot", func() {
		// given
		write("    profiles:\n      - {}\n")

		// when
		exit := harness.run("network", "config", "validate", "--config", config)

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(ContainSubstring("drop profiles: instead"))
	})
})

var _ = Describe("fft network: a declared profile with a name", func() {
	var (
		harness  *cli
		snapshot string
		config   string
	)

	BeforeEach(func() {
		harness = newCLI()
		dir := GinkgoT().TempDir()
		snapshot = filepath.Join(dir, "s.json.gz")
		config = filepath.Join(dir, network.DefaultConfigFile)
		Expect(network.Save(snapshot, scopedSnapshot())).To(Succeed())
		Expect(os.WriteFile(config, []byte("version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n"+
			"profiles:\n  from: declared\n  declared:\n"+
			"    - {name: Restock, tags: {orderType: restock}}\n"+
			"    - {name: Online parcels, tags: {orderType: online}}\n"+
			"expect:\n  - name: one-day\n    for: {role: store}\n"+
			"    reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 1}\n"), 0o600)).To(Succeed())
	})

	It("shows the name in the check's table instead of the tags", func() {
		// when
		exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect")

		// then
		Expect(exit).To(Equal(exitcode.ProblemsFound))
		Expect(harness.out()).To(MatchRegexp(`(?m)^expect\s+BER-01\s+Online parcels\s+one-day: `))
		Expect(harness.out()).NotTo(ContainSubstring("orderType=online"))
	})

	It("keeps the profile string in -o json, which suppressions and scripts match on", func() {
		// when
		exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.ProblemsFound))
		Expect(harness.out()).To(ContainSubstring(`"orderType=online"`))
		Expect(harness.out()).NotTo(ContainSubstring("Online parcels"))
	})

	It("carries the name beside the profile string in the report's data", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", snapshot, "--config", config, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(MatchRegexp(`"name": "orderType=online",\s+"alias": "Online parcels"`))
		Expect(harness.out()).To(MatchRegexp(`"name": "orderType=restock",\s+"alias": "Restock"`))
	})

	It("refuses two profiles of one name as a config it cannot use", func() {
		// given
		Expect(os.WriteFile(config, []byte("version: 1\nprofiles:\n  from: declared\n  declared:\n"+
			"    - {name: Restock, tags: {orderType: restock}}\n"+
			"    - {name: Restock, tags: {orderType: online}}\n"), 0o600)).To(Succeed())

		// when
		exit := harness.run("network", "config", "validate", "--config", config)

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(ContainSubstring(`"Restock" already names profiles.declared[0]`))
	})
})
