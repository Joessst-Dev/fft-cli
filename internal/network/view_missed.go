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
func (n *Network) explainMissed(v *View, r Report, members map[string]Bitset, classes *classIndex) {
	// listed[label][matrix] is the kinds of order the matrix's cells name the
	// facility for.
	listed := map[string]map[int][]int{}
	for mi, m := range v.Coverage {
		for _, row := range m.Cells {
			for pi, c := range row {
				for _, label := range c.Missing {
					if _, ok := v.Neighbourhoods[label]; !ok {
						continue
					}
					if listed[label] == nil {
						listed[label] = map[int][]int{}
					}
					listed[label][mi] = append(listed[label][mi], pi)
				}
			}
		}
	}
	if len(listed) == 0 {
		return
	}

	every := r.Roles.Hubs.Clone()
	every.Or(r.Roles.Stores)
	every.Or(r.Roles.Suppliers)
	byKind := map[Kind]Bitset{KindHub: r.Roles.Hubs, KindSupplier: r.Roles.Suppliers, KindAny: every}
	matrixMembers := func(m CoverageMatrix) Bitset {
		if m.Kind != "" {
			return byKind[m.Kind]
		}
		return members[m.Source]
	}

	// Each facility's reasons are its own work, and are put into the view once
	// all are in.
	labels := slices.Sorted(maps.Keys(listed))
	explained := make([]Neighbourhood, len(labels))
	done := make([]bool, len(labels))
	forEach(len(labels), func(c int) {
		label := labels[c]
		i, ok := n.Locate(label)
		if !ok {
			return
		}
		nb := v.Neighbourhoods[label]
		// The bundles of a set are the same for every kind of order that has it,
		// so they are worked out again once per set, from its first.
		fb := classes.forFacility(i)
		sources := make([][]Bitset, len(nb.Sets))
		setSources := func(set int) []Bitset {
			if sources[set] == nil {
				k := slices.Index(nb.Profiles, set)
				_, sources[set] = fb.bundleSources(k)
			}
			return sources[set]
		}
		nb.Missed = map[string]MissedBy{}
		for mi, profiles := range listed[label] {
			m := v.Coverage[mi]
			set := matrixMembers(m)
			if set == nil {
				continue
			}
			var sets []int
			for _, pi := range profiles {
				if s := nb.Profiles[pi]; !slices.Contains(sets, s) {
					sets = append(sets, s)
				}
			}

			var by MissedBy
			if set.Count() <= MaxBundleSources {
				by.Sources = []string{}
				set.Each(func(src int) {
					if src == i {
						by.Itself = true
						return
					}
					name := n.Facility(src).Label()
					by.Sources = append(by.Sources, name)
					if nb.BySource == nil {
						nb.BySource = map[string][][]int{}
					}
					if nb.BySource[name] == nil {
						nb.BySource[name] = make([][]int, len(nb.Sets))
					}
					for _, s := range sets {
						if nb.BySource[name][s] == nil {
							nb.BySource[name][s] = bundlesOf(src, setSources(s))
						}
					}
				})
				slices.Sort(by.Sources)
			} else {
				by.Bundled = make([]*MissedLines, len(nb.Sets))
				for _, s := range sets {
					by.Bundled[s] = n.bundled(i, set, setSources(s), classes.rank)
				}
			}
			nb.Missed[m.Source] = by
		}
		explained[c], done[c] = nb, true
	})
	for c, label := range labels {
		if done[c] {
			v.Neighbourhoods[label] = explained[c]
		}
	}
}

// bundlesOf is the indexes of the bundles src is a source of, never nil, so
// that "in none" reads as [] rather than as a set left out.
func bundlesOf(src int, sources []Bitset) []int {
	ks := []int{}
	for k, b := range sources {
		if b.Has(src) {
			ks = append(ks, k)
		}
	}
	return ks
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
	type part struct {
		set     Bitset
		bundles []int
	}
	rest := members.Clone()
	if rest.Has(i) {
		rest[i/64] &^= 1 << (uint(i) % 64)
	}
	parts := []part{{set: rest, bundles: []int{}}}
	for k, b := range sources {
		var next []part
		for _, p := range parts {
			with := p.set.Clone()
			with.And(b)
			without := p.set
			without.AndNot(b)
			if !with.Empty() {
				next = append(next, part{set: with, bundles: append(slices.Clone(p.bundles), k)})
			}
			if !without.Empty() {
				next = append(next, part{set: without, bundles: p.bundles})
			}
		}
		parts = next
	}

	lines := make([]MissedLine, 0, len(parts))
	for _, p := range parts {
		if p.set.Empty() {
			continue
		}
		line := MissedLine{Count: p.set.Count(), Bundles: p.bundles, Sources: make([]string, 0, MaxMissedNames+1)}
		// The first few labels in order, kept as they come: a part can hold
		// every store, and sorting thousands of labels to name three is most of
		// the work otherwise. They are compared by rank, which orders the
		// facilities as their labels, so no string is compared per source.
		var best [MaxMissedNames]int
		found := 0
		p.set.Each(func(src int) {
			r := rank[src]
			if found == MaxMissedNames && r >= rank[best[MaxMissedNames-1]] {
				return
			}
			at := found
			for at > 0 && rank[best[at-1]] > r {
				at--
			}
			if found < MaxMissedNames {
				found++
			}
			copy(best[at+1:found], best[at:found-1])
			best[at] = src
		})
		for _, src := range best[:found] {
			line.Sources = append(line.Sources, n.Facility(src).Label())
		}
		lines = append(lines, line)
	}
	slices.SortFunc(lines, func(a, b MissedLine) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Sources[0], b.Sources[0]))
	})
	out := &MissedLines{Lines: lines[:min(len(lines), MaxMissedLines)]}
	for _, l := range lines[len(out.Lines):] {
		out.More += l.Count
	}
	return out
}
