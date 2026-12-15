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
// what a suppression matches them by, and their indices in view.FindingList,
// which listFindings has filled in the check's order.
func (n *Network) viewExpectations(view *View, config Config, report Report) {
	if len(config.Expect) == 0 {
		return
	}
	ran := len(config.Rules) == 0 || slices.Contains(config.Rules, RuleExpect)
	skipped := firstReasons(report.Skipped)
	byExp := expectStoreIndex{}
	// own is why the check judged none of an expectation's stores, from the
	// finding about the expectation itself (a role nobody defined), which names
	// no store and so is no row of Stores and no count of Fails.
	own := map[string]string{}
	byExp.addFindings(report, own)
	sources := n.expectationSources(view, config, report.Roles)

	view.Expectations = make([]ViewExpectation, len(config.Expect))
	for index, exp := range config.Expect {
		viewed := ViewExpectation{Name: exp.Name, For: exp.forWords(), Requires: exp.requires(), Source: sources[exp.Name]}
		if len(exp.Profiles) > 0 {
			viewed.Scoped = true
			viewed.Profiles = matchingProfiles(exp, report.Profiles)
		}
		viewed.Skipped = expectationSkipReason(exp, viewed, ran, skipped, own)

		failing, suppressedOnly := byExp[exp.Name].rows()
		// The check sorts its findings by subject, but leaves the suppressed ones
		// in the order the rules found them.
		slices.SortStableFunc(suppressedOnly, func(left, right ViewExpectStore) int { return strings.Compare(left.Store, right.Store) })
		viewed.Fails, viewed.Suppressed = len(failing), len(suppressedOnly)
		all := append(failing, suppressedOnly...)
		viewed.Stores = all[:min(len(all), MaxExpectationStores)]
		viewed.More = len(all) - len(viewed.Stores)

		targets, ok := n.expectTargets(exp, report)
		if ok {
			viewed.Targets = targets.Count()
		}
		if ok && viewed.Skipped == "" {
			targets.Each(func(i int) {
				if expStores := byExp[exp.Name]; expStores == nil || expStores.byKey[n.Facility(i).Label()] == nil {
					viewed.Holds++
				}
			})
		}
		view.Expectations[index] = viewed
	}
}

// expectationSkipReason is why the check judged none of exp's stores, or ""
// when it judged them; viewed is exp as the view has it so far.
func expectationSkipReason(exp Expectation, viewed ViewExpectation, ran bool, skipped, own map[string]string) string {
	var why string
	switch reason, ok := skipped[exp.Name]; {
	case !ran:
		why = expectationsNotRun
	case ok:
		why = reason
	case viewed.Scoped && len(viewed.Profiles) == 0 && exp.ReachableFrom.given():
		// The check evaluates its reach for no kind of order, which yields no
		// finding: that is not every store holding it.
		why = expectationsNoProfile
	}
	if reason, ok := own[exp.Name]; ok && why == "" {
		why = reason
	}
	return why
}

// firstReasons is the reason each skipped rule was first skipped for.
func firstReasons(skipped []Skipped) map[string]string {
	reasons := map[string]string{}
	for _, skip := range skipped {
		if _, ok := reasons[skip.Rule]; !ok {
			reasons[skip.Rule] = skip.Reason
		}
	}
	return reasons
}

// matchingProfiles is the indices of the profiles exp is scoped to.
func matchingProfiles(exp Expectation, profiles []ProfileCount) []int {
	var matching []int
	for profileIndex, profileCount := range profiles {
		if exp.matchesProfile(profileCount.Profile) {
			matching = append(matching, profileIndex)
		}
	}
	return matching
}

// expectStores is the stores an expectation's findings name, in the order
// they were first named.
type expectStores struct {
	order []string
	byKey map[string]*ViewExpectStore
}

// expectStoreIndex is each expectation's stores, by its name.
type expectStoreIndex map[string]*expectStores

// store is the row for label among exp's stores, added if it is new.
func (index expectStoreIndex) store(exp, label string) *ViewExpectStore {
	expStores, ok := index[exp]
	if !ok {
		expStores = &expectStores{byKey: map[string]*ViewExpectStore{}}
		index[exp] = expStores
	}
	found, ok := expStores.byKey[label]
	if !ok {
		found = &ViewExpectStore{Store: label}
		expStores.byKey[label] = found
		expStores.order = append(expStores.order, label)
	}
	return found
}

// addFindings files the report's expectation findings, live and suppressed,
// under their stores, and the ones about an expectation itself in own.
func (index expectStoreIndex) addFindings(report Report, own map[string]string) {
	for i, finding := range report.Findings {
		name, ok := expectationOf(finding)
		if !ok {
			continue
		}
		if aboutExpectation(finding) {
			own[name] = strings.TrimPrefix(finding.Detail, name+": ")
			continue
		}
		viewStore := index.store(name, finding.Subject)
		viewStore.Findings = append(viewStore.Findings, i)
	}
	for position, finding := range report.Suppressed {
		name, ok := expectationOf(finding)
		if !ok {
			continue
		}
		if aboutExpectation(finding) {
			// Accepted or not, the stores were still not judged.
			own[name] = strings.TrimPrefix(finding.Detail, name+": ")
			continue
		}
		viewStore := index.store(name, finding.Subject)
		viewStore.Suppressed = append(viewStore.Suppressed, ViewSuppressedFinding{Detail: finding.Detail, Profiles: finding.Profiles, By: report.SuppressedBy[position]})
	}
}

// rows splits the stores into those a live finding names and those only a
// suppressed one does, each in the order they were named. Nil has none.
func (stores *expectStores) rows() (failing, suppressedOnly []ViewExpectStore) {
	if stores == nil {
		return nil, nil
	}
	for _, label := range stores.order {
		viewStore := stores.byKey[label]
		if len(viewStore.Findings) > 0 {
			failing = append(failing, *viewStore)
		} else {
			suppressedOnly = append(suppressedOnly, *viewStore)
		}
	}
	return failing, suppressedOnly
}

// expectationOf is the name of the expectation that finding is about, if it is an
// expectation's: the same evidence a suppression matches it by.
func expectationOf(finding Finding) (string, bool) {
	if finding.Rule != RuleExpect {
		return "", false
	}
	name, ok := finding.Evidence["expectation"].(string)
	return name, ok
}

// aboutExpectation reports whether finding is one about the expectation rather
// than about a store: undefinedRole's, whose subject is the expectation's name.
// It is told apart by its evidence, for a store may be labelled like the
// expectation; the findings about a store carry counts or fields, never a role.
func aboutExpectation(finding Finding) bool {
	_, ok := finding.Evidence["role"]
	return ok
}

// expectationSources maps each expectation to the matrix of its sources that
// the view carries: the set its reachableFrom names, the custom role, or the
// kind of source, hub or supplier. Stores as sources have no matrix.
func (n *Network) expectationSources(view *View, config Config, roles Roles) map[string]string {
	drawn := map[string]bool{}
	for _, matrix := range view.Coverage {
		drawn[matrix.Source] = true
	}
	// An expectation's own key names its set's matrix, or is an alias of the
	// matrix it shares with an earlier expectation naming the same set.
	key := map[string]string{}
	for _, source := range n.viewSources(config, roles) {
		if source.group != SourceGroupExpectations {
			continue
		}
		key[source.key] = source.key
		for _, alias := range source.aliases {
			key[alias] = source.key
		}
	}
	out := map[string]string{}
	for _, exp := range config.Expect {
		from := exp.ReachableFrom
		if !from.given() {
			continue
		}
		matrixKey := fromMatrixKey(from, key["expect:"+exp.Name])
		if drawn[matrixKey] {
			out[exp.Name] = matrixKey
		}
	}
	return out
}

// fromMatrixKey is the key of the matrix of from's sources: setKey for a set
// it names, else its role's or its kind's. Stores as sources keep setKey.
func fromMatrixKey(from *ExpectFrom, setKey string) string {
	if from.namesSet() {
		return setKey
	}
	switch Kind(from.Role) {
	case KindHub, KindSupplier:
		return "kind:" + from.Role
	case KindStore:
		return setKey
	default:
		return "role:" + from.Role
	}
}

// forWords is the stores an expectation is about, in words.
func (e Expectation) forWords() string {
	words := "role:" + e.For.Role
	if len(e.For.Where) > 0 {
		words += ", " + whereString(e.For.Where)
	}
	return words
}

// requires is what an expectation asks of each store, a phrase per part,
// worded as its findings word the bounds.
func (e Expectation) requires() []string {
	var out []string
	if from := e.ReachableFrom; from.given() {
		count := func(members int) string { return roleCount(members, from.Role) }
		if from.namesSet() {
			count = func(members int) string { return fmt.Sprintf("%d of %s", members, from.end()) }
		}
		var words string
		switch {
		case from.AtMost == nil:
			words = "reachable from at least " + count(from.AtLeast)
		case from.AtLeast > 0:
			words = fmt.Sprintf("reachable from at least %d and at most %s", from.AtLeast, count(*from.AtMost))
		default:
			words = "reachable from at most " + count(*from.AtMost)
		}
		if days := from.MaxTransitDays; days != nil {
			words += fmt.Sprintf(" within %g days", *days)
		}
		if cost := from.MaxCost; cost != nil {
			words += fmt.Sprintf(" at a cost of at most %g", *cost)
		}
		out = append(out, words)
	}
	for _, path := range sortedStrings(e.Has) {
		out = append(out, path+" should "+e.Has[path].describe())
	}
	return out
}
