package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// otherTenant is the same network on another tenant: every platform id differs
// ("id-BER-01" becomes "b-BER-01") and every tenant id is the same.
func otherTenant(snapshot *network.Snapshot) *network.Snapshot {
	GinkgoHelper()
	raw, err := json.Marshal(snapshot)
	Expect(err).NotTo(HaveOccurred())
	out := &network.Snapshot{}
	Expect(json.Unmarshal([]byte(strings.ReplaceAll(string(raw), `"id-`, `"b-`)), out)).To(Succeed())
	return out
}

func facilityOf(snapshot *network.Snapshot, label string) *network.Facility {
	GinkgoHelper()
	for i := range snapshot.Facilities {
		if snapshot.Facilities[i].Label() == label {
			return &snapshot.Facilities[i]
		}
	}
	Fail("no facility " + label)
	return nil
}

func edgeOf(snapshot *network.Snapshot, id string) *network.Edge {
	GinkgoHelper()
	for i := range snapshot.Edges {
		if snapshot.Edges[i].ID == id {
			return &snapshot.Edges[i]
		}
	}
	Fail("no edge " + id)
	return nil
}

// whitelistSnapshot is a hub whose one connection names the four stores it
// supplies, by platform id.
func whitelistSnapshot() *network.Snapshot {
	snapshot := &network.Snapshot{SchemaVersion: network.SchemaVersion,
		ValueSets: [][]string{{"id-BER-01", "id-BER-02", "id-BER-03", "id-BER-04"}}}
	for _, label := range []string{"HUB-01", "BER-01", "BER-02", "BER-03", "BER-04"} {
		snapshot.Facilities = append(snapshot.Facilities, network.Facility{ID: "id-" + label, TenantFacilityID: label,
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
	}
	snapshot.Edges = []network.Edge{{ID: "whitelist", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged},
		Context: []network.ContextEntry{{Type: network.ContextFacility, Values: 0}}}}
	return snapshot
}

var _ = Describe("fft network diff", func() {
	var (
		harness   *cli
		dir       string
		base      string
		other     string
		cfgFile   string
		baseSnap  *network.Snapshot
		otherSnap *network.Snapshot
	)

	BeforeEach(func() {
		harness = newCLI()
		dir = GinkgoT().TempDir()
		base, other = filepath.Join(dir, "base.json.gz"), filepath.Join(dir, "other.json.gz")
		cfgFile = filepath.Join(dir, network.DefaultConfigFile)
		baseSnap = gappySnapshot()
		otherSnap = otherTenant(baseSnap)
	})

	// save writes the two snapshots as they are now, and runs the diff.
	diff := func(args ...string) int {
		GinkgoHelper()
		Expect(network.Save(base, baseSnap)).To(Succeed())
		Expect(network.Save(other, otherSnap)).To(Succeed())
		cmd := []string{"network", "diff", "--base", base, "--other", other}
		// Naming a config that is not there is an error, as for every network command.
		if _, err := os.Stat(cfgFile); err == nil {
			cmd = append(cmd, "--config", cfgFile)
		}
		return harness.run(append(cmd, args...)...)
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

	It("prints every difference as one table on stdout and exits 0", func() {
		// given
		facilityOf(otherSnap, "BER-03").Status = "OFFLINE"
		edgeOf(otherSnap, "h1").Target.ExcludedFacilities = nil
		edgeOf(otherSnap, "h1").Transit = &network.Transit{Min: 1, Max: 2}

		// when
		exit := diff()

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(Equal([]string{
			"SECTION SUBJECT FIELD BASE OTHER",
			"facility BER-03 status ONLINE OFFLINE",
			"connection HUB-01 -> MANAGED_FACILITY transit - 1-2d",
			"connection HUB-01 -> MANAGED_FACILITY excludedFacilities BER-11 -",
			"reach HUB-01 DE (no tags) reached 10/11 10 untimed 10/10 2d",
			"reach HUB-01 DE (no tags) stores BER-03 BER-11",
		}))
		Expect(harness.errOut()).To(ContainSubstring("Facilities: 1 differ. Connections: 1 source differ. Reach: 1 row differ."))
	})

	It("compares two tenants' snapshots with no id mapping", func() {
		// when
		exit := diff()

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("No differences found."))
	})

	It("lists the facilities a shorter FACILITY list misses, by tenant id", func() {
		// given
		baseSnap, otherSnap = whitelistSnapshot(), otherTenant(whitelistSnapshot())
		otherSnap.ValueSets[0] = []string{"b-BER-01", "b-BER-02"}

		// when
		exit := diff("--fields", "status")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(ContainElements(
			"connection HUB-01 -> MANAGED_FACILITY (FACILITY) context FACILITY BER-03, BER-04 -"))
	})

	It("names source, group, profile and differing stores in a reach row", func() {
		// given
		baseSnap, otherSnap = coverageSnapshot(), otherTenant(coverageSnapshot())
		writeConfig(cfgFile, coverageConfigFile)
		// HUB-01 stops reaching VIE-02 for every kind of order.
		otherSnap.Edges = slicesWithout(otherSnap.Edges, "h1-vie-2")

		// when
		exit := diff()

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(ContainElements(
			"reach HUB-01 AT restock reached 2/2 1d, 1 untimed 1/2 1d",
			"reach HUB-01 AT restock stores VIE-02 -",
			"reach HUB-01 AT express reached 1/2 1 untimed 0/2",
			"reach HUB-01 AT express stores VIE-02 -",
		))
	})

	It("folds profiles with the same difference into every profile", func() {
		// given
		baseSnap, otherSnap = coverageSnapshot(), otherTenant(coverageSnapshot())
		writeConfig(cfgFile, coverageConfigFile)
		edgeOf(otherSnap, "h2").Transit = &network.Transit{Min: 1, Max: 1}

		// when
		exit := diff()

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(Equal([]string{
			"SECTION SUBJECT FIELD BASE OTHER",
			"connection HUB-02 -> MANAGED_FACILITY transit 3-4d 1d",
			"reach HUB-02 AT every profile reached 2/2 4d 2/2 1d",
			"reach HUB-02 DE every profile reached 3/3 4d 3/3 1d",
		}))
	})

	It("uses --config's roles and declared profiles on both sides", func() {
		// given
		baseSnap, otherSnap = coverageSnapshot(), otherTenant(coverageSnapshot())
		writeConfig(cfgFile, coverageConfigFile)
		edgeOf(otherSnap, "h2").Transit = &network.Transit{Min: 1, Max: 1}

		// when
		exit := diff("--from", "HUB-02", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var snapshotDiff network.SnapshotDiff
		Expect(json.Unmarshal([]byte(harness.out()), &snapshotDiff)).To(Succeed())
		Expect(snapshotDiff.Reach).To(HaveLen(4), "two groups, and the two declared kinds of order, not the inferred ones")
		Expect(snapshotDiff.Reach[0].Profile).To(Equal("restock"))
		Expect(snapshotDiff.Reach[1].Profile).To(Equal("express"))
		Expect(harness.errOut()).To(ContainSubstring("Config " + cfgFile))
	})

	It("gives every difference with both sides' values under -o json", func() {
		// given
		baseSnap, otherSnap = whitelistSnapshot(), otherTenant(whitelistSnapshot())
		otherSnap.ValueSets[0] = []string{"b-BER-01", "b-BER-02"}
		facilityOf(otherSnap, "BER-04").Status = "OFFLINE"

		// when
		// No hub reaches five stores, so the network has none to infer: name it.
		exit := diff("--from", "HUB-01", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var doc map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &doc)).To(Succeed())
		Expect(doc).To(HaveKey("base"))
		Expect(doc).To(HaveKey("other"))
		Expect(doc["facilities"]).To(Equal([]any{map[string]any{"facility": "BER-04", "change": "changed",
			"fields": []any{map[string]any{"field": "status", "base": "ONLINE", "other": "OFFLINE"}}}}))
		firstConnection := doc["connections"].([]any)[0].(map[string]any)
		Expect(firstConnection).To(And(HaveKeyWithValue("source", "HUB-01"), HaveKeyWithValue("base", 1.0), HaveKeyWithValue("other", 1.0)))
		change := firstConnection["connections"].([]any)[0].(map[string]any)
		Expect(change).To(HaveKeyWithValue("change", "changed"))
		Expect(change["base"].(map[string]any)["context"]).To(Equal([]any{map[string]any{"type": "FACILITY",
			"values": []any{"BER-01", "BER-02", "BER-03", "BER-04"}}}))
		Expect(change["other"].(map[string]any)["context"]).To(Equal([]any{map[string]any{"type": "FACILITY",
			"values": []any{"BER-01", "BER-02"}}}))
		Expect(change["sets"]).To(Equal([]any{map[string]any{"field": "context FACILITY",
			"onlyBase": []any{"BER-03", "BER-04"}, "onlyOther": []any{}}}))
		reach := doc["reach"].([]any)[0].(map[string]any)
		Expect(reach).To(And(HaveKeyWithValue("source", "HUB-01"), HaveKeyWithValue("group", "DE"),
			HaveKeyWithValue("onlyBase", []any{"BER-03", "BER-04"})))
		Expect(reach["base"]).To(And(HaveKeyWithValue("reached", 4.0), HaveKeyWithValue("size", 4.0)))
		Expect(reach["other"]).To(And(HaveKeyWithValue("reached", 2.0), HaveKeyWithValue("size", 3.0)))
	})

	It("prints the document with empty sections under -o json when nothing differs", func() {
		// when
		exit := diff("-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var doc map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &doc)).To(Succeed(), "an object, not the [] a list command prints")
		Expect(doc).To(And(
			HaveKeyWithValue("facilities", BeEmpty()),
			HaveKeyWithValue("connections", BeEmpty()),
			HaveKeyWithValue("reach", BeEmpty())))
		Expect(harness.out()).To(ContainSubstring(`"facilities": []`))
	})

	It("leaves stdout empty and says so on stderr when nothing differs", func() {
		// when
		exit := diff()

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("No differences found."))
	})

	It("compares --base with the project's current snapshot when --other is left out", func() {
		// given
		harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) { writeJSON(w, http.StatusOK, "{}") })
		current, err := defaultSnapshotPath(&Deps{}, network.Source{Project: config.EphemeralName, BaseURL: os.Getenv(config.EnvBaseURL)})
		Expect(err).NotTo(HaveOccurred())
		Expect(os.MkdirAll(filepath.Dir(current), 0o700)).To(Succeed())
		facilityOf(otherSnap, "BER-03").Status = "OFFLINE"
		Expect(network.Save(base, baseSnap)).To(Succeed())
		Expect(network.Save(current, otherSnap)).To(Succeed())

		// when
		exit := harness.run("network", "diff", "--base", base, "--fields", "status")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(table()).To(ContainElement("facility BER-03 status ONLINE OFFLINE"))
		Expect(harness.errOut()).To(ContainSubstring(current))
	})

	It("says on stderr which scope left connections unread, and does not compare them", func() {
		// given
		otherSnap.Scope = network.ScopeManaged
		otherSnap.Edges = slicesWithout(otherSnap.Edges, "s1")

		// when
		exit := diff()

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("Skipped connections: the other snapshot has --scope managed"))
	})

	// The group is the difference here, not the hub: HUB-01 is measured on both
	// sides, and the note must not say it is measured on one.
	It("does not say a hub is measured on one side only when just a group of stores is missing", func() {
		// given
		baseSnap.Facilities = append(baseSnap.Facilities,
			network.Facility{ID: "id-PAR-01", TenantFacilityID: "PAR-01", Type: network.TypeManaged,
				Status: network.StatusOnline, Country: "FR"})
		otherSnap = otherTenant(gappySnapshot())

		// when
		exit := diff()

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(ContainSubstring("PAR-01"))
		Expect(harness.errOut()).NotTo(ContainSubstring("measured in the"))
	})

	It("exits 2 without --base", func() {
		// when
		exit := harness.run("network", "diff", "--other", other)

		// then
		Expect(exit).To(Equal(exitcode.Usage))
	})

	It("exits 2 on a field it cannot compare, and on an unknown source", func() {
		// given
		Expect(network.Save(base, baseSnap)).To(Succeed())
		Expect(network.Save(other, otherSnap)).To(Succeed())

		// when / then
		Expect(diff("--fields", "colour")).To(Equal(exitcode.Usage))
		Expect(harness.errOut()).To(ContainSubstring("--fields"))
		Expect(diff("--from", "NOPE-01")).To(Equal(exitcode.Usage))
		Expect(diff("--from", "role:depot")).To(Equal(exitcode.Usage))
	})

	It("exits 3 when a snapshot is not there", func() {
		// given
		Expect(network.Save(base, baseSnap)).To(Succeed())

		// when
		missingOther := harness.run("network", "diff", "--base", base, "--other", filepath.Join(dir, "missing.json.gz"))
		missingBase := harness.run("network", "diff", "--base", filepath.Join(dir, "missing.json.gz"), "--other", base)

		// then
		Expect(missingOther).To(Equal(exitcode.Config))
		Expect(missingBase).To(Equal(exitcode.Config))
	})

	It("sends no request", func() {
		// given
		api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) { writeJSON(w, http.StatusOK, "{}") })

		// when
		exit := diff()

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(api.recorded()).To(BeEmpty())
	})
})

// slicesWithout is edges but the one named.
func slicesWithout(edges []network.Edge, id string) []network.Edge {
	out := make([]network.Edge, 0, len(edges))
	for _, edge := range edges {
		if edge.ID != id {
			out = append(out, edge)
		}
	}
	return out
}
