package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// laneSnapshot is one store, BER-01, which a supplier reaches so that the other
// rules have nothing to say about it, with eight ordinary connections to customers
// (each with a cut-off and a cost of 5 EUR) and three odd ones: one with no
// cut-off, one that costs nothing, and one that never delivers.
func laneSnapshot() *network.Snapshot {
	s := &network.Snapshot{SchemaVersion: network.SchemaVersion, CreatedAt: time.Now().Add(-time.Hour),
		Facilities: []network.Facility{{ID: "id-BER-01", TenantFacilityID: "BER-01",
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"},
			{ID: "id-SUP-01", TenantFacilityID: "SUP-01", Type: network.TypeSupplier, Status: network.StatusOnline, Country: "DE"}},
		Schedules: []json.RawMessage{
			json.RawMessage(`{"overwrites":[],"weekdays":[{"cutoffConfigurations":[{"time":"12:00"}],"day":"MONDAY"}]}`),
			json.RawMessage(`[{"country":"DE","recurringNonDeliveryWeekdays":` +
				`["MONDAY","TUESDAY","WEDNESDAY","THURSDAY","FRIDAY","SATURDAY","SUNDAY"]}]`),
		},
	}
	cutoff, closed := 0, 1
	// Each lane serves its own kind of order, or the duplicate-edge rule would
	// rightly call the eleven of them one connection.
	lane := func(id string, cutoffs *int, amount float64) network.Edge {
		s.ValueSets = append(s.ValueSets, []string{id})
		return network.Edge{ID: id, Source: "id-BER-01", Target: network.Target{Type: network.TypeCustomer},
			Context: []network.ContextEntry{{Type: network.ContextTag, Values: len(s.ValueSets) - 1}},
			Cutoffs: cutoffs, Costs: []network.Cost{{Amount: amount, Currency: "EUR"}}}
	}
	s.Edges = append(s.Edges, network.Edge{ID: "s1", Source: "id-SUP-01", Target: network.Target{Type: network.TypeManaged}})
	for i := 1; i <= 8; i++ {
		s.Edges = append(s.Edges, lane(fmt.Sprintf("fine-%d", i), &cutoff, 5))
	}
	dead := lane("dead", &cutoff, 5)
	dead.NonDelivery = &closed
	s.Edges = append(s.Edges, lane("no-cutoff", nil, 5), lane("free", &cutoff, 0), dead)
	return s
}

var _ = Describe("fft network check on connection details", func() {
	var (
		c    *cli
		path string
	)

	BeforeEach(func() {
		c = newCLI()
		path = filepath.Join(GinkgoT().TempDir(), "s.json.gz")
	})

	connectionFindings := func(args ...string) []map[string]any {
		GinkgoHelper()
		Expect(c.run(append([]string{"network", "check", "--snapshot", path, "-o", "json"}, args...)...)).
			To(Equal(exitcode.ProblemsFound))
		var all, out []map[string]any
		Expect(json.Unmarshal([]byte(c.out()), &all)).To(Succeed())
		for _, f := range all {
			if strings.HasPrefix(f["rule"].(string), "connection-") {
				out = append(out, f)
			}
		}
		return out
	}

	DescribeTable("finds the odd connection and only it",
		func(rule, connection string) {
			Expect(network.Save(path, laneSnapshot())).To(Succeed())

			findings := connectionFindings("--rule", rule)

			Expect(findings).To(HaveLen(1), "the eight ordinary connections stay silent")
			Expect(findings[0]).To(HaveKeyWithValue("rule", rule))
			Expect(findings[0]).To(HaveKeyWithValue("subject", "BER-01"))
			Expect(findings[0]["evidence"]).To(HaveKeyWithValue("connection", connection))
			Expect(findings[0]["next"]).NotTo(BeEmpty())
		},
		Entry("a connection that never delivers", network.RuleConnectionNeverDelivers, "dead"),
		Entry("a connection with no cut-off", network.RuleConnectionNoCutoff, "no-cutoff"),
		Entry("a connection that costs nothing", network.RuleConnectionCostOutlier, "free"),
	)

	It("is silent about a network whose connections are all fine", func() {
		s := laneSnapshot()
		s.Edges = s.Edges[:9]
		Expect(network.Save(path, s)).To(Succeed())

		Expect(c.run("network", "check", "--snapshot", path)).To(Equal(exitcode.OK), c.out())

		Expect(c.out()).To(BeEmpty())
		Expect(c.errOut()).NotTo(ContainSubstring("Skipped"))
	})

	When("the snapshot is of format 1", func() {
		BeforeEach(func() {
			s := laneSnapshot()
			s.SchemaVersion = 1
			s.Schedules, s.Edges = nil, s.Edges[:1]
			Expect(network.Save(path, s)).To(Succeed())
		})

		It("loads and checks, and names the three skipped rules on stderr", func() {
			Expect(c.run("network", "check", "--snapshot", path)).To(Equal(exitcode.OK))

			Expect(c.errOut()).To(ContainSubstring("Skipped connection-never-delivers, connection-no-cutoff, " +
				"connection-cost-outlier: the snapshot predates cut-off times, costs and non-delivery days; " +
				"take a new one with fft network snapshot."))
		})

		It("keeps stdout to the findings under -o json, skip or not", func() {
			Expect(c.run("network", "check", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))

			Expect(strings.TrimSpace(c.out())).To(Equal("[]"))
		})

		It("names only the skipped rules that were asked for", func() {
			Expect(c.run("network", "check", "--snapshot", path, "--rule", "connection-no-cutoff")).To(Equal(exitcode.OK))

			Expect(c.errOut()).To(ContainSubstring("Skipped connection-no-cutoff: "))
			Expect(c.errOut()).NotTo(ContainSubstring("connection-never-delivers"))
		})

		It("says an expectation with maxCost was not judged, rather than finding every store unreached", func() {
			config := filepath.Join(GinkgoT().TempDir(), "fft-network.yaml")
			Expect(os.WriteFile(config, []byte("version: 1\nexpect:\n  - name: cheap\n"+
				"    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 1, maxCost: 4.5}\n"), 0o600)).To(Succeed())

			Expect(c.run("network", "check", "--snapshot", path, "--config", config, "--rule", "expect")).To(Equal(exitcode.OK))

			Expect(c.errOut()).To(ContainSubstring("Skipped cheap: maxCost needs costs, and the snapshot predates"))
		})
	})

	It("reads the details from a tenant: a snapshot, then a check, find the connection that never delivers", func() {
		const closedWeek = `[{"country":"DE","recurringNonDeliveryWeekdays":` +
			`["MONDAY","TUESDAY","WEDNESDAY","THURSDAY","FRIDAY","SATURDAY","SUNDAY"],` +
			`"nonDeliveryDays":[],"nonDeliveryDaysPerProvince":[]}]`
		c.fakeTenant(func(w http.ResponseWriter, r *http.Request, body []byte) {
			if r.URL.Path == "/api/facilities/ber-uuid/connections" && r.URL.Query().Get("startAfterId") == "" {
				writeJSON(w, http.StatusOK, connectionPage([]string{
					`{"id":"c1","sourceFacilityRef":"ber-uuid","target":{"type":"MANAGED_FACILITY"},"nonDeliveryDays":` + closedWeek + `}`,
				}, 1))
				return
			}
			networkTenant(w, r, body)
		})
		Expect(c.run("network", "snapshot")).To(Equal(exitcode.OK))

		Expect(c.run("network", "check", "--rule", "connection-never-delivers", "-o", "json")).To(Equal(exitcode.ProblemsFound))

		var findings []map[string]any
		Expect(json.Unmarshal([]byte(c.out()), &findings)).To(Succeed())
		Expect(findings).To(HaveLen(1))
		Expect(findings[0]).To(HaveKeyWithValue("subject", "BER-01"))
		Expect(findings[0]["evidence"]).To(HaveKeyWithValue("connection", "c1"))
	})

	Describe("a suppression by connection", func() {
		var config string

		// The free lane is limited to items of category FREIGHT: the decision the
		// suppression records is about such lanes, not about BER-01.
		BeforeEach(func() {
			s := laneSnapshot()
			s.ValueSets = append(s.ValueSets, []string{"FREIGHT"})
			for i := range s.Edges {
				if s.Edges[i].ID == "free" {
					s.Edges[i].Context = append(s.Edges[i].Context,
						network.ContextEntry{Type: network.ContextCategory, Values: len(s.ValueSets) - 1})
				}
			}
			Expect(network.Save(path, s)).To(Succeed())
			config = filepath.Join(GinkgoT().TempDir(), "fft-network.yaml")
		})
		write := func(text string) {
			GinkgoHelper()
			Expect(os.WriteFile(config, []byte(text), 0o600)).To(Succeed())
		}

		It("silences the connections it describes, counts them on stderr, and keeps the source's other findings", func() {
			write("version: 1\nsuppress:\n  - rule: connection-cost-outlier\n" +
				"    connection: {categories: [FREIGHT]}\n    reason: freight lanes are free by contract\n    until: 2999-01-01\n")

			findings := connectionFindings("--config", config)

			byConnection := map[string]any{}
			for _, f := range findings {
				evidence := f["evidence"].(map[string]any)
				byConnection[evidence["connection"].(string)] = evidence["target"]
			}
			Expect(byConnection).To(Equal(map[string]any{"dead": "*", "no-cutoff": "*"}))
			Expect(c.errOut()).To(ContainSubstring("Suppressed by the config: 1 finding."))
		})

		It("names the target in the table's detail", func() {
			Expect(c.run("network", "check", "--snapshot", path, "--rule", "connection-cost-outlier")).
				To(Equal(exitcode.ProblemsFound))

			Expect(c.out()).To(ContainSubstring("connection free of BER-01 to customers has a fallback cost of 0 EUR"))
		})

		It("is refused on a rule that is not about a connection, and nothing is checked", func() {
			write("version: 1\nsuppress:\n  - {rule: no-source, connection: {categories: [FREIGHT]}, reason: r, until: 2999-01-01}\n")

			Expect(c.run("network", "check", "--snapshot", path, "--config", config)).To(Equal(exitcode.Config))
			Expect(c.out()).To(BeEmpty())
			Expect(c.errOut()).To(ContainSubstring("no-source findings are not about a connection"))
		})

		It("is named by config validate when its category is on no connection", func() {
			write("version: 1\nsuppress:\n  - {rule: connection-cost-outlier, connection: {categories: [FREIGHTT]}, reason: r, until: 2999-01-01}\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", path, "-o", "json")).
				To(Equal(exitcode.Config))
			var got []map[string]any
			Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0]).To(HaveKeyWithValue("path", "suppress[0].connection.categories[0]"))
		})
	})
})
