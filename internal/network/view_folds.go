package network

import (
	"maps"
	"slices"
)

// peerStores is every store some peer group holds: the stores a matrix's cells
// are about.
func (n *Network) peerStores(peers []PeerGroup) Bitset {
	all := n.empty()
	for _, pg := range peers {
		all.Or(pg.members)
	}
	return all
}

// foldByReach groups the kinds of order whose reach agrees on every store of
// some peer group, in order of each group's first. Such columns miss the same
// stores in every group, which a cell's Missing cannot tell: it names only the
// first MaxMissing, or MaxSourceMissing, of them.
func foldByReach(reach []Bitset, stores Bitset) [][]int {
	var folds [][]int
	var seen []Bitset
	for p, got := range reach {
		// From the stores, so a nil reach compares as the empty set it is.
		r := stores.Clone()
		r.And(got)
		k := slices.IndexFunc(seen, func(s Bitset) bool { return slices.Equal(s, r) })
		if k < 0 {
			folds = append(folds, []int{p})
			seen = append(seen, r)
			continue
		}
		folds[k] = append(folds[k], p)
	}
	return folds
}

// foldColumns splits every matrix's folds so that a fold holds only columns
// whose cells agree in every peer group. foldByReach settled the missing stores;
// what a cell shows besides them (Conditional, Flagged and the rules behind it) may differ, and may be
// filled in after the reach was walked, so this runs on the finished cells.
//
// It is the equality 'fft network coverage' folds its rows by (sameCoverage in
// cmd/fft/network_coverage.go): the same stores reached and missed, the same
// counts beside them, and the same transit. What a transit limit drops is
// folded per limit, by foldWithin.
func foldColumns(v *View) {
	for mi := range v.Coverage {
		m := &v.Coverage[mi]
		var out [][]int
		for _, fold := range m.Folds {
			var split [][]int
			for _, p := range fold {
				k := slices.IndexFunc(split, func(s []int) bool { return sameColumn(m.Cells, s[0], p) })
				if k < 0 {
					split = append(split, []int{p})
					continue
				}
				split[k] = append(split[k], p)
			}
			out = append(out, split...)
		}
		// Each fold in order of its first column, so the page's columns keep
		// the profiles' order.
		slices.SortFunc(out, func(a, b []int) int { return a[0] - b[0] })
		m.Folds = out
	}
}

func sameColumn(cells [][]Cell, a, b int) bool {
	for _, row := range cells {
		x, y := row[a], row[b]
		// FlaggedBy too: the same count can come from different rules, and a
		// folded column shows one cell's split for all of them.
		if x.Have != y.Have || x.Conditional != y.Conditional || x.Flagged != y.Flagged ||
			!maps.Equal(x.FlaggedBy, y.FlaggedBy) || x.More != y.More || !slices.Equal(x.Missing, y.Missing) ||
			x.Untimed != y.Untimed || (x.Transit == nil) != (y.Transit == nil) || (x.Transit != nil && *x.Transit != *y.Transit) {
			return false
		}
	}
	return true
}
