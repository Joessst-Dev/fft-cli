package network_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/shellquote"
)

// The page quotes one value itself: an id typed into its search box, which Go
// never saw, for the 'fft network reach' line it then offers to paste. That
// quoting is a port of shellquote.Quote, and a port drifts, so this runs the
// page's own function under node and holds it to the Go one, value for value.
var _ = Describe("the page's quoting of a typed id", func() {
	quoteSource := regexp.MustCompile(`(?s)// BEGIN shellQuote\n(.*?)// END shellQuote`)

	It("spells every value as shellquote.Quote does, and marks the same ones unportable", func() {
		// given
		node, err := exec.LookPath("node")
		if err != nil {
			Skip("node is not installed; the page's quoting is checked where it is, as in CI")
		}
		script, err := os.ReadFile("report/report.js")
		Expect(err).NotTo(HaveOccurred())
		quoted := quoteSource.FindSubmatch(script)
		Expect(quoted).NotTo(BeNil(), "report.js has lost its BEGIN/END shellQuote markers")

		values := []string{
			"BER-01", "", "BER-01;$(id)", "same day", "BER-'01", `a\b`, "\u2018x\u2019", "x\u201ay", "x\u201by",
			"1kb", "0x10", "1.50", "42", "0", "007", "-5", "-0", "+1", ".5", "..5", "-", "--", "+", ".",
			"@all", "a,b", "%x", "~/x", "*", "a b\tc", "nl\nx", "x\x00y", "x\x7fy", "x\u0085y",
			"\u202eevil", "a\u2066b", "zero\u200bwidth", "soft\u00adhyphen", "ü", "日本", "emoji 🚚",
			"SUPPLIER-1234", "urn:fft:facility:tenantFacilityId:BER-01", "a=b", "$HOME", "`id`", "!x",
		}
		input, err := json.Marshal(values)
		Expect(err).NotTo(HaveOccurred())
		run := string(quoted[1]) + "process.stdout.write(JSON.stringify(JSON.parse(process.argv[1]).map(shellQuote)));"

		// when
		out, err := exec.Command(node, "-e", run, string(input)).Output()

		// then
		Expect(err).NotTo(HaveOccurred())

		var got []struct {
			Quoted   string `json:"quoted"`
			Portable bool   `json:"portable"`
		}
		Expect(json.Unmarshal(out, &got)).To(Succeed())
		Expect(got).To(HaveLen(len(values)))
		for i, value := range values {
			want, portable := shellquote.Quote(value)
			Expect(got[i].Quoted).To(Equal(want), "the spelling of %q", value)
			Expect(got[i].Portable).To(Equal(portable), "whether %q is portable", value)
		}
	})
})
