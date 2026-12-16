package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// supplierTenant is networkTenant with a supplier, SUP-01, that has a connection
// of its own.
func supplierTenant(w http.ResponseWriter, r *http.Request, body []byte) {
	switch r.URL.Path {
	case "/api/facilities/search":
		writeJSON(w, http.StatusOK, `{"facilities":[`+
			`{"id":"ber-uuid","tenantFacilityId":"BER-01","type":"MANAGED_FACILITY","status":"ONLINE","address":{"country":"DE"}},`+
			`{"id":"sup-uuid","tenantFacilityId":"SUP-01","type":"SUPPLIER","status":"ONLINE","address":{"country":"DE"}}],`+
			`"pageInfo":{"hasNextPage":false}}`)
	case "/api/facilities/sup-uuid/connections":
		writeJSON(w, http.StatusOK, connectionPage([]string{
			`{"id":"s1","sourceFacilityRef":"sup-uuid","target":{"type":"MANAGED_FACILITY"}}`,
		}, 1))
	default:
		networkTenant(w, r, body)
	}
}

// managedOnlySnapshot is gappySnapshot as --scope managed reads it: SUP-01 is in it,
// its connection is not.
func managedOnlySnapshot() *network.Snapshot {
	snapshot := gappySnapshot()
	snapshot.Scope = network.ScopeManaged
	snapshot.Edges = []network.Edge{snapshot.Edges[0], snapshot.Edges[2]}
	return snapshot
}

var _ = Describe("a snapshot of scope managed", func() {
	var (
		harness *cli
		path    string
	)

	BeforeEach(func() {
		harness = newCLI()
		path = filepath.Join(GinkgoT().TempDir(), "s.snapshot.json.gz")
	})

	Describe("fft network snapshot --scope managed", func() {
		It("never asks for a supplier's connections, and records its scope", func() {
			// given
			api := harness.fakeTenant(supplierTenant)

			// when
			exit := harness.run("network", "snapshot", "--scope", "managed", "--out", path)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			for _, call := range api.recorded() {
				Expect(call.Path).NotTo(Equal("/api/facilities/sup-uuid/connections"))
			}
			loaded, err := network.Load(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Scope).To(Equal(network.ScopeManaged))
			Expect(loaded.Facilities).To(HaveLen(2), "the supplier is still read as a facility")
			Expect(harness.errOut()).To(ContainSubstring("--scope managed and holds no connections of 1 supplier"))
		})

		It("says the scope in the summary under -o json", func() {
			// given
			harness.fakeTenant(supplierTenant)

			// when
			exit := harness.run("network", "snapshot", "--scope", "managed", "--out", path, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var sum snapshotSummary
			Expect(json.Unmarshal([]byte(harness.out()), &sum)).To(Succeed())
			Expect(sum.Scope).To(Equal(network.ScopeManaged))
		})

		It("reads the supplier's connections without it, and says all", func() {
			// given
			api := harness.fakeTenant(supplierTenant)

			// when
			exit := harness.run("network", "snapshot", "--out", path, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.recorded()).To(ContainElement(HaveField("Path", "/api/facilities/sup-uuid/connections")))
			var sum snapshotSummary
			Expect(json.Unmarshal([]byte(harness.out()), &sum)).To(Succeed())
			Expect(sum.Scope).To(Equal(network.ScopeAll))
			Expect(harness.errOut()).NotTo(ContainSubstring("--scope"))
		})

		It("refuses a scope it does not know before sending anything", func() {
			// given
			api := harness.fakeTenant(supplierTenant)

			// when
			exit := harness.run("network", "snapshot", "--scope", "suppliers", "--out", path)

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(api.recorded()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("--scope must be one of all, managed"))
		})
	})

	Describe("fft network status", func() {
		It("says the snapshot's scope, without sending a request", func() {
			// given
			api := harness.fakeTenant(networkTenant)
			Expect(network.Save(path, managedOnlySnapshot())).To(Succeed())

			// when
			exit := harness.run("network", "status", "--snapshot", path, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var status networkStatus
			Expect(json.Unmarshal([]byte(harness.out()), &status)).To(Succeed())
			Expect(status.Snapshot.Info).NotTo(BeNil())
			Expect(status.Snapshot.Info.Scope).To(Equal(network.ScopeManaged))
			Expect(status.Snapshot.Info.SchemaVersion).To(Equal(network.SchemaVersion))
			Expect(api.recorded()).To(BeEmpty())
		})

		It("says a complete snapshot's scope is all, in the table", func() {
			// given
			Expect(network.Save(path, gappySnapshot())).To(Succeed())

			// when
			exit := harness.run("network", "status", "--snapshot", path)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(MatchRegexp(`snapshot\s+\S+\s+.*, scope all`))
		})

		It("still reports a snapshot it cannot read, and why", func() {
			// given
			Expect(os.WriteFile(path, []byte("not gzip"), 0o600)).To(Succeed())

			// when
			exit := harness.run("network", "status", "--snapshot", path, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var status networkStatus
			Expect(json.Unmarshal([]byte(harness.out()), &status)).To(Succeed())
			Expect(status.Snapshot.Exists).To(BeTrue())
			Expect(status.Snapshot.Info.Unreadable).NotTo(BeEmpty())
		})
	})

	Describe("fft network check", func() {
		BeforeEach(func() { Expect(network.Save(path, managedOnlySnapshot())).To(Succeed()) })

		It("names what it skipped and what it checked only in part on stderr", func() {
			// when
			exit := harness.run("network", "check", "--snapshot", path)

			// then
			Expect(exit).To(Equal(exitcode.ProblemsFound))
			Expect(harness.errOut()).To(ContainSubstring("Skipped peer-coverage (supplier), no-source, connection-no-cutoff (supplier), " +
				"connection-cost-outlier (supplier): " +
				"the snapshot has --scope managed, and did not read the connections of 1 supplier."))
			Expect(harness.errOut()).To(MatchRegexp(`Checked dangling-ref, offline-ref, duplicate-edge, .* only on the ` +
				`connections the snapshot holds: the snapshot has --scope managed, and did not read the connections of 1 supplier`))
			Expect(harness.errOut()).To(ContainSubstring("scope managed): 14 facilities"))
		})

		It("still reports what it could judge, and keeps stdout to the findings", func() {
			// when
			exit := harness.run("network", "check", "--snapshot", path, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.ProblemsFound))
			var findings []network.Finding
			Expect(json.Unmarshal([]byte(harness.out()), &findings)).To(Succeed())
			rules := map[string]bool{}
			for _, finding := range findings {
				rules[finding.Rule] = true
			}
			Expect(rules).To(HaveKey(network.RuleOfflineRef), "a hub's connection to an offline facility was read")
			Expect(rules).NotTo(HaveKey(network.RuleNoSource))
		})
	})

	It("warns fft network reach that a supplier's route is not in it", func() {
		// given
		Expect(network.Save(path, managedOnlySnapshot())).To(Succeed())

		// when
		exit := harness.run("network", "reach", "--snapshot", path, "--to", "BER-11")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("--scope managed and holds no connections of 1 supplier"))
		Expect(strings.TrimSpace(harness.out())).NotTo(BeEmpty())
	})
})
