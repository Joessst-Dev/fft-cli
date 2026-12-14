package network

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// BaselineFormat is the version of the document `check --baseline -o json`
// prints. Any change to how a finding is keyed (baselineKeys, keysOf) must bump
// it, and must give a bare array, which cannot carry a version, a structural
// tell, or this fft would compare an old array under the new key and call
// everything new and everything old resolved.
const BaselineFormat = 1

// maxBaseline bounds what is read of a baseline. The file is input from
// wherever CI kept it, and a check on a very large network prints a few
// hundred thousand findings at most, well below this.
const maxBaseline = 256 << 20

const (
	// BaselineNew marks a finding the baseline does not hold.
	BaselineNew = "new"
	// BaselineUnchanged marks a finding the baseline already held.
	BaselineUnchanged = "unchanged"
	// BaselineResolved marks a finding of the baseline the check no longer makes.
	BaselineResolved = "resolved"
)

// baselineKeys is the evidence a finding of each rule is told apart by beyond
// its rule, subject and profile: rule and subject alone are not unique (one
// source has a finding per connection, one facility one per expectation). The
// first key is required, and a baseline whose finding lacks it was written by an
// fft that did not record it, so it could only be matched wrongly. It names ids
// the finding already carries, never counts or prose, which move without the
// problem moving.
//
// It is a census over every rule id, like ruleScope: a spec fails while a rule
// is missing, so a rule added later has to decide how its findings are matched.
var baselineKeys = map[string][]string{
	RuleNoSource:     nil,
	RulePeerCoverage: nil,
	// One finding per facility.
	RuleFacilityUngrouped: nil,
	RuleExpect:            {"expectation"},
	RuleConfigDrift:       nil,

	RuleDanglingRef: nil,
	RuleOfflineRef:  nil,
	// The whole group of duplicates, matched id by id (see perElement).
	RuleDuplicateEdge: {"connections"},

	RuleConnectionNeverDelivers: {"connection"},
	RuleConnectionNoCutoff:      {"connection"},
	RuleConnectionCostOutlier:   {"connection"},

	RuleStrategyInUse: nil,
	// Node and condition names repeat inside one strategy, their ids do not.
	RuleStrategyCategory:  {"strategy", "node", "condition", "facility"},
	RuleStrategyInactive:  {"strategy", "node", "condition", "facility"},
	RuleStrategyExpired:   {"strategy", "node", "condition", "facility"},
	RuleStrategyFallback:  {"strategy", "node", "condition", "facility"},
	RuleStrategyNoRating:  {"strategy", "node", "condition", "facility"},
	RuleToolkitHardcodeID: {"strategy"},
}

// perElement names the evidence a finding is matched on one id at a time, so a
// finding stands for several keys. A duplicate group is such a list: it shrinks
// when the owner deletes one copy and grows when another is added, and either is
// the same gap, not a fixed one and a new one.
var perElement = map[string]string{RuleDuplicateEdge: "connections"}

// nameSubject is the strategy rules whose Subject is a display name
// (`Strategy › Node`) that a rename changes, while the ids in baselineKeys name
// the same thing as before. The subject is left out of their key.
var nameSubject = map[string]bool{
	RuleStrategyCategory: true,
	RuleStrategyInactive: true,
	RuleStrategyExpired:  true,
	RuleStrategyFallback: true,
	RuleStrategyNoRating: true,
}

// BaselineError is a baseline that cannot be compared with. It exits 3, like a
// snapshot that cannot be read: the command was fine, its input is not.
type BaselineError struct {
	Path string
	Err  error
	hint string
}

func (e *BaselineError) Error() string { return fmt.Sprintf("read the baseline %s: %v", e.Path, e.Err) }

// Unwrap returns the cause.
func (e *BaselineError) Unwrap() error { return e.Err }

// ExitCode is 3: the input is unusable.
func (e *BaselineError) ExitCode() int { return exitcode.Config }

// Hint says what to do about it.
func (e *BaselineError) Hint() string { return e.hint }

const rerunHint = "Run `fft network check -o json > FILE` again with this fft, and use that file."

func refuse(path string, err error, hint string) error {
	if hint == "" {
		hint = rerunHint
	}
	return &BaselineError{Path: path, Err: err, hint: hint}
}

// Baseline is an earlier check, read to be compared with.
type Baseline struct {
	Path     string
	Findings []Finding
}

// ReadBaseline reads what `fft network check -o json` printed, or what
// `check --baseline -o json` printed, so one comparison can be the next run's
// baseline. A file whose findings cannot be matched reliably is refused rather
// than compared: a comparison that quietly calls everything new, or everything
// resolved, is worse than none.
func ReadBaseline(path string) (*Baseline, error) {
	file, err := os.Open(path) // #nosec G304 -- the file the user named with --baseline
	if errors.Is(err, fs.ErrNotExist) {
		return nil, refuse(path, errors.New("there is no file there"), "Write one first: fft network check -o json > FILE")
	}
	if err != nil {
		return nil, refuse(path, err, "")
	}
	defer func() { _ = file.Close() }()

	raw, err := io.ReadAll(io.LimitReader(file, maxBaseline+1))
	if err != nil {
		return nil, refuse(path, err, "")
	}
	if len(raw) > maxBaseline {
		return nil, refuse(path, fmt.Errorf("it is larger than %d MiB", maxBaseline>>20), "")
	}

	findings, err := decodeBaseline(path, raw)
	if err != nil {
		return nil, err
	}
	if err := validateBaseline(path, findings); err != nil {
		return nil, err
	}
	return &Baseline{Path: path, Findings: findings}, nil
}

func decodeBaseline(path string, raw []byte) ([]Finding, error) {
	raw = bytes.TrimSpace(raw)
	dec := json.NewDecoder(bytes.NewReader(raw))
	// A 64-bit id or a count in the evidence must survive being read back and
	// printed as a resolved finding.
	dec.UseNumber()

	var findings []Finding
	switch {
	case len(raw) > 0 && raw[0] == '[':
		if err := dec.Decode(&findings); err != nil {
			return nil, refuse(path, fmt.Errorf("it is not a list of findings: %w", err), "")
		}
	case len(raw) > 0 && raw[0] == '{':
		var doc struct {
			Format   *int       `json:"baselineFormat"`
			Findings *[]Finding `json:"findings"`
		}
		if err := dec.Decode(&doc); err != nil {
			return nil, refuse(path, fmt.Errorf("it is not a check's document: %w", err), "")
		}
		switch {
		case doc.Format == nil:
			return nil, refuse(path, errors.New("it is an object without a baselineFormat, so not a check's output"), "")
		case *doc.Format > BaselineFormat:
			return nil, refuse(path, fmt.Errorf("it is baseline format %d, and this fft reads up to %d", *doc.Format, BaselineFormat),
				"It was written by a newer fft: upgrade, or re-run the check with this one: fft network check -o json > FILE")
		case *doc.Format != BaselineFormat:
			return nil, refuse(path, fmt.Errorf("it is baseline format %d, which this fft does not read", *doc.Format), "")
		case doc.Findings == nil:
			return nil, refuse(path, errors.New("it has no findings"), "")
		}
		findings = *doc.Findings
	default:
		return nil, refuse(path, errors.New("it is not JSON, nor what fft network check -o json prints"), "")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, refuse(path, errors.New("there is more in it after the findings"), "")
	}
	return findings, nil
}

// validateBaseline refuses the findings it cannot key: ones with no rule or
// subject, of a rule this fft does not know (renamed, removed, or newer: all
// its findings would read as resolved), or lacking the evidence the rule's key
// needs.
func validateBaseline(path string, findings []Finding) error {
	for i, finding := range findings {
		switch {
		case finding.Rule == "":
			return refuse(path, fmt.Errorf("finding %d has no rule", i+1), "")
		case finding.Subject == "":
			return refuse(path, fmt.Errorf("finding %d (%s) has no subject", i+1, finding.Rule), "")
		}
		keys, known := baselineKeys[finding.Rule]
		if !known {
			return refuse(path, fmt.Errorf("finding %d is of the rule %q, which this fft does not know", i+1, finding.Rule), "")
		}
		if len(keys) > 0 && finding.Evidence[keys[0]] == nil {
			return refuse(path, fmt.Errorf("finding %d (%s %s) has no evidence.%s, which fft needs to match it",
				i+1, finding.Rule, finding.Subject, keys[0]), "")
		}
	}
	return nil
}

// evidenceKey is a piece of evidence as text, the same whether the finding was
// just made (a []string, an int) or read back from JSON (a []any, a
// json.Number): the round trip must not change a finding's key.
func evidenceKey(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case json.Number:
		return typed.String()
	case []string:
		return strings.Join(typed, ",")
	case []any:
		parts := make([]string, len(typed))
		for i, element := range typed {
			parts[i] = evidenceKey(element)
		}
		return strings.Join(parts, ",")
	default:
		return fmt.Sprint(typed)
	}
}

// keysOf is how a finding is matched: its rule, its subject (unless a rename
// would move it), what its rule tells findings apart by, and one order profile
// each. A finding for several profiles has a key for each, so a gap that spreads
// to another profile is news; a list matched per element (perElement) has one
// key for each id likewise.
func keysOf(finding Finding) []string {
	each := perElement[finding.Rule]
	elements := []string{""}
	disc := make([]string, 0, len(baselineKeys[finding.Rule])+1)
	slot := -1
	for i, key := range baselineKeys[finding.Rule] {
		if key != each {
			disc = append(disc, evidenceKey(finding.Evidence[key]))
			continue
		}
		slot = i
		// Sorted: the API's list order must not matter either.
		if parts := evidenceParts(finding.Evidence[key]); len(parts) > 0 {
			elements = slices.Sorted(slices.Values(parts))
		}
		disc = append(disc, "")
	}
	if finding.Rule == RuleExpect {
		// An expectation can fail a facility three ways under one rule, subject,
		// expectation and profile: its fields (has), too little reach (atLeast) or
		// too much (atMost). Fixing one must not read as fixing another, and a
		// facility that was under-reached and is now over-reached is a different
		// problem, not an unchanged one. Only a has finding carries evidence.has,
		// and only the upper bound's carries evidence.max.
		kind := "atLeast"
		switch {
		case finding.Evidence["has"] != nil:
			kind = "has"
		case finding.Evidence["max"] != nil:
			kind = "atMost"
		}
		disc = append(disc, kind)
	}
	subject := finding.Subject
	if nameSubject[finding.Rule] {
		subject = ""
	}
	profiles := finding.Profiles
	if len(profiles) == 0 {
		profiles = []string{""}
	}

	var keys []string
	for _, element := range elements {
		if slot >= 0 {
			disc[slot] = element
		}
		prefix := finding.Rule + "\x00" + subject + "\x00" + strings.Join(disc, "\x1f") + "\x00"
		for _, profile := range profiles {
			keys = append(keys, prefix+profile)
		}
	}
	return keys
}

// evidenceParts is a list in evidence as its elements, whatever the round trip
// through JSON made of it.
func evidenceParts(value any) []string {
	switch typed := value.(type) {
	case nil:
		return nil
	case []string:
		return slices.Clone(typed)
	case []any:
		out := make([]string, len(typed))
		for i, element := range typed {
			out[i] = evidenceKey(element)
		}
		return out
	default:
		return []string{evidenceKey(typed)}
	}
}

// ComparedFinding is a current finding and what the baseline says of it.
type ComparedFinding struct {
	Finding  `yaml:",inline"`
	Baseline string `json:"baseline" yaml:"baseline"`
}

// BaselineCounts is how many findings fell in each group.
type BaselineCounts struct {
	New       int `json:"new" yaml:"new"`
	Unchanged int `json:"unchanged" yaml:"unchanged"`
	Resolved  int `json:"resolved" yaml:"resolved"`
}

// Comparison is a check set against a baseline.
type Comparison struct {
	Format int `json:"baselineFormat" yaml:"baselineFormat"`
	// Findings are every current finding, new and unchanged, in the report's order.
	Findings []ComparedFinding `json:"findings" yaml:"findings"`
	// Resolved are the baseline's own findings that the check no longer makes.
	Resolved []Finding      `json:"resolved" yaml:"resolved"`
	Counts   BaselineCounts `json:"counts" yaml:"counts"`

	// NotCompared is how many findings of the baseline were left out because
	// their rule did not run over the whole network this time, and NowSuppressed
	// how many the config now accepts. Neither is resolved; stderr says so.
	NotCompared   int `json:"-" yaml:"-"`
	NowSuppressed int `json:"-" yaml:"-"`
}

// Compare sets the report against the baseline.
//
// A baseline finding is resolved only if its rule ran in full: one the config
// did not select, one the snapshot could not run (skipped), one that ran on part
// of the network, or the drift rule without a config file would otherwise make
// every finding of it look fixed. A rule that did not run found nothing, and
// that is not the same as clean.
func Compare(report Report, config Config, baseline *Baseline) Comparison {
	held := map[string]bool{}
	for _, finding := range baseline.Findings {
		for _, key := range keysOf(finding) {
			held[key] = true
		}
	}
	current := map[string]bool{}
	for _, finding := range report.Findings {
		for _, key := range keysOf(finding) {
			current[key] = true
		}
	}
	suppressed := map[string]bool{}
	for _, finding := range report.Suppressed {
		for _, key := range keysOf(finding) {
			suppressed[key] = true
		}
	}

	comparison := Comparison{Format: BaselineFormat, Findings: make([]ComparedFinding, 0, len(report.Findings)),
		Resolved: make([]Finding, 0)}
	for _, finding := range report.Findings {
		status := BaselineUnchanged
		if !slices.ContainsFunc(keysOf(finding), func(key string) bool { return !held[key] }) {
			comparison.Counts.Unchanged++
		} else {
			status = BaselineNew
			comparison.Counts.New++
		}
		comparison.Findings = append(comparison.Findings, ComparedFinding{Finding: finding, Baseline: status})
	}

	for _, finding := range baseline.Findings {
		if !ranInFull(finding, report, config) {
			comparison.NotCompared++
			continue
		}
		keys := keysOf(finding)
		switch {
		case slices.ContainsFunc(keys, func(key string) bool { return current[key] }):
		case slices.ContainsFunc(keys, func(key string) bool { return suppressed[key] }):
			comparison.NowSuppressed++
		default:
			comparison.Resolved = append(comparison.Resolved, finding)
			comparison.Counts.Resolved++
		}
	}
	return comparison
}

// ranInFull reports whether this check could have made finding again, had the problem
// still been there.
func ranInFull(finding Finding, report Report, config Config) bool {
	if len(config.Rules) > 0 && !slices.Contains(config.Rules, finding.Rule) {
		return false
	}
	if finding.Rule == RuleConfigDrift && !config.FromFile {
		return false
	}
	// A strategy this check could not read was judged by none of its tree rules,
	// whichever rule the stand-in finding is filed under.
	if slices.Contains(strategyTreeRules, finding.Rule) {
		id := evidenceKey(finding.Evidence["strategy"])
		if slices.ContainsFunc(slices.Concat(report.Findings, report.Suppressed), func(other Finding) bool {
			unreadable, ok := unreadableStrategy(other)
			return ok && unreadable == id
		}) {
			return false
		}
	}
	expectation := ""
	if finding.Rule == RuleExpect {
		expectation = evidenceKey(finding.Evidence["expectation"])
	}
	// A skip names a rule id, with a qualifier for part of it ("peer-coverage
	// (hub)"), or an expectation by its name.
	return !slices.ContainsFunc(report.Skipped, func(skipped Skipped) bool {
		return skipped.Rule == finding.Rule || strings.HasPrefix(skipped.Rule, finding.Rule+" (") ||
			(expectation != "" && skipped.Rule == expectation)
	})
}
