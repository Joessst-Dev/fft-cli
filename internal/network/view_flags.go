package network

import "slices"

// flagIndex answers, for a store a coverage cell misses, which of the check's
// findings report it about a source of that cell's matrix.
//
// A finding names a store, the kinds of order it holds for, and, implicitly,
// the sources it is about: no-source is about every source, peer-coverage about
// the kind of source its evidence names, and an expectation about the sources
// its reachableFrom names. A store missing from a matrix is not reached by any
// of the matrix's sources, so a finding about one of them describes that very
// gap. That is the rule for every matrix, the kinds' and each source's alike,
// so an expectation about HUB-01 flags the hubs' cells and HUB-01's, but not
// HUB-02's.
type flagIndex struct {
	sets []flagSet
	at   map[flagAt][]flagRef
}

// flagSet is the sources a finding is about.
type flagSet struct {
	// all is no-source's: every matrix's sources.
	all     bool
	sources Bitset
	// matrix is the Source of the matrix that is exactly this set, when there is
	// one. A set with no online member intersects nothing, yet the check reports
	// every store it is meant to reach, and that set's own matrix must say so.
	matrix string
}

type flagAt struct{ label, profile string }

// flagRef is one finding about a store: its rule, and the index of its set.
type flagRef struct {
	rule string
	set  int
}

// flags indexes the findings that report a store as not reached.
//
// An expectation's lower bound is such a finding; its upper bound (a store
// reached by too many) and its has (data a store lacks) are not, and carry no
// "want" in their evidence.
func (n *Network) flags(config Config, report Report) flagIndex {
	out := flagIndex{sets: []flagSet{{all: true}}, at: map[flagAt][]flagRef{}}
	kinds := map[string]int{}
	for _, kind := range []Kind{KindHub, KindSupplier} {
		set, _ := report.Roles.set(string(kind))
		kinds[string(kind)] = len(out.sets)
		out.sets = append(out.sets, flagSet{sources: set, matrix: "kind:" + string(kind)})
	}
	expects := map[string]int{}
	for _, exp := range config.Expect {
		from := exp.reach()
		if !exp.ReachableFrom.given() {
			continue
		}
		// The same sources the check judged the expectation by. One it could
		// not read is reported by the check as it is, and flags nothing here.
		selected, err := n.coverageSources(from.end(), report.Roles)
		if err != nil {
			continue
		}
		sources := selected.online
		matrix := "expect:" + exp.Name
		switch _, custom := report.Roles.Custom[from.Role]; {
		case from.Role != "" && custom:
			matrix = "role:" + from.Role
		case from.Role != "":
			matrix = "kind:" + from.Role
		}
		expects[exp.Name] = len(out.sets)
		out.sets = append(out.sets, flagSet{sources: sources, matrix: matrix})
	}

	for _, finding := range report.Findings {
		set := flaggedSet(finding, kinds, expects)
		if set < 0 {
			continue
		}
		for _, profile := range finding.Profiles {
			at := flagAt{finding.Subject, profile}
			out.at[at] = append(out.at[at], flagRef{finding.Rule, set})
		}
	}
	return out
}

// flaggedSet is the index of the set of sources finding reports a store as
// not reached from, or -1 when it reports no such store. kinds and expects
// index the sets by kind and by expectation name.
func flaggedSet(finding Finding, kinds, expects map[string]int) int {
	set := -1
	switch finding.Rule {
	case RuleNoSource:
		set = 0
	case RulePeerCoverage:
		kindName, _ := finding.Evidence["kind"].(string)
		if found, ok := kinds[kindName]; ok {
			set = found
		}
	case RuleExpect:
		name, _ := finding.Evidence["expectation"].(string)
		_, short := finding.Evidence["want"]
		if found, ok := expects[name]; ok && short {
			set = found
		}
	}
	return set
}

// hits says, set by set, whether a finding about it flags a matrix of these
// sources, known as matrix (and, for a matrix several expectations share, as
// each of aliases).
func (x flagIndex) hits(sources Bitset, matrix string, aliases ...string) []bool {
	out := make([]bool, len(x.sets))
	for i, set := range x.sets {
		out[i] = set.all || set.matrix == matrix || slices.Contains(aliases, set.matrix) || intersects(set.sources, sources)
	}
	return out
}

// count adds the store to the cell's flags when a finding hit reports it for
// this kind of order. A store two rules report counts once in Flagged, and
// under each rule in FlaggedBy.
func (x flagIndex) count(cell *Cell, hit []bool, label, profile string) {
	var rules []string
	for _, ref := range x.at[flagAt{label, profile}] {
		if hit[ref.set] && !slices.Contains(rules, ref.rule) {
			rules = append(rules, ref.rule)
		}
	}
	if len(rules) == 0 {
		return
	}
	cell.Flagged++
	if cell.FlaggedBy == nil {
		cell.FlaggedBy = map[string]int{}
	}
	for _, rule := range rules {
		cell.FlaggedBy[rule]++
	}
}

func intersects(left, right Bitset) bool {
	for i := range min(len(left), len(right)) {
		if left[i]&right[i] != 0 {
			return true
		}
	}
	return false
}
