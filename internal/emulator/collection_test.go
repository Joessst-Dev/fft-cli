package emulator

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/api"
)

var _ = Describe("collection inference", func() {
	Describe("arrayKey", func() {
		It("finds the array property in a list envelope", func() {
			// when
			key := arrayKey(`{"facilities":[{"id":"a"}],"total":1}`, "facilities")

			// then
			Expect(key).To(Equal("facilities"))
		})

		It("skips pageInfo and finds the entities in a search envelope", func() {
			// when
			key := arrayKey(`{"pageInfo":{"hasNextPage":false},"facilities":[]}`, "facilities")

			// then
			Expect(key).To(Equal("facilities"))
		})

		It("returns nothing when the response carries no array", func() {
			// when
			fromObject := arrayKey(`{"id":"a","version":1}`, "facilities")
			fromNothing := arrayKey("", "facilities")

			// then
			Expect(fromObject).To(BeEmpty())
			Expect(fromNothing).To(BeEmpty())
		})

		It("prefers the array matching the collection name over sorted order", func() {
			// given
			// "reasons" < "rerouteDescriptions" alphabetically, but the collection is
			// "reroutedescriptions" — the real getRerouteDescriptions shape.
			body := `{"reasons":[{"id":"r"}],"rerouteDescriptions":[{"id":"d"}]}`

			// when
			key := arrayKey(body, "reroutedescriptions")

			// then
			Expect(key).To(Equal("rerouteDescriptions"))
		})

		It("falls back to sorted order when no array matches the collection name", func() {
			// given
			body := `{"reasons":[{"id":"r"}],"rerouteDescriptions":[{"id":"d"}]}`

			// when
			key := arrayKey(body, "somethingElse")

			// then
			Expect(key).To(Equal("reasons"))
		})
	})

	// The load-bearing case: the items-key is not the path segment. Inference reads it
	// out of the synthesized response, so a collection whose envelope names its array
	// differently than its path resolves correctly.
	Describe("inferCollections over the real spec", func() {
		var metas map[string]collectionMeta

		BeforeEach(func() {
			metas = inferCollections(api.Operations())
		})

		DescribeTable("resolves a collection's items-key from the spec",
			func(collection, wantKey string) {
				// when
				meta, ok := metas[collection]

				// then
				Expect(ok).To(BeTrue(), "no metadata inferred for %q", collection)
				Expect(meta.itemsKey).To(Equal(wantKey))
			},
			Entry("facilities", "facilities", "facilities"),
			Entry("listings", "listings", "listings"),
			Entry("stocks", "stocks", "stocks"),
			Entry("orders", "orders", "orders"),
			Entry("reroutedescriptions", "reroutedescriptions", "rerouteDescriptions"),
		)
	})
})
