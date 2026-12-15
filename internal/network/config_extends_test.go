package network_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// sharedBase is the base two tenants' files extend in these specs.
const sharedBase = `version: 1
rules: [expect, no-source, peer-coverage]
roles:
  hub: {facilities: [HUB-01]}
  store: {type: MANAGED_FACILITY}
peers: {by: address.country, minSize: 3}
profiles:
  from: declared
  declared:
    - {orderType: restock}
    - {orderType: online}
offline: {closedSince: customAttributes.closedOn}
expect:
  - name: reached
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 1}
suppress:
  - {rule: peer-coverage, facility: BER-11, reason: opens later, until: 2027-01-15}
`

// layered writes files into a fresh directory, by name, and returns it.
func layered(files map[string]string) string {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	for name, text := range files {
		path := filepath.Join(dir, name)
		Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
		Expect(os.WriteFile(path, []byte(text), 0o600)).To(Succeed())
	}
	return dir
}

// readChild reads tenant.yaml, which extends base.yaml, beside sharedBase.
func readChild(child string) (*network.LoadedFile, error) {
	GinkgoHelper()
	dir := layered(map[string]string{"base.yaml": sharedBase, "tenant.yaml": "version: 1\nextends: base.yaml\n" + child})
	return network.ReadConfig(filepath.Join(dir, "tenant.yaml"))
}

// asJSON is a file's content, for comparing two files whatever form each was
// read from.
func asJSON(file network.File) string {
	GinkgoHelper()
	encoded, err := json.Marshal(file)
	Expect(err).NotTo(HaveOccurred())
	return string(encoded)
}

func expectNames(loaded *network.LoadedFile) []string {
	var out []string
	for _, expectation := range loaded.Expect {
		out = append(out, expectation.Name)
	}
	return out
}

var _ = Describe("a config file that extends a base", func() {
	It("is the base where it writes nothing else", func() {
		// given
		base, err := parse(sharedBase)
		Expect(err).NotTo(HaveOccurred())

		// when
		loaded, err := readChild("")

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(asJSON(loaded.File)).To(Equal(asJSON(base.File)))
		Expect(loaded.Base).To(HaveSuffix("base.yaml"))
	})

	DescribeTable("merges with the base key by key",
		func(child string, check func(*network.LoadedFile)) {
			// when
			loaded, err := readChild(child)

			// then
			Expect(err).NotTo(HaveOccurred())
			check(loaded)
		},
		Entry("a role it writes replaces the base's whole, and the others stay",
			"roles:\n  hub: {outDegree: relative}\n",
			func(loaded *network.LoadedFile) {
				Expect(loaded.Roles.Hub.Facilities).To(BeEmpty())
				Expect(loaded.Roles.Hub.OutDegree).To(Equal(network.OutDegreeRelative))
				Expect(loaded.Roles.Store.Type).To(Equal(network.TypeManaged))
			}),
		Entry("a custom role is added beside the base's roles",
			"roles:\n  webshop: {facilities: [WEB-01]}\n",
			func(loaded *network.LoadedFile) {
				Expect(loaded.Roles.Hub.Facilities).To(Equal([]string{"HUB-01"}))
				Expect(loaded.Roles.Custom).To(HaveKey("webshop"))
			}),
		Entry("peers merge setting by setting",
			"peers: {share: 0.8}\n",
			func(loaded *network.LoadedFile) {
				Expect(loaded.Peers.By).To(Equal("address.country"))
				Expect(*loaded.Peers.MinSize).To(Equal(3))
				Expect(*loaded.Peers.Share).To(Equal(0.8))
			}),
		Entry("profiles.declared replaces the base's list and keeps its from",
			"profiles:\n  declared: [{orderType: transfer}]\n",
			func(loaded *network.LoadedFile) {
				Expect(loaded.Profiles.From).To(Equal(network.ProfilesDeclared))
				Expect(loaded.Profiles.Declared).To(HaveLen(1))
				Expect(loaded.Profiles.Declared[0].Tags).To(Equal(map[string]string{"orderType": "transfer"}))
			}),
		Entry("rules replaces the base's list",
			"rules: [offline-ref]\n",
			func(loaded *network.LoadedFile) { Expect(loaded.Rules).To(Equal([]string{"offline-ref"})) }),
		Entry("expect replaces the base's list",
			"expect:\n  - {name: one-day, for: {role: store}, reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 1}}\n",
			func(loaded *network.LoadedFile) { Expect(expectNames(loaded)).To(Equal([]string{"one-day"})) }),
		Entry("expectAppend adds to the base's list, after it",
			"expectAppend:\n  - {name: one-day, for: {role: store}, reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 1}}\n",
			func(loaded *network.LoadedFile) {
				Expect(expectNames(loaded)).To(Equal([]string{"reached", "one-day"}))
			}),
		Entry("suppressAppend adds to the base's list, after it",
			"suppressAppend:\n  - {rule: no-source, facility: BER-12, reason: r, until: 2027-02-01}\n",
			func(loaded *network.LoadedFile) {
				Expect(loaded.Suppress).To(HaveLen(2))
				Expect(loaded.Suppress[1].Facility).To(Equal("BER-12"))
			}),
		Entry("an explicit null removes the base's value",
			"offline: null\nroles:\n  store: null\n",
			func(loaded *network.LoadedFile) {
				Expect(loaded.Offline).To(BeNil())
				Expect(loaded.Roles.Store).To(BeNil())
				Expect(loaded.Roles.Hub).NotTo(BeNil())
			}),
	)

	It("appends to a list the base does not have, which is then the list", func() {
		// given
		dir := layered(map[string]string{
			"base.yaml":   "version: 1\n",
			"tenant.yaml": "version: 1\nextends: base.yaml\nsuppressAppend:\n  - {rule: no-source, facility: BER-12, reason: r, until: 2027-02-01}\n",
		})

		// when
		loaded, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.Suppress).To(HaveLen(1))
	})

	It("finds the base relative to the file, not to where fft runs", func() {
		// given
		dir := layered(map[string]string{
			"shared/base.yaml":    sharedBase,
			"tenants/tenant.yaml": "version: 1\nextends: ../shared/base.yaml\n",
		})

		// when
		loaded, err := network.ReadConfig(filepath.Join(dir, "tenants", "tenant.yaml"))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(expectNames(loaded)).To(Equal([]string{"reached"}))
	})

	Describe("a problem found after the merge", func() {
		It("names the base, and its line there, when it is in the base", func() {
			// given
			dir := layered(map[string]string{
				"base.yaml":   "version: 1\n\nsuppress:\n  - {rule: no-source, facility: BER-11, until: 2027-01-15}\n",
				"tenant.yaml": "version: 1\nextends: base.yaml\n",
			})

			// when
			_, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))

			// then
			Expect(problems(err)).To(ConsistOf(And(
				HaveField("File", filepath.Join(dir, "base.yaml")),
				HaveField("Line", 4),
				HaveField("Path", "suppress[0].reason"))))
			Expect(err.Error()).To(ContainSubstring("line 4 of " + filepath.Join(dir, "base.yaml") + ": suppress[0].reason"))
		})

		It("names the file's own line when it is in what the file appends", func() {
			// when
			_, err := readChild("expectAppend:\n  - {name: reached, for: {role: store}, reachableFrom: {role: hub, atLeast: 1}}\n")

			// then
			Expect(problems(err)).To(ConsistOf(And(
				HaveField("File", ""),
				HaveField("Line", 4),
				HaveField("Path", "expect[1].name"),
				HaveField("Message", ContainSubstring(`"reached" names two expectations`)))))
		})

		It("names the base when a snapshot finds what it pins is not there", func() {
			// given
			loaded, err := readChild("")
			Expect(err).NotTo(HaveOccurred())
			graph := network.New(&newWorld().hub("HUB-02").stores("BER", "DE", 3).s)

			// when
			got := loaded.Unmatched(graph)

			// then
			Expect(got).To(ContainElement(And(
				HaveField("File", loaded.Base),
				HaveField("Path", "roles.hub.facilities[0]"),
				HaveField("Line", 4))))
		})
	})

	DescribeTable("is refused, at the line and in the file that is wrong",
		func(files map[string]string, inBase bool, path, message string) {
			// given
			dir := layered(files)
			file := ""
			if inBase {
				file = filepath.Join(dir, "base.yaml")
			}

			// when
			_, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))

			// then
			Expect(problems(err)).To(ContainElement(And(
				HaveField("File", file), HaveField("Path", path),
				HaveField("Message", ContainSubstring(message)), HaveField("Line", BeNumerically(">", 0)))))
		},
		Entry("a base that extends another file",
			map[string]string{"base.yaml": "version: 1\nextends: other.yaml\n", "tenant.yaml": "version: 1\nextends: base.yaml\n"},
			true, "", "extends is one level deep"),
		Entry("a base that appends",
			map[string]string{"base.yaml": "version: 1\nexpectAppend: []\n", "tenant.yaml": "version: 1\nextends: base.yaml\n"},
			true, "", "a base has nothing to append to: write expect"),
		Entry("a file that both replaces and appends to a list",
			map[string]string{"base.yaml": sharedBase, "tenant.yaml": "version: 1\nextends: base.yaml\nsuppress: []\nsuppressAppend: []\n"},
			false, "", "write one of them"),
		Entry("a base that is not there",
			map[string]string{"tenant.yaml": "version: 1\nextends: base.yaml\n"},
			false, "extends", "does not exist"),
		Entry("a base that is a directory",
			map[string]string{"base.yaml/x": "", "tenant.yaml": "version: 1\nextends: base.yaml\n"},
			false, "extends", "is not a regular file"),
		Entry("a base that is not named as a config file, which the file could otherwise point at any file with",
			map[string]string{"secret": "version: 1\n", "tenant.yaml": "version: 1\nextends: secret\n"},
			false, "extends", "a base is a .yaml or .yml file, and secret is not"),
		Entry("an extends that names nothing",
			map[string]string{"tenant.yaml": "version: 1\nextends: ''\n"},
			false, "extends", "name the base file"),
		Entry("a typo in the base",
			map[string]string{"base.yaml": "version: 1\nrols: {}\n", "tenant.yaml": "version: 1\nextends: base.yaml\n"},
			true, "", "field rols not found"),
		Entry("a typo in the file",
			map[string]string{"base.yaml": sharedBase, "tenant.yaml": "version: 1\nextends: base.yaml\nexpectApend: []\n"},
			false, "", "field expectApend not found"),
		Entry("a base of another format version",
			map[string]string{"base.yaml": "version: 2\n", "tenant.yaml": "version: 1\nextends: base.yaml\n"},
			true, "version", "must be 1"),
		Entry("a file that does not say its version",
			map[string]string{"base.yaml": sharedBase, "tenant.yaml": "extends: base.yaml\n"},
			false, "version", "must be 1"),
	)

	Describe("a base that is a symlink", func() {
		// linked is a directory where base.yaml links to target, and tenant.yaml
		// extends base.yaml.
		linked := func(target string) string {
			GinkgoHelper()
			dir := layered(map[string]string{
				"secret.txt":  "SECRETTOKEN-abcdefghij\n",
				"real.yaml":   sharedBase,
				"tenant.yaml": "version: 1\nextends: base.yaml\n",
			})
			if err := os.Symlink(target, filepath.Join(dir, "base.yaml")); err != nil {
				Skip("this system does not let the specs make a symlink: " + err.Error())
			}
			return dir
		}

		It("is refused when it points at a file that is not a config file, and the file is not read", func() {
			// given
			dir := linked("secret.txt")

			// when
			_, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))

			// then
			Expect(problems(err)).To(ConsistOf(And(
				HaveField("Path", "extends"),
				HaveField("Message", ContainSubstring("not a .yaml or .yml file")))))
			Expect(err.Error()).NotTo(ContainSubstring("SECRETT"))
		})

		// /proc/self/environ stats as a regular file, so only the name it resolves
		// to keeps it from being read.
		It("is refused when it points at /proc/self/environ", func() {
			// given
			if runtime.GOOS != "linux" {
				Skip("there is no procfs here")
			}
			dir := linked("/proc/self/environ")

			// when
			_, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))

			// then
			Expect(problems(err)).To(ConsistOf(And(
				HaveField("Path", "extends"),
				HaveField("Message", ContainSubstring("which is not a .yaml or .yml file")))))
		})

		It("is refused when it points at a directory", func() {
			// given
			dir := linked(".")

			// when
			_, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))

			// then
			Expect(problems(err)).To(ContainElement(HaveField("Message", ContainSubstring("not a .yaml or .yml file"))))
		})

		It("is refused when it points at nothing", func() {
			// given
			dir := linked("gone.yaml")

			// when
			_, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))

			// then
			Expect(problems(err)).To(ContainElement(HaveField("Message", ContainSubstring("does not exist"))))
		})

		It("is read when it points at a config file", func() {
			// given
			dir := linked("real.yaml")

			// when
			loaded, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(expectNames(loaded)).To(Equal([]string{"reached"}))
		})
	})

	It("refuses an absolute base, which the format says is relative to the file", func() {
		// given
		dir := layered(map[string]string{"elsewhere/base.yaml": sharedBase})
		abs := filepath.Join(dir, "elsewhere", "base.yaml")
		Expect(os.WriteFile(filepath.Join(dir, "tenant.yaml"), []byte("version: 1\nextends: "+abs+"\n"), 0o600)).To(Succeed())

		// when
		_, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))

		// then
		Expect(problems(err)).To(ConsistOf(And(
			HaveField("Path", "extends"), HaveField("Message", ContainSubstring("a base is relative to this file")))))
	})

	DescribeTable("is refused when read without its base, which only a file on disk has",
		func(text, path, message string) {
			// when
			_, err := parse(text)
			schemaErr := schemaValidates(text)

			// then
			Expect(problems(err)).To(ConsistOf(And(
				HaveField("Path", path), HaveField("Message", ContainSubstring(message)), HaveField("Line", 2))))
			Expect(schemaErr).NotTo(Succeed())
		},
		Entry("an expectAppend in a file that extends nothing",
			"version: 1\nexpectAppend: []\n", "expectAppend", "this file extends none: write expect"),
		Entry("a suppressAppend in a file that extends nothing",
			"version: 1\nsuppressAppend: []\n", "suppressAppend", "this file extends none: write suppress"),
	)

	Describe("its JSON Schema", func() {
		It("accepts extends with the Append keys", func() {
			// when
			err := schemaValidates("version: 1\nextends: base.yaml\nroles:\n  hub: {facilities: [HUB-01]}\n" +
				"expectAppend:\n  - {name: one-day, for: {role: store}, reachableFrom: {role: hub, atLeast: 1}}\n" +
				"suppressAppend:\n  - {rule: no-source, facility: BER-12, reason: r, until: 2027-02-01}\n")

			// then
			Expect(err).To(Succeed())
		})

		It("refuses a list written both ways", func() {
			// when
			err := schemaValidates("version: 1\nextends: base.yaml\nexpect: []\nexpectAppend: []\n")

			// then
			Expect(err).NotTo(Succeed())
		})
	})

	It("writes itself as YAML that reads back as the same config", func() {
		// given
		loaded, err := readChild("roles:\n  hub: {outDegree: relative}\nexpectAppend:\n" +
			"  - {name: one-day, for: {role: store}, profiles: [{tags: {}, categories: [{tenantCategoryId: dangerous-goods}]}], " +
			"reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 1}}\n")
		Expect(err).NotTo(HaveOccurred())
		var out strings.Builder

		// when
		writeErr := loaded.WriteYAML(&out)

		// then
		Expect(writeErr).To(Succeed())
		back, err := parse(out.String())
		Expect(err).NotTo(HaveOccurred(), out.String())
		Expect(asJSON(back.File)).To(Equal(asJSON(loaded.File)))
		Expect(schemaValidates(out.String())).To(Succeed())
	})
})
