package network

import (
	"slices"
	"strings"
)

// ViewIndex is every facility of the snapshot in four parallel lists, so the
// page can say what an id it does not explain is. Row k is one facility.
//
// The lists are columns, not one object per facility: a snapshot holds tens of
// thousands of suppliers, a report is a single file a browser has to load, and
// repeating four key names per facility would be most of its bytes. Types are
// a table for the same reason: a tenant has a handful of them.
type ViewIndex struct {
	// Labels are [Facility.Label], the id the page's search takes, sorted so
	// that the same snapshot gives the same bytes. Two facilities with the
	// same tenant id keep their snapshot order.
	Labels []string `json:"labels"`
	// Names are the facilities' names, empty where a facility has none or
	// where its name is its label: a supplier named by its id would otherwise
	// carry that id twice, in the biggest column of the index.
	Names []string `json:"names"`
	// Types index TypeNames: Types[k] is the type of Labels[k].
	Types     []int    `json:"types"`
	TypeNames []string `json:"typeNames"`
	// Peers index [View.Peers]: the peer group Labels[k] is a store of, or -1
	// for a facility in none, which is every hub and supplier.
	Peers []int `json:"peers"`
}

// viewIndex describes every facility of the snapshot, whether or not the view
// names it. peers is the matrix's rows, whose members it reads.
func (n *Network) viewIndex(peers []PeerGroup) *ViewIndex {
	count := len(n.snap.Facilities)
	order := make([]int, count)
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(left, right int) int {
		return strings.Compare(n.Facility(left).Label(), n.Facility(right).Label())
	})

	index := &ViewIndex{
		Labels: make([]string, count), Names: make([]string, count),
		Types: make([]int, count), TypeNames: []string{}, Peers: make([]int, count),
	}
	typeAt := map[string]int{}
	for position, i := range order {
		facility := n.Facility(i)
		typeIndex, ok := typeAt[facility.Type]
		if !ok {
			typeIndex = len(index.TypeNames)
			typeAt[facility.Type] = typeIndex
			index.TypeNames = append(index.TypeNames, facility.Type)
		}
		index.Labels[position], index.Types[position], index.Peers[position] = facility.Label(), typeIndex, peerGroupOf(peers, i)
		if facility.Name != facility.Label() {
			index.Names[position] = facility.Name
		}
	}
	return index
}

// peerGroupOf is the index of the first peer group the facility at i is a
// store of, or -1 when it is in none.
func peerGroupOf(peers []PeerGroup, i int) int {
	for groupIndex, peerGroup := range peers {
		if peerGroup.members.Has(i) {
			return groupIndex
		}
	}
	return -1
}
