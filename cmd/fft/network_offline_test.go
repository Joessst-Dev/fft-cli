package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// offlineSnapshot is a hub with three offline facilities its connections still
// lead to: one that closed long ago, one that closes far ahead, and one with no
// closing date. The dates are far from now so the specs do not age; two of the
// three are technical facilities.
func offlineSnapshot() *network.Snapshot {
	s := &network.Snapshot{SchemaVersion: network.SchemaVersion}
	add := func(label, status, attrs string) {
		f := network.Facility{ID: "id-" + label, TenantFacilityID: label, Type: network.TypeManaged,
			Status: status, Country: "DE"}
		if attrs != "" {
			f.CustomAttributes = []byte(attrs)
		}
		s.Facilities = append(s.Facilities, f)
	}
	add("HUB-01", network.StatusOnline, "")
	add("BER-01", network.StatusOnline, "")
	add("CLOSED-01", "OFFLINE", `{"closingDate":"2000-03-31","kind":"store"}`)
	add("LATER-01", "OFFLINE", `{"closingDate":"2999-01-15","kind":"technical"}`)
	add("NODATE-01", "OFFLINE", `{"kind":"technical"}`)
	s.Edges = []network.Edge{{ID: "h1", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged}}}
	for _, label := range []string{"CLOSED-01", "LATER-01", "NODATE-01"} {
		s.Edges = append(s.Edges, network.Edge{ID: "to-" + label, Source: "id-HUB-01",
			Target: network.Target{Type: network.TypeManaged, FacilityRef: "id-" + label}})
	}
	return s
}

var _ = Describe("fft network check, telling closed facilities from offline ones", func() {
	var (
		c        *cli
		snapshot string
		config   string
	)

	BeforeEach(func() {
		c = newCLI()
		dir := GinkgoT().TempDir()
		snapshot = filepath.Join(dir, "s.json.gz")
		config = filepath.Join(dir, network.DefaultConfigFile)
		Expect(network.Save(snapshot, offlineSnapshot())).To(Succeed())
	})

	write := func(text string) {
		GinkgoHelper()
		Expect(os.WriteFile(config, []byte(text), 0o600)).To(Succeed())
	}

	findings := func(args ...string) map[string]map[string]any {
		GinkgoHelper()
		Expect(c.run(append([]string{"network", "check", "--snapshot", snapshot, "--config", config,
			"--rule", "offline-ref", "-o", "json"}, args...)...)).To(Equal(exitcode.ProblemsFound))
		var got []map[string]any
		Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
		bySubject := map[string]map[string]any{}
		for _, f := range got {
			bySubject[f["subject"].(string)] = f
		}
		return bySubject
	}

	It("gives three findings with three states and three details under -o json", func() {
		write("version: 1\noffline:\n  closedSince: customAttributes.closingDate\n")

		got := findings()

		Expect(got).To(HaveLen(3))
		Expect(got["CLOSED-01"]).To(HaveKeyWithValue("state", "closed"))
		Expect(got["CLOSED-01"]).To(HaveKeyWithValue("detail", "closed since 2000-03-31, 1 connection still leads to it"))
		Expect(got["LATER-01"]).To(HaveKeyWithValue("state", "temporary"))
		Expect(got["LATER-01"]).To(HaveKeyWithValue("detail", "offline until it closes on 2999-01-15, and 1 connection still leads to it"))
		Expect(got["NODATE-01"]).To(HaveKeyWithValue("state", "unknown"))
		Expect(got["NODATE-01"]).To(HaveKeyWithValue("next", ContainSubstring("customAttributes.closingDate")))
		Expect(got["NODATE-01"]["evidence"]).To(HaveKeyWithValue("state", "unknown"))
	})

	It("leaves the output as it was when offline.closedSince is not configured", func() {
		write("version: 1\n")

		got := findings()

		Expect(got).To(HaveLen(3))
		for subject, f := range got {
			Expect(f).NotTo(HaveKey("state"), subject)
			Expect(f["evidence"]).NotTo(HaveKey("state"), subject)
			Expect(f["detail"]).To(MatchRegexp(`^it is offline, and 1 connection still lead to it$`), subject)
		}
	})

	It("silences every facility a selector picks, and counts them on stderr", func() {
		write("version: 1\noffline:\n  closedSince: customAttributes.closingDate\nsuppress:\n" +
			"  - rule: offline-ref\n    where: {customAttributes.kind: technical}\n" +
			"    reason: technical facilities are offline by design\n    until: 2999-06-30\n")

		got := findings()

		Expect(got).To(HaveLen(1))
		Expect(got).To(HaveKey("CLOSED-01"))
		Expect(c.errOut()).To(ContainSubstring("Config " + config + ": 0 expectations, 1 suppression in force."))
		Expect(c.errOut()).To(ContainSubstring("Suppressed by the config: 2 findings."))
	})

	It("stops suppressing by selector once it has expired, and says so", func() {
		write("version: 1\nsuppress:\n" +
			"  - rule: offline-ref\n    where: {customAttributes.kind: technical}\n" +
			"    reason: technical facilities are offline by design\n    until: 2020-06-30\n")

		got := findings()

		Expect(got).To(HaveLen(3))
		Expect(c.errOut()).To(ContainSubstring("expired on 2020-06-30"))
		Expect(c.errOut()).NotTo(ContainSubstring("Suppressed by the config"))
	})

	Describe("config validate", func() {
		validate := func(args ...string) []map[string]any {
			GinkgoHelper()
			Expect(c.run(append([]string{"network", "config", "validate", "--config", config, "-o", "json"}, args...)...)).
				To(Equal(exitcode.Config))
			var got []map[string]any
			Expect(json.Unmarshal([]byte(c.out()), &got)).To(Succeed())
			return got
		}

		It("reports a closedSince field no facility carries, given a snapshot", func() {
			write("version: 1\noffline:\n  closedSince: customAttributes.closedOn\n")

			got := validate("--snapshot", snapshot)

			Expect(got).To(HaveLen(1))
			Expect(got[0]).To(HaveKeyWithValue("path", "offline.closedSince"))
			Expect(got[0]).To(HaveKeyWithValue("line", BeNumerically("==", 3)))
			Expect(got[0]["message"]).To(ContainSubstring("no facility in the snapshot carries customAttributes.closedOn"))
		})

		It("accepts a closedSince field some facility carries", func() {
			write("version: 1\noffline:\n  closedSince: customAttributes.closingDate\n")

			Expect(c.run("network", "config", "validate", "--config", config, "--snapshot", snapshot)).To(Equal(exitcode.OK))
		})

		It("rejects a suppression with both facility and where, and where on dangling-ref", func() {
			write("version: 1\nsuppress:\n" +
				"  - {rule: offline-ref, facility: CLOSED-01, where: {customAttributes.kind: store}, reason: r, until: 2999-01-01}\n" +
				"  - {rule: dangling-ref, where: {customAttributes.kind: store}, reason: r, until: 2999-01-01}\n")

			got := validate()

			Expect(got).To(HaveLen(2))
			Expect(got[0]["message"]).To(ContainSubstring("not several"))
			Expect(got[1]["message"]).To(ContainSubstring("dangling-ref findings are not about a facility"))
		})

		It("reports a selector suppression that picks no facility, given a snapshot", func() {
			write("version: 1\nsuppress:\n" +
				"  - {rule: offline-ref, where: {customAttributes.kind: robotic}, reason: r, until: 2999-01-01}\n")

			got := validate("--snapshot", snapshot)

			Expect(got).To(HaveLen(1))
			Expect(got[0]["message"]).To(Equal("selects no facility in the snapshot"))
		})
	})

	It("names offline.closedSince in the file infer writes", func() {
		Expect(c.run("network", "infer", "--snapshot", snapshot, "--out", "-")).To(Equal(exitcode.OK))

		Expect(c.out()).To(ContainSubstring("closedSince: customAttributes.closingDate"))
		Expect(strings.Count(c.out(), "\noffline:")).To(Equal(0), "an example in a comment, not a setting")
		_, err := network.ParseConfig([]byte(c.out()), "stdout")
		Expect(err).NotTo(HaveOccurred())
	})
})
