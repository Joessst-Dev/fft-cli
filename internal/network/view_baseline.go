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
func (n *Network) viewBaseline(view *View, config Config, report Report, opts ViewOptions, describe func(string)) {
	if opts.Baseline == nil {
		return
	}
	comparison := Compare(report, config, opts.Baseline)
	result := &ViewBaseline{Source: opts.BaselineSource, Counts: comparison.Counts,
		NotCompared: comparison.NotCompared, NowSuppressed: comparison.NowSuppressed, Resolved: []ViewFinding{}}

	// Compare keeps the report's order, and FindingList is that order too.
	for i, finding := range comparison.Findings {
		view.FindingList[i].Baseline = finding.Baseline
	}

	result.addResolved(comparison.Resolved, describe)
	view.Baseline = result

	byExp := countsByExpectation(comparison)
	for index := range view.Expectations {
		counts := byExp[view.Expectations[index].Name]
		if counts == nil {
			counts = &BaselineCounts{}
		}
		view.Expectations[index].Baseline = counts
	}
}

// addResolved lists the resolved findings, up to MaxResolvedPerRule of each
// rule, and counts the rest.
func (vb *ViewBaseline) addResolved(resolved []Finding, describe func(string)) {
	kept := map[string]int{}
	for _, finding := range resolved {
		if kept[finding.Rule] == MaxResolvedPerRule {
			vb.cutResolved(finding.Rule)
			continue
		}
		kept[finding.Rule]++
		vb.Resolved = append(vb.Resolved, viewFinding(finding))
		// A facility the snapshot still has gets its name on the page, as a
		// current finding's does.
		describe(finding.Subject)
		for _, label := range finding.Facilities {
			describe(label)
		}
	}
}

// countsByExpectation is the comparison's counts, split by the expectation
// each finding is about.
func countsByExpectation(comparison Comparison) map[string]*BaselineCounts {
	byExp := map[string]*BaselineCounts{}
	count := func(finding Finding) *BaselineCounts {
		name, ok := expectationOf(finding)
		if !ok {
			return nil
		}
		counts, ok := byExp[name]
		if !ok {
			counts = &BaselineCounts{}
			byExp[name] = counts
		}
		return counts
	}
	for _, finding := range comparison.Findings {
		counts := count(finding.Finding)
		if counts == nil {
			continue
		}
		if finding.Baseline == BaselineNew {
			counts.New++
		} else {
			counts.Unchanged++
		}
	}
	// Every resolved one, not only the ones Resolved kept: the counts are the
	// comparison's.
	for _, finding := range comparison.Resolved {
		if counts := count(finding); counts != nil {
			counts.Resolved++
		}
	}
	return byExp
}

// cutResolved counts a resolved finding of rule that Resolved has no room for.
func (vb *ViewBaseline) cutResolved(rule string) {
	if vb.ResolvedCut == nil {
		vb.ResolvedCut = map[string]int{}
	}
	vb.ResolvedCut[rule]++
}
