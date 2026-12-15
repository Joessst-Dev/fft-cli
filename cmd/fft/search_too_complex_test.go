package main

import (
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// The API's exact answer to a search it will not run on a very large collection.
const queryTooComplex = `[{"summary":"Query too complex - please simplify your search criteria or reduce the result set size"}]`

// genericSentence is a line only the client's generic hint says, so a spec can tell
// "the generic hint" from "a command's own".
const genericSentence = "filter on an exact match"

var _ = Describe("the API's 'Query too complex' 400 on a search", func() {
	var harness *cli

	BeforeEach(func() { harness = newCLI() })

	tooComplexTenant := func() *tenant {
		return harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSON(w, http.StatusBadRequest, queryTooComplex)
		})
	}

	// Each tier must say that a smaller page is not the way out, keep the API's
	// words and exit code, and leave stdout to the data (which there is none of).
	// It matches only what every hint shares: the generic, stock, listing, facility
	// and order hints each go on to explain the cost in their own words.
	expectExplained := func(code int) {
		GinkgoHelper()

		Expect(code).To(Equal(exitcode.General))
		Expect(harness.errOut()).To(ContainSubstring("Query too complex"))
		Expect(harness.errOut()).To(ContainSubstring("will not help:"))
		Expect(harness.out()).To(BeEmpty())
	}

	Describe("a curated search", func() {
		It("explains it for `stock search --file`, with the generic hint", func() {
			// given
			tooComplexTenant()

			// when
			exit := harness.run("stock", "search", "--file", tempFile(`{"query":{}}`))

			// then
			expectExplained(exit)
			Expect(harness.errOut()).To(ContainSubstring(genericSentence))
		})

		It("names the narrow filters of a stock list", func() {
			// given
			tooComplexTenant()

			// when
			exit := harness.run("stock", "list", "--sort", "value:desc")

			// then
			expectExplained(exit)
			Expect(harness.errOut()).To(ContainSubstring("--facility <id> --tenant-article-id <id>"))
			Expect(harness.errOut()).NotTo(ContainSubstring(genericSentence))
		})

		It("names the narrow filter of a facility list", func() {
			// given
			tooComplexTenant()

			// when
			exit := harness.run("facility", "list")

			// then
			expectExplained(exit)
			Expect(harness.errOut()).To(ContainSubstring("--tenant-facility-id <id>"))
		})

		It("names the narrow filter of a listing list", func() {
			// given
			harness.listingTenant(func(w http.ResponseWriter, _ []byte) {
				writeJSON(w, http.StatusBadRequest, queryTooComplex)
			})

			// when
			exit := harness.run("listing", "list", "--facility", "BER-01")

			// then
			expectExplained(exit)
			Expect(harness.errOut()).To(ContainSubstring("--tenant-article-id <id>"))
		})
	})

	Describe("a generated Tier-2 search", func() {
		It("explains it for `picking search-pick-job`", func() {
			// given
			api := tooComplexTenant()

			// when
			exit := harness.run("picking", "search-pick-job", "--file", tempFile(`{"query":{}}`))

			// then
			expectExplained(exit)
			Expect(api.only().Path).To(Equal("/api/pickjobs/search"))
			Expect(harness.errOut()).To(ContainSubstring(genericSentence))
			// Tier 2 has no --size flag: the hint must name the body's "size" too.
			Expect(harness.errOut()).To(ContainSubstring(`the body's "size"`))
		})
	})

	Describe("the Tier-3 escape hatch", func() {
		It("explains it for `fft api searchListing`", func() {
			// given
			tooComplexTenant()

			// when
			exit := harness.run("api", "searchListing", "--file", tempFile(`{"query":{}}`))

			// then
			expectExplained(exit)
			Expect(harness.errOut()).To(ContainSubstring(genericSentence))
			Expect(harness.errOut()).To(ContainSubstring(`the body's "size"`))
		})
	})

	Describe("an --all walk that fails on its second page", func() {
		It("says how far it got, with the hint, and prints no half list", func() {
			// given
			calls := 0
			harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				calls++
				if calls == 1 {
					writeJSON(w, http.StatusOK, envelope("stocks",
						[]string{`{"id":"s1","tenantArticleId":"A-1","value":3}`}, true, "cursor-1", nil))
					return
				}
				writeJSON(w, http.StatusBadRequest, queryTooComplex)
			})

			// when
			exit := harness.run("stock", "list", "--all")

			// then
			expectExplained(exit)
			Expect(calls).To(Equal(2))
			Expect(harness.errOut()).To(ContainSubstring("after 1 page (1 item) of an --all walk"))
			Expect(harness.errOut()).To(ContainSubstring("--facility <id> --tenant-article-id <id>"))
		})

		It("says so for a --file search too, with the generic hint", func() {
			// given
			calls := 0
			harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				calls++
				if calls == 1 {
					writeJSON(w, http.StatusOK, envelope("stocks",
						[]string{`{"id":"s1","tenantArticleId":"A-1","value":3}`}, true, "cursor-1", nil))
					return
				}
				writeJSON(w, http.StatusBadRequest, queryTooComplex)
			})

			// when
			exit := harness.run("stock", "search", "--file", tempFile(`{"query":{}}`), "--all")

			// then
			expectExplained(exit)
			Expect(harness.errOut()).To(ContainSubstring("after 1 page (1 item) of an --all walk"))
			Expect(harness.errOut()).To(ContainSubstring(genericSentence))
		})
	})

	Describe("any other 400", func() {
		// The same status is what an unknown enum value gets; a hint about narrowing
		// the filter would send the user the wrong way.
		const other = `[{"summary":"status must be one of OPEN, CLOSED"}]`

		BeforeEach(func() {
			harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				writeJSON(w, http.StatusBadRequest, other)
			})
		})

		DescribeTable("passes through with the API's message and no hint",
			func(args ...string) {
				// given
				// The body file is made here: a spec's temp dir does not exist yet while
				// the table is being built.
				file := tempFile(`{"query":{}}`)
				for i, arg := range args {
					if arg == "BODY" {
						args[i] = file
					}
				}

				// when
				exit := harness.run(args...)

				// then
				Expect(exit).To(Equal(exitcode.General))
				Expect(harness.errOut()).To(ContainSubstring("status must be one of OPEN, CLOSED"))
				Expect(harness.errOut()).NotTo(ContainSubstring("will not help:"))
				Expect(harness.errOut()).NotTo(ContainSubstring(genericSentence))
			},
			Entry("stock search", "stock", "search", "--file", "BODY"),
			Entry("stock list", "stock", "list"),
			Entry("fft api searchListing", "api", "searchListing", "--file", "BODY"),
			Entry("a generated search", "picking", "search-pick-job", "--file", "BODY"),
		)
	})

	It("does not explain the same message from an operation that is not a search", func() {
		// given
		harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSON(w, http.StatusBadRequest, queryTooComplex)
		})

		// when
		exit := harness.run("api", "getPickJob", "--param", "pickJobId=abc")

		// then
		Expect(exit).To(Equal(exitcode.General))
		Expect(harness.errOut()).To(ContainSubstring("Query too complex"))
		Expect(harness.errOut()).NotTo(ContainSubstring("will not help:"))
		Expect(harness.errOut()).NotTo(ContainSubstring(genericSentence))
	})

	It("lets the order hint replace the generic one rather than add to it", func() {
		// given
		tooComplexTenant()

		// when
		exit := harness.run("order", "search", "--since", "2026-11-24")

		// then
		expectExplained(exit)
		Expect(harness.errOut()).To(ContainSubstring("fft routing decision-logs"))
		Expect(harness.errOut()).NotTo(ContainSubstring(genericSentence))
	})
})
