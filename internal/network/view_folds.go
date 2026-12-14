package network

import (
	"maps"
	"slices"
)

// peerStores is every store some peer group holds: the stores a matrix's cells
// are about.
func (n *Network) peerStores(peers []PeerGroup) Bitset {
	all := n.empty()
	for _, peerGroup := range peers {
		all.Or(peerGroup.members)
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
	for profileIndex, got := range reach {
		// From the stores, so a nil reach compares as the empty set it is.
		reachedStores := stores.Clone()
		reachedStores.And(got)
		found := slices.IndexFunc(seen, func(seenSet Bitset) bool { return slices.Equal(seenSet, reachedStores) })
		if found < 0 {
			folds = append(folds, []int{profileIndex})
			seen = append(seen, reachedStores)
			continue
		}
		folds[found] = append(folds[found], profileIndex)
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
func foldColumns(view *View) {
	for matrixIndex := range view.Coverage {
		matrix := &view.Coverage[matrixIndex]
		var out [][]int
		for _, fold := range matrix.Folds {
			out = append(out, splitByColumn(matrix.Cells, fold)...)
		}
		// Each fold in order of its first column, so the page's columns keep
		// the profiles' order.
		slices.SortFunc(out, func(left, right []int) int { return left[0] - right[0] })
		matrix.Folds = out
	}
}

// splitByColumn splits fold into the groups of its columns whose cells agree,
// in order of each group's first.
func splitByColumn(cells [][]Cell, fold []int) [][]int {
	var split [][]int
	for _, profileIndex := range fold {
		found := slices.IndexFunc(split, func(group []int) bool { return sameColumn(cells, group[0], profileIndex) })
		if found < 0 {
			split = append(split, []int{profileIndex})
			continue
		}
		split[found] = append(split[found], profileIndex)
	}
	return split
}

func sameColumn(cells [][]Cell, left, right int) bool {
	for _, row := range cells {
		leftCell, rightCell := row[left], row[right]
		// FlaggedBy too: the same count can come from different rules, and a
		// folded column shows one cell's split for all of them.
		if leftCell.Have != rightCell.Have || leftCell.Conditional != rightCell.Conditional || leftCell.Flagged != rightCell.Flagged ||
			!maps.Equal(leftCell.FlaggedBy, rightCell.FlaggedBy) || leftCell.More != rightCell.More || !slices.Equal(leftCell.Missing, rightCell.Missing) ||
			leftCell.Untimed != rightCell.Untimed || (leftCell.Transit == nil) != (rightCell.Transit == nil) || (leftCell.Transit != nil && *leftCell.Transit != *rightCell.Transit) {
			return false
		}
	}
	return true
}
