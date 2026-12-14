package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// coverageSnapshot is two hubs over three German and two Austrian stores, for two
// kinds of order:
//
//	HUB-01, restock: every store but VIE-02 in a day; VIE-02, with no transit time
//	HUB-01, express: BER-01 in a day, BER-02 in two; VIE-02, with no transit time
//	HUB-02, either:  every store in four days
func coverageSnapshot() *network.Snapshot {
	snapshot := &network.Snapshot{SchemaVersion: network.SchemaVersion, CreatedAt: time.Now().Add(-time.Hour),
		ValueSets: [][]string{{"restock"}, {"express"}}}
	for _, outlet := range []struct{ label, country string }{
		{"HUB-01", "DE"}, {"HUB-02", "DE"}, {"BER-01", "DE"}, {"BER-02", "DE"}, {"BER-03", "DE"}, {"VIE-01", "AT"}, {"VIE-02", "AT"},
	} {
		snapshot.Facilities = append(snapshot.Facilities, network.Facility{ID: "id-" + outlet.label, TenantFacilityID: outlet.label,
			Type: network.TypeManaged, Status: network.StatusOnline, Country: outlet.country})
	}
	for _, i := range []int{5, 6} {
		snapshot.Facilities[i].CustomAttributes = json.RawMessage(`{"kind":"outlet"}`)
	}
	tag := func(set int) []network.ContextEntry {
		return []network.ContextEntry{{Type: network.ContextTag, Values: set}}
	}
	managed := network.Target{Type: network.TypeManaged}
	snapshot.Edges = []network.Edge{
		{ID: "h1-restock", Source: "id-HUB-01", Context: tag(0), Transit: &network.Transit{Min: 1, Max: 1},
			Target: network.Target{Type: network.TypeManaged, ExcludedFacilities: []string{"id-VIE-02"}}},
		{ID: "h1-express-1", Source: "id-HUB-01", Context: tag(1), Transit: &network.Transit{Min: 1, Max: 1},
			Target: network.Target{Type: network.TypeManaged, FacilityRef: "id-BER-01"}},
		{ID: "h1-express-2", Source: "id-HUB-01", Context: tag(1), Transit: &network.Transit{Min: 2, Max: 2},
			Target: network.Target{Type: network.TypeManaged, FacilityRef: "id-BER-02"}},
		{ID: "h1-vie-2", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged, FacilityRef: "id-VIE-02"}},
		{ID: "h2", Source: "id-HUB-02", Target: managed, Transit: &network.Transit{Min: 3, Max: 4}},
	}
	return snapshot
}

const coverageConfigFile = `version: 1
roles:
  hub:
    facilities: [HUB-01, HUB-02]
  outlet: {where: {customAttributes.kind: outlet}}
profiles:
  from: declared
  declared:
    - {name: restock, tags: {orderType: restock}}
    - {name: express, tags: {orderType: express}}
`

var _ = Describe("fft network coverage", func() {
	var (
		harness  *cli
		dir      string
		snapshot string
		config   string
	)

	BeforeEach(func() {
		harness = newCLI()
		dir = GinkgoT().TempDir()
		snapshot = filepath.Join(dir, "s.json.gz")
		config = filepath.Join(dir, network.DefaultConfigFile)
		Expect(network.Save(snapshot, coverageSnapshot())).To(Succeed())
		writeConfig(config, coverageConfigFile)
	})

	coverage := func(args ...string) int {
		return harness.run(append([]string{"network", "coverage", "--snapshot", snapshot, "--config", config}, args...)...)
	}

	// table is stdout with each run of spaces squeezed to one, which is what the
	// tabwriter's alignment is made of.
	spaces := regexp.MustCompile(` {2,}`)
	table := func() []string {
		var lines []string
		for _, line := range strings.Split(strings.TrimRight(harness.out(), "\n"), "\n") {
			lines = append(lines, strings.TrimSpace(spaces.ReplaceAllString(line, " ")))
		}
		return lines
	}

	It("prints one row per source, group and profile, and exits 0", func() {
		// when
		exit := coverage("--from", "role:hub")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(Equal([]string{
			"SOURCE GROUP PROFILE REACHED TRANSIT",
			"HUB-01 DE restock 3/3 1d",
			"HUB-01 DE express 2/3 1-2d",
			"HUB-01 AT restock 2/2 1d, 1 untimed",
			"HUB-01 AT express 1/2 1 untimed",
			"HUB-02 DE every profile 3/3 4d",
			"HUB-02 AT every profile 2/2 4d",
		}))
	})

	It("names the sources in a list, and takes a limit on the transit time", func() {
		// when
		exit := coverage("--from", "HUB-01,HUB-02", "--max-transit-days", "1")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(Equal([]string{
			"SOURCE GROUP PROFILE REACHED TRANSIT",
			"HUB-01 DE restock 3/3 1d",
			"HUB-01 DE express 1/3 1d",
			"HUB-01 AT restock 1/2 1d",
			"HUB-01 AT express 0/2 -",
			"HUB-02 DE every profile 0/3 -",
			"HUB-02 AT every profile 0/2 -",
		}))
	})

	It("folds profiles with identical rows into 'every profile'", func() {
		// when
		exit := coverage("--from", "HUB-02")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(ContainElements(
			"HUB-02 DE every profile 3/3 4d",
			"HUB-02 AT every profile 2/2 4d"))
		Expect(harness.out()).NotTo(ContainSubstring("restock"))
	})

	It("names the profile alone when there is only one to fold", func() {
		// when
		exit := coverage("--from", "HUB-02", "--profiles", "orderType=express")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(Equal([]string{
			"SOURCE GROUP PROFILE REACHED TRANSIT",
			"HUB-02 DE express 3/3 4d",
			"HUB-02 AT express 2/2 4d",
		}))
	})

	It("writes one JSON record per source, group and profile, unfolded", func() {
		// when
		exit := coverage("--from", "role:hub", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var rows []map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &rows)).To(Succeed())
		Expect(rows).To(HaveLen(2*2*2), "HUB-02's identical rows are one in the table, two here")
		Expect(rows[1]).To(Equal(map[string]any{
			"source": "HUB-01", "group": "DE", "profile": "orderType=express", "name": "express",
			"reached": 2.0, "size": 3.0, "transit": map[string]any{"minTransitDays": 1.0, "maxTransitDays": 2.0},
		}))
		Expect(rows[3]).To(HaveKeyWithValue("untimed", 1.0))
		Expect(rows[3]).NotTo(HaveKey("transit"))
	})

	It("lists the missing stores with --missing", func() {
		// when
		exit := coverage("--from", "role:hub", "--missing")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(Equal([]string{
			"SOURCE GROUP PROFILE REACHED TRANSIT MISSING",
			"HUB-01 DE restock 3/3 1d -",
			"HUB-01 DE express 2/3 1-2d BER-03",
			"HUB-01 AT restock 2/2 1d, 1 untimed -",
			"HUB-01 AT express 1/2 1 untimed VIE-01",
			"HUB-02 DE every profile 3/3 4d -",
			"HUB-02 AT every profile 2/2 4d -",
		}))
	})

	It("names the first stores of a long list of missing ones, and counts the rest", func() {
		// given
		fixture := coverageSnapshot()
		for i := 0; i < 12; i++ {
			label := "SHOP-" + string(rune('A'+i))
			fixture.Facilities = append(fixture.Facilities, network.Facility{ID: "id-" + label, TenantFacilityID: label,
				Type: network.TypeManaged, Status: network.StatusOnline, Country: "FR"})
		}
		Expect(network.Save(snapshot, fixture)).To(Succeed())

		// when
		exit := coverage("--from", "HUB-01", "--for", "address.country=FR", "--missing", "--profiles", "orderType=express")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()[1]).To(Equal("HUB-01 FR express 0/12 - " +
			"SHOP-A, SHOP-B, SHOP-C, SHOP-D, SHOP-E, SHOP-F, SHOP-G, SHOP-H, SHOP-I, SHOP-J +2 more"))
	})

	It("reads declared profiles and custom roles from --config", func() {
		// when
		exit := coverage("--from", "role:hub", "--for", "role:outlet", "--by", "address.country", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var rows []network.CoverageRow
		Expect(json.Unmarshal([]byte(harness.out()), &rows)).To(Succeed())
		Expect(rows).To(HaveLen(2 * 1 * 2))
		for _, row := range rows {
			Expect(row.Group).To(Equal("AT"), "the outlets are the two Austrian stores")
			Expect(row.Name).To(BeElementOf("restock", "express"))
		}
		Expect(harness.errOut()).To(ContainSubstring("Order profiles: 2, as the config declares them."))
		Expect(harness.errOut()).To(ContainSubstring("Targets: role outlet, 2 in 1 group by address.country: AT 2."))
	})

	It("reads the roles and declared profiles of a base the config extends", func() {
		// given
		writeConfig(filepath.Join(dir, "base.yaml"), coverageConfigFile)
		writeConfig(config, "version: 1\nextends: base.yaml\n")

		// when
		exit := coverage("--from", "role:hub", "--profiles", "orderType=express")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(Equal([]string{
			"SOURCE GROUP PROFILE REACHED TRANSIT",
			"HUB-01 DE express 2/3 1-2d",
			"HUB-01 AT express 1/2 1 untimed",
			"HUB-02 DE express 3/3 4d",
			"HUB-02 AT express 2/2 4d",
		}))
		Expect(harness.errOut()).To(ContainSubstring("Order profiles: 2, as the config declares them (1 of them match --profiles)."))
	})

	It("works without a config, naming the profiles the snapshot has", func() {
		// when / then
		Expect(harness.run("network", "coverage", "--snapshot", snapshot, "--from", "HUB-02", "--config", filepath.Join(dir, "none.yaml"))).
			To(Equal(exitcode.Config), "a --config that is named must exist")

		Expect(harness.run("network", "coverage", "--snapshot", snapshot, "--from", "HUB-02", "-o", "json")).To(Equal(exitcode.OK))
		var rows []network.CoverageRow
		Expect(json.Unmarshal([]byte(harness.out()), &rows)).To(Succeed())
		Expect(rows).NotTo(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("one per tag value a connection asks for (the snapshot has no routed orders)"))
	})

	It("matches the expect findings of the equivalent fft-network.yaml", func() {
		// given
		Expect(coverage("--from", "HUB-01", "--for", "address.country=DE", "--profiles", "orderType=express",
			"--max-transit-days", "1", "--missing", "-o", "json")).To(Equal(exitcode.OK))
		var rows []network.CoverageRow
		Expect(json.Unmarshal([]byte(harness.out()), &rows)).To(Succeed())
		Expect(rows).To(HaveLen(1))

		writeConfig(config, coverageConfigFile+`expect:
  - name: equivalent
    for: {role: store, where: {address.country: DE}}
    profiles: [{orderType: express}]
    reachableFrom: {facilities: [HUB-01], atLeast: 1, maxTransitDays: 1}
`)

		// when
		exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.ProblemsFound))
		var findings []network.Finding
		Expect(json.Unmarshal([]byte(harness.out()), &findings)).To(Succeed())
		subjects := []string{}
		for _, finding := range findings {
			subjects = append(subjects, finding.Subject)
		}

		Expect(rows[0].Size - rows[0].Reached).To(Equal(len(findings)))
		Expect(rows[0].Missing).To(ConsistOf(subjects))
		Expect(subjects).To(ConsistOf("BER-02", "BER-03"))
	})

	It("keeps stdout to data: the notes go to stderr", func() {
		// when
		exit := coverage("--from", "role:hub", "--max-transit-days", "2")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		for _, line := range table() {
			Expect(line).NotTo(MatchRegexp(`^(Sources|Targets|Order profiles|Counting|Warning)`), "a note on stdout")
		}
		Expect(harness.errOut()).To(ContainSubstring("Sources: role hub, 2 facilities."))
		Expect(harness.errOut()).To(ContainSubstring("Targets: role store, 5 in 2 groups by address.country: DE 3, AT 2."))
		Expect(harness.errOut()).To(ContainSubstring(
			"Counting connections with a transit time of at most 2 days; one without a transit time does not count."))
	})

	It("lists the sources by name when they were selected, and warns about the offline ones", func() {
		// given
		fixture := coverageSnapshot()
		fixture.Facilities = append(fixture.Facilities, network.Facility{ID: "id-OLD-01", TenantFacilityID: "OLD-01",
			Type: network.TypeManaged, Status: "OFFLINE", Country: "DE"})
		Expect(network.Save(snapshot, fixture)).To(Succeed())

		// when
		exit := coverage("--from", "HUB-01,OLD-01", "--profiles", "orderType=restock")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("Sources: 1 facility: HUB-01."))
		Expect(harness.errOut()).To(ContainSubstring("Warning: 1 selected source offline and has no rows: OLD-01."))
		Expect(table()).To(HaveLen(1 + 2))
	})

	It("prints [] and exits 0 when nothing is left to measure", func() {
		// given
		fixture := coverageSnapshot()
		fixture.Scope = network.ScopeManaged
		fixture.Facilities = append(fixture.Facilities, network.Facility{ID: "id-SUP-01", TenantFacilityID: "SUP-01",
			Type: network.TypeSupplier, Status: network.StatusOnline, Country: "DE"})
		Expect(network.Save(snapshot, fixture)).To(Succeed())

		// when
		exit := coverage("--from", "SUP-01", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(strings.TrimSpace(harness.out())).To(Equal("[]"))
		Expect(harness.errOut()).To(ContainSubstring("--scope managed"))
	})

	It("sends no request", func() {
		// given
		tenant := harness.fakeTenant(func(http.ResponseWriter, *http.Request, []byte) {})

		// when
		exit := coverage("--from", "role:hub")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(tenant.calls).To(BeEmpty())
	})

	DescribeTable("refuses what it cannot use",
		func(message string, args ...string) {
			// when
			exit := coverage(args...)

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring(message))
			Expect(harness.out()).To(BeEmpty())
		},
		Entry("no sources", "--from is required"),
		Entry("a facility the snapshot does not have", "NOPE-01 is not a facility in the snapshot",
			"--from", "HUB-01,NOPE-01"),
		Entry("a role nobody defined", `the role "nope" is neither a built-in role`, "--from", "role:nope"),
		Entry("an empty role", "name exactly one role", "--from", "role:"),
		Entry("a role mixed with a selector", "not both", "--from", "role:hub,address.country=DE"),
		Entry("grouping by group", `by "group"`, "--from", "role:hub", "--by", "group"),
		Entry("grouping by an unknown field", "address.city", "--from", "role:hub", "--by", "address.city"),
		Entry("a source field that does not exist", `unknown field "city"`, "--from", "city=Berlin"),
		Entry("a --for that is no role and no field", "want role:<name> or <field>=<value>",
			"--from", "role:hub", "--for", "BER-01"),
		Entry("profiles that are not id=value", "want id=value", "--from", "role:hub", "--profiles", "express"),
		Entry("a tag named twice in one matcher", "orderType is named twice",
			"--from", "role:hub", "--profiles", "orderType=express,orderType=restock"),
		Entry("profiles that match none", "orderType=restock; orderType=express",
			"--from", "role:hub", "--profiles", "orderType=bulky"),
		Entry("a negative transit limit", "0 or more", "--from", "role:hub", "--max-transit-days", "-1"),
	)

	It("exits 3 when a named --config is missing", func() {
		// when
		exit := harness.run("network", "coverage", "--snapshot", snapshot, "--from", "role:hub",
			"--config", filepath.Join(dir, "gone.yaml"))

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(BeEmpty())
	})
})

// writeConfig writes an fft-network.yaml for a spec.
func writeConfig(path, text string) {
	GinkgoHelper()
	Expect(os.WriteFile(path, []byte(text), 0o600)).To(Succeed())
}

var _ = Describe("fft network coverage: a declared profile naming a category by tenantCategoryId", func() {
	var (
		harness  *cli
		dir      string
		snapshot string
	)

	BeforeEach(func() {
		harness = newCLI()
		dir = GinkgoT().TempDir()
		snapshot = filepath.Join(dir, "s.json.gz")
		Expect(network.Save(snapshot, categorySnapshot(true))).To(Succeed())
	})

	// config declares a hazmat and a bulky profile, the categories written as given.
	config := func(hazmat, bulky string) string {
		GinkgoHelper()
		path := filepath.Join(dir, "fft-network.yaml")
		writeConfig(path, "version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n"+
			"profiles:\n  from: declared\n  declared:\n"+
			"    - {name: Hazmat, categories: ["+hazmat+"]}\n"+
			"    - {name: Bulky, categories: ["+bulky+"]}\n")
		return path
	}

	cover := func(path string) int {
		GinkgoHelper()
		return harness.run("network", "coverage", "--snapshot", snapshot, "--config", path,
			"--from", "HUB-01", "--for", "address.country=DE", "-o", "json")
	}

	It("counts the target against the resolved profile, exactly as the platform id does", func() {
		// given
		Expect(cover(config(hazmatID, bulkyID))).To(Equal(exitcode.OK), harness.errOut())
		want := harness.out()

		harness = newCLI()

		// when
		exit := cover(config("tenant:dangerous-goods", "{tenantCategoryId: bulky-goods}"))

		// then
		Expect(exit).To(Equal(exitcode.OK))
		// Unresolved, the string would match no connection and every profile would read 0.
		Expect(harness.out()).To(Equal(want))
		var rows []network.CoverageRow
		Expect(json.Unmarshal([]byte(harness.out()), &rows)).To(Succeed())
		reached := map[string]int{}
		for _, row := range rows {
			reached[row.Name] = row.Reached
		}
		Expect(reached).To(HaveKeyWithValue("Hazmat", 1))
		Expect(reached).To(HaveKeyWithValue("Bulky", 0))
	})

	It("exits 3 with nothing on stdout when a reference matches no item category", func() {
		// when
		exit := cover(config("tenant:dangerous-good", "tenant:bulky-goods"))

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("no item category in the snapshot has the tenantCategoryId dangerous-good"))
	})
})
