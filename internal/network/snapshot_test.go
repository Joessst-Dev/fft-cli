package network_test

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

var _ = Describe("a snapshot on disk", func() {
	var path string

	BeforeEach(func() { path = filepath.Join(GinkgoT().TempDir(), "s.json.gz") })

	gzipped := func(content string) {
		file, err := os.Create(path)
		Expect(err).NotTo(HaveOccurred())
		gzipWriter := gzip.NewWriter(file)
		_, err = gzipWriter.Write([]byte(content))
		Expect(err).NotTo(HaveOccurred())
		Expect(gzipWriter.Close()).To(Succeed())
		Expect(file.Close()).To(Succeed())
	}

	It("reads back what was saved", func() {
		// given
		captured := snapshot(spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextTag, "express")}})

		Expect(network.Save(path, captured)).To(Succeed())

		// when
		loaded, err := network.Load(path)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded).To(Equal(captured))
	})

	It("reads back the connection details it saved", func() {
		// given
		captured := snapshot(spec{target: wildcard(network.TypeManaged)})
		cutoffs, nonDelivery := 0, 1
		captured.Schedules = []json.RawMessage{
			json.RawMessage(`{"overwrites":[],"weekdays":[{"cutoffConfigurations":[{"time":"12:00"}],"day":"MONDAY"}]}`),
			json.RawMessage(`[{"country":"DE","recurringNonDeliveryWeekdays":["SUNDAY"]}]`),
		}
		captured.Edges[0].Cutoffs, captured.Edges[0].NonDelivery = &cutoffs, &nonDelivery
		captured.Edges[0].Costs = []network.Cost{{Amount: 4.5, Currency: "EUR"}, {Amount: 1.25, Currency: "EUR", Unit: "KILOGRAM"}}

		Expect(network.Save(path, captured)).To(Succeed())

		// when
		loaded, err := network.Load(path)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded).To(Equal(captured))
		Expect(loaded.HasConnectionDetails()).To(BeTrue())
	})

	It("still loads a snapshot of format 1, with the connection details absent and said to be", func() {
		// given
		// What fft wrote before it read cut-offs, costs and non-delivery days.
		gzipped(`{"schemaVersion":1,"facilities":[{"id":"a","type":"MANAGED_FACILITY","status":"ONLINE"}],` +
			`"edges":[{"id":"c1","source":"a","target":{"type":"CUSTOMER"},"transit":{"minTransitDays":1,"maxTransitDays":2}}],` +
			`"valueSets":[],"groups":[],"tags":[],"strategies":[],"decisionLogs":[],"orderProfiles":[]}`)

		// when
		loaded, err := network.Load(path)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.SchemaVersion).To(Equal(1))
		Expect(loaded.HasConnectionDetails()).To(BeFalse())
		Expect(loaded.Schedules).To(BeEmpty())
		Expect(loaded.Edges[0].Costs).To(BeEmpty())
		Expect(loaded.Edges[0].Cutoffs).To(BeNil())
		Expect(loaded.Edges[0].Transit).NotTo(BeNil(), "what it did have is intact")
	})

	DescribeTable("is refused with exit 3 and a way forward",
		func(prepare func(), message, hint string) {
			// given
			prepare()

			// when
			_, err := network.Load(path)

			// then
			Expect(err).To(MatchError(ContainSubstring(message)))
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Config))
			var snapErr *network.SnapshotError
			Expect(errors.As(err, &snapErr)).To(BeTrue())
			Expect(snapErr.Hint()).To(ContainSubstring(hint))
		},
		Entry("when there is none", func() {}, "there is no snapshot there", "fft network snapshot"),
		Entry("when it is not gzip", func() {
			Expect(os.WriteFile(path, []byte("{}"), 0o600)).To(Succeed())
		}, "read the snapshot", "not a snapshot fft wrote"),
		Entry("when it was cut short", func() { gzipped(`{"schemaVersion":1,"facilities":[`) },
			"unexpected EOF", "cut short"),
		Entry("when it has no schema version", func() { gzipped(`{}`) }, "no schema version", "not a snapshot fft wrote"),
		Entry("when a newer fft wrote it", func() { gzipped(`{"schemaVersion":99}`) },
			"format 99", "Upgrade fft"),
		Entry("when a context entry points past the value sets", func() {
			gzipped(`{"schemaVersion":1,"edges":[{"id":"c1","context":[{"type":"TAG_REFERENCE","values":4}]}]}`)
		}, "no value set", "not a snapshot fft wrote"),
		Entry("when a connection points past its schedules", func() {
			gzipped(`{"schemaVersion":2,"edges":[{"id":"c1","source":"a","target":{"type":"CUSTOMER"},"cutoffs":0}],"schedules":[]}`)
		}, "a schedule the snapshot does not have", "not a snapshot fft wrote"),
		Entry("when its scope is one this fft does not know", func() {
			gzipped(`{"schemaVersion":3,"scope":"suppliers"}`)
		}, `unknown scope "suppliers"`, "not a snapshot fft wrote"),
	)

	It("reads back the scope it saved", func() {
		// given
		captured := snapshot(spec{target: wildcard(network.TypeManaged)})
		captured.Scope = network.ScopeManaged

		Expect(network.Save(path, captured)).To(Succeed())

		// when
		loaded, err := network.Load(path)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.Scope).To(Equal(network.ScopeManaged))
		Expect(loaded.Scoped()).To(BeTrue())
	})

	It("reads a snapshot of format 2 as complete: it predates scopes", func() {
		// given
		gzipped(`{"schemaVersion":2,"facilities":[{"id":"s","type":"SUPPLIER","status":"ONLINE"}],"edges":[]}`)

		// when
		loaded, err := network.Load(path)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.ScopeName()).To(Equal(network.ScopeAll))
		Expect(loaded.ConnectionsRead(loaded.Facilities[0])).To(BeTrue())
	})

	Describe("its header", func() {
		It("is what was saved", func() {
			// given
			captured := snapshot(spec{target: wildcard(network.TypeManaged)})
			captured.Scope = network.ScopeManaged
			captured.FFTVersion = "v1.2.3"
			captured.Source = network.Source{Project: "spec", BaseURL: "https://tenant.example"}
			Expect(network.Save(path, captured)).To(Succeed())

			// when
			header, err := network.ReadHeader(path)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(header.SchemaVersion).To(Equal(network.SchemaVersion))
			Expect(header.FFTVersion).To(Equal("v1.2.3"))
			Expect(header.Source.Project).To(Equal("spec"))
			Expect(header.ScopeName()).To(Equal(network.ScopeManaged))
		})

		It("is read without decoding the network after it", func() {
			// given
			// Cut off inside the facilities: Load would fail, and the header is
			// all before the cut.
			gzipped(`{"schemaVersion":3,"fftVersion":"v1.2.3","createdAt":"2026-11-30T09:12:00Z",` +
				`"source":{"project":"spec","baseUrl":"https://tenant.example"},"scope":"managed",` +
				`"stats":{"duration":0,"resumed":0,"pauses":0},"facilities":[{"id":"a","ty`)

			// when
			// The header is read before Load has touched the file, so nothing Load
			// leaves behind can answer for it.
			header, err := network.ReadHeader(path)
			_, loadErr := network.Load(path)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(header.Scope).To(Equal(network.ScopeManaged))
			Expect(header.CreatedAt.Year()).To(Equal(2026))
			Expect(loadErr).To(HaveOccurred(), "the spec's premise: the file is not whole")
		})

		It("is refused when a newer fft wrote the snapshot", func() {
			// given
			gzipped(`{"schemaVersion":99}`)

			// when
			_, err := network.ReadHeader(path)

			// then
			Expect(err).To(MatchError(ContainSubstring("format 99")))
		})

		It("says the scope is all when the snapshot has none", func() {
			// given
			gzipped(`{"schemaVersion":2,"facilities":[]}`)

			// when
			header, err := network.ReadHeader(path)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(header.ScopeName()).To(Equal(network.ScopeAll))
		})
	})
})

var _ = DescribeTable("a --scope value",
	func(input, stored string, ok bool) {
		// when
		got, err := network.ParseScope(input)

		// then
		if !ok {
			Expect(err).To(MatchError(ContainSubstring("--scope must be one of all, managed")))
			return
		}
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(stored))
	},
	Entry("all is stored as no scope", "all", "", true),
	Entry("empty is all", "", "", true),
	Entry("managed is stored as managed", "managed", network.ScopeManaged, true),
	Entry("anything else is refused", "suppliers", "", false),
)
