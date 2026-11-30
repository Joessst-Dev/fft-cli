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
	s := gappySnapshot()
	s.Scope = network.ScopeManaged
	s.Edges = []network.Edge{s.Edges[0], s.Edges[2]}
	return s
}

var _ = Describe("a snapshot of scope managed", func() {
	var (
		c    *cli
		path string
	)

	BeforeEach(func() {
		c = newCLI()
		path = filepath.Join(GinkgoT().TempDir(), "s.snapshot.json.gz")
	})

	Describe("fft network snapshot --scope managed", func() {
		It("never asks for a supplier's connections, and records its scope", func() {
			api := c.fakeTenant(supplierTenant)

			Expect(c.run("network", "snapshot", "--scope", "managed", "--out", path)).To(Equal(exitcode.OK))

			for _, call := range api.recorded() {
				Expect(call.Path).NotTo(Equal("/api/facilities/sup-uuid/connections"))
			}
			s, err := network.Load(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(s.Scope).To(Equal(network.ScopeManaged))
			Expect(s.Facilities).To(HaveLen(2), "the supplier is still read as a facility")
			Expect(c.errOut()).To(ContainSubstring("--scope managed and holds no connections of 1 supplier"))
		})

		It("says the scope in the summary under -o json", func() {
			c.fakeTenant(supplierTenant)

			Expect(c.run("network", "snapshot", "--scope", "managed", "--out", path, "-o", "json")).To(Equal(exitcode.OK))

			var sum snapshotSummary
			Expect(json.Unmarshal([]byte(c.out()), &sum)).To(Succeed())
			Expect(sum.Scope).To(Equal(network.ScopeManaged))
		})

		It("reads the supplier's connections without it, and says all", func() {
			api := c.fakeTenant(supplierTenant)

			Expect(c.run("network", "snapshot", "--out", path, "-o", "json")).To(Equal(exitcode.OK))

			Expect(api.recorded()).To(ContainElement(HaveField("Path", "/api/facilities/sup-uuid/connections")))
			var sum snapshotSummary
			Expect(json.Unmarshal([]byte(c.out()), &sum)).To(Succeed())
			Expect(sum.Scope).To(Equal(network.ScopeAll))
			Expect(c.errOut()).NotTo(ContainSubstring("--scope"))
		})

		It("refuses a scope it does not know before sending anything", func() {
			api := c.fakeTenant(supplierTenant)

			Expect(c.run("network", "snapshot", "--scope", "suppliers", "--out", path)).To(Equal(exitcode.Usage))

			Expect(api.recorded()).To(BeEmpty())
			Expect(c.errOut()).To(ContainSubstring("--scope must be one of all, managed"))
		})
	})

	Describe("fft network status", func() {
		It("says the snapshot's scope, without sending a request", func() {
			api := c.fakeTenant(networkTenant)
			Expect(network.Save(path, managedOnlySnapshot())).To(Succeed())

			Expect(c.run("network", "status", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))

			var st networkStatus
			Expect(json.Unmarshal([]byte(c.out()), &st)).To(Succeed())
			Expect(st.Snapshot.Info).NotTo(BeNil())
			Expect(st.Snapshot.Info.Scope).To(Equal(network.ScopeManaged))
			Expect(st.Snapshot.Info.SchemaVersion).To(Equal(network.SchemaVersion))
			Expect(api.recorded()).To(BeEmpty())
		})

		It("says a complete snapshot's scope is all, in the table", func() {
			Expect(network.Save(path, gappySnapshot())).To(Succeed())

			Expect(c.run("network", "status", "--snapshot", path)).To(Equal(exitcode.OK))

			Expect(c.out()).To(MatchRegexp(`snapshot\s+\S+\s+.*, scope all`))
		})

		It("still reports a snapshot it cannot read, and why", func() {
			Expect(os.WriteFile(path, []byte("not gzip"), 0o600)).To(Succeed())

			Expect(c.run("network", "status", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))

			var st networkStatus
			Expect(json.Unmarshal([]byte(c.out()), &st)).To(Succeed())
			Expect(st.Snapshot.Exists).To(BeTrue())
			Expect(st.Snapshot.Info.Unreadable).NotTo(BeEmpty())
		})
	})

	Describe("fft network check", func() {
		BeforeEach(func() { Expect(network.Save(path, managedOnlySnapshot())).To(Succeed()) })

		It("names what it skipped and what it checked only in part on stderr", func() {
			Expect(c.run("network", "check", "--snapshot", path)).To(Equal(exitcode.ProblemsFound))

			Expect(c.errOut()).To(ContainSubstring("Skipped peer-coverage (supplier), no-source, connection-no-cutoff (supplier), " +
				"connection-cost-outlier (supplier): " +
				"the snapshot has --scope managed, and did not read the connections of 1 supplier."))
			Expect(c.errOut()).To(MatchRegexp(`Checked dangling-ref, offline-ref, duplicate-edge, .* only on the ` +
				`connections the snapshot holds: the snapshot has --scope managed, and did not read the connections of 1 supplier`))
			Expect(c.errOut()).To(ContainSubstring("scope managed): 14 facilities"))
		})

		It("still reports what it could judge, and keeps stdout to the findings", func() {
			Expect(c.run("network", "check", "--snapshot", path, "-o", "json")).To(Equal(exitcode.ProblemsFound))

			var findings []network.Finding
			Expect(json.Unmarshal([]byte(c.out()), &findings)).To(Succeed())
			rules := map[string]bool{}
			for _, f := range findings {
				rules[f.Rule] = true
			}
			Expect(rules).To(HaveKey(network.RuleOfflineRef), "a hub's connection to an offline facility was read")
			Expect(rules).NotTo(HaveKey(network.RuleNoSource))
		})
	})

	It("warns fft network reach that a supplier's route is not in it", func() {
		Expect(network.Save(path, managedOnlySnapshot())).To(Succeed())

		Expect(c.run("network", "reach", "--snapshot", path, "--to", "BER-11")).To(Equal(exitcode.OK))

		Expect(c.errOut()).To(ContainSubstring("--scope managed and holds no connections of 1 supplier"))
		Expect(strings.TrimSpace(c.out())).NotTo(BeEmpty())
	})
})
