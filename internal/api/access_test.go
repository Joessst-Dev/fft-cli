package api

import (
	"fmt"
	"net/http"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// knownMutatingPOSTs is the other half of the POST census: the 119 POST operations
// that write. It is a fixture, not production code, and it exists so that the two
// lists together must account for every POST in the spec.
//
// That is the whole point. Regenerating opmeta.gen.go against a newer spec can
// introduce a POST nobody has looked at. Fail-closed classification would treat it
// as a mutation, which is safe but silent — and silence is how a read ends up
// blocked in a read-only project for a release nobody understands. So the census
// below fails the build instead: the new operation is in neither list, and someone
// has to decide which.
var knownMutatingPOSTs = []string{
	"Post StowJob Actions",
	"actionsRoutingStrategy",
	"addCarrier",
	"addDiscountToFacility",
	"addDocument",
	"addDocumentDeprecated",
	"addDocumentToProcess",
	"addFacility",
	"addFacilityGroup",
	"addHandoverjob",
	"addLabel",
	"addLoadUnit",
	"addNestedServiceJobLink",
	"addOrder",
	"addPackJob",
	"addPackingContainerType",
	"addPackingSourceContainer",
	"addParcel",
	"addPickJob",
	"addPickJobLoadUnits",
	"addPickRun",
	"addReceiptToInboundProcess",
	"addRemoteConfigurationScope",
	"addServiceJobLink",
	"addShipment",
	"addSubscription",
	"addTag",
	"addTargetContainers",
	"addTargetcontainer",
	"applyOperativeProcessAction",
	"assignFacility",
	"bulkOrdersAction",
	"bulkProcessesAction",
	"calculateBestCarrier",
	"createAttachment",
	"createCarrierCountryServiceMapping",
	"createCarrierToFacility",
	"createCategory",
	"createConnectionToFacility",
	"createCustomService",
	"createCustomServiceAdditionalInformation",
	"createDeliveryNote",
	"createEventScopeConfig",
	"createExpiry",
	"createFacilityCustomServiceConnection",
	"createHandoverContainer",
	"createHandoverjobSignature",
	"createInboundProcess",
	"createItemReturn",
	"createItemReturnJob",
	"createItemReturnParcel",
	"createLoadUnitTypes",
	"createLookupRecord",
	"createMeasurementUnit",
	"createOidcProvider",
	"createOperationsValidation",
	"createOperativeContainerType",
	"createPackagingUnitDetail",
	"createParcelInformation",
	"createPickupService",
	"createProduct",
	"createProductRelation",
	"createPurchaseOrder",
	"createReceipt",
	"createRemoteConfiguration",
	"createReturnNote",
	"createRole",
	"createServiceContainer",
	"createServiceJob",
	"createShippingInformation",
	"createSimulationOrder",
	"createStack",
	"createStock",
	"createStowJob",
	"createTrackingInformation",
	"createUser",
	"directCreateParcel",
	"executeGraphQLCommand",
	"executeMeAction",
	"executeNotificationCenterConfigAction",
	"executeNotificationCenterFacilityConfigAction",
	"facilityAction",
	"facilityGroupAction",
	"handoverJobAction",
	"itemReturnActions",
	"loadUnitActions",
	"operationsValidationAction",
	"orderAction",
	"orderLineItemAction",
	"packJobAction",
	"parcelAction",
	"performLabelAction",
	"performReservationActions",
	"performStocksActions",
	"pickJobAction",
	"pickRunAction",
	"postCancelationReason",
	"postDeliveryPromise",
	"postExternalAction",
	"postExternalActionLog",
	"postExternalStockChangeReason",
	"postFacilityStorageLocations",
	"postFacilityZone",
	"postOrderSourceConfiguration",
	"postRerouteDescription",
	"postRoutingStrategy",
	"postRoutingStrategyNodeConfigCategory",
	"postStockAvailabilityThresholdConfig",
	"processAction",
	"productAction",
	"reRoute",
	"rerouteProcess",
	"restowItemAction",
	"shipmentActions",
	"trackingInformationActions",
	"triggerRetryNotRoutable",
	"updateItemReturnJob",
	"updateServiceData",
	"updateServiceJob",
}

var _ = Describe("Mutates", func() {
	Describe("the method law", func() {
		It("never calls a GET, HEAD or OPTIONS a mutation", func() {
			// given
			operations := Operations()

			// when
			var writes []string
			for _, operation := range operations {
				if slices.Contains([]string{http.MethodGet, http.MethodHead, http.MethodOptions}, operation.Method) && operation.Mutates() {
					writes = append(writes, operation.ID+" "+operation.Method+" "+operation.Path)
				}
			}

			// then
			Expect(writes).To(BeEmpty(), "these read, but were classified as writes")
		})

		It("always calls a PUT, PATCH or DELETE a mutation", func() {
			// given
			operations := Operations()

			// when
			var reads []string
			for _, operation := range operations {
				if slices.Contains([]string{http.MethodPut, http.MethodPatch, http.MethodDelete}, operation.Method) && !operation.Mutates() {
					reads = append(reads, operation.ID+" "+operation.Method+" "+operation.Path)
				}
			}

			// then
			Expect(reads).To(BeEmpty(), "these write, but were classified as reads")
		})
	})

	// The census. POST is the only method the CLI cannot classify from the method
	// alone, so every POST in the spec must appear in exactly one of the two lists —
	// the production allowlist, or the fixture above. Neither is a new operation
	// nobody has classified; both is a contradiction.
	Describe("the POST census", func() {
		mutating := func() map[string]bool {
			byID := make(map[string]bool, len(knownMutatingPOSTs))
			for _, id := range knownMutatingPOSTs {
				byID[id] = true
			}
			return byID
		}

		It("classifies every POST in the spec exactly once", func() {
			// given
			known := mutating()
			operations := Operations()

			// when
			var both, unclassified, disagreeing []string
			for _, operation := range operations {
				if operation.Method != http.MethodPost {
					continue
				}
				read, write := readPOSTs[operation.ID], known[operation.ID]
				if read && write {
					both = append(both, operation.ID)
				}
				if !read && !write {
					unclassified = append(unclassified, operation.ID+" ("+operation.Path+")")
				}
				if operation.Mutates() != write {
					disagreeing = append(disagreeing, fmt.Sprintf("%s (lists: %v, Mutates(): %v)", operation.ID, write, operation.Mutates()))
				}
			}

			// then
			Expect(both).To(BeEmpty(), "in both readPOSTs and knownMutatingPOSTs; an operation cannot be both")
			Expect(unclassified).To(BeEmpty(),
				"the spec has POSTs this build has never classified. Add each to readPOSTs "+
					"if it reads, or to knownMutatingPOSTs if it writes — and do not guess from the name")
			Expect(disagreeing).To(BeEmpty(), "classified one way by the lists and the other by Mutates()")
		})

		// An upstream rename that orphans an entry must be loud. Fail-closed would
		// otherwise silently downgrade a renamed read to a write, and the only symptom
		// would be a search that stopped working on a read-only project.
		It("has no entry that the spec no longer has as a POST", func() {
			// when / then
			for id := range readPOSTs {
				operation, ok := LookupOperation(id)
				Expect(ok).To(BeTrue(), "readPOSTs names %q, which the spec does not have", id)
				Expect(operation.Method).To(Equal(http.MethodPost),
					"readPOSTs names %q, which the spec now serves as %s", id, operation.Method)
			}

			for _, id := range knownMutatingPOSTs {
				operation, ok := LookupOperation(id)
				Expect(ok).To(BeTrue(), "knownMutatingPOSTs names %q, which the spec does not have", id)
				Expect(operation.Method).To(Equal(http.MethodPost),
					"knownMutatingPOSTs names %q, which the spec now serves as %s", id, operation.Method)
			}
		})

		// The spec's own opinion, used as a check on ours. It is one-directional and
		// only useful in one direction: a *_READ scope proves nothing (addDocument
		// declares PROCESS_READ and plainly writes), but a *_WRITE scope on something
		// this file calls a read is the spec contradicting us, and that has to be
		// answered rather than passed over.
		//
		// This is not hypothetical. calculateBestCarrier — "Calculate best carriers",
		// no persistable field anywhere in its request — was allowlisted as a read on
		// the strength of exactly that reading, and the spec guards it with
		// CARRIER_WRITE. It is a mutation here now because of this check.
		It("allowlists no POST that the spec guards with a write permission", func() {
			// when / then
			for id := range readPOSTs {
				operation, ok := LookupOperation(id)
				Expect(ok).To(BeTrue())

				for _, permission := range operation.Permissions {
					Expect(permission).To(HaveSuffix("_READ"),
						"%q is in readPOSTs, but the spec guards it with %q. Either it writes — move it to "+
							"knownMutatingPOSTs — or say here why the spec is wrong", id, permission)
				}
			}
		})

		It("accounts for all 167 of the spec's POSTs", func() {
			// when
			var posts int
			for _, operation := range Operations() {
				if operation.Method == http.MethodPost {
					posts++
				}
			}

			// then
			Expect(posts).To(Equal(len(readPOSTs) + len(knownMutatingPOSTs)))
			// Pin the literal in the spec's own name too: the check above is purely
			// relational and would stay green even if this description's number drifted.
			Expect(posts).To(Equal(167))
		})
	})

	// The operations whose name lies about what they do. Each of these was checked
	// against the API documentation; the census above would pass just as happily with
	// any of them on the wrong side, so they are pinned individually.
	DescribeTable("the operations that read like the opposite of what they are",
		func(id string, mutates bool) {
			// given
			operation, ok := LookupOperation(id)
			Expect(ok).To(BeTrue())

			// when
			classified := operation.Mutates()

			// then
			Expect(classified).To(Equal(mutates))
		},
		Entry("postDeliveryPromise reserves stock and creates a PROMISED order", "postDeliveryPromise", true),
		Entry("createSimulationOrder persists the simulation", "createSimulationOrder", true),
		Entry("createLookupRecord is an upsert that answers 200", "createLookupRecord", true),
		Entry("executeGraphQLCommand can carry a mutation", "executeGraphQLCommand", true),
		Entry("calculateBestCarrier reads like a calculator and is guarded CARRIER_WRITE", "calculateBestCarrier", true),
		Entry("createHandoverjobSignature can append a SIGNATURE_* document to the job", "createHandoverjobSignature", true),

		Entry("searchFacility is a POST that reads", "searchFacility", false),
		Entry("postCheckoutOptions only computes options", "postCheckoutOptions", false),
		Entry("evaluateRoutingStrategy is a dry run", "evaluateRoutingStrategy", false),
		Entry("createSourcingOptionsRequest reserves no stock", "createSourcingOptionsRequest", false),
		Entry("downloadMergedDocuments hands back a PDF", "downloadMergedDocuments", false),
		Entry("createSignaturePdf renders a self-contained PDF", "createSignaturePdf", false),
	)

	// Three operationIds in the spec contain spaces. They are map keys and annotation
	// values, never Go identifiers, and this pins that the whole chain tolerates them.
	DescribeTable("the operationIds that are not identifiers",
		func(id string) {
			// given
			operation, ok := LookupOperation(id)
			Expect(ok).To(BeTrue(), "the spec no longer has %q", id)

			// when
			classified := operation.Mutates()

			// then
			Expect(classified).To(BeTrue())
		},
		Entry("Post StowJob Actions", "Post StowJob Actions"),
		Entry("Patch InboundProcess", "Patch InboundProcess"),
		Entry("Patch StowJob", "Patch StowJob"),
	)

	Describe("failing closed", func() {
		It("calls a method it has never seen a mutation", func() {
			// when
			classified := Operation{ID: "trace", Method: "TRACE"}.Mutates()

			// then
			Expect(classified).To(BeTrue())
		})

		It("calls a POST it has never seen a mutation", func() {
			// when
			classified := Operation{ID: "somethingNobodyHasClassified", Method: http.MethodPost}.Mutates()

			// then
			Expect(classified).To(BeTrue())
		})
	})
})
