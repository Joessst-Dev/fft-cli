package network

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// MaxMissedLines is how many lines a matrix too large to name source by source
// gets for one missed store. A matrix of every supplier would otherwise put a
// line per pattern of connections in every row of the cell detail; the few
// largest are the answer, and MissedLines.More counts the rest.
const MaxMissedLines = 5

// MaxMissedNames is how many sources such a line names. "4,210 suppliers" is
// read as a count; naming a few of them is what tells a reader which.
const MaxMissedNames = 3

// MissedBy is why one matrix's sources do not reach a facility.
//
// A matrix of at most MaxBundleSources sources (a hub, the hubs of a small
// network, a small role or expectation set) names them in Sources, a line
// each, whose reasons are in [Neighbourhood.BySource]. A larger one (the
// suppliers, any source, a big role) has its sources bundled by what their
// connections do for the facility instead, in Bundled.
type MissedBy struct {
	// Sources are the matrix's sources but the facility, sorted. Non-nil (and
	// so on the wire, as [] when empty) says the matrix is named source by
	// source; see MarshalJSON.
	Sources []string `json:"sources,omitempty"`
	// Itself says the facility is one of the matrix's sources, and so not
	// reached by it: a facility is never its own source.
	Itself bool `json:"itself,omitempty"`
	// Bundled[set] are the lines for the bundles Sets[set], null for a set no
	// kind of order the facility is missed for has.
	Bundled []*MissedLines `json:"bundled,omitempty"`
}

// MarshalJSON keeps an empty, non-nil Sources on the wire. omitempty would drop
// it, and a matrix whose only member is the facility (an expectation naming just
// that store) would then read as one Go left unexplained, when "itself" is its
// whole explanation.
func (m MissedBy) MarshalJSON() ([]byte, error) {
	type plain MissedBy
	out := struct {
		plain
		Sources *[]string `json:"sources,omitempty"`
	}{plain: plain(m)}
	if m.Sources != nil {
		out.Sources = &m.Sources
	}
	return json.Marshal(out)
}

// MissedLines is a large matrix's sources, bundled by what their connections
// do for one facility, largest bundle first, up to MaxMissedLines.
type MissedLines struct {
	Lines []MissedLine `json:"lines"`
	// More counts the sources in the lines MaxMissedLines left out.
	More int `json:"more,omitempty"`
}

// MissedLine is sources whose connections do the same for the facility.
type MissedLine struct {
	// Sources names up to MaxMissedNames of them; Count counts them all.
	Sources []string `json:"sources"`
	Count   int      `json:"count"`
	// Bundles are as on [Neighbourhood.BySource]: indexes into Sets[set],
	// empty when none of these sources' connections could lead here.
	Bundles []int `json:"bundles"`
}

// explainMissed fills each neighbourhood's Missed and BySource: for every
// matrix whose cells name the facility, why that matrix's sources do not reach
// it.
//
// The reasons are the bundles explain already worked out from ReachTo, so a
// line says what 'fft network reach --to' says about that source's
// connections; this only sorts the sources into them. members are the
// per-source matrices' sources, by CoverageMatrix.Source.
func (n *Network) explainMissed(view *View, report Report, members map[string]Bitset, classes *classIndex) {
	// listed[label][matrix] is the kinds of order the matrix's cells name the
	// facility for.
	listed := missedListing{}
	for matrixIndex, matrix := range view.Coverage {
		for _, row := range matrix.Cells {
			listed.addRow(view.Neighbourhoods, matrixIndex, row)
		}
	}
	if len(listed) == 0 {
		return
	}

	every := report.Roles.Hubs.Clone()
	every.Or(report.Roles.Stores)
	every.Or(report.Roles.Suppliers)
	byKind := map[Kind]Bitset{KindHub: report.Roles.Hubs, KindSupplier: report.Roles.Suppliers, KindAny: every}
	matrixMembers := func(matrix CoverageMatrix) Bitset {
		if matrix.Kind != "" {
			return byKind[matrix.Kind]
		}
		return members[matrix.Source]
	}

	// Each facility's reasons are its own work, and are put into the view once
	// all are in.
	labels := slices.Sorted(maps.Keys(listed))
	explained := make([]Neighbourhood, len(labels))
	done := make([]bool, len(labels))
	forEach(len(labels), func(position int) {
		label := labels[position]
		i, ok := n.Locate(label)
		if !ok {
			return
		}
		neighbourhood := n.missedNeighbourhood(view.Neighbourhoods[label], i, listed[label], view.Coverage, matrixMembers, classes)
		explained[position], done[position] = neighbourhood, true
	})
	for position, label := range labels {
		if done[position] {
			view.Neighbourhoods[label] = explained[position]
		}
	}
}

// missedListing is, by facility label and then by matrix index, the kinds of
// order the matrix's cells name the facility for.
type missedListing map[string]map[int][]int

// addRow lists the facilities a row of matrix matrixIndex names, of those the
// view has a neighbourhood for.
func (listed missedListing) addRow(neighbourhoods map[string]Neighbourhood, matrixIndex int, row []Cell) {
	for profileIndex, cell := range row {
		listed.addLabels(neighbourhoods, matrixIndex, profileIndex, cell.Missing)
	}
}

func (listed missedListing) addLabels(neighbourhoods map[string]Neighbourhood, matrixIndex, profileIndex int, labels []string) {
	for _, label := range labels {
		if _, ok := neighbourhoods[label]; !ok {
			continue
		}
		if listed[label] == nil {
			listed[label] = map[int][]int{}
		}
		listed[label][matrixIndex] = append(listed[label][matrixIndex], profileIndex)
	}
}

// missedNeighbourhood is the neighbourhood of the facility at i with Missed
// and BySource filled in, for the matrices of coverage listed names it in.
func (n *Network) missedNeighbourhood(neighbourhood Neighbourhood, i int, listed map[int][]int, coverage []CoverageMatrix,
	matrixMembers func(CoverageMatrix) Bitset, classes *classIndex,
) Neighbourhood {
	// The bundles of a set are the same for every kind of order that has it,
	// so they are worked out again once per set, from its first.
	perFacility := classes.forFacility(i)
	sources := make([][]Bitset, len(neighbourhood.Sets))
	setSources := func(set int) []Bitset {
		if sources[set] == nil {
			profileIndex := slices.Index(neighbourhood.Profiles, set)
			_, sources[set] = perFacility.bundleSources(profileIndex)
		}
		return sources[set]
	}
	neighbourhood.Missed = map[string]MissedBy{}
	for matrixIndex, profiles := range listed {
		matrix := coverage[matrixIndex]
		set := matrixMembers(matrix)
		if set == nil {
			continue
		}
		sets := distinctSets(neighbourhood.Profiles, profiles)
		if set.Count() <= MaxBundleSources {
			neighbourhood.Missed[matrix.Source] = n.missedBySource(&neighbourhood, i, set, sets, setSources)
		} else {
			neighbourhood.Missed[matrix.Source] = n.missedByBundle(i, set, sets, len(neighbourhood.Sets), setSources, classes.rank)
		}
	}
	return neighbourhood
}

// distinctSets is the bundle sets of the kinds of order profiles, each once,
// in order of each's first; setOf[p] is profile p's set.
func distinctSets(setOf, profiles []int) []int {
	var sets []int
	for _, profileIndex := range profiles {
		if set := setOf[profileIndex]; !slices.Contains(sets, set) {
			sets = append(sets, set)
		}
	}
	return sets
}

// missedBySource names a small matrix's sources one by one, and records in
// the neighbourhood which bundles of each of sets each source is in.
func (n *Network) missedBySource(neighbourhood *Neighbourhood, i int, set Bitset, sets []int, setSources func(int) []Bitset) MissedBy {
	var by MissedBy
	by.Sources = []string{}
	set.Each(func(source int) {
		if source == i {
			by.Itself = true
			return
		}
		name := n.Facility(source).Label()
		by.Sources = append(by.Sources, name)
		if neighbourhood.BySource == nil {
			neighbourhood.BySource = map[string][][]int{}
		}
		if neighbourhood.BySource[name] == nil {
			neighbourhood.BySource[name] = make([][]int, len(neighbourhood.Sets))
		}
		for _, setIndex := range sets {
			if neighbourhood.BySource[name][setIndex] == nil {
				neighbourhood.BySource[name][setIndex] = bundlesOf(source, setSources(setIndex))
			}
		}
	})
	slices.Sort(by.Sources)
	return by
}

// missedByBundle sorts a large matrix's sources into lines per bundle set of
// sets, setCount being how many the neighbourhood has.
func (n *Network) missedByBundle(i int, set Bitset, sets []int, setCount int, setSources func(int) []Bitset, rank []int) MissedBy {
	var by MissedBy
	by.Bundled = make([]*MissedLines, setCount)
	for _, setIndex := range sets {
		by.Bundled[setIndex] = n.bundled(i, set, setSources(setIndex), rank)
	}
	return by
}

// bundlesOf is the indexes of the bundles source is a source of, never nil, so
// that "in none" reads as [] rather than as a set left out.
func bundlesOf(source int, sources []Bitset) []int {
	indices := []int{}
	for bundleIndex, sourceSet := range sources {
		if sourceSet.Has(source) {
			indices = append(indices, bundleIndex)
		}
	}
	return indices
}

// bundled sorts a large matrix's members into lines by which bundles of the
// facility at i their connections are in. sources[k] is every source of the
// k-th bundle.
//
// The members are split one bundle at a time, so the work is bundles times
// patterns, not sources: a matrix of any source holds every store. The
// facility is left out: among thousands, that it does not source itself is no
// news.
func (n *Network) bundled(i int, members Bitset, sources []Bitset, rank []int) *MissedLines {
	rest := members.Clone()
	if rest.Has(i) {
		rest[i/64] &^= 1 << (uint(i) % 64)
	}
	parts := []missedPart{{set: rest, bundles: []int{}}}
	for bundleIndex, sourceSet := range sources {
		parts = splitParts(parts, bundleIndex, sourceSet)
	}

	lines := make([]MissedLine, 0, len(parts))
	for _, part := range parts {
		if part.set.Empty() {
			continue
		}
		line := MissedLine{Count: part.set.Count(), Bundles: part.bundles, Sources: make([]string, 0, MaxMissedNames+1)}
		// The first few labels in order, kept as they come: a part can hold
		// every store, and sorting thousands of labels to name three is most of
		// the work otherwise. They are compared by rank, which orders the
		// facilities as their labels, so no string is compared per source.
		var best [MaxMissedNames]int
		found := 0
		part.set.Each(func(source int) {
			sourceRank := rank[source]
			if found == MaxMissedNames && sourceRank >= rank[best[MaxMissedNames-1]] {
				return
			}
			at := found
			for at > 0 && rank[best[at-1]] > sourceRank {
				at--
			}
			if found < MaxMissedNames {
				found++
			}
			copy(best[at+1:found], best[at:found-1])
			best[at] = source
		})
		for _, source := range best[:found] {
			line.Sources = append(line.Sources, n.Facility(source).Label())
		}
		lines = append(lines, line)
	}
	slices.SortFunc(lines, func(left, right MissedLine) int {
		return cmp.Or(cmp.Compare(right.Count, left.Count), strings.Compare(left.Sources[0], right.Sources[0]))
	})
	out := &MissedLines{Lines: lines[:min(len(lines), MaxMissedLines)]}
	for _, line := range lines[len(out.Lines):] {
		out.More += line.Count
	}
	return out
}

// missedPart is members whose connections are in the same bundles.
type missedPart struct {
	set     Bitset
	bundles []int
}

// splitParts splits each of parts by whether its members are sources of the
// bundle at bundleIndex, whose sources are sourceSet, dropping empty halves.
func splitParts(parts []missedPart, bundleIndex int, sourceSet Bitset) []missedPart {
	var next []missedPart
	for _, piece := range parts {
		with := piece.set.Clone()
		with.And(sourceSet)
		without := piece.set
		without.AndNot(sourceSet)
		if !with.Empty() {
			next = append(next, missedPart{set: with, bundles: append(slices.Clone(piece.bundles), bundleIndex)})
		}
		if !without.Empty() {
			next = append(next, missedPart{set: without, bundles: piece.bundles})
		}
	}
	return next
}
