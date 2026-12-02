package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/testsupport"
)

// networkTenant answers every request a crawl sends with a two-facility network:
// BER-01 with one wildcard connection, and FRA-02 with none.
func networkTenant(w http.ResponseWriter, r *http.Request, _ []byte) {
	last := `"pageInfo":{"hasNextPage":false}`
	switch path := r.URL.Path; {
	case path == "/api/facilities/search":
		writeJSON(w, http.StatusOK, `{"facilities":[`+
			`{"id":"ber-uuid","tenantFacilityId":"BER-01","type":"MANAGED_FACILITY","status":"ONLINE","address":{"country":"DE"}},`+
			`{"id":"fra-uuid","tenantFacilityId":"FRA-02","type":"MANAGED_FACILITY","status":"OFFLINE","address":{"country":"DE"}}],`+last+`}`)
	case path == "/api/facilities/ber-uuid/connections" && r.URL.Query().Get("startAfterId") == "":
		writeJSON(w, http.StatusOK, connectionPage([]string{
			`{"id":"c1","sourceFacilityRef":"ber-uuid","target":{"type":"MANAGED_FACILITY"},` +
				`"context":[{"type":"TAG_REFERENCE","values":["express"]}]}`,
		}, 1))
	case strings.HasSuffix(path, "/connections"):
		writeJSON(w, http.StatusOK, connectionPage(nil, 0))
	case path == "/api/facilitygroups/search":
		writeJSON(w, http.StatusOK, `{"facilityGroups":[],`+last+`}`)
	case path == "/api/tags":
		writeJSON(w, http.StatusOK, `{"tags":[{"id":"orderType","allowedValues":["express"]}],"total":1}`)
	case path == "/api/routing/strategies":
		writeJSON(w, http.StatusOK, `{"routingStrategies":[{"id":"s1","inUse":true}],"total":1}`)
	case path == "/api/routing/nodeconfigcategories":
		writeJSON(w, http.StatusOK, `{"routingStrategyNodeConfigCategories":[],"total":0}`)
	case path == "/api/categories":
		writeJSON(w, http.StatusOK, `[]`)
	case path == "/api/routing/decisionlogs":
		writeJSON(w, http.StatusOK, `{"decisionLogs":[{"id":"l1","relatedRefs":{"orderRef":"o1"}}],"total":1}`)
	case path == "/api/orders/o1":
		writeJSON(w, http.StatusOK, `{"id":"o1","tags":[{"id":"orderType","value":"express"}]}`)
	default:
		writeJSON(w, http.StatusNotFound, fmt.Sprintf(`[{"summary":"no route for %s"}]`, path))
	}
}

var _ = Describe("fft network snapshot", func() {
	var c *cli

	BeforeEach(func() { c = newCLI() })

	defaultPath := func() string {
		path, err := defaultSnapshotPath(&Deps{}, network.Source{
			Project: config.EphemeralName, BaseURL: os.Getenv(config.EnvBaseURL)})
		Expect(err).NotTo(HaveOccurred())
		return path
	}

	It("writes the network to the project's file in the cache directory, readable by its owner only", func() {
		c.fakeTenant(networkTenant)

		Expect(c.run("network", "snapshot")).To(Equal(exitcode.OK))

		s, err := network.Load(defaultPath())
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Facilities).To(HaveLen(2))
		Expect(s.Edges).To(HaveLen(1))
		Expect(s.OrderProfiles).To(HaveLen(1))
		testsupport.ExpectOwnerOnlyFile(defaultPath())
	})

	DescribeTable("naming the default file after the tenant",
		func(a, b network.Source) {
			pa, err := defaultSnapshotPath(&Deps{}, a)
			Expect(err).NotTo(HaveOccurred())
			pb, err := defaultSnapshotPath(&Deps{}, b)
			Expect(err).NotTo(HaveOccurred())

			// One file for two tenants means the second crawl truncates the
			// first's journal and overwrites its snapshot.
			Expect(pa).NotTo(Equal(pb))
		},
		Entry("projects whose names sanitise to the same slug",
			network.Source{Project: "acme prod", BaseURL: "https://a.example"},
			network.Source{Project: "acme/prod", BaseURL: "https://a.example"}),
		Entry("headless runs, which are all called env, against different tenants",
			network.Source{Project: config.EphemeralName, BaseURL: "https://a.example"},
			network.Source{Project: config.EphemeralName, BaseURL: "https://b.example"}),
		Entry("one project name on two base URLs",
			network.Source{Project: "acme", BaseURL: "https://a.example"},
			network.Source{Project: "acme", BaseURL: "https://b.example"}),
	)

	It("keeps the same default file for the same tenant, so --resume finds its journal", func() {
		src := network.Source{Project: "acme", BaseURL: "https://a.example"}
		first, err := defaultSnapshotPath(&Deps{}, src)
		Expect(err).NotTo(HaveOccurred())
		second, err := defaultSnapshotPath(&Deps{}, src)
		Expect(err).NotTo(HaveOccurred())

		Expect(second).To(Equal(first))
	})

	It("prints a summary on stdout and its progress on stderr", func() {
		c.fakeTenant(networkTenant)

		Expect(c.run("network", "snapshot")).To(Equal(exitcode.OK))

		lines := strings.Split(strings.TrimSpace(c.out()), "\n")
		Expect(lines).To(HaveLen(2))
		Expect(strings.Fields(lines[0])).To(Equal(strings.Fields(
			"FACILITIES ONLINE CONNECTIONS GROUPS STRATEGIES DECISION LOGS ORDER PROFILES")))
		Expect(strings.Fields(lines[1])).To(Equal([]string{"2", "1", "1", "0", "1", "1", "1"}))
		Expect(c.errOut()).To(ContainSubstring("reading the connections of 2 facilities"))
		Expect(c.errOut()).To(ContainSubstring("Snapshot written to " + defaultPath()))
	})

	It("names the snapshot's path in the -o json summary, so a script can find it", func() {
		c.fakeTenant(networkTenant)
		out := filepath.Join(GinkgoT().TempDir(), "n.json.gz")

		Expect(c.run("network", "snapshot", "--out", out, "-o", "json")).To(Equal(exitcode.OK))

		var sum map[string]any
		Expect(json.Unmarshal([]byte(c.out()), &sum)).To(Succeed())
		Expect(sum).To(HaveKeyWithValue("path", out))
		Expect(sum).To(HaveKeyWithValue("connections", BeNumerically("==", 1)))
		Expect(out).To(BeAnExistingFile())
	})

	It("warns that a token it cannot renew may expire mid-crawl", func() {
		c.fakeTenant(networkTenant)

		Expect(c.run("network", "snapshot")).To(Equal(exitcode.OK))

		Expect(c.errOut()).To(ContainSubstring("cannot be renewed"))
	})

	It("runs under --read-only, since every request it sends is a read", func() {
		api := c.fakeTenant(networkTenant)

		Expect(c.run("--read-only", "network", "snapshot")).To(Equal(exitcode.OK))

		for _, call := range api.recorded() {
			if call.Method == http.MethodPost {
				Expect(call.Path).To(HaveSuffix("/search"))
			} else {
				Expect(call.Method).To(Equal(http.MethodGet))
			}
		}
	})

	It("skips the decision logs and orders with --decision-logs 0", func() {
		api := c.fakeTenant(networkTenant)

		Expect(c.run("network", "snapshot", "--decision-logs", "0")).To(Equal(exitcode.OK))

		for _, call := range api.recorded() {
			Expect(call.Path).NotTo(HavePrefix("/api/routing/decisionlogs"))
			Expect(call.Path).NotTo(HavePrefix("/api/orders"))
		}
	})

	It("carries on after a gateway throttles", func() {
		throttled := 0
		c.fakeTenant(func(w http.ResponseWriter, r *http.Request, body []byte) {
			if r.URL.Path == "/api/facilities/fra-uuid/connections" && throttled < 3 {
				throttled++
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			networkTenant(w, r, body)
		})

		Expect(c.run("network", "snapshot")).To(Equal(exitcode.OK))

		Expect(c.errOut()).To(ContainSubstring("pausing 1m0s"))
	})

	When("the API refuses the facility search as 'Query too complex'", func() {
		It("stops at once with the explanation and the 400's exit code, without pausing", func() {
			c.fakeTenant(func(w http.ResponseWriter, r *http.Request, body []byte) {
				if r.URL.Path == "/api/facilities/search" {
					writeJSON(w, http.StatusBadRequest, queryTooComplex)
					return
				}
				networkTenant(w, r, body)
			})

			Expect(c.run("network", "snapshot")).To(Equal(exitcode.General))

			Expect(c.errOut()).To(ContainSubstring("Query too complex"))
			Expect(c.errOut()).To(ContainSubstring(`A smaller page size (--size, or the body's "size") will not help`))
			Expect(c.errOut()).NotTo(ContainSubstring("pausing"))
			Expect(c.out()).To(BeEmpty())
			Expect(defaultPath() + network.JournalSuffix).To(BeAnExistingFile())
		})
	})

	When("the crawl stops part-way", func() {
		refuseFRA := func(w http.ResponseWriter, r *http.Request, body []byte) {
			if r.URL.Path == "/api/facilities/fra-uuid/connections" {
				writeJSON(w, http.StatusForbidden, `[{"summary":"forbidden"}]`)
				return
			}
			networkTenant(w, r, body)
		}

		It("exits with the cause's code and says how to resume", func() {
			c.fakeTenant(refuseFRA)

			Expect(c.run("network", "snapshot", "--concurrency", "1")).To(Equal(exitcode.Forbidden))

			Expect(c.errOut()).To(ContainSubstring("--resume"))
			Expect(defaultPath() + network.JournalSuffix).To(BeAnExistingFile())
			Expect(defaultPath()).NotTo(BeAnExistingFile())
		})

		It("continues with --resume without reading again what it already has", func() {
			refusing := true
			api := c.fakeTenant(func(w http.ResponseWriter, r *http.Request, body []byte) {
				if refusing {
					refuseFRA(w, r, body)
					return
				}
				networkTenant(w, r, body)
			})
			Expect(c.run("network", "snapshot", "--concurrency", "1")).To(Equal(exitcode.Forbidden))
			before := len(api.recorded())

			refusing = false
			Expect(c.run("network", "snapshot", "--resume")).To(Equal(exitcode.OK))

			for _, call := range api.recorded()[before:] {
				Expect(call.Path).NotTo(Equal("/api/facilities/ber-uuid/connections"))
			}
			s, err := network.Load(defaultPath())
			Expect(err).NotTo(HaveOccurred())
			Expect(s.Edges).To(HaveLen(1))
			Expect(s.Stats.Resumed).To(Equal(1))
		})
	})

	DescribeTable("refuses a flag out of range before sending anything",
		func(args ...string) {
			api := c.fakeTenant(networkTenant)

			Expect(c.run(append([]string{"network", "snapshot"}, args...)...)).To(Equal(exitcode.Usage))

			Expect(api.recorded()).To(BeEmpty())
		},
		Entry("no concurrency", "--concurrency", "0"),
		Entry("more concurrency than the tenant should bear", "--concurrency", "9"),
		Entry("a negative number of decision logs", "--decision-logs", "-1"),
		Entry("more decision logs than one page holds", "--decision-logs", "251"),
	)
})

var _ = Describe("the read-only gate on a command that sends several operations", func() {
	var c *cli

	BeforeEach(func() { c = newCLI() })

	gated := func(ids string) *cobra.Command {
		return &cobra.Command{Use: "crawl", Annotations: map[string]string{annotationOperations: ids}}
	}

	It("lets it run when every operation is a read", func() {
		c.headless()
		c.setenv(config.EnvReadOnly, "1")
		Expect(c.deps.complete(newRootCmd(c.deps))).To(Succeed())

		Expect(c.deps.guard(gated("searchFacility,getFacilityConnections"), nil)).To(Succeed())
	})

	It("refuses it when any one of them writes", func() {
		c.headless()
		c.setenv(config.EnvReadOnly, "1")
		Expect(c.deps.complete(newRootCmd(c.deps))).To(Succeed())

		err := c.deps.guard(gated("searchFacility,addFacility"), nil)

		Expect(exitcode.FromError(err)).To(Equal(exitcode.ReadOnly))
	})

	It("refuses it when an operation is not in the spec, whatever the project", func() {
		err := c.deps.guard(gated("searchFacility,noSuchOperation"), nil)

		Expect(err).To(MatchError(ContainSubstring(`"noSuchOperation"`)))
	})
})

// gappySnapshot is a hub supplying eleven Berlin stores but BER-11, a supplier
// supplying all of them, and a connection to a facility that is offline.
func gappySnapshot() *network.Snapshot {
	s := &network.Snapshot{SchemaVersion: network.SchemaVersion, CreatedAt: time.Now().Add(-time.Hour)}
	add := func(label, typ, status string) {
		s.Facilities = append(s.Facilities, network.Facility{ID: "id-" + label, TenantFacilityID: label,
			Type: typ, Status: status, Country: "DE"})
	}
	add("HUB-01", network.TypeManaged, network.StatusOnline)
	add("SUP-01", network.TypeSupplier, network.StatusOnline)
	add("OLD-01", network.TypeManaged, "OFFLINE")
	for i := 1; i <= 11; i++ {
		add(fmt.Sprintf("BER-%02d", i), network.TypeManaged, network.StatusOnline)
	}
	s.Edges = []network.Edge{
		{ID: "h1", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged, ExcludedFacilities: []string{"id-BER-11"}}},
		{ID: "s1", Source: "id-SUP-01", Target: network.Target{Type: network.TypeManaged}},
		{ID: "o1", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged, FacilityRef: "id-OLD-01"}},
	}
	return s
}

func cleanSnapshot() *network.Snapshot {
	s := gappySnapshot()
	s.Edges = s.Edges[1:2]
	s.Edges = append(s.Edges, network.Edge{ID: "h1", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged}})
	return s
}

// catchAllSnapshot is the gappy network with HUB-01's connections at 1-2 days
// and a second one it reaches BER-11 by, and two fallbacks, SHIP-07 and
// SHIP-08, that reach as far as HUB-01 through one wildcard connection each at
// 9-12 days.
func catchAllSnapshot() *network.Snapshot {
	s := gappySnapshot()
	fast := &network.Transit{Min: 1, Max: 2}
	for k := range s.Edges {
		s.Edges[k].Transit = fast
	}
	s.Edges = append(s.Edges, network.Edge{ID: "h2", Source: "id-HUB-01",
		Target: network.Target{Type: network.TypeManaged, FacilityRef: "id-BER-11"}, Transit: fast})
	for _, ship := range []string{"SHIP-07", "SHIP-08"} {
		s.Facilities = append(s.Facilities, network.Facility{ID: "id-" + ship, TenantFacilityID: ship,
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
		s.Edges = append(s.Edges, network.Edge{ID: "w-" + ship, Source: "id-" + ship,
			Target: network.Target{Type: network.TypeManaged}, Transit: &network.Transit{Min: 9, Max: 12}})
	}
	return s
}

var _ = Describe("fft network status", func() {
	var (
		c    *cli
		path string
	)

	BeforeEach(func() {
		c = newCLI()
		path = filepath.Join(GinkgoT().TempDir(), "s.snapshot.json.gz")
	})

	status := func(args ...string) networkStatus {
		GinkgoHelper()
		Expect(c.run(append([]string{"network", "status", "-o", "json"}, args...)...)).To(Equal(exitcode.OK))
		var st networkStatus
		Expect(json.Unmarshal([]byte(c.out()), &st)).To(Succeed())
		return st
	}

	It("reports no snapshot and no journal before the first crawl", func() {
		st := status("--snapshot", path)

		Expect(st.Snapshot).To(Equal(networkFile{Path: path}))
		Expect(st.Journal).To(Equal(networkFile{Path: path + network.JournalSuffix}))
	})

	It("names the journal an interrupted crawl left", func() {
		Expect(os.WriteFile(path+network.JournalSuffix, []byte("{}\n"), 0o600)).To(Succeed())

		st := status("--snapshot", path)

		Expect(st.Journal.Exists).To(BeTrue())
		Expect(st.Snapshot.Exists).To(BeFalse())
	})

	It("reports an existing empty file as size 0, not as a file with no size", func() {
		// A journal truncated by a crash: exists with no size would be the
		// ambiguity the missing-file case avoids.
		Expect(os.WriteFile(path+network.JournalSuffix, nil, 0o600)).To(Succeed())

		st := status("--snapshot", path)

		Expect(st.Journal.Exists).To(BeTrue())
		Expect(st.Journal.Size).NotTo(BeNil())
		Expect(*st.Journal.Size).To(BeZero())
		Expect(st.Snapshot.Size).To(BeNil(), "a missing file has no size")
	})

	It("puts the report beside the snapshot, where fft network report writes it", func() {
		Expect(network.Save(path, gappySnapshot())).To(Succeed())
		Expect(c.run("network", "report", "--snapshot", path)).To(Equal(exitcode.OK))
		written := strings.TrimSpace(c.out())
		c = newCLI()

		st := status("--snapshot", path)

		Expect(st.Snapshot.Exists).To(BeTrue())
		Expect(st.Snapshot.ModifiedAt).NotTo(BeNil())
		Expect(st.Report.Path).To(Equal(written))
		Expect(st.Report.Exists).To(BeTrue())
	})

	It("reports on the project's snapshot in the cache directory when none is named", func() {
		c.fakeTenant(networkTenant)
		want, err := defaultSnapshotPath(&Deps{}, network.Source{
			Project: config.EphemeralName, BaseURL: os.Getenv(config.EnvBaseURL)})
		Expect(err).NotTo(HaveOccurred())

		Expect(status().Snapshot.Path).To(Equal(want))
	})

	It("names the config by its absolute path", func() {
		st := status("--snapshot", path, "--config", "fft-network.yaml")

		Expect(filepath.IsAbs(st.Config.Path)).To(BeTrue())
		Expect(st.Config.Path).To(HaveSuffix(string(filepath.Separator) + "fft-network.yaml"))
	})

	It("sends no request", func() {
		api := c.fakeTenant(networkTenant)

		c.run("network", "status", "--snapshot", path)

		Expect(api.recorded()).To(BeEmpty())
	})
})

var _ = Describe("fft network check", func() {
	var (
		c    *cli
		path string
	)

	BeforeEach(func() {
		c = newCLI()
		path = filepath.Join(GinkgoT().TempDir(), "s.json.gz")
	})

	save := func(s *network.Snapshot) {
		GinkgoHelper()
		Expect(network.Save(path, s)).To(Succeed())
	}

	It("prints the findings on stdout and exits 11", func() {
		save(gappySnapshot())

		Expect(c.run("network", "check", "--snapshot", path)).To(Equal(exitcode.ProblemsFound))

		lines := strings.Split(strings.TrimSpace(c.out()), "\n")
		Expect(strings.Fields(lines[0])).To(Equal([]string{"RULE", "SUBJECT", "PROFILES", "DETAIL"}))
		Expect(lines).To(HaveLen(3))
		Expect(lines[1]).To(MatchRegexp(`^peer-coverage\s+BER-11\s+\(no tags\)\s+no hub reaches it, though one reaches 90% of its peers in DE$`))
		Expect(lines[2]).To(MatchRegexp(`^offline-ref\s+OLD-01\s+-\s+it is offline, and 1 connection still leads? to it$`))
		Expect(c.errOut()).To(ContainSubstring("Error: the check found 2 problems"))
	})

	It("says on stderr what it assumed about the network", func() {
		save(gappySnapshot())

		c.run("network", "check", "--snapshot", path)

		Expect(c.errOut()).To(ContainSubstring("14 facilities, 3 connections"))
		Expect(c.errOut()).To(ContainSubstring("Hubs: 1, the facilities reaching 10 or more others"))
		Expect(c.errOut()).To(ContainSubstring("Peer groups, by country: DE 11"))
		Expect(c.errOut()).To(ContainSubstring("Coverage: a hub reaches 10 of 11 stores in DE (90%"))
	})

	It("names on stderr the facilities it set aside as hubs, and why", func() {
		save(catchAllSnapshot())

		c.run("network", "check", "--snapshot", path, "--rule", "offline-ref")

		Expect(c.errOut()).To(ContainSubstring("Hubs: 1, the facilities reaching 13 or more others"))
		Expect(c.errOut()).To(ContainSubstring("Set aside as hubs: 2, reaching as far through one slow connection each: " +
			"SHIP-07 (one connection to any MANAGED_FACILITY, 9-12 days, over 2× the hubs' median of 2 days); " +
			"SHIP-08 (one connection to any MANAGED_FACILITY, 9-12 days, over 2× the hubs' median of 2 days)."))
		Expect(c.out()).NotTo(ContainSubstring("SHIP-07"), "stdout is findings only")
	})

	It("says nothing of facilities set aside when there are none", func() {
		save(gappySnapshot())

		c.run("network", "check", "--snapshot", path)

		Expect(c.errOut()).NotTo(ContainSubstring("Set aside"))
	})

	It("gives each finding's evidence and next step under -o json", func() {
		save(gappySnapshot())

		Expect(c.run("network", "check", "--snapshot", path, "-o", "json")).To(Equal(exitcode.ProblemsFound))

		var findings []map[string]any
		Expect(json.Unmarshal([]byte(c.out()), &findings)).To(Succeed())
		Expect(findings).To(HaveLen(2))
		Expect(findings[0]).To(HaveKeyWithValue("rule", "peer-coverage"))
		Expect(findings[0]).To(HaveKeyWithValue("subject", "BER-11"))
		Expect(findings[0]).To(HaveKey("evidence"))
		Expect(findings[0]).To(HaveKeyWithValue("next", ContainSubstring("Compare it with a peer")))
	})

	It("exits 0 with nothing on stdout when the network is clean", func() {
		save(cleanSnapshot())

		Expect(c.run("network", "check", "--snapshot", path)).To(Equal(exitcode.OK))

		Expect(c.out()).To(BeEmpty())
		Expect(c.errOut()).To(ContainSubstring("No problems found."))
	})

	It("prints an empty array for a clean network under -o json", func() {
		save(cleanSnapshot())

		Expect(c.run("network", "check", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))

		Expect(strings.TrimSpace(c.out())).To(Equal("[]"))
	})

	It("runs only the rules named with --rule", func() {
		save(gappySnapshot())

		Expect(c.run("network", "check", "--snapshot", path, "--rule", "offline-ref")).To(Equal(exitcode.ProblemsFound))

		Expect(c.out()).NotTo(ContainSubstring("peer-coverage"))
		Expect(c.out()).To(ContainSubstring("offline-ref"))
	})

	It("refuses a rule it does not have, naming the ones it does", func() {
		save(gappySnapshot())

		Expect(c.run("network", "check", "--snapshot", path, "--rule", "no-sources")).To(Equal(exitcode.Usage))

		Expect(c.errOut()).To(ContainSubstring(`unknown --rule "no-sources"`))
		Expect(c.errOut()).To(ContainSubstring("no-source, peer-coverage"))
	})

	It("reads the snapshot fft network snapshot wrote for the project when --snapshot is not given", func() {
		c.fakeTenant(networkTenant)
		Expect(c.run("network", "snapshot", "-o", "json")).To(Equal(exitcode.OK))
		var sum map[string]any
		Expect(json.Unmarshal([]byte(c.out()), &sum)).To(Succeed())

		Expect(c.run("network", "check")).To(BeElementOf(exitcode.OK, exitcode.ProblemsFound))

		Expect(c.errOut()).To(ContainSubstring("Snapshot " + sum["path"].(string)))
	})

	It("exits 3 and says how to take one when there is no snapshot", func() {
		Expect(c.run("network", "check", "--snapshot", path)).To(Equal(exitcode.Config))

		Expect(c.errOut()).To(ContainSubstring("fft network snapshot"))
	})

	It("sends no request", func() {
		save(gappySnapshot())
		api := c.fakeTenant(networkTenant)

		c.run("network", "check", "--snapshot", path)

		Expect(api.recorded()).To(BeEmpty())
	})

	Describe("--baseline", func() {
		// without is the gappy snapshot minus one connection.
		without := func(edgeID string) *network.Snapshot {
			s := gappySnapshot()
			s.Edges = slices.DeleteFunc(s.Edges, func(e network.Edge) bool { return e.ID == edgeID })
			return s
		}

		// keep runs the check on s, as CI would, and keeps its -o json for the next
		// run. It starts the next run on a fresh harness, so what a spec reads
		// afterwards is that run's output alone.
		keep := func(s *network.Snapshot, args ...string) string {
			GinkgoHelper()
			save(s)
			c.run(append([]string{"network", "check", "--snapshot", path, "-o", "json"}, args...)...)
			file := filepath.Join(GinkgoT().TempDir(), "check.json")
			Expect(os.WriteFile(file, []byte(c.out()), 0o600)).To(Succeed())
			c = newCLI()
			return file
		}

		It("reports 0 new and 0 resolved and exits 0 for the same snapshot and config", func() {
			baseline := keep(gappySnapshot())

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", baseline)).To(Equal(exitcode.OK))

			Expect(c.out()).To(BeEmpty())
			Expect(c.errOut()).To(ContainSubstring("0 new, 0 resolved, 2 unchanged."))
			Expect(c.errOut()).To(ContainSubstring("No changes since the baseline."))
		})

		It("lists exactly the new findings, and exits 11, when a connection that closed a gap is removed", func() {
			baseline := keep(gappySnapshot())
			save(without("s1"))

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", baseline)).To(Equal(exitcode.ProblemsFound))

			lines := strings.Split(strings.TrimSpace(c.out()), "\n")
			Expect(strings.Fields(lines[0])).To(Equal([]string{"BASELINE", "RULE", "SUBJECT", "PROFILES", "DETAIL"}))
			Expect(lines).To(HaveLen(2), "the two findings the baseline held are not repeated")
			Expect(lines[1]).To(MatchRegexp(`^new\s+no-source\s+BER-11\s+\(no tags\)\s+no online source reaches it`))
			Expect(c.errOut()).To(ContainSubstring("1 new, 0 resolved, 2 unchanged."))
			Expect(c.errOut()).To(ContainSubstring("Error: the check found 1 new problem"))
		})

		It("lists a finding that disappeared as resolved, and exits 0", func() {
			baseline := keep(gappySnapshot())
			save(without("o1"))

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", baseline)).To(Equal(exitcode.OK))

			lines := strings.Split(strings.TrimSpace(c.out()), "\n")
			Expect(lines).To(HaveLen(2))
			Expect(lines[1]).To(MatchRegexp(`^resolved\s+offline-ref\s+OLD-01\s+-\s+it is offline`))
			Expect(c.errOut()).To(ContainSubstring("0 new, 1 resolved, 1 unchanged."))
		})

		It("marks each finding new or unchanged under -o json, and lists the resolved ones separately", func() {
			baseline := keep(without("o1"))
			save(gappySnapshot())

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", baseline, "-o", "json")).
				To(Equal(exitcode.ProblemsFound))

			var doc struct {
				Format   int `json:"baselineFormat"`
				Findings []struct {
					Rule, Subject, Baseline string
					Evidence                map[string]any
				}
				Resolved []map[string]any
				Counts   map[string]int
			}
			Expect(json.Unmarshal([]byte(c.out()), &doc)).To(Succeed())
			Expect(doc.Format).To(Equal(network.BaselineFormat))
			Expect(doc.Counts).To(Equal(map[string]int{"new": 1, "unchanged": 1, "resolved": 0}))
			Expect(doc.Resolved).To(BeEmpty())
			Expect(doc.Findings).To(HaveLen(2))
			Expect(doc.Findings[0].Rule).To(Equal("peer-coverage"))
			Expect(doc.Findings[0].Baseline).To(Equal("unchanged"))
			Expect(doc.Findings[0].Evidence).NotTo(BeEmpty(), "the finding is the check's own, with its evidence")
			Expect(doc.Findings[1].Rule).To(Equal("offline-ref"))
			Expect(doc.Findings[1].Baseline).To(Equal("new"))
			// An empty list is [], never null, so jq '.resolved | length' works.
			Expect(c.out()).To(ContainSubstring(`"resolved": []`))
		})

		It("prints the resolved findings as the baseline had them under -o json", func() {
			baseline := keep(gappySnapshot())
			save(without("o1"))

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", baseline, "-o", "json")).To(Equal(exitcode.OK))

			var doc struct{ Resolved []map[string]any }
			Expect(json.Unmarshal([]byte(c.out()), &doc)).To(Succeed())
			Expect(doc.Resolved).To(HaveLen(1))
			Expect(doc.Resolved[0]).To(HaveKeyWithValue("rule", "offline-ref"))
			Expect(doc.Resolved[0]).To(HaveKeyWithValue("subject", "OLD-01"))
		})

		It("prints the comparison as YAML with the same fields", func() {
			baseline := keep(gappySnapshot())

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", baseline, "-o", "yaml")).To(Equal(exitcode.OK))

			Expect(c.out()).To(ContainSubstring("baselineFormat: 1"))
			Expect(c.out()).To(ContainSubstring("baseline: unchanged"))
			Expect(c.out()).To(MatchRegexp(`(?m)^  - rule: peer-coverage$`), "the finding's fields sit beside baseline, not under a key of their own")
		})

		It("lists the unchanged findings too with --baseline-show unchanged", func() {
			baseline := keep(gappySnapshot())

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", baseline,
				"--baseline-show", "unchanged")).To(Equal(exitcode.OK))

			lines := strings.Split(strings.TrimSpace(c.out()), "\n")
			Expect(lines).To(HaveLen(3))
			Expect(lines[1]).To(MatchRegexp(`^unchanged\s+peer-coverage\s+BER-11`))
			Expect(lines[2]).To(MatchRegexp(`^unchanged\s+offline-ref\s+OLD-01`))
		})

		It("exits 11 for unchanged findings with --fail-on any", func() {
			baseline := keep(gappySnapshot())

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", baseline,
				"--fail-on", "any")).To(Equal(exitcode.ProblemsFound))

			Expect(c.out()).To(BeEmpty(), "nothing changed, so nothing is listed; the exit code is today's")
			Expect(c.errOut()).To(ContainSubstring("Error: the check found 2 problems"))
		})

		It("takes its own -o json comparison as the next baseline", func() {
			first := keep(gappySnapshot())
			save(without("s1"))
			Expect(c.run("network", "check", "--snapshot", path, "--baseline", first, "-o", "json")).
				To(Equal(exitcode.ProblemsFound))
			second := filepath.Join(GinkgoT().TempDir(), "comparison.json")
			Expect(os.WriteFile(second, []byte(c.out()), 0o600)).To(Succeed())
			c = newCLI()

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", second)).To(Equal(exitcode.OK))

			Expect(c.errOut()).To(ContainSubstring("0 new, 0 resolved, 3 unchanged."))
		})

		DescribeTable("refuses what is not a choice, with exit 2 and before reading anything",
			func(args ...string) {
				save(gappySnapshot())

				Expect(c.run(append([]string{"network", "check", "--snapshot", path}, args...)...)).To(Equal(exitcode.Usage))

				Expect(c.out()).To(BeEmpty())
			},
			Entry("--fail-on without --baseline", "--fail-on", "any"),
			Entry("--baseline-show without --baseline", "--baseline-show", "unchanged"),
			Entry("a --fail-on that is neither new nor any", "--baseline", "x.json", "--fail-on", "all"),
			Entry("a --baseline-show that is not unchanged", "--baseline", "x.json", "--baseline-show", "resolved"),
		)

		It("exits 3 for a baseline it cannot match, saying to run the check again", func() {
			save(gappySnapshot())
			bad := tempFile(`[{"rule":"from-the-future","subject":"BER-01"}]`)

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", bad)).To(Equal(exitcode.Config))

			Expect(c.out()).To(BeEmpty())
			Expect(c.errOut()).To(ContainSubstring("from-the-future"))
			Expect(c.errOut()).To(ContainSubstring("fft network check -o json"))
		})

		It("exits 3 for a baseline that is not there", func() {
			save(gappySnapshot())

			Expect(c.run("network", "check", "--snapshot", path, "--baseline",
				filepath.Join(GinkgoT().TempDir(), "none.json"))).To(Equal(exitcode.Config))
		})

		It("does not call findings of rules left out with --rule resolved", func() {
			baseline := keep(gappySnapshot())

			Expect(c.run("network", "check", "--snapshot", path, "--baseline", baseline,
				"--rule", "offline-ref")).To(Equal(exitcode.OK))

			Expect(c.out()).To(BeEmpty(), "peer-coverage did not run: its finding is not fixed")
			Expect(c.errOut()).To(ContainSubstring("0 new, 0 resolved, 1 unchanged."))
			Expect(c.errOut()).To(ContainSubstring("Not compared: 1 finding of the baseline whose rule did not run in full."))
		})

		It("sends no request", func() {
			baseline := keep(gappySnapshot())
			api := c.fakeTenant(networkTenant)

			c.run("network", "check", "--snapshot", path, "--baseline", baseline)

			Expect(api.recorded()).To(BeEmpty())
		})

		It("leaves plain -o json a bare array of findings", func() {
			save(gappySnapshot())

			c.run("network", "check", "--snapshot", path, "-o", "json")

			Expect(strings.TrimSpace(c.out())).To(HavePrefix("["))
		})
	})
})

var _ = Describe("fft network infer and config", func() {
	var (
		c        *cli
		dir      string
		snapshot string
		config   string
	)

	BeforeEach(func() {
		c = newCLI()
		dir = GinkgoT().TempDir()
		snapshot = filepath.Join(dir, "s.json.gz")
		config = filepath.Join(dir, network.DefaultConfigFile)
		Expect(network.Save(snapshot, gappySnapshot())).To(Succeed())
	})

	write := func(text string) {
		GinkgoHelper()
		Expect(os.WriteFile(config, []byte(text), 0o600)).To(Succeed())
	}

	Describe("infer", func() {
		It("writes a config the check then follows, finding the same gap as an expectation", func() {
			Expect(c.run("network", "infer", "--snapshot", snapshot, "--out", config)).To(Equal(exitcode.OK))
			Expect(c.errOut()).To(ContainSubstring("Wrote " + config))

			Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config)).To(Equal(exitcode.ProblemsFound))

			Expect(c.out()).To(MatchRegexp(`(?m)^expect\s+BER-11\s+.*hub-coverage-de: 0 hubs reach it, and at least 1 should$`))
			Expect(c.errOut()).To(ContainSubstring("Hubs: 1, as the config pins them."))
			Expect(c.errOut()).To(ContainSubstring("Config " + config + ": 1 expectation, 0 suppressions in force."))
		})

		It("will not replace a file without --force", func() {
			write("version: 1\n")

			Expect(c.run("network", "infer", "--snapshot", snapshot, "--out", config)).To(Equal(exitcode.Usage))
			Expect(c.errOut()).To(ContainSubstring("pass --force"))

			Expect(c.run("network", "infer", "--snapshot", snapshot, "--out", config, "--force")).To(Equal(exitcode.OK))
		})

		It("prints the proposal on stdout with --out -", func() {
			Expect(c.run("network", "infer", "--snapshot", snapshot, "--out", "-")).To(Equal(exitcode.OK))

			Expect(c.out()).To(HavePrefix("# fft-network.yaml"))
			_, err := network.ParseConfig([]byte(c.out()), "stdout")
			Expect(err).NotTo(HaveOccurred())
		})

		It("lists the facilities it set aside as hubs under notHubs, and the check then agrees", func() {
			Expect(network.Save(snapshot, catchAllSnapshot())).To(Succeed())

			Expect(c.run("network", "infer", "--snapshot", snapshot, "--out", "-")).To(Equal(exitcode.OK))

			Expect(c.out()).To(ContainSubstring("    facilities:\n      - HUB-01\n"))
			Expect(c.out()).To(ContainSubstring("    notHubs:\n      # one connection to any MANAGED_FACILITY, 9-12 days, over 2× the hubs' median of 2 days\n" +
				"      - SHIP-07\n"))
			write(c.out())

			Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "config-drift")).
				To(Equal(exitcode.OK))
			Expect(c.errOut()).To(ContainSubstring("Hubs: 1, as the config pins them."))
			Expect(c.errOut()).NotTo(ContainSubstring("Set aside"), "a pinned hub tier sets nothing aside")
		})
	})

	Describe("check with a config", func() {
		It("does not report a finding the config suppresses, and counts it on stderr", func() {
			write("version: 1\nsuppress:\n" +
				"  - {rule: offline-ref, facility: OLD-01, reason: reopens in spring, until: 2099-03-01}\n" +
				"  - {rule: peer-coverage, facility: BER-11, reason: new store, until: 2099-03-01}\n")

			Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config)).To(Equal(exitcode.OK))

			Expect(c.out()).To(BeEmpty())
			Expect(c.errOut()).To(ContainSubstring("Suppressed by the config: 2 findings."))
		})

		It("warns about an expired suppression, which suppresses nothing", func() {
			write("version: 1\nsuppress:\n" +
				"  - {rule: offline-ref, facility: OLD-01, reason: reopens in spring, until: 2020-03-01}\n")

			Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config)).To(Equal(exitcode.ProblemsFound))

			Expect(c.errOut()).To(ContainSubstring("expired on 2020-03-01"))
			Expect(c.out()).To(ContainSubstring("offline-ref"))
		})

		It("names the facility of a reachableFrom set that misses the store", func() {
			write("version: 1\nexpect:\n  - name: both\n    for: {role: store}\n" +
				"    reachableFrom: {facilities: [HUB-01, SUP-01], atLeast: 2}\n")

			Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect", "-o", "json")).
				To(Equal(exitcode.ProblemsFound))

			var got []network.Finding
			Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0].Subject).To(Equal("BER-11"))
			Expect(got[0].Detail).To(Equal("both: HUB-01 does not reach it, and at least 2 of HUB-01, SUP-01 should"))
			Expect(got[0].Evidence).To(HaveKeyWithValue("missing", ConsistOf("HUB-01")))
		})

		It("reports a store a source reaches although the config says none may, with the connection as evidence", func() {
			write("version: 1\nexpect:\n  - name: supplier-stays-out\n    for: {role: store}\n" +
				"    reachableFrom: {role: supplier, atMost: 0}\n")

			Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config, "-o", "json")).To(Equal(exitcode.ProblemsFound))

			var findings []struct {
				Rule, Subject, Detail string
				Evidence              map[string]any
			}
			Expect(json.Unmarshal([]byte(c.out()), &findings)).To(Succeed())
			var ber1 map[string]any
			for _, f := range findings {
				if f.Rule == "expect" && f.Subject == "BER-01" {
					Expect(f.Detail).To(Equal("supplier-stays-out: SUP-01 reaches it, and at most 0 suppliers should"))
					ber1 = f.Evidence
				}
			}
			Expect(ber1).To(HaveKeyWithValue("connections", ConsistOf("s1")))
			Expect(ber1).To(HaveKeyWithValue("sources", ConsistOf("SUP-01")))
		})

		Describe("a facility that reaches every store through one wide connection", func() {
			// SHIP-07 has a wildcard connection with a long transit time: by reach it
			// is a hub, but the team may have reviewed it as none.
			BeforeEach(func() {
				wide := gappySnapshot()
				wide.Facilities = append(wide.Facilities, network.Facility{ID: "id-SHIP-07", TenantFacilityID: "SHIP-07",
					Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
				wide.Edges = append(wide.Edges, network.Edge{ID: "w1", Source: "id-SHIP-07",
					Target: network.Target{Type: network.TypeManaged}, Transit: &network.Transit{Min: 9, Max: 12}})
				Expect(network.Save(snapshot, wide)).To(Succeed())
			})

			It("is reported as a hub the config does not pin", func() {
				write("version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n")

				Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "config-drift")).
					To(Equal(exitcode.ProblemsFound))

				Expect(c.out()).To(MatchRegexp(`(?m)^config-drift\s+SHIP-07\s+.*roles\.hub does not pin it`))
			})

			It("is silent once the config lists it under notHubs", func() {
				write("version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n    notHubs: [SHIP-07]\n")

				Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "config-drift")).
					To(Equal(exitcode.OK))

				Expect(c.out()).To(BeEmpty())
			})

			It("makes validate refuse a facility that is both pinned and a notHub", func() {
				write("version: 1\nroles:\n  hub:\n    facilities: [HUB-01, SHIP-07]\n    notHubs: [SHIP-07]\n")

				Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)).
					To(Equal(exitcode.Config))

				Expect(c.out()).To(ContainSubstring("SHIP-07 is also pinned in roles.hub.facilities[1]"))
			})
		})

		It("exits 3 for a config it cannot use, naming the line", func() {
			write("version: 1\nexpect:\n  - name: x\n    for: {role: shop}\n    reachableFrom: {role: hub, atLeast: 1}\n")

			Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config)).To(Equal(exitcode.Config))

			Expect(c.errOut()).To(ContainSubstring(`line 4: expect[0].for.role: must be one of hub, store, supplier, not "shop"`))
		})

		It("exits 3 when the config it was pointed at is not there", func() {
			Expect(c.run("network", "check", "--snapshot", snapshot, "--config", config)).To(Equal(exitcode.Config))

			Expect(c.errOut()).To(ContainSubstring("there is no config file there"))
		})
	})

	Describe("config validate", func() {
		It("exits 0 and prints nothing for a valid file", func() {
			write("version: 1\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)).To(Equal(exitcode.OK))

			Expect(c.out()).To(BeEmpty())
			Expect(c.errOut()).To(ContainSubstring("is valid"))
		})

		It("lists every problem with its line, and exits 3", func() {
			write("version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-09]\nsuppress:\n" +
				"  - {rule: offline-ref, facility: OLD-01, reason: r, until: 2020-03-01}\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot, "-o", "json")).
				To(Equal(exitcode.Config))

			var got []map[string]any
			Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
			Expect(got).To(ConsistOf(
				HaveKeyWithValue("message", "HUB-09 is not a facility in the snapshot"),
				HaveKeyWithValue("message", ContainSubstring("expired on 2020-03-01")),
			))
			Expect(got[0]).To(HaveKeyWithValue("line", BeNumerically("==", 4)))
		})

		It("rejects a role together with facilities, naming the line", func() {
			write("version: 1\nexpect:\n  - name: a\n    for: {role: store}\n" +
				"    reachableFrom: {role: hub, facilities: [HUB-01], atLeast: 1}\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot, "-o", "json")).
				To(Equal(exitcode.Config))

			var got []map[string]any
			Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
			Expect(got).To(ConsistOf(And(
				HaveKeyWithValue("line", BeNumerically("==", 5)),
				HaveKeyWithValue("path", "expect[0].reachableFrom"))))
		})

		It("reports a reachableFrom facility the snapshot lacks, naming the line", func() {
			write("version: 1\nexpect:\n  - name: b\n    for: {role: store}\n    reachableFrom:\n" +
				"      facilities: [HUB-01, HUB-09]\n      atLeast: 1\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot, "-o", "json")).
				To(Equal(exitcode.Config))

			var got []map[string]any
			Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
			Expect(got).To(ConsistOf(And(
				HaveKeyWithValue("line", BeNumerically("==", 6)),
				HaveKeyWithValue("message", "HUB-09 is not a facility in the snapshot"))))
		})

		It("still checks the file itself when there is no snapshot", func() {
			write("version: 3\n")

			Expect(c.run("network", "config", "validate", "--config", config)).To(Equal(exitcode.Config))

			Expect(c.out()).To(MatchRegexp(`(?m)^1\s+version\s+must be 1`))
		})
	})

	It("prints the JSON Schema", func() {
		Expect(c.run("network", "config", "schema")).To(Equal(exitcode.OK))

		var schema map[string]any
		Expect(json.Unmarshal([]byte(c.out()), &schema)).To(Succeed())
		Expect(schema).To(HaveKeyWithValue("title", "fft-network.yaml"))
	})
})

var _ = Describe("fft network reach", func() {
	var (
		c    *cli
		path string
	)

	BeforeEach(func() {
		c = newCLI()
		path = filepath.Join(GinkgoT().TempDir(), "s.json.gz")
		Expect(network.Save(path, gappySnapshot())).To(Succeed())
	})

	It("lists the connections that could lead to a facility, and why each does not", func() {
		Expect(c.run("network", "reach", "--snapshot", path, "--to", "BER-11")).To(Equal(exitcode.OK))

		lines := strings.Split(strings.TrimSpace(c.out()), "\n")
		Expect(strings.Fields(lines[0])).To(Equal([]string{"CONNECTION", "SOURCE", "KIND", "RESULT", "TRANSIT", "REASON"}))
		Expect(lines[1]).To(MatchRegexp(`^s1\s+SUP-01\s+supplier\s+applies\s+-\s+every context entry passes$`))
		Expect(lines[2]).To(MatchRegexp(`^h1\s+HUB-01\s+hub\s+excluded\s+-\s+the target's excludedFacilityRefs lists it$`))
		Expect(c.errOut()).To(ContainSubstring("BER-11 (online, MANAGED_FACILITY), for an order with (no tags): 2 connections could lead there; 1 apply, 0 conditionally, 1 excluded."))
		Expect(c.errOut()).To(ContainSubstring("1 excluded: the target's excludedFacilityRefs lists it"))
	})

	It("keeps only the connections with the --result asked for", func() {
		Expect(c.run("network", "reach", "--snapshot", path, "--to", "BER-11", "--result", "excluded", "-o", "json")).
			To(Equal(exitcode.OK))

		var rows []map[string]any
		Expect(json.Unmarshal([]byte(c.out()), &rows)).To(Succeed())
		Expect(rows).To(HaveLen(1))
		Expect(rows[0]).To(HaveKeyWithValue("connection", "h1"))
	})

	DescribeTable("refuses what it cannot use",
		func(args ...string) {
			Expect(c.run(append([]string{"network", "reach", "--snapshot", path}, args...)...)).To(Equal(exitcode.Usage))
		},
		Entry("no facility", "--tag", "a=b"),
		Entry("a facility the snapshot does not have", "--to", "GONE-01"),
		Entry("a tag that is not id=value", "--to", "BER-11", "--tag", "express"),
		Entry("an unknown result", "--to", "BER-11", "--result", "maybe"),
	)
})

var _ = Describe("fft network report", func() {
	var (
		c    *cli
		dir  string
		path string
	)

	BeforeEach(func() {
		c = newCLI()
		dir = GinkgoT().TempDir()
		path = filepath.Join(dir, "s.json.gz")
		Expect(network.Save(path, gappySnapshot())).To(Succeed())
	})

	It("writes the page beside the snapshot, readable by its owner only, and prints its path", func() {
		Expect(c.run("network", "report", "--snapshot", path)).To(Equal(exitcode.OK))

		report := filepath.Join(dir, "s.report.html")
		Expect(c.out()).To(Equal(report + "\n"))
		testsupport.ExpectOwnerOnlyFile(report)
		page, err := os.ReadFile(report)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(page)).To(HavePrefix("<!DOCTYPE html>"))
		Expect(string(page)).To(ContainSubstring("BER-11"))
	})

	It("exits 0 although the check finds problems, and points at the check", func() {
		Expect(c.run("network", "report", "--snapshot", path)).To(Equal(exitcode.OK))

		Expect(c.errOut()).To(ContainSubstring("11 stores in 1 peer group, 1 kind of order; 2 findings (fft network check lists them)."))
	})

	It("prints the data the page draws under -o json", func() {
		Expect(c.run("network", "report", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))

		var v network.View
		Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
		Expect(v.Peers).To(Equal([]network.ViewPeer{{Key: "DE", Size: 11}}))
		Expect(v.Coverage[0].Kind).To(Equal(network.KindHub))
		Expect(v.Coverage[0].Cells[0][0].Missing).To(Equal([]string{"BER-11"}))
		Expect(filepath.Join(dir, "s.report.html")).To(BeAnExistingFile())
	})

	It("prints each neighbourhood's sets in full under -o json, although the page stores them once", func() {
		Expect(c.run("network", "report", "--snapshot", path, "--explain", "role:hub", "-o", "json")).To(Equal(exitcode.OK))

		var doc map[string]json.RawMessage
		Expect(json.Unmarshal([]byte(c.out()), &doc)).To(Succeed())
		Expect(doc).NotTo(HaveKey("bundleSets"))
		var nbs map[string]struct {
			Sets [][]map[string]any `json:"sets"`
		}
		Expect(json.Unmarshal(doc["neighbourhoods"], &nbs)).To(Succeed())
		Expect(nbs).To(HaveKey("HUB-01"))
		Expect(nbs["HUB-01"].Sets).NotTo(BeEmpty())
		Expect(nbs["HUB-01"].Sets[0][0]).To(HaveKey("reason"))
	})

	It("indexes under -o json every facility of the snapshot, not only the ones the view names", func() {
		Expect(c.run("network", "report", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))

		var v struct {
			Index network.ViewIndex `json:"index"`
		}
		Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
		snap := gappySnapshot()
		Expect(v.Index.Labels).To(HaveLen(len(snap.Facilities)))
		Expect(v.Index.Labels).To(ContainElement("BER-01"))
	})

	It("lists under -o json exactly the findings 'fft network check -o json' prints, naming their facilities", func() {
		s := gappySnapshot()
		// A second copy of the supplier's connection adds a duplicate-edge finding,
		// so the list spans three rules.
		s.Edges = append(s.Edges, network.Edge{ID: "s2", Source: "id-SUP-01", Target: network.Target{Type: network.TypeManaged}})
		s.Facilities[2].Name = "Old Town"
		Expect(network.Save(path, s)).To(Succeed())

		type key struct {
			Rule     string   `json:"rule"`
			Subject  string   `json:"subject"`
			Profiles []string `json:"profiles"`
		}
		Expect(c.run("network", "check", "--snapshot", path, "-o", "json")).To(Equal(exitcode.ProblemsFound))
		var checked []key
		Expect(json.Unmarshal([]byte(c.out()), &checked)).To(Succeed())

		c = newCLI()
		Expect(c.run("network", "report", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))
		var v struct {
			FindingList []key                           `json:"findingList"`
			Facilities  map[string]network.ViewFacility `json:"facilities"`
		}
		Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())

		Expect(checked).To(HaveLen(3))
		Expect(v.FindingList).To(Equal(checked))
		Expect(v.Facilities).To(HaveKeyWithValue("OLD-01", HaveField("Name", "Old Town")))
	})

	It("counts under -o json each expectation's fails as 'fft network check -o json' reports its findings", func() {
		config := filepath.Join(dir, "fft-network.yaml")
		Expect(os.WriteFile(config, []byte(`version: 1
expect:
  - name: reached
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 1}
  - name: supplied
    for: {role: store}
    reachableFrom: {role: supplier, atLeast: 1}
  - name: from-hub-01
    for: {role: store}
    reachableFrom: {facilities: [HUB-01], atLeast: 1}
suppress:
  - {rule: from-hub-01, facility: BER-11, reason: second route at go-live, until: 2099-01-15}
`), 0o600)).To(Succeed())

		Expect(c.run("network", "check", "--snapshot", path, "--config", config, "-o", "json")).To(Equal(exitcode.ProblemsFound))
		var checked []network.Finding
		Expect(json.Unmarshal([]byte(c.out()), &checked)).To(Succeed())
		failing := map[string]map[string]bool{}
		for _, f := range checked {
			if name, ok := f.Evidence["expectation"].(string); ok && f.Rule == network.RuleExpect {
				if failing[name] == nil {
					failing[name] = map[string]bool{}
				}
				failing[name][f.Subject] = true
			}
		}

		c = newCLI()
		Expect(c.run("network", "report", "--snapshot", path, "--config", config, "-o", "json")).To(Equal(exitcode.OK))
		var v network.View
		Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())

		type counts struct{ Targets, Holds, Fails, Suppressed int }
		got := map[string]counts{}
		for _, e := range v.Expectations {
			got[e.Name] = counts{e.Targets, e.Holds, e.Fails, e.Suppressed}
			Expect(e.Fails).To(Equal(len(failing[e.Name])), e.Name)
		}
		Expect(got).To(Equal(map[string]counts{
			"reached":     {Targets: 11, Holds: 10, Fails: 1},
			"supplied":    {Targets: 11, Holds: 11},
			"from-hub-01": {Targets: 11, Holds: 10, Suppressed: 1},
		}))
	})

	It("says where the page went on stderr under -o json, so an agent can hand it over", func() {
		Expect(c.run("network", "report", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))

		Expect(c.errOut()).To(ContainSubstring("Report written to " + filepath.Join(dir, "s.report.html")))
		// stdout stays the data and nothing else.
		Expect(json.Valid([]byte(c.out()))).To(BeTrue())
	})

	It("refuses --out - with -o json, which ask for different things on one stdout, and writes nothing", func() {
		Expect(c.run("network", "report", "--snapshot", path, "--out", "-", "-o", "json")).To(Equal(exitcode.Usage))

		Expect(c.out()).To(BeEmpty())
		Expect(c.errOut()).To(ContainSubstring("--out -"))
		Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile())
	})

	It("prints the page itself with --out -, and writes no file", func() {
		Expect(c.run("network", "report", "--snapshot", path, "--out", "-")).To(Equal(exitcode.OK))

		Expect(c.out()).To(HavePrefix("<!DOCTYPE html>"))
		Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile())
	})

	It("warns when it writes into a git working tree", func() {
		repo := filepath.Join(dir, "repo")
		Expect(os.MkdirAll(filepath.Join(repo, ".git"), 0o700)).To(Succeed())
		out := filepath.Join(repo, "docs", "gaps.html")

		Expect(c.run("network", "report", "--snapshot", path, "--out", out)).To(Equal(exitcode.OK))

		Expect(c.errOut()).To(ContainSubstring("inside the repository at " + repo))
		Expect(out).To(BeAnExistingFile())
	})

	It("exits 3 and says how to take one when there is no snapshot", func() {
		Expect(c.run("network", "report", "--snapshot", filepath.Join(dir, "none.json.gz"))).To(Equal(exitcode.Config))

		Expect(c.errOut()).To(ContainSubstring("fft network snapshot"))
	})

	It("explains the connections of the facilities the findings name, and of those asked for", func() {
		Expect(c.run("network", "report", "--snapshot", path, "--facility", "BER-03", "-o", "json")).To(Equal(exitcode.OK))

		var v network.View
		Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
		Expect(v.Neighbourhoods).To(HaveKey("BER-11"))
		Expect(v.Neighbourhoods).To(HaveKey("OLD-01"))
		Expect(v.Neighbourhoods).To(HaveKey("BER-03"))
	})

	It("carries a matrix per hub, per role and per expectation's sources under -o json, the kinds' still marked by kind", func() {
		// A second hub, which reaches every store: "some hub" then misses none,
		// and only HUB-01's own matrix shows BER-11.
		s := gappySnapshot()
		s.Facilities = append(s.Facilities, network.Facility{ID: "id-HUB-02", TenantFacilityID: "HUB-02",
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
		s.Edges = append(s.Edges, network.Edge{ID: "h2", Source: "id-HUB-02", Target: network.Target{Type: network.TypeManaged}})
		Expect(network.Save(path, s)).To(Succeed())
		config := filepath.Join(dir, network.DefaultConfigFile)
		Expect(os.WriteFile(config, []byte(`version: 1
roles:
  xd: {facilities: [SUP-01]}
expect:
  - name: hub-01-lane
    for: {role: store}
    reachableFrom: {facilities: [HUB-01], atLeast: 1}
`), 0o600)).To(Succeed())

		Expect(c.run("network", "report", "--snapshot", path, "--config", config, "-o", "json")).To(Equal(exitcode.OK))

		var v network.View
		Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
		sources := map[string]network.CoverageMatrix{}
		kinds := []network.Kind{}
		for _, m := range v.Coverage {
			sources[m.Source] = m
			if m.Kind != "" {
				kinds = append(kinds, m.Kind)
			}
		}
		Expect(kinds).To(Equal([]network.Kind{network.KindHub, network.KindSupplier, network.KindAny}))
		Expect(sources).To(HaveKey("hub:HUB-01"))
		Expect(sources).To(HaveKey("hub:HUB-02"))
		Expect(sources).To(HaveKey("role:xd"))
		Expect(sources).To(HaveKey("expect:hub-01-lane"))
		Expect(sources["kind:hub"].Cells[0][0].Have).To(Equal(11))
		Expect(sources["hub:HUB-01"].Cells[0][0].Missing).To(Equal([]string{"BER-11"}))
		Expect(sources["expect:hub-01-lane"].Group).To(Equal(network.SourceGroupExpectations))
		Expect(sources["expect:hub-01-lane"].Cells).To(Equal(sources["hub:HUB-01"].Cells))
		// jq '.coverage[] | select(.kind == "hub")' still finds one matrix: the
		// others carry no kind at all.
		var raw struct {
			Coverage []map[string]any `json:"coverage"`
		}
		Expect(json.Unmarshal([]byte(c.out()), &raw)).To(Succeed())
		hubs := 0
		for _, m := range raw.Coverage {
			if m["kind"] == "hub" {
				hubs++
			}
			if m["group"] != network.SourceGroupKinds {
				Expect(m).NotTo(HaveKey("kind"))
			}
		}
		Expect(hubs).To(Equal(1))
	})

	// A hint that names a source must name it in the form 'coverage --from'
	// reads: the label of a role is a bare name that --from takes for a facility
	// id, and answers with an empty table and exit 0, not an error.
	It("gives each per-source matrix the --from argument that measures it, and it counts the same", func() {
		s := gappySnapshot()
		s.Facilities = append(s.Facilities, network.Facility{ID: "id-HUB-02", TenantFacilityID: "HUB-02",
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
		s.Edges = append(s.Edges, network.Edge{ID: "h2", Source: "id-HUB-02",
			Target: network.Target{Type: network.TypeManaged, ExcludedFacilities: []string{"id-BER-10", "id-BER-11"}}})
		Expect(network.Save(path, s)).To(Succeed())
		config := filepath.Join(dir, network.DefaultConfigFile)
		Expect(os.WriteFile(config, []byte(`version: 1
roles:
  xd: {facilities: [SUP-01]}
expect:
  - name: hub-02-lane
    for: {role: store}
    reachableFrom: {facilities: [HUB-02], atLeast: 1}
  - name: any-supplier
    for: {role: store}
    reachableFrom: {type: SUPPLIER, atLeast: 1}
`), 0o600)).To(Succeed())
		Expect(c.run("network", "report", "--snapshot", path, "--config", config, "-o", "json")).To(Equal(exitcode.OK))
		var v network.View
		Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())

		from := map[string]string{}
		for _, m := range v.Coverage {
			from[m.Source] = m.From
		}
		Expect(from).To(Equal(map[string]string{
			"kind:hub": "", "kind:supplier": "", "kind:any": "",
			"hub:HUB-01": "HUB-01", "hub:HUB-02": "HUB-02", "role:xd": "role:xd",
			"expect:hub-02-lane": "HUB-02", "expect:any-supplier": "type:SUPPLIER",
		}))

		// Each source here has one member, so a coverage row is the matrix's cell.
		for _, m := range v.Coverage {
			if m.From == "" {
				continue
			}
			c.stderr.Reset()
			c.stdout.Reset()
			Expect(c.run("network", "coverage", "--snapshot", path, "--config", config, "--from", m.From, "-o", "json")).
				To(Equal(exitcode.OK), m.Source)
			var rows []network.CoverageRow
			Expect(json.Unmarshal([]byte(c.out()), &rows)).To(Succeed(), m.Source)
			Expect(rows).NotTo(BeEmpty(), m.Source)
			for _, row := range rows {
				pi, gi := -1, -1
				for k, p := range v.Profiles {
					if p.Name == row.Profile {
						pi = k
					}
				}
				for k, p := range v.Peers {
					if p.Key == row.Group {
						gi = k
					}
				}
				Expect(pi).To(BeNumerically(">=", 0), m.Source)
				Expect(gi).To(BeNumerically(">=", 0), m.Source)
				Expect(m.Cells[gi][pi].Have).To(Equal(row.Reached), m.Source+" / "+row.Group+" / "+row.Profile)
			}
		}
	})

	It("counts each per-source matrix within a transit limit as 'fft network coverage --max-transit-days' does", func() {
		s := gappySnapshot()
		s.Facilities = append(s.Facilities, network.Facility{ID: "id-HUB-02", TenantFacilityID: "HUB-02",
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
		s.Edges[0].Transit = &network.Transit{Min: 1, Max: 1}
		// HUB-02 reaches BER-01 to BER-04 in a day and the rest of Berlin in four.
		s.Edges = append(s.Edges,
			network.Edge{ID: "h2-fast", Source: "id-HUB-02", Target: network.Target{Type: network.TypeManaged,
				ExcludedFacilities: []string{"id-BER-05", "id-BER-06", "id-BER-07", "id-BER-08", "id-BER-09", "id-BER-10", "id-BER-11"}},
				Transit: &network.Transit{Min: 1, Max: 1}},
			network.Edge{ID: "h2-slow", Source: "id-HUB-02", Target: network.Target{Type: network.TypeManaged},
				Transit: &network.Transit{Min: 3, Max: 4}})
		Expect(network.Save(path, s)).To(Succeed())
		Expect(c.run("network", "report", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))
		var v network.View
		Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
		li := slices.Index(v.TransitLimits, 2)
		Expect(li).To(BeNumerically(">=", 0), "%v", v.TransitLimits)

		checked := 0
		for _, m := range v.Coverage {
			if m.From == "" {
				continue
			}
			c.stderr.Reset()
			c.stdout.Reset()
			Expect(c.run("network", "coverage", "--snapshot", path, "--from", m.From,
				"--max-transit-days", "2", "--missing", "-o", "json")).To(Equal(exitcode.OK), m.Source)
			var rows []network.CoverageRow
			Expect(json.Unmarshal([]byte(c.out()), &rows)).To(Succeed(), m.Source)
			Expect(rows).To(HaveLen(1), m.Source)
			cell := m.Cells[0][0]
			within := m.Within[li].Have[0][0]
			Expect(within).To(Equal(rows[0].Reached), m.Source)
			named := slices.Clone(cell.Missing)
			for _, b := range cell.BeyondAt(within) {
				named = append(named, b.Store)
			}
			Expect(named).To(ConsistOf(rows[0].Missing), m.Source)
			checked++
		}
		Expect(checked).To(Equal(2))
		hub2 := v.Coverage[slices.IndexFunc(v.Coverage, func(m network.CoverageMatrix) bool { return m.Source == "hub:HUB-02" })]
		Expect(hub2.Within[li].Have[0][0]).To(Equal(4))
		Expect(hub2.Cells[0][0].BeyondAt(4)).To(HaveLen(7), "BER-05 to BER-11, reached in four days")
	})

	It("says on stderr which sources the heatmap has no matrix of, when there are too many to carry", func() {
		s := gappySnapshot()
		for i := 1; i <= network.MaxSourceMatrices+1; i++ {
			hub := fmt.Sprintf("HUB-X%02d", i)
			s.Facilities = append(s.Facilities, network.Facility{ID: "id-" + hub, TenantFacilityID: hub,
				Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
			s.Edges = append(s.Edges, network.Edge{ID: "x" + hub, Source: "id-" + hub, Target: network.Target{Type: network.TypeManaged}})
		}
		Expect(network.Save(path, s)).To(Succeed())

		Expect(c.run("network", "report", "--snapshot", path)).To(Equal(exitcode.OK))

		Expect(c.errOut()).To(ContainSubstring(fmt.Sprintf(
			"The heatmap shows %d sources on their own; 2 more are left out, and "+
				"fft network coverage --from <source> measures any of them: --from HUB-X50; --from HUB-X51.",
			network.MaxSourceMatrices)))
	})

	It("lists the suppressions in force with their counts under -o json, and the expired ones apart", func() {
		config := filepath.Join(dir, "fft-network.yaml")
		Expect(os.WriteFile(config, []byte("version: 1\nsuppress:\n"+
			"  - {rule: peer-coverage, facility: BER-11, reason: new store, until: 2099-03-01}\n"+
			"  - {rule: offline-ref, facility: OLD-01, reason: reopened, until: 2020-03-01}\n"), 0o600)).To(Succeed())

		Expect(c.run("network", "report", "--snapshot", path, "--config", config, "-o", "json")).To(Equal(exitcode.OK))

		var v network.View
		Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
		Expect(v.Suppressed).To(Equal(1))
		Expect(v.Suppressions).To(Equal([]network.ViewSuppression{
			{Rule: "peer-coverage", Matches: "facility BER-11", Reason: "new store", Until: "2099-03-01", Count: 1},
		}))
		Expect(v.ExpiredSuppressions).To(Equal([]network.ViewSuppression{
			{Rule: "offline-ref", Matches: "facility OLD-01", Reason: "reopened", Until: "2020-03-01"},
		}))
		Expect(v.Findings).To(HaveKeyWithValue("offline-ref", 1), "an expired suppression suppresses nothing")
	})

	It("says on stderr how many facilities --max-facilities left out", func() {
		Expect(c.run("network", "report", "--snapshot", path, "--max-facilities", "1")).To(Equal(exitcode.OK))

		Expect(c.errOut()).To(ContainSubstring("1 more are left out (--max-facilities)"))
	})

	Describe("--explain", func() {
		view := func(args ...string) network.View {
			GinkgoHelper()
			Expect(c.run(append([]string{"network", "report", "--snapshot", path, "-o", "json"}, args...)...)).To(Equal(exitcode.OK))
			var v network.View
			Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
			return v
		}

		It("explains every facility a role holds, and counts them as asked for", func() {
			v := view("--explain", "role:hub")

			Expect(v.Neighbourhoods).To(HaveKey("HUB-01"))
			Expect(v.Explained).To(Equal(network.ViewExplained{Asked: 1, Findings: 2}))
		})

		It("adds to --facility, and is repeated for any of its selectors", func() {
			v := view("--facility", "BER-03", "--explain", "type:SUPPLIER", "--explain", "role:hub")

			Expect(v.Neighbourhoods).To(HaveKey("BER-03"))
			Expect(v.Neighbourhoods).To(HaveKey("SUP-01"))
			Expect(v.Neighbourhoods).To(HaveKey("HUB-01"))
			Expect(v.Explained.Asked).To(Equal(3))
		})

		It("reads a selector's items as all to match, as coverage's --from does", func() {
			v := view("--explain", "type:MANAGED_FACILITY,address.country=DE,BER-04")

			Expect(v.Neighbourhoods).To(HaveKey("BER-04"))
			Expect(v.Explained.Asked).To(Equal(1))
		})

		It("puts what it picks first under --max-facilities, and says what the cap left out", func() {
			v := view("--explain", "role:store", "--max-facilities", "3")

			Expect(v.Neighbourhoods).To(HaveLen(3))
			Expect(v.Explained).To(Equal(network.ViewExplained{Asked: 3}))
			Expect(v.Omitted).To(Equal(9), "the other eight stores and OLD-01, which a finding names")
			Expect(c.errOut()).To(ContainSubstring("9 more are left out (--max-facilities)"))
		})

		It("says on stderr what the page explains, by why, and how large it is", func() {
			view("--explain", "role:hub")

			Expect(c.errOut()).To(MatchRegexp(`The page explains the connections of 3 facilities: 1 asked for, ` +
				`2 a finding names, 0 a coverage cell lists\. It is [0-9.]+ kB\.`))
		})

		It("says so when a selector picks nothing, and still writes the page", func() {
			view("--explain", "address.country=FR")

			Expect(c.errOut()).To(ContainSubstring("--explain address.country=FR picks no facility."))
			Expect(filepath.Join(dir, "s.report.html")).To(BeAnExistingFile())
		})

		DescribeTable("refuses a selector in the words coverage's --from does, and writes nothing",
			func(selector, says string) {
				Expect(c.run("network", "report", "--snapshot", path, "--explain", selector)).To(Equal(exitcode.Usage))

				Expect(c.errOut()).To(ContainSubstring("--explain"))
				Expect(c.errOut()).To(ContainSubstring(says))
				Expect(c.out()).To(BeEmpty())
				Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile())
			},
			Entry("an empty role", "role:", "name exactly one role"),
			Entry("a role mixed with a selector", "role:hub,type:SUPPLIER", "not both"),
			Entry("a role nobody defined", "role:nope", `the role "nope" is neither a built-in role`),
			Entry("a field that does not exist", "city=Berlin", `unknown field "city"`),
			Entry("a type there is none of", "type:STORE", "type must be"),
			Entry("a facility the snapshot does not have", "NOPE-01", "NOPE-01 is not a facility in the snapshot"),
		)
	})

	DescribeTable("refuses what it cannot use, before writing anything",
		func(args ...string) {
			Expect(c.run(append([]string{"network", "report", "--snapshot", path}, args...)...)).To(Equal(exitcode.Usage))

			Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile())
		},
		Entry("a facility the snapshot does not have", "--facility", "NOPE-01"),
		Entry("no facilities to explain", "--max-facilities", "0"),
	)

	It("sends no request", func() {
		api := c.fakeTenant(networkTenant)

		c.run("network", "report", "--snapshot", path)

		Expect(api.recorded()).To(BeEmpty())
	})

	// The page's "Config file" line once read fft-network.yaml whatever --config
	// named, and never the base; with one config per tenant, a report did not
	// say which it was drawn with. These read the JSON by its names, which are
	// the interface jq scripts use.
	Describe("the config file it names", func() {
		write := func(name, text string) {
			GinkgoHelper()
			file := filepath.Join(dir, name)
			Expect(os.MkdirAll(filepath.Dir(file), 0o700)).To(Succeed())
			Expect(os.WriteFile(file, []byte(text), 0o600)).To(Succeed())
		}
		decided := func(args ...string) map[string]any {
			GinkgoHelper()
			Expect(c.run(append([]string{"network", "report", "--snapshot", path, "-o", "json"}, args...)...)).
				To(Equal(exitcode.OK))
			var v struct{ Decided map[string]any }
			Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
			return v.Decided
		}

		BeforeEach(func() {
			// --config is relative to where fft runs, as a user types it.
			GinkgoT().Chdir(dir)
		})

		It("is the file --config named, not the default", func() {
			write("other.yaml", "version: 1\n")

			d := decided("--config", "other.yaml")

			Expect(d).To(HaveKeyWithValue("fromFile", true))
			Expect(d).To(HaveKeyWithValue("configFile", "other.yaml"))
			Expect(d).NotTo(HaveKey("configBase"))
		})

		It("is the default file when --config is not given and it exists", func() {
			write(network.DefaultConfigFile, "version: 1\n")

			Expect(decided()).To(HaveKeyWithValue("configFile", network.DefaultConfigFile))
		})

		It("names the base the config extends, as its extends: wrote it", func() {
			write("base.yaml", "version: 1\n")
			write(filepath.Join("tenants", "test.yaml"), "version: 1\nextends: ../base.yaml\n")

			d := decided("--config", filepath.Join("tenants", "test.yaml"))

			Expect(d).To(HaveKeyWithValue("configFile", filepath.Join("tenants", "test.yaml")))
			Expect(d).To(HaveKeyWithValue("configBase", "../base.yaml"))
		})

		It("names an absolute --config by its file name, so a shared page carries no home directory", func() {
			write("base.yaml", "version: 1\n")
			write("other.yaml", "version: 1\nextends: base.yaml\n")

			d := decided("--config", filepath.Join(dir, "other.yaml"))

			Expect(d).To(HaveKeyWithValue("configFile", "other.yaml"))
			Expect(d).To(HaveKeyWithValue("configBase", "base.yaml"))
			Expect(c.out()).NotTo(ContainSubstring(dir))
		})

		It("names none without a config file, and says nothing came from one", func() {
			d := decided()

			Expect(d).To(HaveKeyWithValue("fromFile", false))
			Expect(d).NotTo(HaveKey("configFile"))
			Expect(d).NotTo(HaveKey("configBase"))
		})

		It("counts the expectations and the suppressions in force as check does on stderr", func() {
			write("base.yaml", "version: 1\nsuppress:\n"+
				"  - {rule: offline-ref, facility: OLD-01, reason: reopens in spring, until: 2099-03-01}\n"+
				"  - {rule: peer-coverage, facility: BER-11, reason: expired, until: 2020-03-01}\n")
			write("other.yaml", "version: 1\nextends: base.yaml\nexpect:\n"+
				"  - name: both\n    for: {role: store}\n    reachableFrom: {facilities: [HUB-01, SUP-01], atLeast: 2}\n")

			c.run("network", "check", "--snapshot", path, "--config", "other.yaml")
			Expect(c.errOut()).To(ContainSubstring("1 expectation, 1 suppression in force."))
			c = newCLI()

			d := decided("--config", "other.yaml")

			Expect(d).To(HaveKeyWithValue("expectations", BeNumerically("==", 1)))
			Expect(d).To(HaveKeyWithValue("suppressions", BeNumerically("==", 1)))
		})
	})

	// The report's comparison is check --baseline's, run on the same Report:
	// these hold the two commands to the same counts, refusal and words.
	Describe("--baseline", func() {
		without := func(edgeIDs ...string) *network.Snapshot {
			s := gappySnapshot()
			s.Edges = slices.DeleteFunc(s.Edges, func(e network.Edge) bool { return slices.Contains(edgeIDs, e.ID) })
			return s
		}
		// keep is what CI kept of an earlier check of s. It leaves the harness
		// fresh, so what a spec reads afterwards is its own run's output.
		keep := func(s *network.Snapshot) string {
			GinkgoHelper()
			Expect(network.Save(path, s)).To(Succeed())
			c.run("network", "check", "--snapshot", path, "-o", "json")
			file := filepath.Join(GinkgoT().TempDir(), "check.json")
			Expect(os.WriteFile(file, []byte(c.out()), 0o600)).To(Succeed())
			c = newCLI()
			return file
		}
		type report struct {
			FindingList []struct{ Rule, Subject, Baseline string }
			Baseline    *struct {
				Source   string
				Counts   network.BaselineCounts
				Resolved []struct{ Rule, Subject string }
			}
		}

		When("one finding is new, one unchanged and one resolved", func() {
			var baseline string
			BeforeEach(func() {
				// Without s1 BER-11 has no source at all; without o1 nothing
				// leads to OLD-01 any more.
				baseline = keep(gappySnapshot())
				Expect(network.Save(path, without("s1", "o1"))).To(Succeed())
			})

			It("counts under -o json what 'fft network check --baseline' counts, and exits 0", func() {
				Expect(c.run("network", "check", "--snapshot", path, "--baseline", baseline, "-o", "json")).
					To(Equal(exitcode.ProblemsFound))
				var checked struct{ Counts network.BaselineCounts }
				Expect(json.Unmarshal([]byte(c.out()), &checked)).To(Succeed())
				Expect(checked.Counts).To(Equal(network.BaselineCounts{New: 1, Unchanged: 1, Resolved: 1}), "the spec's premise")
				c = newCLI()

				Expect(c.run("network", "report", "--snapshot", path, "--baseline", baseline, "-o", "json")).
					To(Equal(exitcode.OK), "the report draws; the check is the gate")

				var v report
				Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
				Expect(v.Baseline).NotTo(BeNil())
				Expect(v.Baseline.Counts).To(Equal(checked.Counts))
				// The page is passed around: an absolute path is named by its file.
				Expect(v.Baseline.Source).To(Equal("check.json"))
				Expect(v.Baseline.Resolved).To(HaveLen(1))
				Expect(v.Baseline.Resolved[0].Rule).To(Equal("offline-ref"))
				Expect(v.Baseline.Resolved[0].Subject).To(Equal("OLD-01"))
				marked := map[string]string{}
				for _, f := range v.FindingList {
					marked[f.Rule+" "+f.Subject] = f.Baseline
				}
				Expect(marked).To(Equal(map[string]string{
					"no-source BER-11":     network.BaselineNew,
					"peer-coverage BER-11": network.BaselineUnchanged,
				}))
			})

			It("counts on stderr in the words of 'fft network check --baseline'", func() {
				Expect(c.run("network", "report", "--snapshot", path, "--baseline", baseline)).To(Equal(exitcode.OK))

				Expect(c.errOut()).To(ContainSubstring("Baseline " + baseline + ": 1 new, 1 resolved, 1 unchanged."))
				Expect(c.out()).To(Equal(filepath.Join(dir, "s.report.html")+"\n"), "stdout is still the page's path")
			})
		})

		It("exits as 'fft network check' does, with its message, for a baseline it cannot match", func() {
			bad := tempFile(`[{"rule":"from-the-future","subject":"BER-01"}]`)
			checkCode := c.run("network", "check", "--snapshot", path, "--baseline", bad)
			checkErr := c.errOut()
			Expect(checkCode).To(Equal(exitcode.Config), "the spec's premise")
			c = newCLI()

			Expect(c.run("network", "report", "--snapshot", path, "--baseline", bad)).To(Equal(checkCode))

			Expect(c.errOut()).To(Equal(checkErr))
			Expect(c.out()).To(BeEmpty())
			Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile(), "it refuses before drawing anything")
		})

		It("leaves the report as it was without the flag", func() {
			Expect(c.run("network", "report", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))

			var v map[string]any
			Expect(json.Unmarshal([]byte(c.out()), &v)).To(Succeed())
			Expect(v).NotTo(HaveKey("baseline"))
			Expect(v["findingList"]).NotTo(BeEmpty())
			for _, f := range v["findingList"].([]any) {
				Expect(f).NotTo(HaveKey("baseline"))
			}
			Expect(c.errOut()).NotTo(ContainSubstring("Baseline"))
		})
	})
})
