package network

import (
	"fmt"
	"slices"
	"strings"
)

// MaxExpectationStores is how many failing stores an expectation's row names.
// An expectation the whole network misses would otherwise list every store,
// and 'fft network check' lists them all.
const MaxExpectationStores = 100

// ViewExpectation is one expectation in force, and what the check made of it.
//
// Holds, Fails and Suppressed count the stores it is about, and are the
// check's own: Fails is the stores with an expect finding of this expectation,
// Suppressed those whose every such finding a suppression accepted, and Holds
// the rest of the stores the check judged it on.
type ViewExpectation struct {
	Name string `json:"name"`
	// For is the stores it is about, in words: "role:store, address.country=DE".
	For string `json:"for"`
	// Requires is what it asks of each, a phrase per part: its reach, its
	// upper bound and the fields its has names.
	Requires []string `json:"requires"`
	// Profiles are the kinds of order it covers, by index in View.Profiles,
	// when the file scopes it with profiles: (Scoped). An expectation without
	// one covers every kind of order, and one whose entries match none of the
	// snapshot's covers none.
	Scoped   bool  `json:"scoped,omitempty"`
	Profiles []int `json:"profiles,omitempty"`
	// Source is the coverage matrix of the sources its reachableFrom names
	// (CoverageMatrix.Source), when the view carries one.
	Source string `json:"source,omitempty"`

	Targets    int `json:"targets"`
	Holds      int `json:"holds"`
	Fails      int `json:"fails"`
	Suppressed int `json:"suppressed"`
	// Stores are the failing stores, those with an unsuppressed finding first,
	// each by label, up to MaxExpectationStores; More counts the rest.
	Stores []ViewExpectStore `json:"stores,omitempty"`
	More   int               `json:"more,omitempty"`
	// Skipped is why the check could not judge it, when it could not: Holds is
	// then zero, for a store it did not judge is not one that holds.
	Skipped string `json:"skipped,omitempty"`
	// Baseline counts its findings by what the baseline says of them, when the
	// view was compared with one: the expect rule's share of
	// ViewBaseline.Counts, findings rather than stores, as the comparison counts.
	Baseline *BaselineCounts `json:"baseline,omitempty"`
}

// ViewExpectStore is one store an expectation fails.
type ViewExpectStore struct {
	Store string `json:"store"`
	// Findings are its findings of this expectation, by index in
	// View.FindingList: one per part it fails.
	Findings []int `json:"findings,omitempty"`
	// Suppressed are the findings a suppression accepted, which FindingList
	// does not hold.
	Suppressed []ViewSuppressedFinding `json:"suppressed,omitempty"`
}

// ViewSuppressedFinding is a finding a suppression accepted, as an
// expectation's row shows it.
type ViewSuppressedFinding struct {
	Detail   string   `json:"detail"`
	Profiles []string `json:"profiles,omitempty"`
	// By is the suppression that accepted it, by index in View.Suppressions.
	By int `json:"by"`
}

// expectationsNotRun is the reason a view gives for every expectation when the
// config's rules leave the expect rule out.
const expectationsNotRun = "the config's rules leave out expect"

// expectationsNoProfile is the reason a view gives for an expectation whose
// profiles: match none of the kinds of order the check compares.
const expectationsNoProfile = "its profiles match none of the snapshot's kinds of order"

// viewExpectations lists the config's expectations with what the check found
// of each. It reads the findings by their evidence's expectation name, which is
// what a suppression matches them by, and their indices in v.FindingList,
// which listFindings has filled in the check's order.
func (n *Network) viewExpectations(v *View, cfg Config, r Report) {
	if len(cfg.Expect) == 0 {
		return
	}
	ran := len(cfg.Rules) == 0 || slices.Contains(cfg.Rules, RuleExpect)
	skipped := map[string]string{}
	for _, s := range r.Skipped {
		if _, ok := skipped[s.Rule]; !ok {
			skipped[s.Rule] = s.Reason
		}
	}
	type stores struct {
		order []string
		byKey map[string]*ViewExpectStore
	}
	byExp := map[string]*stores{}
	store := func(exp, label string) *ViewExpectStore {
		s, ok := byExp[exp]
		if !ok {
			s = &stores{byKey: map[string]*ViewExpectStore{}}
			byExp[exp] = s
		}
		st, ok := s.byKey[label]
		if !ok {
			st = &ViewExpectStore{Store: label}
			s.byKey[label] = st
			s.order = append(s.order, label)
		}
		return st
	}
	// own is why the check judged none of an expectation's stores, from the
	// finding about the expectation itself (a role nobody defined), which names
	// no store and so is no row of Stores and no count of Fails.
	own := map[string]string{}
	for i, f := range r.Findings {
		if name, ok := expectationOf(f); ok {
			if aboutExpectation(f) {
				own[name] = strings.TrimPrefix(f.Detail, name+": ")
				continue
			}
			st := store(name, f.Subject)
			st.Findings = append(st.Findings, i)
		}
	}
	for k, f := range r.Suppressed {
		if name, ok := expectationOf(f); ok {
			if aboutExpectation(f) {
				// Accepted or not, the stores were still not judged.
				own[name] = strings.TrimPrefix(f.Detail, name+": ")
				continue
			}
			st := store(name, f.Subject)
			st.Suppressed = append(st.Suppressed, ViewSuppressedFinding{Detail: f.Detail, Profiles: f.Profiles, By: r.SuppressedBy[k]})
		}
	}
	sources := n.expectationSources(v, cfg, r.Roles)

	v.Expectations = make([]ViewExpectation, len(cfg.Expect))
	for k, exp := range cfg.Expect {
		ve := ViewExpectation{Name: exp.Name, For: exp.forWords(), Requires: exp.requires(), Source: sources[exp.Name]}
		if len(exp.Profiles) > 0 {
			ve.Scoped = true
			for p, pc := range r.Profiles {
				if exp.matchesProfile(pc.Profile) {
					ve.Profiles = append(ve.Profiles, p)
				}
			}
		}
		switch reason, ok := skipped[exp.Name]; {
		case !ran:
			ve.Skipped = expectationsNotRun
		case ok:
			ve.Skipped = reason
		case ve.Scoped && len(ve.Profiles) == 0 && exp.ReachableFrom.given():
			// The check evaluates its reach for no kind of order, which yields no
			// finding: that is not every store holding it.
			ve.Skipped = expectationsNoProfile
		}
		if reason, ok := own[exp.Name]; ok && ve.Skipped == "" {
			ve.Skipped = reason
		}

		var failing, suppressedOnly []ViewExpectStore
		if s := byExp[exp.Name]; s != nil {
			for _, label := range s.order {
				st := s.byKey[label]
				if len(st.Findings) > 0 {
					failing = append(failing, *st)
				} else {
					suppressedOnly = append(suppressedOnly, *st)
				}
			}
		}
		// The check sorts its findings by subject, but leaves the suppressed ones
		// in the order the rules found them.
		slices.SortStableFunc(suppressedOnly, func(a, b ViewExpectStore) int { return strings.Compare(a.Store, b.Store) })
		ve.Fails, ve.Suppressed = len(failing), len(suppressedOnly)
		all := append(failing, suppressedOnly...)
		ve.Stores = all[:min(len(all), MaxExpectationStores)]
		ve.More = len(all) - len(ve.Stores)

		targets, ok := n.expectTargets(exp, r)
		if ok {
			ve.Targets = targets.Count()
		}
		if ok && ve.Skipped == "" {
			targets.Each(func(i int) {
				if s := byExp[exp.Name]; s == nil || s.byKey[n.Facility(i).Label()] == nil {
					ve.Holds++
				}
			})
		}
		v.Expectations[k] = ve
	}
}

// expectationOf is the name of the expectation f is a finding of, if it is
// one: the same evidence a suppression matches it by.
func expectationOf(f Finding) (string, bool) {
	if f.Rule != RuleExpect {
		return "", false
	}
	name, ok := f.Evidence["expectation"].(string)
	return name, ok
}

// aboutExpectation reports whether f is a finding about the expectation rather
// than about a store: undefinedRole's, whose subject is the expectation's name.
// It is told apart by its evidence, for a store may be labelled like the
// expectation; the findings about a store carry counts or fields, never a role.
func aboutExpectation(f Finding) bool {
	_, ok := f.Evidence["role"]
	return ok
}

// expectationSources maps each expectation to the matrix of its sources that
// the view carries: the set its reachableFrom names, the custom role, or the
// kind of source, hub or supplier. Stores as sources have no matrix.
func (n *Network) expectationSources(v *View, cfg Config, roles Roles) map[string]string {
	drawn := map[string]bool{}
	for _, m := range v.Coverage {
		drawn[m.Source] = true
	}
	// An expectation's own key names its set's matrix, or is an alias of the
	// matrix it shares with an earlier expectation naming the same set.
	key := map[string]string{}
	for _, s := range n.viewSources(cfg, roles) {
		if s.group != SourceGroupExpectations {
			continue
		}
		key[s.key] = s.key
		for _, alias := range s.aliases {
			key[alias] = s.key
		}
	}
	out := map[string]string{}
	for _, exp := range cfg.Expect {
		rf := exp.ReachableFrom
		if !rf.given() {
			continue
		}
		k := key["expect:"+exp.Name]
		if !rf.namesSet() {
			switch Kind(rf.Role) {
			case KindHub, KindSupplier:
				k = "kind:" + rf.Role
			case KindStore:
			default:
				k = "role:" + rf.Role
			}
		}
		if drawn[k] {
			out[exp.Name] = k
		}
	}
	return out
}

// forWords is the stores an expectation is about, in words.
func (e Expectation) forWords() string {
	s := "role:" + e.For.Role
	if len(e.For.Where) > 0 {
		s += ", " + whereString(e.For.Where)
	}
	return s
}

// requires is what an expectation asks of each store, a phrase per part,
// worded as its findings word the bounds.
func (e Expectation) requires() []string {
	var out []string
	if rf := e.ReachableFrom; rf.given() {
		count := func(k int) string { return roleCount(k, rf.Role) }
		if rf.namesSet() {
			count = func(k int) string { return fmt.Sprintf("%d of %s", k, rf.end()) }
		}
		var s string
		switch {
		case rf.AtMost == nil:
			s = "reachable from at least " + count(rf.AtLeast)
		case rf.AtLeast > 0:
			s = fmt.Sprintf("reachable from at least %d and at most %s", rf.AtLeast, count(*rf.AtMost))
		default:
			s = "reachable from at most " + count(*rf.AtMost)
		}
		if d := rf.MaxTransitDays; d != nil {
			s += fmt.Sprintf(" within %g days", *d)
		}
		if c := rf.MaxCost; c != nil {
			s += fmt.Sprintf(" at a cost of at most %g", *c)
		}
		out = append(out, s)
	}
	for _, path := range sortedStrings(e.Has) {
		out = append(out, path+" should "+e.Has[path].describe())
	}
	return out
}
