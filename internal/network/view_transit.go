package network

import (
	"cmp"
	"slices"
	"strings"
)

// MaxTransitLimits is how many "reached within N days" a report offers besides
// any transit time. Each is a copy of every matrix's counts, and a config whose
// expectations guard a dozen promises would otherwise multiply the page by it.
const MaxTransitLimits = 8

// MaxBeyond is how many of the stores a cell reaches only beyond some transit
// limit it names, slowest first; the rest it counts. As many as a per-source
// cell names missing stores (MaxSourceMissing), and for the same reason.
const MaxBeyond = MaxSourceMissing

// defaultTransitLimits are the limits offered whatever the expectations say:
// the next day, the delivery promises that are common, and a working week.
var defaultTransitLimits = []float64{1, 2, 3, 5}

// WithinLimit is a matrix counted at one transit limit.
type WithinLimit struct {
	// Have is, by [peer][profile] as [CoverageMatrix.Cells], how many of the
	// group's stores the source reaches through connections whose transit is at
	// most the limit: [CoverageRow.Reached] for 'fft network coverage
	// --max-transit-days'. Every other store is missing at the limit: the cell's
	// Missing, its Untimed, and the first Have-Within.Have-Untimed of its
	// Beyond.
	Have [][]int `json:"have"`
	// Folds are [CoverageMatrix.Folds] at the limit: a fold of any transit time
	// split where its columns differ within it.
	Folds [][]int `json:"folds,omitempty"`
}

// BeyondStore is a store a cell reaches, but only beyond some transit limit.
// Days is its fastest transit from the cell's sources: the smallest
// maxTransitDays that still reaches it.
type BeyondStore struct {
	Store string  `json:"store"`
	Days  float64 `json:"days"`
}

// transitLimits are the limits a view offers: the defaults and every
// maxTransitDays the expectations use, ascending. Past MaxTransitLimits the
// expectations' own come first, since a team wrote them down; the left-out
// ones are the expectations' that did not fit.
func transitLimits(cfg Config) (offered, leftOut []float64) {
	var named []float64
	for _, exp := range cfg.Expect {
		if d := exp.reach().MaxTransitDays; d != nil {
			named = append(named, *d)
		}
	}
	slices.Sort(named)
	named = slices.Compact(named)
	if len(named) > MaxTransitLimits {
		named, leftOut = named[:MaxTransitLimits], named[MaxTransitLimits:]
	}
	offered = slices.Clone(named)
	for _, d := range defaultTransitLimits {
		if len(offered) < MaxTransitLimits && !slices.Contains(offered, d) {
			offered = append(offered, d)
		}
	}
	slices.Sort(offered)
	return offered, leftOut
}

// withinSets is, by matrix, limit and profile, what the matrix's sources reach
// within the limit: what folding at a limit compares, as foldByReach compares
// what they reach at all.
type withinSets [][][]Bitset

// transitFilter counts every matrix at each transit limit, and fills each
// cell's transit range and the stores it reaches only slowly.
//
// A limit is counted as 'fft network coverage --max-transit-days' counts it:
// through setsReach, which walks connections with eachSourceReach as the
// sourceMatrices do, over the matrix's sources (a kind's matrix: the hubs, the
// suppliers, or all three roles for any source). A store counts as reached
// within the limit when some source reaches it through connections whose
// transit is at most the limit; reach that depends on an item's category or the
// recipient's address does not count, as it does not at any transit time.
//
// kindReach is the kinds' matrices' reach at any transit time, by kind and
// profile, as View worked it out; members are the per-source matrices' sources.
func (n *Network) transitFilter(v *View, cfg Config, r Report, kindReach [][]Bitset, members map[string]Bitset) withinSets {
	if len(v.Coverage) == 0 {
		return nil
	}
	every := r.Roles.Hubs.Clone()
	every.Or(r.Roles.Stores)
	every.Or(r.Roles.Suppliers)
	byKind := map[Kind]Bitset{KindHub: r.Roles.Hubs, KindSupplier: r.Roles.Suppliers, KindAny: every}

	sets := make([]Bitset, len(v.Coverage))
	union := n.empty()
	for mi, m := range v.Coverage {
		if m.Kind != "" {
			sets[mi] = byKind[m.Kind]
		} else {
			sets[mi] = members[m.Source]
		}
		union.Or(sets[mi])
	}
	ceilings := n.transitCeilings(union, nil)
	if len(ceilings) == 0 {
		// No connection has a transit time: every limit would count nothing.
		return nil
	}
	limits, leftOut := transitLimits(cfg)
	v.TransitLimits, v.TransitLimitsLeftOut = limits, leftOut

	// anyReach is each matrix's reach at any transit time, the cells' Have: a
	// store a limit drops was reached, and Have-Within.Have counts them.
	anyReach := make([][]Bitset, len(v.Coverage))
	var perSource []Bitset
	var perSourceAt []int
	for mi, m := range v.Coverage {
		if m.Kind != "" {
			anyReach[mi] = kindReach[mi]
			continue
		}
		perSource = append(perSource, sets[mi])
		perSourceAt = append(perSourceAt, mi)
	}
	for k, got := range n.setsReach(perSource, r.Roles.Stores, r.Profiles, nil) {
		anyReach[perSourceAt[k]] = got
	}

	stores := n.peerStores(r.Peers)
	// Every store the walk meets is in a peer group: InferPeers groups them all.
	groupOf := make([]int, n.Len())
	for g, pg := range r.Peers {
		pg.members.Each(func(i int) { groupOf[i] = g })
	}

	type slow struct {
		i    int
		days float64
	}
	// slower[mi][g][p] are the reached stores whose fastest transit is above
	// the smallest limit: the only ones with a transit time a limit can drop.
	slower := make([][][][]slow, len(v.Coverage))
	within := make(withinSets, len(v.Coverage))
	for mi := range v.Coverage {
		m := &v.Coverage[mi]
		slower[mi] = make([][][]slow, len(r.Peers))
		for g := range slower[mi] {
			slower[mi][g] = make([][]slow, len(r.Profiles))
		}
		within[mi] = make([][]Bitset, len(limits))
		m.Within = make([]WithinLimit, len(limits))
		for li := range limits {
			have := make([][]int, len(r.Peers))
			for g := range have {
				have[g] = make([]int, len(r.Profiles))
			}
			m.Within[li] = WithinLimit{Have: have}
		}
	}

	// Reach only grows with the ceiling, and changes only at one, so walking
	// the ceilings upwards meets every store at its fastest transit, as
	// MeasureCoverage's Transit does; the limits are walked with them, so a
	// limit's count is setsReach's own at that limit.
	points := slices.Concat(ceilings, limits)
	slices.Sort(points)
	points = slices.Compact(points)
	prev := make([][]Bitset, len(v.Coverage))
	for mi := range prev {
		prev[mi] = make([]Bitset, len(r.Profiles))
		for p := range prev[mi] {
			prev[mi][p] = n.empty()
		}
	}
	// The walks at the points are independent; their results are folded in
	// ascending order, as each fold needs the one before. They run a batch of
	// workers(0) at a time and each batch is folded before the next is walked,
	// so only that many results are alive at once, as the serial loop held one:
	// a tenant with hour-grained transit times has hundreds of points.
	batch := max(1, workers(0))
	for lo := 0; lo < len(points); lo += batch {
		hi := min(lo+batch, len(points))
		reachedAt := make([][][]Bitset, hi-lo)
		forEach(hi-lo, func(k int) {
			reachedAt[k] = n.setsReach(sets, r.Roles.Stores, r.Profiles, &points[lo+k])
		})
		for k, reached := range reachedAt {
			d := points[lo+k]
			reachedAt[k] = nil
			li := slices.Index(limits, d)
			for mi := range v.Coverage {
				for p := range r.Profiles {
					// Never more than anyReach: a limit only drops connections, a
					// kind's sources are the ones reachFor files under it (the roles
					// do not overlap), and the targets are the stores, every one of
					// them in a peer group.
					got := reached[mi][p]
					fresh := got.Clone()
					fresh.AndNot(prev[mi][p])
					fresh.Each(func(i int) {
						g := groupOf[i]
						c := &v.Coverage[mi].Cells[g][p]
						if c.Transit == nil {
							c.Transit = &Transit{Min: d}
						}
						c.Transit.Max = d
						if d > limits[0] {
							slower[mi][g][p] = append(slower[mi][g][p], slow{i, d})
						}
					})
					prev[mi][p] = got
					if li >= 0 {
						within[mi][li] = append(within[mi][li], got)
						for g, pg := range r.Peers {
							in := pg.members.Clone()
							in.And(got)
							v.Coverage[mi].Within[li].Have[g][p] = in.Count()
						}
					}
				}
			}
		}
	}

	for mi := range v.Coverage {
		for p := range r.Profiles {
			// What no timed connection reaches, an untimed one did. Every
			// limit drops them, but they are counted, not named: a catch-all
			// connection without a transit time would otherwise name MaxBeyond
			// stores in every cell of every matrix.
			untimed := anyReach[mi][p].Clone()
			untimed.And(stores)
			untimed.AndNot(prev[mi][p])
			untimed.Each(func(i int) { v.Coverage[mi].Cells[groupOf[i]][p].Untimed++ })
		}
		for g, row := range slower[mi] {
			for p, slows := range row {
				// Slowest first, so the stores a limit drops are always the
				// first of the list; as slow as each other, by id.
				slices.SortFunc(slows, func(a, b slow) int {
					return cmp.Or(cmp.Compare(b.days, a.days),
						strings.Compare(n.Facility(a.i).Label(), n.Facility(b.i).Label()))
				})
				c := &v.Coverage[mi].Cells[g][p]
				for _, s := range slows[:min(len(slows), MaxBeyond)] {
					c.Beyond = append(c.Beyond, BeyondStore{Store: v.describe(n, s.i), Days: s.days})
				}
			}
		}
	}
	return within
}

// foldWithin folds each matrix's columns at each transit limit: a fold of any
// transit time, split where its columns reach different stores within the
// limit, or list different stores beyond it. It runs on the finished folds,
// after foldColumns.
func foldWithin(v *View, within withinSets) {
	for mi := range v.Coverage {
		m := &v.Coverage[mi]
		for li := range m.Within {
			w := &m.Within[li]
			var out [][]int
			for _, fold := range m.Folds {
				var split [][]int
				for _, p := range fold {
					k := slices.IndexFunc(split, func(s []int) bool {
						return slices.Equal(within[mi][li][s[0]], within[mi][li][p]) && sameWithin(m.Cells, w.Have, s[0], p)
					})
					if k < 0 {
						split = append(split, []int{p})
						continue
					}
					split[k] = append(split[k], p)
				}
				out = append(out, split...)
			}
			slices.SortFunc(out, func(a, b []int) int { return a[0] - b[0] })
			w.Folds = out
		}
	}
}

// sameWithin says columns a and b list the same stores beyond a limit, with
// the same transit, in every group: foldWithin compared what they reach within
// it, so the counts agree already, but not the days a slow store takes.
func sameWithin(cells [][]Cell, have [][]int, a, b int) bool {
	for g, row := range cells {
		x, y := row[a], row[b]
		if !slices.Equal(x.BeyondAt(have[g][a]), y.BeyondAt(have[g][b])) {
			return false
		}
	}
	return true
}

// BeyondAt is the stores with a transit time that a limit drops from c, given
// how many of the group's stores its sources reach within the limit
// ([WithinLimit.Have]): the first Have-within-Untimed of Beyond, as many as it
// lists. The rest the limit drops are the Untimed.
func (c Cell) BeyondAt(within int) []BeyondStore {
	return c.Beyond[:max(0, min(len(c.Beyond), c.Have-within-c.Untimed))]
}
