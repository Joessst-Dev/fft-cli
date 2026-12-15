package emulator

import (
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Store", func() {
	var store *Store

	BeforeEach(func() {
		store = NewStore(map[string]collectionMeta{})
	})

	Describe("Create", func() {
		It("assigns an id and version 1, and echoes the body", func() {
			// when
			got, _ := store.Create("facilities", entityDoc{"name": "Hamburg"})

			// then
			Expect(idOf(got)).NotTo(BeEmpty())
			Expect(got).To(HaveKeyWithValue("name", "Hamburg"))
			version, ok := versionOf(got)
			Expect(ok).To(BeTrue())
			Expect(version).To(Equal(1))
		})

		It("keeps an id the body already carries", func() {
			// when
			got, _ := store.Create("facilities", entityDoc{"id": "f-custom"})

			// then
			Expect(idOf(got)).To(Equal("f-custom"))
		})

		It("keeps a version the body already carries, as a seed fixture does", func() {
			// when
			got, _ := store.Create("facilities", entityDoc{"name": "Hamburg", "version": 7})

			// then
			version, ok := versionOf(got)
			Expect(ok).To(BeTrue())
			Expect(version).To(Equal(7))
		})

		It("gives generated ids that do not collide", func() {
			// when
			first, _ := store.Create("facilities", entityDoc{})
			second, _ := store.Create("facilities", entityDoc{})

			// then
			Expect(idOf(first)).NotTo(Equal(idOf(second)))
		})

		It("shapes a generated id like a platform UUID, so it passes through FacilityRef", func() {
			// when
			created, _ := store.Create("facilities", entityDoc{})

			// then
			Expect(idOf(created)).To(MatchRegexp(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`))
		})

		It("refuses to grow one collection past the cap, but leaves others free", func() {
			// given
			// The emulator authenticates nothing, so an unbounded store is a memory
			// DoS. Fill the collection directly rather than issue 100k requests.
			collection := store.collection("facilities")
			for i := range maxEntitiesPerCollection {
				id := synthID(i + 1)
				collection.byID[id] = entityDoc{defaultIDField: id}
				collection.order = append(collection.order, id)
			}

			// when
			_, storedPastCap := store.Create("facilities", entityDoc{"name": "one too many"})
			_, storedElsewhere := store.Create("orders", entityDoc{"name": "a different collection is fine"})

			// then
			Expect(storedPastCap).To(BeFalse())
			Expect(storedElsewhere).To(BeTrue())
		})
	})

	Describe("FindBy", func() {
		It("resolves an entity by a non-id field, as URN path resolution needs", func() {
			// given
			store.Create("facilities", entityDoc{"tenantFacilityId": "K12345"})

			// when
			id, ok := store.FindBy("facilities", "tenantFacilityId", "K12345")

			// then
			Expect(ok).To(BeTrue())
			got, _ := store.Get("facilities", id)
			Expect(got).To(HaveKeyWithValue("tenantFacilityId", "K12345"))
		})

		It("reports a miss when nothing matches", func() {
			// when
			_, ok := store.FindBy("facilities", "tenantFacilityId", "nope")

			// then
			Expect(ok).To(BeFalse())
		})
	})

	Describe("Get", func() {
		It("returns a stored entity", func() {
			// given
			created, _ := store.Create("facilities", entityDoc{"name": "Hamburg"})

			// when
			got, ok := store.Get("facilities", idOf(created))

			// then
			Expect(ok).To(BeTrue())
			Expect(got).To(HaveKeyWithValue("name", "Hamburg"))
		})

		It("reports a miss for an unknown id", func() {
			// when
			_, ok := store.Get("facilities", "nope")

			// then
			Expect(ok).To(BeFalse())
		})

		It("does not hand back the stored map, so a caller cannot mutate state", func() {
			// given
			created, _ := store.Create("facilities", entityDoc{"name": "Hamburg"})
			got, _ := store.Get("facilities", idOf(created))
			got["name"] = "tampered"

			// when
			again, _ := store.Get("facilities", idOf(created))

			// then
			Expect(again).To(HaveKeyWithValue("name", "Hamburg"))
		})
	})

	Describe("List", func() {
		It("returns entities in insertion order", func() {
			// given
			first, _ := store.Create("facilities", entityDoc{"name": "a"})
			second, _ := store.Create("facilities", entityDoc{"name": "b"})

			// when
			list := store.List("facilities")

			// then
			Expect(list).To(HaveLen(2))
			Expect(idOf(list[0])).To(Equal(idOf(first)))
			Expect(idOf(list[1])).To(Equal(idOf(second)))
		})

		It("returns nothing for an untouched collection", func() {
			// when
			list := store.List("facilities")

			// then
			Expect(list).To(BeEmpty())
		})
	})

	Describe("Update", func() {
		var id string

		BeforeEach(func() {
			created, _ := store.Create("facilities", entityDoc{"name": "Hamburg"})
			id = idOf(created)
		})

		It("replaces the body and bumps the version on a PUT", func() {
			// when
			got, err := store.Update("facilities", id, entityDoc{"version": 1, "name": "Bremen"}, false)

			// then
			Expect(err).NotTo(HaveOccurred())
			version, _ := versionOf(got)
			Expect(version).To(Equal(2))
			Expect(got).To(HaveKeyWithValue("name", "Bremen"))
		})

		It("merges into the existing entity on a PATCH", func() {
			// when
			got, err := store.Update("facilities", id, entityDoc{"version": 1, "city": "HB"}, true)

			// then
			Expect(err).NotTo(HaveOccurred())

			Expect(got).To(HaveKeyWithValue("name", "Hamburg"))
			Expect(got).To(HaveKeyWithValue("city", "HB"))
		})

		It("refuses a stale version with a conflict carrying both numbers", func() {
			// when
			_, err := store.Update("facilities", id, entityDoc{"version": 99, "name": "x"}, false)

			// then
			var conflict *conflictError
			Expect(errors.As(err, &conflict)).To(BeTrue())
			Expect(conflict.requestVersion).To(Equal(99))
			Expect(conflict.version).To(Equal(1))
		})

		It("re-reading the current version and retrying succeeds, as the client does", func() {
			// given
			_, err := store.Update("facilities", id, entityDoc{"version": 99}, false)
			Expect(err).To(HaveOccurred())
			current, _ := store.Get("facilities", id)
			version, _ := versionOf(current)

			// when
			_, err = store.Update("facilities", id, entityDoc{"version": version, "name": "retry"}, false)

			// then
			Expect(err).NotTo(HaveOccurred())
		})

		It("reports a miss for an unknown id", func() {
			// when
			_, err := store.Update("facilities", "nope", entityDoc{}, false)

			// then
			var notFound *notFoundError
			Expect(errors.As(err, &notFound)).To(BeTrue())
		})
	})

	Describe("Delete", func() {
		It("removes an entity and reports it was there", func() {
			// given
			created, _ := store.Create("facilities", entityDoc{})
			id := idOf(created)

			// when
			deleted := store.Delete("facilities", id)

			// then
			Expect(deleted).To(BeTrue())
			_, ok := store.Get("facilities", id)
			Expect(ok).To(BeFalse())
		})

		It("reports a miss when the entity was not there", func() {
			// when
			deleted := store.Delete("facilities", "nope")

			// then
			Expect(deleted).To(BeFalse())
		})

		It("drops the entity from the listed order", func() {
			// given
			first, _ := store.Create("facilities", entityDoc{})
			second, _ := store.Create("facilities", entityDoc{})

			// when
			store.Delete("facilities", idOf(first))

			// then
			list := store.List("facilities")
			Expect(list).To(HaveLen(1))
			Expect(idOf(list[0])).To(Equal(idOf(second)))
		})
	})
})
