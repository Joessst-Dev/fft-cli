package network_test

import (
	"encoding/json"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

var _ = Describe("a view's index of the snapshot's facilities", func() {
	// at is the row of the facility with this label.
	at := func(index *network.ViewIndex, label string) int {
		GinkgoHelper()
		row := slices.Index(index.Labels, label)
		Expect(row).To(BeNumerically(">=", 0), label+" is not in the index")
		return row
	}

	It("lists every facility of the snapshot, including those no finding or cell names", func() {
		fixture := europe()
		view := fixture.view()

		Expect(view.Index).NotTo(BeNil())
		Expect(view.Index.Labels).To(HaveLen(len(fixture.s.Facilities)))
		Expect(view.Index.Labels).To(ContainElements("HUB-01", "SUP-01", "BER-01", "VIE-10"))
		undescribed := 0
		for _, label := range view.Index.Labels {
			if _, ok := view.Facilities[label]; !ok {
				undescribed++
			}
		}
		Expect(undescribed).To(BeNumerically(">", 0), "the view itself does not describe them all")
	})

	It("gives each facility's name, type and peer group", func() {
		fixture := europe()
		fixture.s.Facilities[0].Name = "Hub One"
		view := fixture.view()
		index := view.Index

		row := at(index, "HUB-01")
		Expect(index.Names[row]).To(Equal("Hub One"))
		Expect(index.TypeNames[index.Types[row]]).To(Equal(network.TypeManaged))
		Expect(index.Peers[row]).To(Equal(-1), "a hub is a store of no peer group")

		row = at(index, "SUP-01")
		Expect(index.TypeNames[index.Types[row]]).To(Equal(network.TypeSupplier))

		row = at(index, "VIE-03")
		Expect(view.Peers[index.Peers[row]].Key).To(Equal("AT"))
		row = at(index, "BER-03")
		Expect(view.Peers[index.Peers[row]].Key).To(Equal("DE"))
	})

	It("leaves a name out where it is the facility's label, which the label already says", func() {
		fixture := newWorld().hub("HUB-01").hub("HUB-02")
		fixture.s.Facilities[0].Name = "HUB-01"
		fixture.s.Facilities[1].Name = "Second hub"
		index := fixture.view().Index

		Expect(index.Names[at(index, "HUB-01")]).To(BeEmpty())
		Expect(index.Names[at(index, "HUB-02")]).To(Equal("Second hub"))
	})

	It("keeps its columns the same length, with every type index in the table", func() {
		index := europe().view().Index

		Expect(index.Names).To(HaveLen(len(index.Labels)))
		Expect(index.Types).To(HaveLen(len(index.Labels)))
		Expect(index.Peers).To(HaveLen(len(index.Labels)))
		for _, typeIndex := range index.Types {
			Expect(typeIndex).To(BeNumerically("<", len(index.TypeNames)))
		}
		Expect(index.TypeNames).To(ConsistOf(network.TypeManaged, network.TypeSupplier))
	})

	It("is sorted by label, however the snapshot orders its facilities", func() {
		fixture := europe()
		slices.Reverse(fixture.s.Facilities)

		Expect(slices.IsSorted(fixture.view().Index.Labels)).To(BeTrue())
	})

	It("is the same, byte for byte, for the same snapshot in any order", func() {
		first, second := europe(), europe()
		slices.Reverse(second.s.Facilities)

		firstJSON, err := json.Marshal(first.view().Index)
		Expect(err).NotTo(HaveOccurred())
		secondJSON, err := json.Marshal(second.view().Index)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(secondJSON)).To(Equal(string(firstJSON)))
	})

	It("labels a facility with no tenant id by its platform id, as the page's search does", func() {
		fixture := newWorld().hub("HUB-01")
		fixture.s.Facilities = append(fixture.s.Facilities, network.Facility{ID: "7c1f", Type: network.TypeManaged, Status: network.StatusOnline})

		Expect(fixture.view().Index.Labels).To(ContainElement("7c1f"))
	})

	It("is part of -o json's view as 'index'", func() {
		encoded, err := json.Marshal(europe().view())
		Expect(err).NotTo(HaveOccurred())

		var raw map[string]json.RawMessage
		Expect(json.Unmarshal(encoded, &raw)).To(Succeed())
		Expect(raw).To(HaveKey("index"))
	})
})
