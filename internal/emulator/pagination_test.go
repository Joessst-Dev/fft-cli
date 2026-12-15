package emulator

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("cursor pagination", func() {
	docs := func(count int) []entityDoc {
		out := make([]entityDoc, count)
		for i := range out {
			out[i] = entityDoc{"id": string(rune('a' + i))}
		}
		return out
	}

	It("walks the whole collection, advancing the cursor each page", func() {
		// given
		all := docs(5)

		// when
		// Page 1.
		first, firstErr := paginateCursor(all, "", 2, false)
		// Page 2 starts after page 1's cursor.
		second, secondErr := paginateCursor(all, first.endCursor, 2, false)
		// Page 3 is the last: no next page, empty cursor.
		third, thirdErr := paginateCursor(all, second.endCursor, 2, false)

		// then
		Expect(firstErr).NotTo(HaveOccurred())
		Expect(first.items).To(HaveLen(2))
		Expect(first.hasNext).To(BeTrue())
		Expect(first.endCursor).NotTo(BeEmpty())

		Expect(secondErr).NotTo(HaveOccurred())
		Expect(idOf(second.items[0])).To(Equal("c"))
		Expect(second.endCursor).NotTo(Equal(first.endCursor), "the cursor must advance or SearchAll loops")

		Expect(thirdErr).NotTo(HaveOccurred())
		Expect(third.items).To(HaveLen(1))
		Expect(third.hasNext).To(BeFalse())
		Expect(third.endCursor).To(BeEmpty(), "a non-empty cursor on the last page is an infinite loop")
	})

	It("omits the total unless it was asked for", func() {
		// given
		all := docs(3)

		// when
		without, _ := paginateCursor(all, "", 10, false)
		with, _ := paginateCursor(all, "", 10, true)

		// then
		Expect(without.total).To(BeNil())
		Expect(with.total).NotTo(BeNil())
		Expect(*with.total).To(Equal(3))
	})

	It("returns an empty last page rather than reading past the end", func() {
		// given
		all := docs(2)

		// when
		page, err := paginateCursor(all, encodeCursor(2), 10, false)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(page.items).To(BeEmpty())
		Expect(page.hasNext).To(BeFalse())
	})

	It("rejects a corrupt cursor", func() {
		// when
		_, err := paginateCursor(docs(1), "not-base64!!", 10, false)

		// then
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("startAfterId pagination", func() {
	docs := func(ids ...string) []entityDoc {
		out := make([]entityDoc, len(ids))
		for i, id := range ids {
			out[i] = entityDoc{"id": id}
		}
		return out
	}

	It("returns the first page from the top when no cursor is given", func() {
		// when
		page := paginateAfterID(docs("a", "b", "c"), "", 2)

		// then
		Expect(page).To(HaveLen(2))
		Expect(idOf(page[0])).To(Equal("a"))
	})

	It("returns the page after the given id", func() {
		// when
		page := paginateAfterID(docs("a", "b", "c", "d"), "b", 2)

		// then
		Expect(idOf(page[0])).To(Equal("c"))
		Expect(idOf(page[1])).To(Equal("d"))
	})

	It("returns a short final page", func() {
		// when
		page := paginateAfterID(docs("a", "b", "c"), "b", 10)

		// then
		Expect(page).To(HaveLen(1))
		Expect(idOf(page[0])).To(Equal("c"))
	})
})

var _ = Describe("clampSize", func() {
	It("applies the fallback for an absent size", func() {
		// when
		size := clampSize(0, defaultListSize)

		// then
		Expect(size).To(Equal(defaultListSize))
	})

	It("pulls an out-of-range size back into bounds", func() {
		// when
		tooLarge := clampSize(9999, defaultSearchSize)
		tooSmall := clampSize(-4, defaultSearchSize)

		// then
		Expect(tooLarge).To(Equal(maxSize))
		Expect(tooSmall).To(Equal(minSize))
	})
})
