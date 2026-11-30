package network

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// RuleFacilityUngrouped reports an online store that is in no facility group
// while most of its peers are. A connection that targets a group never reaches
// such a store, which peer-coverage shows only indirectly, as "no hub reaches
// it"; this states the cause. The id lives here, with the rule, as the
// connection rules' and the strategy rules' do.
const RuleFacilityUngrouped = "facility-ungrouped"

// groupLabel names a group the way a person wrote it down: by its tenant id
// when it has one, as Facility.Label does.
func groupLabel(g Group) string {
	return cmp.Or(g.TenantID, g.ID)
}

// ungrouped reports every store of a peer group that is in no facility group,
// when the group is large enough to compare and most of it is grouped, using
// the same thresholds as peer-coverage.
func (n *Network) ungrouped(cfg Config, r Report) []Finding {
	// n.groups keys a group by both its id and its tenant id, so the snapshot's
	// groups are walked, not the map: each group would count twice.
	grouped := n.empty()
	for _, g := range n.snap.Groups {
		grouped.Or(n.groups[g.ID])
	}

	var out []Finding
	for _, pg := range r.Peers {
		in := pg.members.Clone()
		in.And(grouped)
		have := in.Count()
		// Nothing grouped is a peer group that never uses groups, which leaves
		// nothing to compare a store with; saying so for every store would be noise.
		if have == 0 || pg.Size < cfg.PeerMinSize || have == pg.Size ||
			float64(have)/float64(pg.Size) < cfg.PeerShare {
			continue
		}

		peers := n.peersInGroups(pg)
		pct := share(have, pg.Size)
		missing := pg.members.Clone()
		missing.AndNot(grouped)
		missing.Each(func(i int) {
			f := n.Facility(i)
			out = append(out, Finding{
				Rule:       RuleFacilityUngrouped,
				Subject:    f.Label(),
				Facilities: []string{f.Label()},
				Detail:     fmt.Sprintf("it is in no facility group, though %s of its peers in %s are in one", pct, pg.Key),
				Evidence: map[string]any{
					"peerGroup":     pg.Key,
					"peerShare":     pct,
					"groups":        []string{},
					"peersInGroups": peers,
				},
				Next: "Add it to a group its peers are in (see peersInGroups), or confirm it is kept out on purpose: " +
					"membership is the facility group's facilityRefs, changed with `fft api facilityGroupAction`, " +
					"never by updating the facility.",
			})
		})
	}
	return out
}

// peersInGroups counts, for each group, how many of a peer group's stores are in
// it, keeping the maxEvidence largest: a network can have hundreds of groups.
func (n *Network) peersInGroups(pg PeerGroup) map[string]int {
	type count struct {
		label string
		n     int
	}
	var counts []count
	for _, g := range n.snap.Groups {
		in := pg.members.Clone()
		in.And(n.groups[g.ID])
		if c := in.Count(); c > 0 {
			counts = append(counts, count{groupLabel(g), c})
		}
	}
	slices.SortFunc(counts, func(a, b count) int {
		return cmp.Or(cmp.Compare(b.n, a.n), strings.Compare(a.label, b.label))
	})
	if len(counts) > maxEvidence {
		counts = counts[:maxEvidence]
	}
	out := make(map[string]int, len(counts))
	for _, c := range counts {
		out[c.label] = c.n
	}
	return out
}
