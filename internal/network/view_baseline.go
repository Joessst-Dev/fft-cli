package network

// MaxResolvedPerRule is how many resolved findings of one rule a view carries.
// A baseline is a file from wherever CI kept it, and a fix that closes a
// country's gap can resolve thousands at once; the counts stay exact, and
// 'fft network check --baseline' lists every one.
const MaxResolvedPerRule = 200

// ViewBaseline is the view set against an earlier check: what
// 'fft network check --baseline' works out for the same snapshot, config and
// baseline, from the same [Compare].
type ViewBaseline struct {
	// Source names the baseline file as ViewOptions gave it. The file carries
	// no date of its own, and its modification time is the copy's, not the
	// check's, so the name is all the page can say it was compared with.
	Source string         `json:"source"`
	Counts BaselineCounts `json:"counts"`
	// NotCompared and NowSuppressed are the baseline's findings that are
	// neither resolved nor current: their rule did not run in full, or the
	// config now accepts them. 'fft network check --baseline' says both on
	// stderr.
	NotCompared   int `json:"notCompared,omitempty"`
	NowSuppressed int `json:"nowSuppressed,omitempty"`
	// Resolved are the baseline's findings this check no longer makes, as the
	// baseline had them, up to MaxResolvedPerRule of each rule; ResolvedCut
	// counts, by rule, the ones left out.
	Resolved    []ViewFinding  `json:"resolved"`
	ResolvedCut map[string]int `json:"resolvedCut,omitempty"`
}

// viewBaseline compares the check the view was drawn from with the baseline,
// and marks the view with it: each of FindingList new or unchanged, the
// resolved ones listed apart, and each expectation's share of the counts. It
// runs no second check: a report and 'check --baseline' cannot disagree on
// what is new when they compare the same Report.
func (n *Network) viewBaseline(v *View, cfg Config, r Report, opts ViewOptions, describe func(string)) {
	if opts.Baseline == nil {
		return
	}
	c := Compare(r, cfg, opts.Baseline)
	vb := &ViewBaseline{Source: opts.BaselineSource, Counts: c.Counts,
		NotCompared: c.NotCompared, NowSuppressed: c.NowSuppressed, Resolved: []ViewFinding{}}

	// Compare keeps the report's order, and FindingList is that order too.
	for i, f := range c.Findings {
		v.FindingList[i].Baseline = f.Baseline
	}

	kept := map[string]int{}
	for _, f := range c.Resolved {
		if kept[f.Rule] == MaxResolvedPerRule {
			if vb.ResolvedCut == nil {
				vb.ResolvedCut = map[string]int{}
			}
			vb.ResolvedCut[f.Rule]++
			continue
		}
		kept[f.Rule]++
		vb.Resolved = append(vb.Resolved, viewFinding(f))
		// A facility the snapshot still has gets its name on the page, as a
		// current finding's does.
		describe(f.Subject)
		for _, label := range f.Facilities {
			describe(label)
		}
	}
	v.Baseline = vb

	byExp := map[string]*BaselineCounts{}
	count := func(f Finding) *BaselineCounts {
		name, ok := expectationOf(f)
		if !ok {
			return nil
		}
		bc, ok := byExp[name]
		if !ok {
			bc = &BaselineCounts{}
			byExp[name] = bc
		}
		return bc
	}
	for _, f := range c.Findings {
		if bc := count(f.Finding); bc != nil {
			if f.Baseline == BaselineNew {
				bc.New++
			} else {
				bc.Unchanged++
			}
		}
	}
	// Every resolved one, not only the ones Resolved kept: the counts are the
	// comparison's.
	for _, f := range c.Resolved {
		if bc := count(f); bc != nil {
			bc.Resolved++
		}
	}
	for k := range v.Expectations {
		bc := byExp[v.Expectations[k].Name]
		if bc == nil {
			bc = &BaselineCounts{}
		}
		v.Expectations[k].Baseline = bc
	}
}
