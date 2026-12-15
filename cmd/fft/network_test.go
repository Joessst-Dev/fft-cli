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
	var harness *cli

	BeforeEach(func() { harness = newCLI() })

	defaultPath := func() string {
		path, err := defaultSnapshotPath(&Deps{}, network.Source{
			Project: config.EphemeralName, BaseURL: os.Getenv(config.EnvBaseURL)})
		Expect(err).NotTo(HaveOccurred())
		return path
	}

	It("writes the network to the project's file in the cache directory, readable by its owner only", func() {
		// given
		harness.fakeTenant(networkTenant)

		// when
		exit := harness.run("network", "snapshot")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		snapshot, err := network.Load(defaultPath())
		Expect(err).NotTo(HaveOccurred())
		Expect(snapshot.Facilities).To(HaveLen(2))
		Expect(snapshot.Edges).To(HaveLen(1))
		Expect(snapshot.OrderProfiles).To(HaveLen(1))
		testsupport.ExpectOwnerOnlyFile(defaultPath())
	})

	DescribeTable("naming the default file after the tenant",
		func(first, second network.Source) {
			// when
			firstPath, firstErr := defaultSnapshotPath(&Deps{}, first)
			secondPath, secondErr := defaultSnapshotPath(&Deps{}, second)

			// then
			Expect(firstErr).NotTo(HaveOccurred())
			Expect(secondErr).NotTo(HaveOccurred())

			// One file for two tenants means the second crawl truncates the
			// first's journal and overwrites its snapshot.
			Expect(firstPath).NotTo(Equal(secondPath))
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
		// given
		source := network.Source{Project: "acme", BaseURL: "https://a.example"}

		// when
		first, firstErr := defaultSnapshotPath(&Deps{}, source)
		second, secondErr := defaultSnapshotPath(&Deps{}, source)

		// then
		Expect(firstErr).NotTo(HaveOccurred())
		Expect(secondErr).NotTo(HaveOccurred())
		Expect(second).To(Equal(first))
	})

	It("prints a summary on stdout and its progress on stderr", func() {
		// given
		harness.fakeTenant(networkTenant)

		// when
		exit := harness.run("network", "snapshot")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		lines := strings.Split(strings.TrimSpace(harness.out()), "\n")
		Expect(lines).To(HaveLen(2))
		Expect(strings.Fields(lines[0])).To(Equal(strings.Fields(
			"FACILITIES ONLINE CONNECTIONS GROUPS STRATEGIES DECISION LOGS ORDER PROFILES")))
		Expect(strings.Fields(lines[1])).To(Equal([]string{"2", "1", "1", "0", "1", "1", "1"}))
		Expect(harness.errOut()).To(ContainSubstring("reading the connections of 2 facilities"))
		Expect(harness.errOut()).To(ContainSubstring("Snapshot written to " + defaultPath()))
	})

	It("names the snapshot's path in the -o json summary, so a script can find it", func() {
		// given
		harness.fakeTenant(networkTenant)
		out := filepath.Join(GinkgoT().TempDir(), "n.json.gz")

		// when
		exit := harness.run("network", "snapshot", "--out", out, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var sum map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &sum)).To(Succeed())
		Expect(sum).To(HaveKeyWithValue("path", out))
		Expect(sum).To(HaveKeyWithValue("connections", BeNumerically("==", 1)))
		Expect(out).To(BeAnExistingFile())
	})

	It("warns that a token it cannot renew may expire mid-crawl", func() {
		// given
		harness.fakeTenant(networkTenant)

		// when
		exit := harness.run("network", "snapshot")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("cannot be renewed"))
	})

	It("runs under --read-only, since every request it sends is a read", func() {
		// given
		api := harness.fakeTenant(networkTenant)

		// when
		exit := harness.run("--read-only", "network", "snapshot")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		for _, call := range api.recorded() {
			if call.Method == http.MethodPost {
				Expect(call.Path).To(HaveSuffix("/search"))
			} else {
				Expect(call.Method).To(Equal(http.MethodGet))
			}
		}
	})

	It("skips the decision logs and orders with --decision-logs 0", func() {
		// given
		api := harness.fakeTenant(networkTenant)

		// when
		exit := harness.run("network", "snapshot", "--decision-logs", "0")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		for _, call := range api.recorded() {
			Expect(call.Path).NotTo(HavePrefix("/api/routing/decisionlogs"))
			Expect(call.Path).NotTo(HavePrefix("/api/orders"))
		}
	})

	It("carries on after a gateway throttles", func() {
		// given
		throttled := 0
		harness.fakeTenant(func(w http.ResponseWriter, r *http.Request, body []byte) {
			if r.URL.Path == "/api/facilities/fra-uuid/connections" && throttled < 3 {
				throttled++
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			networkTenant(w, r, body)
		})

		// when
		exit := harness.run("network", "snapshot")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("pausing 1m0s"))
	})

	When("the API refuses the facility search as 'Query too complex'", func() {
		It("stops at once with the explanation and the 400's exit code, without pausing", func() {
			// given
			harness.fakeTenant(func(w http.ResponseWriter, r *http.Request, body []byte) {
				if r.URL.Path == "/api/facilities/search" {
					writeJSON(w, http.StatusBadRequest, queryTooComplex)
					return
				}
				networkTenant(w, r, body)
			})

			// when
			exit := harness.run("network", "snapshot")

			// then
			Expect(exit).To(Equal(exitcode.General))
			Expect(harness.errOut()).To(ContainSubstring("Query too complex"))
			Expect(harness.errOut()).To(ContainSubstring(`A smaller page size (--size, or the body's "size") will not help`))
			Expect(harness.errOut()).NotTo(ContainSubstring("pausing"))
			Expect(harness.out()).To(BeEmpty())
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
			// given
			harness.fakeTenant(refuseFRA)

			// when
			exit := harness.run("network", "snapshot", "--concurrency", "1")

			// then
			Expect(exit).To(Equal(exitcode.Forbidden))
			Expect(harness.errOut()).To(ContainSubstring("--resume"))
			Expect(defaultPath() + network.JournalSuffix).To(BeAnExistingFile())
			Expect(defaultPath()).NotTo(BeAnExistingFile())
		})

		It("continues with --resume without reading again what it already has", func() {
			// given
			refusing := true
			api := harness.fakeTenant(func(w http.ResponseWriter, r *http.Request, body []byte) {
				if refusing {
					refuseFRA(w, r, body)
					return
				}
				networkTenant(w, r, body)
			})
			Expect(harness.run("network", "snapshot", "--concurrency", "1")).To(Equal(exitcode.Forbidden))
			before := len(api.recorded())

			refusing = false

			// when
			exit := harness.run("network", "snapshot", "--resume")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			for _, call := range api.recorded()[before:] {
				Expect(call.Path).NotTo(Equal("/api/facilities/ber-uuid/connections"))
			}
			snapshot, err := network.Load(defaultPath())
			Expect(err).NotTo(HaveOccurred())
			Expect(snapshot.Edges).To(HaveLen(1))
			Expect(snapshot.Stats.Resumed).To(Equal(1))
		})
	})

	DescribeTable("refuses a flag out of range before sending anything",
		func(args ...string) {
			// given
			api := harness.fakeTenant(networkTenant)

			// when
			exit := harness.run(append([]string{"network", "snapshot"}, args...)...)

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(api.recorded()).To(BeEmpty())
		},
		Entry("no concurrency", "--concurrency", "0"),
		Entry("more concurrency than the tenant should bear", "--concurrency", "9"),
		Entry("a negative number of decision logs", "--decision-logs", "-1"),
		Entry("more decision logs than one page holds", "--decision-logs", "251"),
	)
})

var _ = Describe("the read-only gate on a command that sends several operations", func() {
	var harness *cli

	BeforeEach(func() { harness = newCLI() })

	gated := func(ids string) *cobra.Command {
		return &cobra.Command{Use: "crawl", Annotations: map[string]string{annotationOperations: ids}}
	}

	It("lets it run when every operation is a read", func() {
		// given
		harness.headless()
		harness.setenv(config.EnvReadOnly, "1")
		Expect(harness.deps.complete(newRootCmd(harness.deps))).To(Succeed())

		// when
		err := harness.deps.guard(gated("searchFacility,getFacilityConnections"), nil)

		// then
		Expect(err).To(Succeed())
	})

	It("refuses it when any one of them writes", func() {
		// given
		harness.headless()
		harness.setenv(config.EnvReadOnly, "1")
		Expect(harness.deps.complete(newRootCmd(harness.deps))).To(Succeed())

		// when
		err := harness.deps.guard(gated("searchFacility,addFacility"), nil)

		// then
		Expect(exitcode.FromError(err)).To(Equal(exitcode.ReadOnly))
	})

	It("refuses it when an operation is not in the spec, whatever the project", func() {
		// when
		err := harness.deps.guard(gated("searchFacility,noSuchOperation"), nil)

		// then
		Expect(err).To(MatchError(ContainSubstring(`"noSuchOperation"`)))
	})
})

// gappySnapshot is a hub supplying eleven Berlin stores but BER-11, a supplier
// supplying all of them, and a connection to a facility that is offline.
func gappySnapshot() *network.Snapshot {
	snapshot := &network.Snapshot{SchemaVersion: network.SchemaVersion, CreatedAt: time.Now().Add(-time.Hour)}
	add := func(label, typ, status string) {
		snapshot.Facilities = append(snapshot.Facilities, network.Facility{ID: "id-" + label, TenantFacilityID: label,
			Type: typ, Status: status, Country: "DE"})
	}
	add("HUB-01", network.TypeManaged, network.StatusOnline)
	add("SUP-01", network.TypeSupplier, network.StatusOnline)
	add("OLD-01", network.TypeManaged, "OFFLINE")
	for i := 1; i <= 11; i++ {
		add(fmt.Sprintf("BER-%02d", i), network.TypeManaged, network.StatusOnline)
	}
	snapshot.Edges = []network.Edge{
		{ID: "h1", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged, ExcludedFacilities: []string{"id-BER-11"}}},
		{ID: "s1", Source: "id-SUP-01", Target: network.Target{Type: network.TypeManaged}},
		{ID: "o1", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged, FacilityRef: "id-OLD-01"}},
	}
	return snapshot
}

func cleanSnapshot() *network.Snapshot {
	snapshot := gappySnapshot()
	snapshot.Edges = snapshot.Edges[1:2]
	snapshot.Edges = append(snapshot.Edges, network.Edge{ID: "h1", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged}})
	return snapshot
}

// catchAllSnapshot is the gappy network with HUB-01's connections at 1-2 days
// and a second one it reaches BER-11 by, and two fallbacks, SHIP-07 and
// SHIP-08, that reach as far as HUB-01 through one wildcard connection each at
// 9-12 days.
func catchAllSnapshot() *network.Snapshot {
	snapshot := gappySnapshot()
	fast := &network.Transit{Min: 1, Max: 2}
	for i := range snapshot.Edges {
		snapshot.Edges[i].Transit = fast
	}
	snapshot.Edges = append(snapshot.Edges, network.Edge{ID: "h2", Source: "id-HUB-01",
		Target: network.Target{Type: network.TypeManaged, FacilityRef: "id-BER-11"}, Transit: fast})
	for _, ship := range []string{"SHIP-07", "SHIP-08"} {
		snapshot.Facilities = append(snapshot.Facilities, network.Facility{ID: "id-" + ship, TenantFacilityID: ship,
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
		snapshot.Edges = append(snapshot.Edges, network.Edge{ID: "w-" + ship, Source: "id-" + ship,
			Target: network.Target{Type: network.TypeManaged}, Transit: &network.Transit{Min: 9, Max: 12}})
	}
	return snapshot
}

var _ = Describe("fft network status", func() {
	var (
		harness *cli
		path    string
	)

	BeforeEach(func() {
		harness = newCLI()
		path = filepath.Join(GinkgoT().TempDir(), "s.snapshot.json.gz")
	})

	status := func(args ...string) networkStatus {
		GinkgoHelper()
		Expect(harness.run(append([]string{"network", "status", "-o", "json"}, args...)...)).To(Equal(exitcode.OK))
		var networkState networkStatus
		Expect(json.Unmarshal([]byte(harness.out()), &networkState)).To(Succeed())
		return networkState
	}

	It("reports no snapshot and no journal before the first crawl", func() {
		// when
		networkState := status("--snapshot", path)

		// then
		Expect(networkState.Snapshot).To(Equal(networkFile{Path: path}))
		Expect(networkState.Journal).To(Equal(networkFile{Path: path + network.JournalSuffix}))
	})

	It("names the journal an interrupted crawl left", func() {
		// given
		Expect(os.WriteFile(path+network.JournalSuffix, []byte("{}\n"), 0o600)).To(Succeed())

		// when
		networkState := status("--snapshot", path)

		// then
		Expect(networkState.Journal.Exists).To(BeTrue())
		Expect(networkState.Snapshot.Exists).To(BeFalse())
	})

	It("reports an existing empty file as size 0, not as a file with no size", func() {
		// given
		// A journal truncated by a crash: exists with no size would be the
		// ambiguity the missing-file case avoids.
		Expect(os.WriteFile(path+network.JournalSuffix, nil, 0o600)).To(Succeed())

		// when
		networkState := status("--snapshot", path)

		// then
		Expect(networkState.Journal.Exists).To(BeTrue())
		Expect(networkState.Journal.Size).NotTo(BeNil())
		Expect(*networkState.Journal.Size).To(BeZero())
		Expect(networkState.Snapshot.Size).To(BeNil(), "a missing file has no size")
	})

	It("puts the report beside the snapshot, where fft network report writes it", func() {
		// given
		Expect(network.Save(path, gappySnapshot())).To(Succeed())
		Expect(harness.run("network", "report", "--snapshot", path)).To(Equal(exitcode.OK))
		written := strings.TrimSpace(harness.out())
		harness = newCLI()

		// when
		networkState := status("--snapshot", path)

		// then
		Expect(networkState.Snapshot.Exists).To(BeTrue())
		Expect(networkState.Snapshot.ModifiedAt).NotTo(BeNil())
		Expect(networkState.Report.Path).To(Equal(written))
		Expect(networkState.Report.Exists).To(BeTrue())
	})

	It("reports on the project's snapshot in the cache directory when none is named", func() {
		// given
		harness.fakeTenant(networkTenant)
		want, err := defaultSnapshotPath(&Deps{}, network.Source{
			Project: config.EphemeralName, BaseURL: os.Getenv(config.EnvBaseURL)})
		Expect(err).NotTo(HaveOccurred())

		// when
		networkState := status()

		// then
		Expect(networkState.Snapshot.Path).To(Equal(want))
	})

	It("names the config by its absolute path", func() {
		// when
		networkState := status("--snapshot", path, "--config", "fft-network.yaml")

		// then
		Expect(filepath.IsAbs(networkState.Config.Path)).To(BeTrue())
		Expect(networkState.Config.Path).To(HaveSuffix(string(filepath.Separator) + "fft-network.yaml"))
	})

	It("sends no request", func() {
		// given
		api := harness.fakeTenant(networkTenant)

		// when
		harness.run("network", "status", "--snapshot", path)

		// then
		Expect(api.recorded()).To(BeEmpty())
	})
})

var _ = Describe("fft network check", func() {
	var (
		harness *cli
		path    string
	)

	BeforeEach(func() {
		harness = newCLI()
		path = filepath.Join(GinkgoT().TempDir(), "s.json.gz")
	})

	save := func(snapshot *network.Snapshot) {
		GinkgoHelper()
		Expect(network.Save(path, snapshot)).To(Succeed())
	}

	It("prints the findings on stdout and exits 11", func() {
		// given
		save(gappySnapshot())

		// when
		exit := harness.run("network", "check", "--snapshot", path)

		// then
		Expect(exit).To(Equal(exitcode.ProblemsFound))
		lines := strings.Split(strings.TrimSpace(harness.out()), "\n")
		Expect(strings.Fields(lines[0])).To(Equal([]string{"RULE", "SUBJECT", "PROFILES", "DETAIL"}))
		Expect(lines).To(HaveLen(3))
		Expect(lines[1]).To(MatchRegexp(`^peer-coverage\s+BER-11\s+\(no tags\)\s+no hub reaches it, though one reaches 90% of its peers in DE$`))
		Expect(lines[2]).To(MatchRegexp(`^offline-ref\s+OLD-01\s+-\s+it is offline, and 1 connection still leads? to it$`))
		Expect(harness.errOut()).To(ContainSubstring("Error: the check found 2 problems"))
	})

	It("says on stderr what it assumed about the network", func() {
		// given
		save(gappySnapshot())

		// when
		harness.run("network", "check", "--snapshot", path)

		// then
		Expect(harness.errOut()).To(ContainSubstring("14 facilities, 3 connections"))
		Expect(harness.errOut()).To(ContainSubstring("Hubs: 1, the facilities reaching 10 or more others"))
		Expect(harness.errOut()).To(ContainSubstring("Peer groups, by country: DE 11"))
		Expect(harness.errOut()).To(ContainSubstring("Coverage: a hub reaches 10 of 11 stores in DE (90%"))
	})

	It("names on stderr the facilities it set aside as hubs, and why", func() {
		// given
		save(catchAllSnapshot())

		// when
		harness.run("network", "check", "--snapshot", path, "--rule", "offline-ref")

		// then
		Expect(harness.errOut()).To(ContainSubstring("Hubs: 1, the facilities reaching 13 or more others"))
		Expect(harness.errOut()).To(ContainSubstring("Set aside as hubs: 2, reaching as far through one slow connection each: " +
			"SHIP-07 (one connection to any MANAGED_FACILITY, 9-12 days, over 2× the hubs' median of 2 days); " +
			"SHIP-08 (one connection to any MANAGED_FACILITY, 9-12 days, over 2× the hubs' median of 2 days)."))
		Expect(harness.out()).NotTo(ContainSubstring("SHIP-07"), "stdout is findings only")
	})

	It("says nothing of facilities set aside when there are none", func() {
		// given
		save(gappySnapshot())

		// when
		harness.run("network", "check", "--snapshot", path)

		// then
		Expect(harness.errOut()).NotTo(ContainSubstring("Set aside"))
	})

	It("gives each finding's evidence and next step under -o json", func() {
		// given
		save(gappySnapshot())

		// when
		exit := harness.run("network", "check", "--snapshot", path, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.ProblemsFound))
		var findings []map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &findings)).To(Succeed())
		Expect(findings).To(HaveLen(2))
		Expect(findings[0]).To(HaveKeyWithValue("rule", "peer-coverage"))
		Expect(findings[0]).To(HaveKeyWithValue("subject", "BER-11"))
		Expect(findings[0]).To(HaveKey("evidence"))
		Expect(findings[0]).To(HaveKeyWithValue("next", ContainSubstring("Compare it with a peer")))
	})

	It("exits 0 with nothing on stdout when the network is clean", func() {
		// given
		save(cleanSnapshot())

		// when
		exit := harness.run("network", "check", "--snapshot", path)

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("No problems found."))
	})

	It("prints an empty array for a clean network under -o json", func() {
		// given
		save(cleanSnapshot())

		// when
		exit := harness.run("network", "check", "--snapshot", path, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(strings.TrimSpace(harness.out())).To(Equal("[]"))
	})

	It("runs only the rules named with --rule", func() {
		// given
		save(gappySnapshot())

		// when
		exit := harness.run("network", "check", "--snapshot", path, "--rule", "offline-ref")

		// then
		Expect(exit).To(Equal(exitcode.ProblemsFound))
		Expect(harness.out()).NotTo(ContainSubstring("peer-coverage"))
		Expect(harness.out()).To(ContainSubstring("offline-ref"))
	})

	It("refuses a rule it does not have, naming the ones it does", func() {
		// given
		save(gappySnapshot())

		// when
		exit := harness.run("network", "check", "--snapshot", path, "--rule", "no-sources")

		// then
		Expect(exit).To(Equal(exitcode.Usage))
		Expect(harness.errOut()).To(ContainSubstring(`unknown --rule "no-sources"`))
		Expect(harness.errOut()).To(ContainSubstring("no-source, peer-coverage"))
	})

	It("reads the snapshot fft network snapshot wrote for the project when --snapshot is not given", func() {
		// given
		harness.fakeTenant(networkTenant)
		Expect(harness.run("network", "snapshot", "-o", "json")).To(Equal(exitcode.OK))
		var sum map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &sum)).To(Succeed())

		// when
		exit := harness.run("network", "check")

		// then
		Expect(exit).To(BeElementOf(exitcode.OK, exitcode.ProblemsFound))
		Expect(harness.errOut()).To(ContainSubstring("Snapshot " + sum["path"].(string)))
	})

	It("exits 3 and says how to take one when there is no snapshot", func() {
		// when
		exit := harness.run("network", "check", "--snapshot", path)

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.errOut()).To(ContainSubstring("fft network snapshot"))
	})

	It("sends no request", func() {
		// given
		save(gappySnapshot())
		api := harness.fakeTenant(networkTenant)

		// when
		harness.run("network", "check", "--snapshot", path)

		// then
		Expect(api.recorded()).To(BeEmpty())
	})

	Describe("--baseline", func() {
		// without is the gappy snapshot minus one connection.
		without := func(edgeID string) *network.Snapshot {
			snapshot := gappySnapshot()
			snapshot.Edges = slices.DeleteFunc(snapshot.Edges, func(edge network.Edge) bool { return edge.ID == edgeID })
			return snapshot
		}

		// keep runs the check on s, as CI would, and keeps its -o json for the next
		// run. It starts the next run on a fresh harness, so what a spec reads
		// afterwards is that run's output alone.
		keep := func(snapshot *network.Snapshot, args ...string) string {
			GinkgoHelper()
			save(snapshot)
			harness.run(append([]string{"network", "check", "--snapshot", path, "-o", "json"}, args...)...)
			file := filepath.Join(GinkgoT().TempDir(), "check.json")
			Expect(os.WriteFile(file, []byte(harness.out()), 0o600)).To(Succeed())
			harness = newCLI()
			return file
		}

		It("reports 0 new and 0 resolved and exits 0 for the same snapshot and config", func() {
			// given
			baseline := keep(gappySnapshot())

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", baseline)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("0 new, 0 resolved, 2 unchanged."))
			Expect(harness.errOut()).To(ContainSubstring("No changes since the baseline."))
		})

		It("lists exactly the new findings, and exits 11, when a connection that closed a gap is removed", func() {
			// given
			baseline := keep(gappySnapshot())
			save(without("s1"))

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", baseline)

			// then
			Expect(exit).To(Equal(exitcode.ProblemsFound))
			lines := strings.Split(strings.TrimSpace(harness.out()), "\n")
			Expect(strings.Fields(lines[0])).To(Equal([]string{"BASELINE", "RULE", "SUBJECT", "PROFILES", "DETAIL"}))
			Expect(lines).To(HaveLen(2), "the two findings the baseline held are not repeated")
			Expect(lines[1]).To(MatchRegexp(`^new\s+no-source\s+BER-11\s+\(no tags\)\s+no online source reaches it`))
			Expect(harness.errOut()).To(ContainSubstring("1 new, 0 resolved, 2 unchanged."))
			Expect(harness.errOut()).To(ContainSubstring("Error: the check found 1 new problem"))
		})

		It("lists a finding that disappeared as resolved, and exits 0", func() {
			// given
			baseline := keep(gappySnapshot())
			save(without("o1"))

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", baseline)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			lines := strings.Split(strings.TrimSpace(harness.out()), "\n")
			Expect(lines).To(HaveLen(2))
			Expect(lines[1]).To(MatchRegexp(`^resolved\s+offline-ref\s+OLD-01\s+-\s+it is offline`))
			Expect(harness.errOut()).To(ContainSubstring("0 new, 1 resolved, 1 unchanged."))
		})

		It("marks each finding new or unchanged under -o json, and lists the resolved ones separately", func() {
			// given
			baseline := keep(without("o1"))
			save(gappySnapshot())

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", baseline, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.ProblemsFound))
			var doc struct {
				Format   int `json:"baselineFormat"`
				Findings []struct {
					Rule, Subject, Baseline string
					Evidence                map[string]any
				}
				Resolved []map[string]any
				Counts   map[string]int
			}
			Expect(json.Unmarshal([]byte(harness.out()), &doc)).To(Succeed())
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
			Expect(harness.out()).To(ContainSubstring(`"resolved": []`))
		})

		It("prints the resolved findings as the baseline had them under -o json", func() {
			// given
			baseline := keep(gappySnapshot())
			save(without("o1"))

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", baseline, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var doc struct{ Resolved []map[string]any }
			Expect(json.Unmarshal([]byte(harness.out()), &doc)).To(Succeed())
			Expect(doc.Resolved).To(HaveLen(1))
			Expect(doc.Resolved[0]).To(HaveKeyWithValue("rule", "offline-ref"))
			Expect(doc.Resolved[0]).To(HaveKeyWithValue("subject", "OLD-01"))
		})

		It("prints the comparison as YAML with the same fields", func() {
			// given
			baseline := keep(gappySnapshot())

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", baseline, "-o", "yaml")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("baselineFormat: 1"))
			Expect(harness.out()).To(ContainSubstring("baseline: unchanged"))
			Expect(harness.out()).To(MatchRegexp(`(?m)^  - rule: peer-coverage$`), "the finding's fields sit beside baseline, not under a key of their own")
		})

		It("lists the unchanged findings too with --baseline-show unchanged", func() {
			// given
			baseline := keep(gappySnapshot())

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", baseline,
				"--baseline-show", "unchanged")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			lines := strings.Split(strings.TrimSpace(harness.out()), "\n")
			Expect(lines).To(HaveLen(3))
			Expect(lines[1]).To(MatchRegexp(`^unchanged\s+peer-coverage\s+BER-11`))
			Expect(lines[2]).To(MatchRegexp(`^unchanged\s+offline-ref\s+OLD-01`))
		})

		It("exits 11 for unchanged findings with --fail-on any", func() {
			// given
			baseline := keep(gappySnapshot())

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", baseline,
				"--fail-on", "any")

			// then
			Expect(exit).To(Equal(exitcode.ProblemsFound))
			Expect(harness.out()).To(BeEmpty(), "nothing changed, so nothing is listed; the exit code is today's")
			Expect(harness.errOut()).To(ContainSubstring("Error: the check found 2 problems"))
		})

		It("takes its own -o json comparison as the next baseline", func() {
			// given
			first := keep(gappySnapshot())
			save(without("s1"))
			Expect(harness.run("network", "check", "--snapshot", path, "--baseline", first, "-o", "json")).
				To(Equal(exitcode.ProblemsFound))
			second := filepath.Join(GinkgoT().TempDir(), "comparison.json")
			Expect(os.WriteFile(second, []byte(harness.out()), 0o600)).To(Succeed())
			harness = newCLI()

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", second)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("0 new, 0 resolved, 3 unchanged."))
		})

		DescribeTable("refuses what is not a choice, with exit 2 and before reading anything",
			func(args ...string) {
				// given
				save(gappySnapshot())

				// when
				exit := harness.run(append([]string{"network", "check", "--snapshot", path}, args...)...)

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				Expect(harness.out()).To(BeEmpty())
			},
			Entry("--fail-on without --baseline", "--fail-on", "any"),
			Entry("--baseline-show without --baseline", "--baseline-show", "unchanged"),
			Entry("a --fail-on that is neither new nor any", "--baseline", "x.json", "--fail-on", "all"),
			Entry("a --baseline-show that is not unchanged", "--baseline", "x.json", "--baseline-show", "resolved"),
		)

		It("exits 3 for a baseline it cannot match, saying to run the check again", func() {
			// given
			save(gappySnapshot())
			bad := tempFile(`[{"rule":"from-the-future","subject":"BER-01"}]`)

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", bad)

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("from-the-future"))
			Expect(harness.errOut()).To(ContainSubstring("fft network check -o json"))
		})

		It("exits 3 for a baseline that is not there", func() {
			// given
			save(gappySnapshot())

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline",
				filepath.Join(GinkgoT().TempDir(), "none.json"))

			// then
			Expect(exit).To(Equal(exitcode.Config))
		})

		It("does not call findings of rules left out with --rule resolved", func() {
			// given
			baseline := keep(gappySnapshot())

			// when
			exit := harness.run("network", "check", "--snapshot", path, "--baseline", baseline,
				"--rule", "offline-ref")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(BeEmpty(), "peer-coverage did not run: its finding is not fixed")
			Expect(harness.errOut()).To(ContainSubstring("0 new, 0 resolved, 1 unchanged."))
			Expect(harness.errOut()).To(ContainSubstring("Not compared: 1 finding of the baseline whose rule did not run in full."))
		})

		It("sends no request", func() {
			// given
			baseline := keep(gappySnapshot())
			api := harness.fakeTenant(networkTenant)

			// when
			harness.run("network", "check", "--snapshot", path, "--baseline", baseline)

			// then
			Expect(api.recorded()).To(BeEmpty())
		})

		It("leaves plain -o json a bare array of findings", func() {
			// given
			save(gappySnapshot())

			// when
			harness.run("network", "check", "--snapshot", path, "-o", "json")

			// then
			Expect(strings.TrimSpace(harness.out())).To(HavePrefix("["))
		})
	})
})

var _ = Describe("fft network infer and config", func() {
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
		Expect(network.Save(snapshot, gappySnapshot())).To(Succeed())
	})

	write := func(text string) {
		GinkgoHelper()
		Expect(os.WriteFile(config, []byte(text), 0o600)).To(Succeed())
	}

	Describe("infer", func() {
		It("writes a config the check then follows, finding the same gap as an expectation", func() {
			// when / then
			// Infer and the check that follows its config are both the subject; infer is
			// checked before the check reads the file it wrote.
			Expect(harness.run("network", "infer", "--snapshot", snapshot, "--out", config)).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("Wrote " + config))

			Expect(harness.run("network", "check", "--snapshot", snapshot, "--config", config)).To(Equal(exitcode.ProblemsFound))

			Expect(harness.out()).To(MatchRegexp(`(?m)^expect\s+BER-11\s+.*hub-coverage-de: 0 hubs reach it, and at least 1 should$`))
			Expect(harness.errOut()).To(ContainSubstring("Hubs: 1, as the config pins them."))
			Expect(harness.errOut()).To(ContainSubstring("Config " + config + ": 1 expectation, 0 suppressions in force."))
		})

		It("will not replace a file without --force", func() {
			// given
			write("version: 1\n")

			// when / then
			Expect(harness.run("network", "infer", "--snapshot", snapshot, "--out", config)).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("pass --force"))
			Expect(harness.run("network", "infer", "--snapshot", snapshot, "--out", config, "--force")).To(Equal(exitcode.OK))
		})

		It("prints the proposal on stdout with --out -", func() {
			// when
			exit := harness.run("network", "infer", "--snapshot", snapshot, "--out", "-")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(HavePrefix("# fft-network.yaml"))
			_, err := network.ParseConfig([]byte(harness.out()), "stdout")
			Expect(err).NotTo(HaveOccurred())
		})

		It("lists the facilities it set aside as hubs under notHubs, and the check then agrees", func() {
			// given
			Expect(network.Save(snapshot, catchAllSnapshot())).To(Succeed())

			// when / then
			Expect(harness.run("network", "infer", "--snapshot", snapshot, "--out", "-")).To(Equal(exitcode.OK))

			Expect(harness.out()).To(ContainSubstring("    facilities:\n      - HUB-01\n"))
			Expect(harness.out()).To(ContainSubstring("    notHubs:\n      # one connection to any MANAGED_FACILITY, 9-12 days, over 2× the hubs' median of 2 days\n" +
				"      - SHIP-07\n"))
			write(harness.out())
			Expect(harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "config-drift")).
				To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("Hubs: 1, as the config pins them."))
			Expect(harness.errOut()).NotTo(ContainSubstring("Set aside"), "a pinned hub tier sets nothing aside")
		})
	})

	Describe("check with a config", func() {
		It("does not report a finding the config suppresses, and counts it on stderr", func() {
			// given
			write("version: 1\nsuppress:\n" +
				"  - {rule: offline-ref, facility: OLD-01, reason: reopens in spring, until: 2099-03-01}\n" +
				"  - {rule: peer-coverage, facility: BER-11, reason: new store, until: 2099-03-01}\n")

			// when
			exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("Suppressed by the config: 2 findings."))
		})

		It("warns about an expired suppression, which suppresses nothing", func() {
			// given
			write("version: 1\nsuppress:\n" +
				"  - {rule: offline-ref, facility: OLD-01, reason: reopens in spring, until: 2020-03-01}\n")

			// when
			exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config)

			// then
			Expect(exit).To(Equal(exitcode.ProblemsFound))
			Expect(harness.errOut()).To(ContainSubstring("expired on 2020-03-01"))
			Expect(harness.out()).To(ContainSubstring("offline-ref"))
		})

		It("names the facility of a reachableFrom set that misses the store", func() {
			// given
			write("version: 1\nexpect:\n  - name: both\n    for: {role: store}\n" +
				"    reachableFrom: {facilities: [HUB-01, SUP-01], atLeast: 2}\n")

			// when
			exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "expect", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.ProblemsFound))
			var got []network.Finding
			Expect(json.Unmarshal([]byte(harness.out()), &got)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0].Subject).To(Equal("BER-11"))
			Expect(got[0].Detail).To(Equal("both: HUB-01 does not reach it, and at least 2 of HUB-01, SUP-01 should"))
			Expect(got[0].Evidence).To(HaveKeyWithValue("missing", ConsistOf("HUB-01")))
		})

		It("reports a store a source reaches although the config says none may, with the connection as evidence", func() {
			// given
			write("version: 1\nexpect:\n  - name: supplier-stays-out\n    for: {role: store}\n" +
				"    reachableFrom: {role: supplier, atMost: 0}\n")

			// when
			exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.ProblemsFound))
			var findings []struct {
				Rule, Subject, Detail string
				Evidence              map[string]any
			}
			Expect(json.Unmarshal([]byte(harness.out()), &findings)).To(Succeed())
			var ber1 map[string]any
			for _, finding := range findings {
				if finding.Rule == "expect" && finding.Subject == "BER-01" {
					Expect(finding.Detail).To(Equal("supplier-stays-out: SUP-01 reaches it, and at most 0 suppliers should"))
					ber1 = finding.Evidence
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
				// given
				write("version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n")

				// when
				exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "config-drift")

				// then
				Expect(exit).To(Equal(exitcode.ProblemsFound))
				Expect(harness.out()).To(MatchRegexp(`(?m)^config-drift\s+SHIP-07\s+.*roles\.hub does not pin it`))
			})

			It("is silent once the config lists it under notHubs", func() {
				// given
				write("version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n    notHubs: [SHIP-07]\n")

				// when
				exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config, "--rule", "config-drift")

				// then
				Expect(exit).To(Equal(exitcode.OK))
				Expect(harness.out()).To(BeEmpty())
			})

			It("makes validate refuse a facility that is both pinned and a notHub", func() {
				// given
				write("version: 1\nroles:\n  hub:\n    facilities: [HUB-01, SHIP-07]\n    notHubs: [SHIP-07]\n")

				// when
				exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)

				// then
				Expect(exit).To(Equal(exitcode.Config))
				Expect(harness.out()).To(ContainSubstring("SHIP-07 is also pinned in roles.hub.facilities[1]"))
			})
		})

		It("exits 3 for a config it cannot use, naming the line", func() {
			// given
			write("version: 1\nexpect:\n  - name: x\n    for: {role: shop}\n    reachableFrom: {role: hub, atLeast: 1}\n")

			// when
			exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config)

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring(`line 4: expect[0].for.role: must be one of hub, store, supplier, not "shop"`))
		})

		It("exits 3 when the config it was pointed at is not there", func() {
			// when
			exit := harness.run("network", "check", "--snapshot", snapshot, "--config", config)

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring("there is no config file there"))
		})
	})

	Describe("config validate", func() {
		It("exits 0 and prints nothing for a valid file", func() {
			// given
			write("version: 1\n")

			// when
			exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("is valid"))
		})

		It("lists every problem with its line, and exits 3", func() {
			// given
			write("version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-09]\nsuppress:\n" +
				"  - {rule: offline-ref, facility: OLD-01, reason: r, until: 2020-03-01}\n")

			// when
			exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.Config))
			var got []map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &got)).To(Succeed())
			Expect(got).To(ConsistOf(
				HaveKeyWithValue("message", "HUB-09 is not a facility in the snapshot"),
				HaveKeyWithValue("message", ContainSubstring("expired on 2020-03-01")),
			))
			Expect(got[0]).To(HaveKeyWithValue("line", BeNumerically("==", 4)))
		})

		It("rejects a role together with facilities, naming the line", func() {
			// given
			write("version: 1\nexpect:\n  - name: a\n    for: {role: store}\n" +
				"    reachableFrom: {role: hub, facilities: [HUB-01], atLeast: 1}\n")

			// when
			exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.Config))
			var got []map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &got)).To(Succeed())
			Expect(got).To(ConsistOf(And(
				HaveKeyWithValue("line", BeNumerically("==", 5)),
				HaveKeyWithValue("path", "expect[0].reachableFrom"))))
		})

		It("reports a reachableFrom facility the snapshot lacks, naming the line", func() {
			// given
			write("version: 1\nexpect:\n  - name: b\n    for: {role: store}\n    reachableFrom:\n" +
				"      facilities: [HUB-01, HUB-09]\n      atLeast: 1\n")

			// when
			exit := harness.run("network", "config", "validate", "--config", config, "--snapshot", snapshot, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.Config))
			var got []map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &got)).To(Succeed())
			Expect(got).To(ConsistOf(And(
				HaveKeyWithValue("line", BeNumerically("==", 6)),
				HaveKeyWithValue("message", "HUB-09 is not a facility in the snapshot"))))
		})

		It("still checks the file itself when there is no snapshot", func() {
			// given
			write("version: 3\n")

			// when
			exit := harness.run("network", "config", "validate", "--config", config)

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.out()).To(MatchRegexp(`(?m)^1\s+version\s+must be 1`))
		})
	})

	It("prints the JSON Schema", func() {
		// when
		exit := harness.run("network", "config", "schema")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var schema map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &schema)).To(Succeed())
		Expect(schema).To(HaveKeyWithValue("title", "fft-network.yaml"))
	})
})

var _ = Describe("fft network reach", func() {
	var (
		harness *cli
		path    string
	)

	BeforeEach(func() {
		harness = newCLI()
		path = filepath.Join(GinkgoT().TempDir(), "s.json.gz")
		Expect(network.Save(path, gappySnapshot())).To(Succeed())
	})

	It("lists the connections that could lead to a facility, and why each does not", func() {
		// when
		exit := harness.run("network", "reach", "--snapshot", path, "--to", "BER-11")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		lines := strings.Split(strings.TrimSpace(harness.out()), "\n")
		Expect(strings.Fields(lines[0])).To(Equal([]string{"CONNECTION", "SOURCE", "KIND", "RESULT", "TRANSIT", "REASON"}))
		Expect(lines[1]).To(MatchRegexp(`^s1\s+SUP-01\s+supplier\s+applies\s+-\s+every context entry passes$`))
		Expect(lines[2]).To(MatchRegexp(`^h1\s+HUB-01\s+hub\s+excluded\s+-\s+the target's excludedFacilityRefs lists it$`))
		Expect(harness.errOut()).To(ContainSubstring("BER-11 (online, MANAGED_FACILITY), for an order with (no tags): 2 connections could lead there; 1 apply, 0 conditionally, 1 excluded."))
		Expect(harness.errOut()).To(ContainSubstring("1 excluded: the target's excludedFacilityRefs lists it"))
	})

	It("keeps only the connections with the --result asked for", func() {
		// when
		exit := harness.run("network", "reach", "--snapshot", path, "--to", "BER-11", "--result", "excluded", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var rows []map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &rows)).To(Succeed())
		Expect(rows).To(HaveLen(1))
		Expect(rows[0]).To(HaveKeyWithValue("connection", "h1"))
	})

	DescribeTable("refuses what it cannot use",
		func(args ...string) {
			// when
			exit := harness.run(append([]string{"network", "reach", "--snapshot", path}, args...)...)

			// then
			Expect(exit).To(Equal(exitcode.Usage))
		},
		Entry("no facility", "--tag", "a=b"),
		Entry("a facility the snapshot does not have", "--to", "GONE-01"),
		Entry("a tag that is not id=value", "--to", "BER-11", "--tag", "express"),
		Entry("an unknown result", "--to", "BER-11", "--result", "maybe"),
	)
})

// networkSpecLastProfileIndex is the index of the last profile called name, or
// -1.
func networkSpecLastProfileIndex(profiles []network.ViewProfile, name string) int {
	index := -1
	for i, profile := range profiles {
		if profile.Name == name {
			index = i
		}
	}
	return index
}

// networkSpecLastPeerIndex is the index of the last peer group keyed key, or -1.
func networkSpecLastPeerIndex(peers []network.ViewPeer, key string) int {
	index := -1
	for i, peer := range peers {
		if peer.Key == key {
			index = i
		}
	}
	return index
}

// networkSpecFailingByExpectation sets, per expectation, the subjects of its
// findings among those of the check.
func networkSpecFailingByExpectation(findings []network.Finding) map[string]map[string]bool {
	failing := map[string]map[string]bool{}
	for _, finding := range findings {
		name, ok := finding.Evidence["expectation"].(string)
		if !ok || finding.Rule != network.RuleExpect {
			continue
		}
		if failing[name] == nil {
			failing[name] = map[string]bool{}
		}
		failing[name][finding.Subject] = true
	}
	return failing
}

var _ = Describe("fft network report", func() {
	var (
		harness *cli
		dir     string
		path    string
	)

	BeforeEach(func() {
		harness = newCLI()
		dir = GinkgoT().TempDir()
		path = filepath.Join(dir, "s.json.gz")
		Expect(network.Save(path, gappySnapshot())).To(Succeed())
	})

	It("writes the page beside the snapshot, readable by its owner only, and prints its path", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", path)

		// then
		Expect(exit).To(Equal(exitcode.OK))
		report := filepath.Join(dir, "s.report.html")
		Expect(harness.out()).To(Equal(report + "\n"))
		testsupport.ExpectOwnerOnlyFile(report)
		page, err := os.ReadFile(report)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(page)).To(HavePrefix("<!DOCTYPE html>"))
		Expect(string(page)).To(ContainSubstring("BER-11"))
	})

	It("exits 0 although the check finds problems, and points at the check", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", path)

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("11 stores in 1 peer group, 1 kind of order; 2 findings (fft network check lists them)."))
	})

	It("prints the data the page draws under -o json", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", path, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var networkView network.View
		Expect(json.Unmarshal([]byte(harness.out()), &networkView)).To(Succeed())
		Expect(networkView.Peers).To(Equal([]network.ViewPeer{{Key: "DE", Size: 11}}))
		Expect(networkView.Coverage[0].Kind).To(Equal(network.KindHub))
		Expect(networkView.Coverage[0].Cells[0][0].Missing).To(Equal([]string{"BER-11"}))
		Expect(filepath.Join(dir, "s.report.html")).To(BeAnExistingFile())
	})

	It("prints each neighbourhood's sets in full under -o json, although the page stores them once", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", path, "--explain", "role:hub", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var doc map[string]json.RawMessage
		Expect(json.Unmarshal([]byte(harness.out()), &doc)).To(Succeed())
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
		// when
		exit := harness.run("network", "report", "--snapshot", path, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var networkView struct {
			Index network.ViewIndex `json:"index"`
		}
		Expect(json.Unmarshal([]byte(harness.out()), &networkView)).To(Succeed())
		snap := gappySnapshot()
		Expect(networkView.Index.Labels).To(HaveLen(len(snap.Facilities)))
		Expect(networkView.Index.Labels).To(ContainElement("BER-01"))
	})

	It("lists under -o json exactly the findings 'fft network check -o json' prints, naming their facilities", func() {
		// given
		snapshot := gappySnapshot()
		// A second copy of the supplier's connection adds a duplicate-edge finding,
		// so the list spans three rules.
		snapshot.Edges = append(snapshot.Edges, network.Edge{ID: "s2", Source: "id-SUP-01", Target: network.Target{Type: network.TypeManaged}})
		snapshot.Facilities[2].Name = "Old Town"
		Expect(network.Save(path, snapshot)).To(Succeed())

		type key struct {
			Rule     string   `json:"rule"`
			Subject  string   `json:"subject"`
			Profiles []string `json:"profiles"`
		}
		Expect(harness.run("network", "check", "--snapshot", path, "-o", "json")).To(Equal(exitcode.ProblemsFound))
		var checked []key
		Expect(json.Unmarshal([]byte(harness.out()), &checked)).To(Succeed())

		harness = newCLI()

		// when
		exit := harness.run("network", "report", "--snapshot", path, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var networkView struct {
			FindingList []key                           `json:"findingList"`
			Facilities  map[string]network.ViewFacility `json:"facilities"`
		}
		Expect(json.Unmarshal([]byte(harness.out()), &networkView)).To(Succeed())

		Expect(checked).To(HaveLen(3))
		Expect(networkView.FindingList).To(Equal(checked))
		Expect(networkView.Facilities).To(HaveKeyWithValue("OLD-01", HaveField("Name", "Old Town")))
	})

	It("counts under -o json each expectation's fails as 'fft network check -o json' reports its findings", func() {
		// given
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

		Expect(harness.run("network", "check", "--snapshot", path, "--config", config, "-o", "json")).To(Equal(exitcode.ProblemsFound))
		var checked []network.Finding
		Expect(json.Unmarshal([]byte(harness.out()), &checked)).To(Succeed())
		failing := networkSpecFailingByExpectation(checked)

		harness = newCLI()

		// when
		exit := harness.run("network", "report", "--snapshot", path, "--config", config, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var networkView network.View
		Expect(json.Unmarshal([]byte(harness.out()), &networkView)).To(Succeed())

		type counts struct{ Targets, Holds, Fails, Suppressed int }
		got := map[string]counts{}
		for _, expectation := range networkView.Expectations {
			got[expectation.Name] = counts{expectation.Targets, expectation.Holds, expectation.Fails, expectation.Suppressed}
			Expect(expectation.Fails).To(Equal(len(failing[expectation.Name])), expectation.Name)
		}
		Expect(got).To(Equal(map[string]counts{
			"reached":     {Targets: 11, Holds: 10, Fails: 1},
			"supplied":    {Targets: 11, Holds: 11},
			"from-hub-01": {Targets: 11, Holds: 10, Suppressed: 1},
		}))
	})

	It("says where the page went on stderr under -o json, so an agent can hand it over", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", path, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("Report written to " + filepath.Join(dir, "s.report.html")))
		// stdout stays the data and nothing else.
		Expect(json.Valid([]byte(harness.out()))).To(BeTrue())
	})

	It("refuses --out - with -o json, which ask for different things on one stdout, and writes nothing", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", path, "--out", "-", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.Usage))
		Expect(harness.out()).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("--out -"))
		Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile())
	})

	It("prints the page itself with --out -, and writes no file", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", path, "--out", "-")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(HavePrefix("<!DOCTYPE html>"))
		Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile())
	})

	It("warns when it writes into a git working tree", func() {
		// given
		repo := filepath.Join(dir, "repo")
		Expect(os.MkdirAll(filepath.Join(repo, ".git"), 0o700)).To(Succeed())
		out := filepath.Join(repo, "docs", "gaps.html")

		// when
		exit := harness.run("network", "report", "--snapshot", path, "--out", out)

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("inside the repository at " + repo))
		Expect(out).To(BeAnExistingFile())
	})

	It("exits 3 and says how to take one when there is no snapshot", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", filepath.Join(dir, "none.json.gz"))

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.errOut()).To(ContainSubstring("fft network snapshot"))
	})

	It("explains the connections of the facilities the findings name, and of those asked for", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", path, "--facility", "BER-03", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var networkView network.View
		Expect(json.Unmarshal([]byte(harness.out()), &networkView)).To(Succeed())
		Expect(networkView.Neighbourhoods).To(HaveKey("BER-11"))
		Expect(networkView.Neighbourhoods).To(HaveKey("OLD-01"))
		Expect(networkView.Neighbourhoods).To(HaveKey("BER-03"))
	})

	It("carries a matrix per hub, per role and per expectation's sources under -o json, the kinds' still marked by kind", func() {
		// given
		// A second hub, which reaches every store: "some hub" then misses none,
		// and only HUB-01's own matrix shows BER-11.
		snapshot := gappySnapshot()
		snapshot.Facilities = append(snapshot.Facilities, network.Facility{ID: "id-HUB-02", TenantFacilityID: "HUB-02",
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
		snapshot.Edges = append(snapshot.Edges, network.Edge{ID: "h2", Source: "id-HUB-02", Target: network.Target{Type: network.TypeManaged}})
		Expect(network.Save(path, snapshot)).To(Succeed())
		config := filepath.Join(dir, network.DefaultConfigFile)
		Expect(os.WriteFile(config, []byte(`version: 1
roles:
  xd: {facilities: [SUP-01]}
expect:
  - name: hub-01-lane
    for: {role: store}
    reachableFrom: {facilities: [HUB-01], atLeast: 1}
`), 0o600)).To(Succeed())

		// when
		exit := harness.run("network", "report", "--snapshot", path, "--config", config, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var networkView network.View
		Expect(json.Unmarshal([]byte(harness.out()), &networkView)).To(Succeed())
		sources := map[string]network.CoverageMatrix{}
		kinds := []network.Kind{}
		for _, matrix := range networkView.Coverage {
			sources[matrix.Source] = matrix
			if matrix.Kind != "" {
				kinds = append(kinds, matrix.Kind)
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
		Expect(json.Unmarshal([]byte(harness.out()), &raw)).To(Succeed())
		hubs := 0
		for _, cell := range raw.Coverage {
			if cell["kind"] == "hub" {
				hubs++
			}
			if cell["group"] != network.SourceGroupKinds {
				Expect(cell).NotTo(HaveKey("kind"))
			}
		}
		Expect(hubs).To(Equal(1))
	})

	// A hint that names a source must name it in the form 'coverage --from'
	// reads: the label of a role is a bare name that --from takes for a facility
	// id, and answers with an empty table and exit 0, not an error.
	It("gives each per-source matrix the --from argument that measures it, and it counts the same", func() {
		// given
		snapshot := gappySnapshot()
		snapshot.Facilities = append(snapshot.Facilities, network.Facility{ID: "id-HUB-02", TenantFacilityID: "HUB-02",
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
		snapshot.Edges = append(snapshot.Edges, network.Edge{ID: "h2", Source: "id-HUB-02",
			Target: network.Target{Type: network.TypeManaged, ExcludedFacilities: []string{"id-BER-10", "id-BER-11"}}})
		Expect(network.Save(path, snapshot)).To(Succeed())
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

		// when / then
		Expect(harness.run("network", "report", "--snapshot", path, "--config", config, "-o", "json")).To(Equal(exitcode.OK))
		var networkView network.View
		Expect(json.Unmarshal([]byte(harness.out()), &networkView)).To(Succeed())

		from := map[string]string{}
		for _, matrix := range networkView.Coverage {
			from[matrix.Source] = matrix.From
		}
		Expect(from).To(Equal(map[string]string{
			"kind:hub": "", "kind:supplier": "", "kind:any": "",
			"hub:HUB-01": "HUB-01", "hub:HUB-02": "HUB-02", "role:xd": "role:xd",
			"expect:hub-02-lane": "HUB-02", "expect:any-supplier": "type:SUPPLIER",
		}))

		// Each source here has one member, so a coverage row is the matrix's cell.
		for _, matrix := range networkView.Coverage {
			if matrix.From == "" {
				continue
			}
			harness.stderr.Reset()
			harness.stdout.Reset()
			Expect(harness.run("network", "coverage", "--snapshot", path, "--config", config, "--from", matrix.From, "-o", "json")).
				To(Equal(exitcode.OK), matrix.Source)
			var rows []network.CoverageRow
			Expect(json.Unmarshal([]byte(harness.out()), &rows)).To(Succeed(), matrix.Source)
			Expect(rows).NotTo(BeEmpty(), matrix.Source)
			for _, row := range rows {
				profileIndex := networkSpecLastProfileIndex(networkView.Profiles, row.Profile)
				groupIndex := networkSpecLastPeerIndex(networkView.Peers, row.Group)
				Expect(profileIndex).To(BeNumerically(">=", 0), matrix.Source)
				Expect(groupIndex).To(BeNumerically(">=", 0), matrix.Source)
				Expect(matrix.Cells[groupIndex][profileIndex].Have).To(Equal(row.Reached), matrix.Source+" / "+row.Group+" / "+row.Profile)
			}
		}
	})

	It("counts each per-source matrix within a transit limit as 'fft network coverage --max-transit-days' does", func() {
		// given
		snapshot := gappySnapshot()
		snapshot.Facilities = append(snapshot.Facilities, network.Facility{ID: "id-HUB-02", TenantFacilityID: "HUB-02",
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
		snapshot.Edges[0].Transit = &network.Transit{Min: 1, Max: 1}
		// HUB-02 reaches BER-01 to BER-04 in a day and the rest of Berlin in four.
		snapshot.Edges = append(snapshot.Edges,
			network.Edge{ID: "h2-fast", Source: "id-HUB-02", Target: network.Target{Type: network.TypeManaged,
				ExcludedFacilities: []string{"id-BER-05", "id-BER-06", "id-BER-07", "id-BER-08", "id-BER-09", "id-BER-10", "id-BER-11"}},
				Transit: &network.Transit{Min: 1, Max: 1}},
			network.Edge{ID: "h2-slow", Source: "id-HUB-02", Target: network.Target{Type: network.TypeManaged},
				Transit: &network.Transit{Min: 3, Max: 4}})
		Expect(network.Save(path, snapshot)).To(Succeed())

		// when / then
		Expect(harness.run("network", "report", "--snapshot", path, "-o", "json")).To(Equal(exitcode.OK))
		var networkView network.View
		Expect(json.Unmarshal([]byte(harness.out()), &networkView)).To(Succeed())
		limitIndex := slices.Index(networkView.TransitLimits, 2)
		Expect(limitIndex).To(BeNumerically(">=", 0), "%v", networkView.TransitLimits)

		checked := 0
		for _, matrix := range networkView.Coverage {
			if matrix.From == "" {
				continue
			}
			harness.stderr.Reset()
			harness.stdout.Reset()
			Expect(harness.run("network", "coverage", "--snapshot", path, "--from", matrix.From,
				"--max-transit-days", "2", "--missing", "-o", "json")).To(Equal(exitcode.OK), matrix.Source)
			var rows []network.CoverageRow
			Expect(json.Unmarshal([]byte(harness.out()), &rows)).To(Succeed(), matrix.Source)
			Expect(rows).To(HaveLen(1), matrix.Source)
			cell := matrix.Cells[0][0]
			within := matrix.Within[limitIndex].Have[0][0]
			Expect(within).To(Equal(rows[0].Reached), matrix.Source)
			named := slices.Clone(cell.Missing)
			for _, beyond := range cell.BeyondAt(within) {
				named = append(named, beyond.Store)
			}
			Expect(named).To(ConsistOf(rows[0].Missing), matrix.Source)
			checked++
		}
		Expect(checked).To(Equal(2))
		hub2 := networkView.Coverage[slices.IndexFunc(networkView.Coverage, func(matrix network.CoverageMatrix) bool { return matrix.Source == "hub:HUB-02" })]
		Expect(hub2.Within[limitIndex].Have[0][0]).To(Equal(4))
		Expect(hub2.Cells[0][0].BeyondAt(4)).To(HaveLen(7), "BER-05 to BER-11, reached in four days")
	})

	It("says on stderr which sources the heatmap has no matrix of, when there are too many to carry", func() {
		// given
		snapshot := gappySnapshot()
		for i := 1; i <= network.MaxSourceMatrices+1; i++ {
			hub := fmt.Sprintf("HUB-X%02d", i)
			snapshot.Facilities = append(snapshot.Facilities, network.Facility{ID: "id-" + hub, TenantFacilityID: hub,
				Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
			snapshot.Edges = append(snapshot.Edges, network.Edge{ID: "x" + hub, Source: "id-" + hub, Target: network.Target{Type: network.TypeManaged}})
		}
		Expect(network.Save(path, snapshot)).To(Succeed())

		// when
		exit := harness.run("network", "report", "--snapshot", path)

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring(fmt.Sprintf(
			"The heatmap shows %d sources on their own; 2 more are left out, and "+
				"fft network coverage --from <source> measures any of them: --from HUB-X50; --from HUB-X51.",
			network.MaxSourceMatrices)))
	})

	It("lists the suppressions in force with their counts under -o json, and the expired ones apart", func() {
		// given
		config := filepath.Join(dir, "fft-network.yaml")
		Expect(os.WriteFile(config, []byte("version: 1\nsuppress:\n"+
			"  - {rule: peer-coverage, facility: BER-11, reason: new store, until: 2099-03-01}\n"+
			"  - {rule: offline-ref, facility: OLD-01, reason: reopened, until: 2020-03-01}\n"), 0o600)).To(Succeed())

		// when
		exit := harness.run("network", "report", "--snapshot", path, "--config", config, "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var networkView network.View
		Expect(json.Unmarshal([]byte(harness.out()), &networkView)).To(Succeed())
		Expect(networkView.Suppressed).To(Equal(1))
		Expect(networkView.Suppressions).To(Equal([]network.ViewSuppression{
			{Rule: "peer-coverage", Matches: "facility BER-11", Reason: "new store", Until: "2099-03-01", Count: 1},
		}))
		Expect(networkView.ExpiredSuppressions).To(Equal([]network.ViewSuppression{
			{Rule: "offline-ref", Matches: "facility OLD-01", Reason: "reopened", Until: "2020-03-01"},
		}))
		Expect(networkView.Findings).To(HaveKeyWithValue("offline-ref", 1), "an expired suppression suppresses nothing")
	})

	It("says on stderr how many facilities --max-facilities left out", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", path, "--max-facilities", "1")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("1 more are left out (--max-facilities)"))
	})

	Describe("--explain", func() {
		view := func(args ...string) network.View {
			GinkgoHelper()
			Expect(harness.run(append([]string{"network", "report", "--snapshot", path, "-o", "json"}, args...)...)).To(Equal(exitcode.OK))
			var networkView network.View
			Expect(json.Unmarshal([]byte(harness.out()), &networkView)).To(Succeed())
			return networkView
		}

		It("explains every facility a role holds, and counts them as asked for", func() {
			// when
			networkView := view("--explain", "role:hub")

			// then
			Expect(networkView.Neighbourhoods).To(HaveKey("HUB-01"))
			Expect(networkView.Explained).To(Equal(network.ViewExplained{Asked: 1, Findings: 2}))
		})

		It("adds to --facility, and is repeated for any of its selectors", func() {
			// when
			networkView := view("--facility", "BER-03", "--explain", "type:SUPPLIER", "--explain", "role:hub")

			// then
			Expect(networkView.Neighbourhoods).To(HaveKey("BER-03"))
			Expect(networkView.Neighbourhoods).To(HaveKey("SUP-01"))
			Expect(networkView.Neighbourhoods).To(HaveKey("HUB-01"))
			Expect(networkView.Explained.Asked).To(Equal(3))
		})

		It("reads a selector's items as all to match, as coverage's --from does", func() {
			// when
			networkView := view("--explain", "type:MANAGED_FACILITY,address.country=DE,BER-04")

			// then
			Expect(networkView.Neighbourhoods).To(HaveKey("BER-04"))
			Expect(networkView.Explained.Asked).To(Equal(1))
		})

		It("puts what it picks first under --max-facilities, and says what the cap left out", func() {
			// when
			networkView := view("--explain", "role:store", "--max-facilities", "3")

			// then
			Expect(networkView.Neighbourhoods).To(HaveLen(3))
			Expect(networkView.Explained).To(Equal(network.ViewExplained{Asked: 3}))
			Expect(networkView.Omitted).To(Equal(9), "the other eight stores and OLD-01, which a finding names")
			Expect(harness.errOut()).To(ContainSubstring("9 more are left out (--max-facilities)"))
		})

		It("says on stderr what the page explains, by why, and how large it is", func() {
			// when
			view("--explain", "role:hub")

			// then
			Expect(harness.errOut()).To(MatchRegexp(`The page explains the connections of 3 facilities: 1 asked for, ` +
				`2 a finding names, 0 a coverage cell lists\. It is [0-9.]+ kB\.`))
		})

		It("says so when a selector picks nothing, and still writes the page", func() {
			// when
			view("--explain", "address.country=FR")

			// then
			Expect(harness.errOut()).To(ContainSubstring("--explain address.country=FR picks no facility."))
			Expect(filepath.Join(dir, "s.report.html")).To(BeAnExistingFile())
		})

		DescribeTable("refuses a selector in the words coverage's --from does, and writes nothing",
			func(selector, says string) {
				// when
				exit := harness.run("network", "report", "--snapshot", path, "--explain", selector)

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				Expect(harness.errOut()).To(ContainSubstring("--explain"))
				Expect(harness.errOut()).To(ContainSubstring(says))
				Expect(harness.out()).To(BeEmpty())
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
			// when
			exit := harness.run(append([]string{"network", "report", "--snapshot", path}, args...)...)

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile())
		},
		Entry("a facility the snapshot does not have", "--facility", "NOPE-01"),
		Entry("no facilities to explain", "--max-facilities", "0"),
	)

	It("sends no request", func() {
		// given
		api := harness.fakeTenant(networkTenant)

		// when
		harness.run("network", "report", "--snapshot", path)

		// then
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
			Expect(harness.run(append([]string{"network", "report", "--snapshot", path, "-o", "json"}, args...)...)).
				To(Equal(exitcode.OK))
			var summary struct{ Decided map[string]any }
			Expect(json.Unmarshal([]byte(harness.out()), &summary)).To(Succeed())
			return summary.Decided
		}

		BeforeEach(func() {
			// --config is relative to where fft runs, as a user types it.
			GinkgoT().Chdir(dir)
		})

		It("is the file --config named, not the default", func() {
			// given
			write("other.yaml", "version: 1\n")

			// when
			decision := decided("--config", "other.yaml")

			// then
			Expect(decision).To(HaveKeyWithValue("fromFile", true))
			Expect(decision).To(HaveKeyWithValue("configFile", "other.yaml"))
			Expect(decision).NotTo(HaveKey("configBase"))
		})

		It("is the default file when --config is not given and it exists", func() {
			// given
			write(network.DefaultConfigFile, "version: 1\n")

			// when
			decision := decided()

			// then
			Expect(decision).To(HaveKeyWithValue("configFile", network.DefaultConfigFile))
		})

		It("names the base the config extends, as its extends: wrote it", func() {
			// given
			write("base.yaml", "version: 1\n")
			write(filepath.Join("tenants", "test.yaml"), "version: 1\nextends: ../base.yaml\n")

			// when
			decision := decided("--config", filepath.Join("tenants", "test.yaml"))

			// then
			Expect(decision).To(HaveKeyWithValue("configFile", filepath.Join("tenants", "test.yaml")))
			Expect(decision).To(HaveKeyWithValue("configBase", "../base.yaml"))
		})

		It("names an absolute --config by its file name, so a shared page carries no home directory", func() {
			// given
			write("base.yaml", "version: 1\n")
			write("other.yaml", "version: 1\nextends: base.yaml\n")

			// when
			decision := decided("--config", filepath.Join(dir, "other.yaml"))

			// then
			Expect(decision).To(HaveKeyWithValue("configFile", "other.yaml"))
			Expect(decision).To(HaveKeyWithValue("configBase", "base.yaml"))
			Expect(harness.out()).NotTo(ContainSubstring(dir))
		})

		It("names none without a config file, and says nothing came from one", func() {
			// when
			decision := decided()

			// then
			Expect(decision).To(HaveKeyWithValue("fromFile", false))
			Expect(decision).NotTo(HaveKey("configFile"))
			Expect(decision).NotTo(HaveKey("configBase"))
		})

		It("counts the expectations and the suppressions in force as check does on stderr", func() {
			// given
			write("base.yaml", "version: 1\nsuppress:\n"+
				"  - {rule: offline-ref, facility: OLD-01, reason: reopens in spring, until: 2099-03-01}\n"+
				"  - {rule: peer-coverage, facility: BER-11, reason: expired, until: 2020-03-01}\n")
			write("other.yaml", "version: 1\nextends: base.yaml\nexpect:\n"+
				"  - name: both\n    for: {role: store}\n    reachableFrom: {facilities: [HUB-01, SUP-01], atLeast: 2}\n")

			// when / then
			harness.run("network", "check", "--snapshot", path, "--config", "other.yaml")
			Expect(harness.errOut()).To(ContainSubstring("1 expectation, 1 suppression in force."))
			harness = newCLI()
			decision := decided("--config", "other.yaml")
			Expect(decision).To(HaveKeyWithValue("expectations", BeNumerically("==", 1)))
			Expect(decision).To(HaveKeyWithValue("suppressions", BeNumerically("==", 1)))
		})
	})

	// The report's comparison is check --baseline's, run on the same Report:
	// these hold the two commands to the same counts, refusal and words.
	Describe("--baseline", func() {
		without := func(edgeIDs ...string) *network.Snapshot {
			snapshot := gappySnapshot()
			snapshot.Edges = slices.DeleteFunc(snapshot.Edges, func(edge network.Edge) bool { return slices.Contains(edgeIDs, edge.ID) })
			return snapshot
		}
		// keep is what CI kept of an earlier check of s. It leaves the harness
		// fresh, so what a spec reads afterwards is its own run's output.
		keep := func(snapshot *network.Snapshot) string {
			GinkgoHelper()
			Expect(network.Save(path, snapshot)).To(Succeed())
			harness.run("network", "check", "--snapshot", path, "-o", "json")
			file := filepath.Join(GinkgoT().TempDir(), "check.json")
			Expect(os.WriteFile(file, []byte(harness.out()), 0o600)).To(Succeed())
			harness = newCLI()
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
				// given
				Expect(harness.run("network", "check", "--snapshot", path, "--baseline", baseline, "-o", "json")).
					To(Equal(exitcode.ProblemsFound))
				var checked struct{ Counts network.BaselineCounts }
				Expect(json.Unmarshal([]byte(harness.out()), &checked)).To(Succeed())
				Expect(checked.Counts).To(Equal(network.BaselineCounts{New: 1, Unchanged: 1, Resolved: 1}), "the spec's premise")
				harness = newCLI()

				// when
				exit := harness.run("network", "report", "--snapshot", path, "--baseline", baseline, "-o", "json")

				// then
				Expect(exit).To(Equal(exitcode.OK), "the report draws; the check is the gate")
				var parsed report
				Expect(json.Unmarshal([]byte(harness.out()), &parsed)).To(Succeed())
				Expect(parsed.Baseline).NotTo(BeNil())
				Expect(parsed.Baseline.Counts).To(Equal(checked.Counts))
				// The page is passed around: an absolute path is named by its file.
				Expect(parsed.Baseline.Source).To(Equal("check.json"))
				Expect(parsed.Baseline.Resolved).To(HaveLen(1))
				Expect(parsed.Baseline.Resolved[0].Rule).To(Equal("offline-ref"))
				Expect(parsed.Baseline.Resolved[0].Subject).To(Equal("OLD-01"))
				marked := map[string]string{}
				for _, finding := range parsed.FindingList {
					marked[finding.Rule+" "+finding.Subject] = finding.Baseline
				}
				Expect(marked).To(Equal(map[string]string{
					"no-source BER-11":     network.BaselineNew,
					"peer-coverage BER-11": network.BaselineUnchanged,
				}))
			})

			It("counts on stderr in the words of 'fft network check --baseline'", func() {
				// when
				exit := harness.run("network", "report", "--snapshot", path, "--baseline", baseline)

				// then
				Expect(exit).To(Equal(exitcode.OK))
				Expect(harness.errOut()).To(ContainSubstring("Baseline " + baseline + ": 1 new, 1 resolved, 1 unchanged."))
				Expect(harness.out()).To(Equal(filepath.Join(dir, "s.report.html")+"\n"), "stdout is still the page's path")
			})
		})

		It("exits as 'fft network check' does, with its message, for a baseline it cannot match", func() {
			// given
			bad := tempFile(`[{"rule":"from-the-future","subject":"BER-01"}]`)
			checkCode := harness.run("network", "check", "--snapshot", path, "--baseline", bad)
			checkErr := harness.errOut()
			Expect(checkCode).To(Equal(exitcode.Config), "the spec's premise")
			harness = newCLI()

			// when
			exit := harness.run("network", "report", "--snapshot", path, "--baseline", bad)

			// then
			Expect(exit).To(Equal(checkCode))
			Expect(harness.errOut()).To(Equal(checkErr))
			Expect(harness.out()).To(BeEmpty())
			Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile(), "it refuses before drawing anything")
		})

		It("leaves the report as it was without the flag", func() {
			// when
			exit := harness.run("network", "report", "--snapshot", path, "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var document map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &document)).To(Succeed())
			Expect(document).NotTo(HaveKey("baseline"))
			Expect(document["findingList"]).NotTo(BeEmpty())
			for _, finding := range document["findingList"].([]any) {
				Expect(finding).NotTo(HaveKey("baseline"))
			}
			Expect(harness.errOut()).NotTo(ContainSubstring("Baseline"))
		})
	})
})
