package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// crossDockSnapshot is a hub whose one connection to a store carries a
// CATEGORY entry and a TARGET_COUNTRY entry: a lane no tag profile can cover.
func crossDockSnapshot() *network.Snapshot {
	s := &network.Snapshot{SchemaVersion: network.SchemaVersion, CreatedAt: time.Now().Add(-time.Hour)}
	for _, f := range []struct{ label, typ string }{{"HUB-01", network.TypeManaged}, {"BER-01", network.TypeManaged}} {
		s.Facilities = append(s.Facilities, network.Facility{ID: "id-" + f.label, TenantFacilityID: f.label,
			Type: f.typ, Status: network.StatusOnline, Country: "DE"})
	}
	s.ValueSets = [][]string{{"HAZMAT"}, {"DE", "AT"}}
	s.Edges = []network.Edge{{ID: "lane", Source: "id-HUB-01", Target: network.Target{Type: network.TypeManaged},
		Context: []network.ContextEntry{
			{Type: network.ContextCategory, Values: 0},
			{Type: network.ContextTargetCountry, Values: 1},
		}}}
	return s
}

var _ = Describe("fft network reach with a declared category and recipient", func() {
	var (
		c    *cli
		path string
	)

	BeforeEach(func() {
		c = newCLI()
		path = filepath.Join(GinkgoT().TempDir(), "s.json.gz")
		Expect(network.Save(path, crossDockSnapshot())).To(Succeed())
	})

	result := func(args ...string) (string, string) {
		GinkgoHelper()
		Expect(c.run(append([]string{"network", "reach", "--snapshot", path, "--to", "BER-01", "-o", "json"}, args...)...)).
			To(Equal(exitcode.OK))
		var rows []map[string]any
		Expect(json.Unmarshal([]byte(c.out()), &rows)).To(Succeed())
		Expect(rows).To(HaveLen(1))
		return rows[0]["result"].(string), rows[0]["reason"].(string)
	}

	It("leaves the connection conditional without them", func() {
		got, why := result()

		Expect(got).To(Equal("conditional"))
		Expect(why).To(ContainSubstring("context[0] CATEGORY depends on the order line or the recipient"))
		Expect(c.errOut()).To(ContainSubstring("for an order with (no tags): 1 connections could lead there; 0 apply, 1 conditionally, 0 excluded."))
	})

	It("is still conditional with the category alone, the country being undeclared", func() {
		got, why := result("--category", "HAZMAT")

		Expect(got).To(Equal("conditional"))
		Expect(why).To(ContainSubstring("context[1] TARGET_COUNTRY depends on"))
	})

	It("applies for the matching category and recipient country", func() {
		got, why := result("--category", "HAZMAT", "--recipient-country", "DE")

		Expect(got).To(Equal("applies"))
		Expect(why).To(Equal("every context entry passes"))
		Expect(c.errOut()).To(ContainSubstring("for an order with category=HAZMAT recipient.country=DE:"))
	})

	It("excludes for another category, with the reason", func() {
		got, why := result("--category", "BULKY", "--recipient-country", "DE")

		Expect(got).To(Equal("excluded"))
		Expect(why).To(Equal("context[0] CATEGORY: the order line is in none of HAZMAT"))
	})

	It("excludes for another recipient country, with the reason", func() {
		got, why := result("--category", "HAZMAT", "--recipient-country", "FR")

		Expect(got).To(Equal("excluded"))
		Expect(why).To(Equal("context[1] TARGET_COUNTRY: the recipient is in FR, not in DE, AT"))
	})

	It("is conditional when --category is repeated and the entry lists only some of the values", func() {
		got, why := result("--category", "BULKY", "--category", "HAZMAT", "--recipient-country", "AT")

		// Some of the order's items are BULKY, which the entry does not list, so
		// whether it holds depends on the item. The reason must reach the CLI.
		Expect(got).To(Equal("conditional"))
		Expect(why).To(ContainSubstring("only HAZMAT of the order's categories is listed, so it depends on the item"))
	})

	It("takes --category more than once, applying when every value is listed", func() {
		got, why := result("--category", "HAZMAT", "--category", "HAZMAT", "--recipient-country", "AT")

		Expect(got).To(Equal("applies"))
		Expect(why).To(Equal("every context entry passes"))
	})

	DescribeTable("refuses a value it cannot use, before reading the snapshot",
		func(args ...string) {
			Expect(c.run(append([]string{"network", "reach", "--snapshot", filepath.Join(GinkgoT().TempDir(), "gone"),
				"--to", "BER-01"}, args...)...)).To(Equal(exitcode.Usage))

			Expect(strings.ToLower(c.errOut())).To(Or(ContainSubstring("--recipient-country"), ContainSubstring("--category")))
		},
		Entry("a country in lower case", "--recipient-country", "de"),
		Entry("a three-letter country", "--recipient-country", "DEU"),
		Entry("a country that is not letters", "--recipient-country", "1A"),
		Entry("an empty category", "--category", ""),
	)
})
