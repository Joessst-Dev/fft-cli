package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// tenantBase is the config two tenants share: the profiles and the expectation,
// with the category named by its tenant id.
const tenantBase = `version: 1
profiles:
  from: declared
  declared:
    - {name: Hazmat, categories: [tenant:dangerous-goods]}
expect:
  - name: reached
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 1}
`

var _ = Describe("fft network config show", func() {
	var (
		harness *cli
		dir     string
	)

	BeforeEach(func() {
		harness = newCLI()
		dir = GinkgoT().TempDir()
		for name, text := range map[string]string{
			"fft-network.base.yaml": tenantBase,
			"fft-network.test.yaml": "version: 1\nextends: fft-network.base.yaml\nroles:\n  hub: {facilities: [HUB-01]}\n",
			"fft-network.prod.yaml": "version: 1\nextends: fft-network.base.yaml\nroles:\n  hub: {facilities: [HUB-09]}\n" +
				"expectAppend:\n  - {name: one-day, for: {role: store}, reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 1}}\n",
		} {
			Expect(os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600)).To(Succeed())
		}
	})

	file := func(name string) string { return filepath.Join(dir, name) }

	// tenantSnapshot is categorySnapshot on a tenant whose hazardous goods
	// category has its own platform id.
	tenantSnapshot := func(name, hazmat string) string {
		GinkgoHelper()
		snapshot := categorySnapshot(true)
		snapshot.ItemCategories[0].ID = hazmat
		snapshot.ValueSets[0] = []string{hazmat}
		path := filepath.Join(dir, name)
		Expect(network.Save(path, snapshot)).To(Succeed())
		return path
	}

	It("prints the file merged with its base, the categories as written, and says it merged", func() {
		// when
		exit := harness.run("network", "config", "show", "--config", file("fft-network.prod.yaml"))

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(Equal(`version: 1
roles:
  hub:
    facilities:
      - HUB-09
profiles:
  from: declared
  declared:
    - name: Hazmat
      categories:
        - tenant:dangerous-goods
expect:
  - name: reached
    for:
      role: store
    reachableFrom:
      role: hub
      atLeast: 1
  - name: one-day
    for:
      role: store
    reachableFrom:
      role: hub
      atLeast: 1
      maxTransitDays: 1
`))
		Expect(harness.errOut()).To(ContainSubstring("fft-network.prod.yaml extends " + file("fft-network.base.yaml")))
	})

	It("prints, for each of two tenants sharing one base, the config a run against its snapshot uses", func() {
		// given
		testSnap := tenantSnapshot("test.json.gz", "11111111-1111-4111-8111-111111111111")
		prodSnap := tenantSnapshot("prod.json.gz", "99999999-9999-4999-8999-999999999999")

		// when
		testExit := harness.run("network", "config", "show", "--config", file("fft-network.test.yaml"),
			"--resolved", "--snapshot", testSnap)
		test := harness.out()
		harness = newCLI()
		prodExit := harness.run("network", "config", "show", "--config", file("fft-network.prod.yaml"),
			"--resolved", "--snapshot", prodSnap)
		prod := harness.out()

		// then
		Expect(testExit).To(Equal(exitcode.OK))
		Expect(prodExit).To(Equal(exitcode.OK))
		Expect(test).To(ContainSubstring("- 11111111-1111-4111-8111-111111111111"))
		Expect(test).To(ContainSubstring("- HUB-01"))
		Expect(test).NotTo(ContainSubstring("one-day"))
		Expect(prod).To(ContainSubstring("- 99999999-9999-4999-8999-999999999999"))
		Expect(prod).To(ContainSubstring("- HUB-09"))
		Expect(prod).To(ContainSubstring("one-day"))
		Expect(test + prod).NotTo(ContainSubstring("tenant:"))
	})

	It("prints JSON with -o json", func() {
		// when
		exit := harness.run("network", "config", "show", "--config", file("fft-network.test.yaml"), "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var doc map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &doc)).To(Succeed())
		Expect(doc).To(HaveKeyWithValue("roles", HaveKeyWithValue("hub", HaveKeyWithValue("facilities", ConsistOf("HUB-01")))))
		Expect(doc).NotTo(HaveKey("extends"))
	})

	It("exits 3 with --resolved when a category does not resolve, and prints nothing", func() {
		// given
		snapshotFile := tenantSnapshot("s.json.gz", hazmatID)
		Expect(os.WriteFile(file("fft-network.base.yaml"),
			[]byte(`version: 1
profiles:
  from: declared
  declared:
    - {categories: [tenant:dangerous-good]}
`), 0o600)).To(Succeed())

		// when
		exit := harness.run("network", "config", "show", "--config", file("fft-network.test.yaml"),
			"--resolved", "--snapshot", snapshotFile)

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("line 5 of " + file("fft-network.base.yaml") +
			": profiles.declared[0].categories[0]: no item category in the snapshot has the tenantCategoryId dangerous-good"))
	})

	It("exits 3 when there is no config file", func() {
		// when
		exit := harness.run("network", "config", "show", "--config", file("missing.yaml"))

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(BeEmpty())
	})
})

var _ = Describe("fft network: a config file that extends a base", func() {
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
		Expect(os.WriteFile(filepath.Join(dir, "base.yaml"), []byte(tenantBase+
			"suppress:\n  - {rule: no-source, facility: BER-01, until: 2027-01-15}\n"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "tenant.yaml"),
			[]byte("version: 1\nextends: base.yaml\nroles:\n  hub: {facilities: [HUB-01]}\n"), 0o600)).To(Succeed())
	})

	It("lists, in validate, a problem in the base with the base's file and line", func() {
		// when
		exit := harness.run("network", "config", "validate", "--config", filepath.Join(dir, "tenant.yaml"))

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(MatchRegexp(`(?m)^` + regexp.QuoteMeta(filepath.Join(dir, "base.yaml")) +
			`:11\s+suppress\[0\]\.reason\s+say why the finding is accepted`))
	})

	It("names just the file for a problem in the base that has no line", func() {
		// given
		// A base too large to read is a problem of the file, not of a line of it.
		Expect(os.WriteFile(filepath.Join(dir, "base.yaml"), []byte("version: 1\n# "+strings.Repeat("x", 4<<20)+"\n"), 0o600)).To(Succeed())

		// when
		exit := harness.run("network", "config", "validate", "--config", filepath.Join(dir, "tenant.yaml"))

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.out()).To(MatchRegexp(`(?m)^` + regexp.QuoteMeta(filepath.Join(dir, "base.yaml")) + `\s+the file is larger than 4 MiB`))
		Expect(harness.out()).NotTo(ContainSubstring("base.yaml:-"))
	})

	It("lists it as the file in -o json", func() {
		// when
		exit := harness.run("network", "config", "validate", "--config", filepath.Join(dir, "tenant.yaml"), "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.Config))
		var got []map[string]any
		Expect(json.Unmarshal([]byte(harness.out()), &got)).To(Succeed())
		Expect(got).To(ConsistOf(And(
			HaveKeyWithValue("file", filepath.Join(dir, "base.yaml")),
			HaveKeyWithValue("line", BeNumerically("==", 11)),
			HaveKeyWithValue("path", "suppress[0].reason"))))
	})

	It("names the base when check says which config it read", func() {
		// given
		Expect(os.WriteFile(filepath.Join(dir, "base.yaml"), []byte(tenantBase), 0o600)).To(Succeed())

		// when
		exit := harness.run("network", "check", "--snapshot", snapshot, "--config", filepath.Join(dir, "tenant.yaml"), "--rule", "expect")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).To(ContainSubstring("tenant.yaml (extends " + filepath.Join(dir, "base.yaml") + "): 1 expectation"))
	})
})
