package network

import (
	"cmp"
	"encoding/binary"
	"maps"
	"slices"
	"strings"

	"github.com/Joessst-Dev/fft-cli/internal/shellquote"
)

// The blocks of a report's source picker, as [CoverageMatrix.Group] names them.
const (
	SourceGroupKinds        = "kinds"
	SourceGroupHubs         = "hubs"
	SourceGroupRoles        = "roles"
	SourceGroupExpectations = "expectations"
)

// MaxSourceMatrices is how many per-source matrices a view carries besides the
// kinds'. Each is a matrix of the whole network, and a tenant with a hundred
// hubs would otherwise get a page of hundreds of megabytes.
const MaxSourceMatrices = 50

// MaxSourceMissing is how many unreached stores a per-source cell names. A hub
// that serves one country misses every other country's stores, in every
// column: on 40 groups and 10 kinds of order, fifty matrices of MaxMissing
// names each would be some 60 MB for a browser to load, and of this many about
// 6 MB. 'fft network coverage --from <source> --missing' lists them all.
const MaxSourceMissing = 20

// kindLabels are what a report calls the matrix of a kind of source.
var kindLabels = map[Kind]string{KindHub: "Hubs", KindSupplier: "Suppliers", KindAny: "Any source"}

// viewSource is one per-source matrix to be: who is in it, and what it is called.
type viewSource struct {
	key, label, group string
	// from is the 'coverage --from' argument that counts this source, or empty
	// when it has no portable spelling.
	from    string
	members Bitset
	// named says the matrix lists its members: a role or a set, where a hub is
	// its own label.
	named bool
	// aliases are the keys of the other expectations that share this set.
	aliases []string
}

// sourceMatrices adds a matrix per hub, per custom role and per set of sources
// an expectation names, up to MaxSourceMatrices of them.
//
// They are counted as 'fft network coverage --from' counts, through the same
// eachSourceReach walk MeasureCoverage takes, over the check's profiles and the
// report's peer groups, which are MeasureCoverage's groups for the stores by the
// config's peers.by. A matrix of several sources counts a store as reached when
// some member reaches it, as the kinds' matrices do: that is what an
// expectation's atLeast: 1 asks, and a store missing there is missing from
// every member's own coverage rows. Two things follow from walking connections
// as reachableFrom does: reach that depends on an item's category or the
// recipient's address does not count (Conditional stays zero), and a source is
// not its own source, so a store in the set is reached only if another member
// reaches it, as the expectation would report it.
//
// It returns the members of each matrix it adds, by CoverageMatrix.Source.
func (n *Network) sourceMatrices(v *View, cfg Config, r Report, flags flagIndex) map[string]Bitset {
	all := n.viewSources(cfg, r.Roles)

	// A source whose connections the crawl did not read would show "reaches
	// nothing" for lack of data, so it gets no matrix, as a kind's column does.
	var sources []viewSource
	for _, s := range all {
		if n.unreadIn(s.members) > 0 {
			v.SourcesUnread = append(v.SourcesUnread, s.leftOut())
			continue
		}
		sources = append(sources, s)
	}
	// The cap keeps the sources a team named first: the sets its expectations
	// guard, then its roles, and only then the hubs, which a large network has
	// dozens of.
	priority := map[string]int{SourceGroupExpectations: 0, SourceGroupRoles: 1, SourceGroupHubs: 2}
	byPriority := slices.Clone(sources)
	slices.SortStableFunc(byPriority, func(a, b viewSource) int { return cmp.Compare(priority[a.group], priority[b.group]) })
	kept := map[string]bool{}
	for k, s := range byPriority {
		if k < MaxSourceMatrices {
			kept[s.key] = true
		} else {
			v.SourcesOmitted = append(v.SourcesOmitted, s.leftOut())
		}
	}
	sources = slices.DeleteFunc(sources, func(s viewSource) bool { return !kept[s.key] })
	if len(sources) == 0 {
		return nil
	}

	sets := make([]Bitset, len(sources))
	for s, src := range sources {
		sets[s] = src.members
	}
	reached := n.setsReach(sets, r.Roles.Stores, r.Profiles, nil)

	stores := n.peerStores(r.Peers)
	for s, src := range sources {
		m := CoverageMatrix{Source: src.key, Label: src.label, Group: src.group, From: src.from, Cells: make([][]Cell, len(r.Peers))}
		hit := flags.hits(src.members, src.key, src.aliases...)
		if src.named {
			m.SourceCount = src.members.Count()
			m.Sources = make([]string, 0, min(m.SourceCount, MaxBundleSources))
			src.members.Each(func(i int) { m.Sources = append(m.Sources, n.Facility(i).Label()) })
			slices.Sort(m.Sources)
			m.Sources = m.Sources[:min(len(m.Sources), MaxBundleSources)]
		}
		for gi, pg := range r.Peers {
			m.Cells[gi] = make([]Cell, len(r.Profiles))
			for pi, pc := range r.Profiles {
				profile := pc.Profile.String()
				missing := pg.members.Clone()
				missing.AndNot(reached[s][pi])
				c := &m.Cells[gi][pi]
				c.Have = pg.Size - missing.Count()
				var idx []int
				missing.Each(func(i int) { idx = append(idx, i) })
				// Sorted before the cap, so the names are the first of what
				// 'fft network coverage --missing' lists.
				slices.SortFunc(idx, func(a, b int) int { return strings.Compare(n.Facility(a).Label(), n.Facility(b).Label()) })
				for _, i := range idx {
					flags.count(c, hit, n.Facility(i).Label(), profile)
				}
				for k, i := range idx {
					if k == MaxSourceMissing {
						c.More = len(idx) - k
						break
					}
					c.Missing = append(c.Missing, v.describe(n, i))
				}
			}
		}
		m.Folds = foldByReach(reached[s], stores)
		v.Coverage = append(v.Coverage, m)
	}
	members := make(map[string]Bitset, len(sources))
	for _, src := range sources {
		members[src.key] = src.members
	}
	return members
}

// viewSources are the per-source matrices a view could carry, in the order the
// page shows them: each hub when there is more than one (one hub is the hubs'
// matrix), each custom role, then each distinct set of sources the
// expectations' reachableFrom names by selector. An expectation that names a
// role is that role's matrix. Expectations that name the same facilities share
// one matrix, called by all their names.
func (n *Network) viewSources(cfg Config, roles Roles) []viewSource {
	var out []viewSource
	if roles.Hubs.Count() > 1 {
		var hubs []viewSource
		roles.Hubs.Each(func(i int) {
			set := n.empty()
			set.Set(i)
			label := n.Facility(i).Label()
			hubs = append(hubs, viewSource{key: "hub:" + label, label: label, group: SourceGroupHubs,
				from: fromArg(fromItem{label, fromFacility}), members: set})
		})
		slices.SortFunc(hubs, func(a, b viewSource) int { return strings.Compare(a.label, b.label) })
		out = append(out, hubs...)
	}
	for _, name := range roles.CustomNames() {
		out = append(out, viewSource{key: "role:" + name, label: name, group: SourceGroupRoles,
			from: fromArg(fromItem{"role:" + name, fromRole}), members: roles.Custom[name], named: true})
	}

	bySet := map[string]int{}
	for _, exp := range cfg.Expect {
		rf := exp.ReachableFrom
		if !rf.given() || !rf.namesSet() {
			continue
		}
		// Validate refuses a selector coverageSources cannot read, so only a
		// config built in code gets an error here, and its expectation is
		// reported by the check already.
		set, _, err := n.coverageSources(rf.end(), roles)
		if err != nil {
			continue
		}
		key := setKey(set)
		if k, ok := bySet[key]; ok {
			out[k].label += ", " + exp.Name
			out[k].aliases = append(out[k].aliases, "expect:"+exp.Name)
			continue
		}
		bySet[key] = len(out)
		out = append(out, viewSource{key: "expect:" + exp.Name, label: exp.Name, group: SourceGroupExpectations,
			from: fromArg(selectorItems(rf.end())...), members: set, named: true})
	}
	return out
}

func (s viewSource) leftOut() LeftOutSource {
	return LeftOutSource{Label: s.label, Group: s.group, From: s.from}
}

// fromItem is one item of a --from argument, and what it is meant to read back
// as. --from splits on commas, trims blanks, and takes any item with a role: or
// type: prefix, or an =, for a selector, so a facility id spelled like one cannot
// be named: a hint that named it would measure something else without a word.
type fromItem struct{ text, kind string }

const (
	fromFacility = "facility"
	fromRole     = "role"
	fromType     = "type"
	fromWhere    = "where"
)

// selectorItems spells a selector the way 'coverage --from' reads it.
func selectorItems(e ConnectionEnd) []fromItem {
	var items []fromItem
	if e.Type != "" {
		items = append(items, fromItem{"type:" + e.Type, fromType})
	}
	for _, field := range slices.Sorted(maps.Keys(e.Where)) {
		items = append(items, fromItem{field + "=" + e.Where[field], fromWhere})
	}
	for _, id := range e.Facilities {
		items = append(items, fromItem{id, fromFacility})
	}
	return items
}

// fromArg is items as one shell-quoted --from argument, or "" when some item
// would not be read back as what it is, or has no portable spelling. Not naming
// a source is the honest answer there; the page and stderr say how to name it.
func fromArg(items ...fromItem) string {
	if len(items) == 0 {
		return ""
	}
	texts := make([]string, len(items))
	for i, it := range items {
		if it.text == "" || strings.TrimSpace(it.text) != it.text || strings.Contains(it.text, ",") {
			return ""
		}
		_, isRole := strings.CutPrefix(it.text, "role:")
		isType := strings.HasPrefix(it.text, "type:")
		field, value, isWhere := strings.Cut(it.text, "=")
		var ok bool
		switch it.kind {
		case fromFacility:
			ok = !isRole && !isType && !isWhere
		case fromRole:
			ok = isRole && len(it.text) > len("role:")
		case fromType:
			ok = isType && len(it.text) > len("type:")
		case fromWhere:
			ok = !isRole && !isType && isWhere && field != "" && value != ""
		}
		if !ok {
			return ""
		}
		texts[i] = it.text
	}
	arg, portable := shellquote.Quote(strings.Join(texts, ","))
	if !portable {
		return ""
	}
	return arg
}

// setsReach is, for each set of sources and each profile, what some member of
// the set reaches among targets, walking connections as eachSourceReach does
// for reachableFrom: only those within maxDays when it is set. A source is
// never its own source, so a member is reached only if another member reaches
// it.
func (n *Network) setsReach(sets []Bitset, targets Bitset, profiles []ProfileCount, maxDays *float64) [][]Bitset {
	union := n.empty()
	for _, s := range sets {
		union.Or(s)
	}
	reached := make([][]Bitset, len(sets))
	for s := range reached {
		reached[s] = make([]Bitset, len(profiles))
		for p := range reached[s] {
			reached[s][p] = n.empty()
		}
	}
	n.eachSourceReach(union, targets, profiles, maxDays, nil, func(src, p int, got Bitset) {
		for s := range sets {
			if !sets[s].Has(src) {
				continue
			}
			acc := reached[s][p]
			had := acc.Has(src)
			acc.Or(got)
			// A source is never its own source; another member may still reach it.
			if !had && got.Has(src) {
				acc[src/64] &^= 1 << (uint(src) % 64)
			}
		}
	})
	return reached
}

// setKey is a set as a map key.
func setKey(b Bitset) string {
	k := make([]byte, 0, 8*len(b))
	for _, w := range b {
		k = binary.LittleEndian.AppendUint64(k, w)
	}
	return string(k)
}

// describe adds the facility at i to the view's facilities, once, and is its
// label.
func (v *View) describe(n *Network, i int) string {
	f := n.Facility(i)
	if _, ok := v.Facilities[f.Label()]; ok {
		return f.Label()
	}
	arg, portable := shellquote.Quote(f.Label())
	v.Facilities[f.Label()] = ViewFacility{
		Name: f.Name, Type: f.Type, Status: f.Status, Country: f.Country,
		ReachArg: arg, Unportable: !portable,
	}
	return f.Label()
}
