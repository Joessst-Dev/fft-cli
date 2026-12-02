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
	at := func(x *network.ViewIndex, label string) int {
		GinkgoHelper()
		k := slices.Index(x.Labels, label)
		Expect(k).To(BeNumerically(">=", 0), label+" is not in the index")
		return k
	}

	It("lists every facility of the snapshot, including those no finding or cell names", func() {
		w := europe()
		v := w.view()

		Expect(v.Index).NotTo(BeNil())
		Expect(v.Index.Labels).To(HaveLen(len(w.s.Facilities)))
		Expect(v.Index.Labels).To(ContainElements("HUB-01", "SUP-01", "BER-01", "VIE-10"))
		undescribed := 0
		for _, label := range v.Index.Labels {
			if _, ok := v.Facilities[label]; !ok {
				undescribed++
			}
		}
		Expect(undescribed).To(BeNumerically(">", 0), "the view itself does not describe them all")
	})

	It("gives each facility's name, type and peer group", func() {
		w := europe()
		w.s.Facilities[0].Name = "Hub One"
		v := w.view()
		x := v.Index

		k := at(x, "HUB-01")
		Expect(x.Names[k]).To(Equal("Hub One"))
		Expect(x.TypeNames[x.Types[k]]).To(Equal(network.TypeManaged))
		Expect(x.Peers[k]).To(Equal(-1), "a hub is a store of no peer group")

		k = at(x, "SUP-01")
		Expect(x.TypeNames[x.Types[k]]).To(Equal(network.TypeSupplier))

		k = at(x, "VIE-03")
		Expect(v.Peers[x.Peers[k]].Key).To(Equal("AT"))
		k = at(x, "BER-03")
		Expect(v.Peers[x.Peers[k]].Key).To(Equal("DE"))
	})

	It("leaves a name out where it is the facility's label, which the label already says", func() {
		w := newWorld().hub("HUB-01").hub("HUB-02")
		w.s.Facilities[0].Name = "HUB-01"
		w.s.Facilities[1].Name = "Second hub"
		x := w.view().Index

		Expect(x.Names[at(x, "HUB-01")]).To(BeEmpty())
		Expect(x.Names[at(x, "HUB-02")]).To(Equal("Second hub"))
	})

	It("keeps its columns the same length, with every type index in the table", func() {
		x := europe().view().Index

		Expect(x.Names).To(HaveLen(len(x.Labels)))
		Expect(x.Types).To(HaveLen(len(x.Labels)))
		Expect(x.Peers).To(HaveLen(len(x.Labels)))
		for _, t := range x.Types {
			Expect(t).To(BeNumerically("<", len(x.TypeNames)))
		}
		Expect(x.TypeNames).To(ConsistOf(network.TypeManaged, network.TypeSupplier))
	})

	It("is sorted by label, however the snapshot orders its facilities", func() {
		w := europe()
		slices.Reverse(w.s.Facilities)

		Expect(slices.IsSorted(w.view().Index.Labels)).To(BeTrue())
	})

	It("is the same, byte for byte, for the same snapshot in any order", func() {
		a, b := europe(), europe()
		slices.Reverse(b.s.Facilities)

		ja, err := json.Marshal(a.view().Index)
		Expect(err).NotTo(HaveOccurred())
		jb, err := json.Marshal(b.view().Index)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(jb)).To(Equal(string(ja)))
	})

	It("labels a facility with no tenant id by its platform id, as the page's search does", func() {
		w := newWorld().hub("HUB-01")
		w.s.Facilities = append(w.s.Facilities, network.Facility{ID: "7c1f", Type: network.TypeManaged, Status: network.StatusOnline})

		Expect(w.view().Index.Labels).To(ContainElement("7c1f"))
	})

	It("is part of -o json's view as 'index'", func() {
		b, err := json.Marshal(europe().view())
		Expect(err).NotTo(HaveOccurred())

		var raw map[string]json.RawMessage
		Expect(json.Unmarshal(b, &raw)).To(Succeed())
		Expect(raw).To(HaveKey("index"))
	})
})
