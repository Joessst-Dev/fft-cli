package main

import (
	"net/http"
	"strings"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

var _ = Describe("the spec-aware help", func() {
	Describe("truncateAt", func() {
		// The spec's prose is full of curly quotes and em-dashes, and a byte-index cut
		// through one of them emits a broken rune into --help.
		It("never splits a UTF-8 rune", func() {
			// given
			// "—" is three bytes, so a cut at 13, 14 or 15 lands inside it.
			text := "the platform—wide identifier"

			// when / then
			for width := range len(text) {
				out := truncateAt(text, width)

				Expect(utf8.ValidString(out)).To(BeTrue(),
					"truncateAt(%q, %d) produced invalid UTF-8: %q", text, width, out)
			}
		})

		It("leaves a string that already fits alone", func() {
			// when
			truncated := truncateAt("short", 40)

			// then
			Expect(truncated).To(Equal("short"))
		})

		It("marks that it cut something", func() {
			// when
			truncated := truncateAt("a much longer sentence than this", 10)

			// then
			Expect(truncated).To(HaveSuffix("…"))
		})

		It("survives every parameter description in the real spec", func() {
			// when / then
			for _, operation := range api.Operations() {
				for _, param := range operation.Params {
					Expect(utf8.ValidString(truncateAt(param.Description, 100))).To(BeTrue(),
						"%s/%s", operation.ID, param.Name)
				}
			}
		})
	})

	Describe("a deprecated operation's notice", func() {
		It("goes to stderr, so it cannot contaminate -o json", func() {
			// given
			// Cobra prints a deprecation notice on every run, and 21 operations in the
			// spec are deprecated. If it ever landed on stdout, `fft ... -o json | jq`
			// would break for exactly those — and only for those, which is the kind of bug
			// that ships.
			harness := newCLI()

			harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				w.Header().Set("Content-Type", "application/json")
				_, err := w.Write([]byte(`{"articles":[]}`))
				Expect(err).NotTo(HaveOccurred())
			})

			deprecated, ok := api.LookupOperation("getArticles")
			Expect(ok).To(BeTrue())
			Expect(deprecated.Deprecated).To(BeTrue(), "getArticles is no longer deprecated; pick another")

			// when
			// getArticles is tagged Stock, so it lands under the curated
			// `fft stock` group alongside the hand-written commands.
			exit := harness.run("stock", "get-articles", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).NotTo(ContainSubstring("deprecated"))
			Expect(harness.errOut()).To(ContainSubstring("deprecated"))
		})
	})

	Describe("wrap", func() {
		It("breaks on word boundaries and never mid-word", func() {
			// when
			out := wrap("the quick brown fox jumps over the lazy dog", 12)

			// then
			Expect(out).To(ContainSubstring("\n"))
			for _, line := range strings.Split(out, "\n") {
				Expect(line).NotTo(BeEmpty())
				Expect(len(line)).To(BeNumerically("<=", 12))
			}
		})

		It("returns nothing for nothing", func() {
			// when
			wrapped := wrap("", 40)

			// then
			Expect(wrapped).To(BeEmpty())
		})
	})
})
