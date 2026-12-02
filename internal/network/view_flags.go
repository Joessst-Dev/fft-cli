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
func (n *Network) flags(cfg Config, r Report) flagIndex {
	x := flagIndex{sets: []flagSet{{all: true}}, at: map[flagAt][]flagRef{}}
	kinds := map[string]int{}
	for _, k := range []Kind{KindHub, KindSupplier} {
		set, _ := r.Roles.set(string(k))
		kinds[string(k)] = len(x.sets)
		x.sets = append(x.sets, flagSet{sources: set, matrix: "kind:" + string(k)})
	}
	expects := map[string]int{}
	for _, exp := range cfg.Expect {
		rf := exp.reach()
		if !exp.ReachableFrom.given() {
			continue
		}
		// The same sources the check judged the expectation by. One it could
		// not read is reported by the check as it is, and flags nothing here.
		sources, _, err := n.coverageSources(rf.end(), r.Roles)
		if err != nil {
			continue
		}
		matrix := "expect:" + exp.Name
		switch _, custom := r.Roles.Custom[rf.Role]; {
		case rf.Role != "" && custom:
			matrix = "role:" + rf.Role
		case rf.Role != "":
			matrix = "kind:" + rf.Role
		}
		expects[exp.Name] = len(x.sets)
		x.sets = append(x.sets, flagSet{sources: sources, matrix: matrix})
	}

	for _, f := range r.Findings {
		set := -1
		switch f.Rule {
		case RuleNoSource:
			set = 0
		case RulePeerCoverage:
			k, _ := f.Evidence["kind"].(string)
			if s, ok := kinds[k]; ok {
				set = s
			}
		case RuleExpect:
			name, _ := f.Evidence["expectation"].(string)
			_, short := f.Evidence["want"]
			if s, ok := expects[name]; ok && short {
				set = s
			}
		}
		if set < 0 {
			continue
		}
		for _, p := range f.Profiles {
			at := flagAt{f.Subject, p}
			x.at[at] = append(x.at[at], flagRef{f.Rule, set})
		}
	}
	return x
}

// hits says, set by set, whether a finding about it flags a matrix of these
// sources, known as matrix (and, for a matrix several expectations share, as
// each of aliases).
func (x flagIndex) hits(sources Bitset, matrix string, aliases ...string) []bool {
	out := make([]bool, len(x.sets))
	for i, s := range x.sets {
		out[i] = s.all || s.matrix == matrix || slices.Contains(aliases, s.matrix) || intersects(s.sources, sources)
	}
	return out
}

// count adds the store to the cell's flags when a finding hit reports it for
// this kind of order. A store two rules report counts once in Flagged, and
// under each rule in FlaggedBy.
func (x flagIndex) count(c *Cell, hit []bool, label, profile string) {
	var rules []string
	for _, ref := range x.at[flagAt{label, profile}] {
		if hit[ref.set] && !slices.Contains(rules, ref.rule) {
			rules = append(rules, ref.rule)
		}
	}
	if len(rules) == 0 {
		return
	}
	c.Flagged++
	if c.FlaggedBy == nil {
		c.FlaggedBy = map[string]int{}
	}
	for _, rule := range rules {
		c.FlaggedBy[rule]++
	}
}

func intersects(a, b Bitset) bool {
	for i := range min(len(a), len(b)) {
		if a[i]&b[i] != 0 {
			return true
		}
	}
	return false
}
