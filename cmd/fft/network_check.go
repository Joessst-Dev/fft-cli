package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

const networkCheckLong = `Find the routing gaps in a network snapshot.

It reads the snapshot 'fft network snapshot' wrote and sends no request, so it
runs in CI, offline, and as often as you like against the same data.

  fft network check
  fft network check --rule no-source --rule peer-coverage
  fft network check -o json | jq -r '.[] | select(.rule == "peer-coverage") | .subject'

On a network with known gaps, keep one run and report only what changed since:

  fft network check -o json > check.json
  fft network check --baseline check.json

The rules:

  no-source           a store no online source reaches, for some kind of order
  peer-coverage       a store no hub (or supplier) reaches, although one reaches at
                      least 90% of the stores in its country (groups of 10 or more)
  facility-ungrouped  a store in no facility group, although at least 90% of the
                      stores in its country are in one (groups of 10 or more)
  dangling-ref        a target, exclusion or context value that names a facility,
                      group or tag value the network does not have
  offline-ref         an offline facility that connections still lead to
  duplicate-edge      connections of one source that are the same connection

With fft-network.yaml, also:

  expect          a facility fewer sources reach than the file declares
  config-drift    the network has moved away from what the file pins

And on the routing strategy in use:

  strategy-in-use       no strategy in use, or more than one
  strategy-category     a node's categoryRef names no node config category
  strategy-inactive     an inactive condition or node with nodes below it
  strategy-expired      a node or condition whose time frames have all ended
  strategy-fallback     a fallback facility that is missing or offline
  strategy-no-rating    a path whose merged config has no active rating
  toolkit-hardcoded-id  a facility id in a toolkit rule that names nothing

And on what each connection says beyond where it leads:

  connection-never-delivers  recurring non-delivery weekdays that cover all seven
                             days for some country
  connection-no-cutoff       no cut-off time on any day, though at least 80% of the
                             other connections of its kind of source to the same
                             type of target have one (5 or more peers)
  connection-cost-outlier    a fallback cost of zero, or more than 5x above or below
                             the median of its peers' (same kind of source, same
                             target, same currency; 5 or more peers)

A snapshot taken before fft read these fields cannot be judged by them: the three
rules are skipped, stderr names them, and 'fft network snapshot' takes a new one.

A kind of order is the tags it carries, as far as any connection reads them,
taken from the orders the snapshot's decision logs routed. Hubs are the facilities
whose connections reach far more facilities than anybody else's, unless all of
that reach comes through one connection much slower than the hubs': such a
fallback catch-all is set aside, and stderr says which and why. What the check
decided about both is printed on stderr, with how many of each country's stores a
hub and a supplier reach: a gap most of a country shares is no outlier, and only
that line shows it.

stdout carries the findings and nothing else; -o json adds each one's evidence
and next step. Exit 0 means no problems; exit 11 means the check ran and found
some. Fixing a gap is a change to the network, and that is its owner's decision.

With --baseline, stdout carries the new findings and the resolved ones, and
stderr counts the unchanged. A finding is the same as the baseline's by its rule,
its subject and its order profile, and by the connection, expectation or
strategy node where the rule has several per subject (a strategy by its ids, so
a rename is not news; a duplicate group by each connection id); its text and
counts may change. Exit 11 means a new finding, whatever else is open; --fail-on any
brings back exit 11 for any finding. -o json prints one document, with each
finding marked new or unchanged and the resolved ones listed apart, which is
also readable as the next baseline. A baseline written by an fft that kept less
cannot be matched, and is refused with exit 3.`

func newNetworkCheckCmd(deps *Deps) *cobra.Command {
	var opts networkCheckOptions

	cmd := &cobra.Command{
		Use:   "check",
		Short: "Find the routing gaps in a network snapshot",
		Long:  networkCheckLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(cmd *cobra.Command, _ []string) error {
			return runNetworkCheck(cmd, deps, &opts)
		},
	}

	opts.cpuProfile = cpuProfileFlag(cmd)
	flags := cmd.Flags()
	flags.StringVar(&opts.snapshotFlag, "snapshot", "", "Read this snapshot instead of the project's file in the cache directory")
	flags.StringVar(&opts.configPath, "config", network.DefaultConfigFile,
		"The config file; when it is the default and does not exist, the check infers everything")
	flags.StringArrayVar(&opts.rules, "rule", nil, "Run only this rule (repeatable): "+strings.Join(network.RuleIDs(), ", "))
	registerEnumCompletion(cmd, "rule", network.RuleIDs())
	flags.StringVar(&opts.baseline, "baseline", "",
		"Compare with the output of an earlier check, and report only what changed")
	flags.StringVar(&opts.show, "baseline-show", "", "With --baseline, also list the findings that did not change: unchanged")
	registerEnumCompletion(cmd, "baseline-show", []string{baselineShowUnchanged})
	flags.StringVar(&opts.failOn, "fail-on", failOnNew, "With --baseline, exit 11 for: new (a new finding) or any (any finding)")
	registerEnumCompletion(cmd, "fail-on", []string{failOnNew, failOnAny})

	return cmd
}

// networkCheckOptions holds the flags of fft network check.
type networkCheckOptions struct {
	snapshotFlag string
	configPath   string
	rules        []string
	baseline     string
	show         string
	failOn       string
	cpuProfile   *string
}

// runNetworkCheck is fft network check once its flags are parsed.
func runNetworkCheck(cmd *cobra.Command, deps *Deps, opts *networkCheckOptions) error {
	if err := validateBaselineFlags(cmd, opts.baseline, opts.show, opts.failOn); err != nil {
		return err
	}
	if err := checkRuleIDs(opts.rules); err != nil {
		return err
	}

	stop, err := startCPUProfile(deps, *opts.cpuProfile)
	if err != nil {
		return err
	}
	defer stop()

	// Read before the check: a baseline that cannot be matched fails
	// at once, not after the work.
	var base *network.Baseline
	if opts.baseline != "" {
		if base, err = network.ReadBaseline(opts.baseline); err != nil {
			return err
		}
	}

	path, err := snapshotPath(deps, opts.snapshotFlag)
	if err != nil {
		return err
	}
	snapshot, err := network.Load(path)
	if err != nil {
		return err
	}
	graph := network.New(snapshot)

	networkConfig := network.DefaultConfig()
	loaded, err := loadNetworkConfig(opts.configPath, cmd.Flags().Changed("config"), graph)
	if err != nil {
		return err
	}
	if loaded != nil {
		networkConfig = loaded.Settings(time.Now())
		describeConfig(deps, loaded, graph)
	}
	if len(opts.rules) > 0 {
		networkConfig.Rules = opts.rules
	}
	report := graph.Check(networkConfig)

	describeCheck(deps, path, graph, networkConfig, report)
	describeSkipped(deps, report.Skipped)
	if base != nil {
		return renderComparison(deps, report, network.Compare(report, networkConfig, base), base.Path, opts.show, opts.failOn)
	}
	return renderFindings(deps, report)
}

// checkRuleIDs refuses a --rule that names no rule.
func checkRuleIDs(rules []string) error {
	for _, rule := range rules {
		if !slices.Contains(network.RuleIDs(), rule) {
			return exitcode.UsageError{Err: fmt.Errorf("unknown --rule %q: want one of %s",
				rule, strings.Join(network.RuleIDs(), ", "))}
		}
	}
	return nil
}

const (
	baselineShowUnchanged = "unchanged"
	failOnNew             = "new"
	failOnAny             = "any"
)

// validateBaselineFlags refuses what could only be a mistake before any work is
// done: a value that is no choice, or an option about a baseline without one,
// which would read as a comparison that was never made.
func validateBaselineFlags(cmd *cobra.Command, baseline, show, failOn string) error {
	if show != "" && show != baselineShowUnchanged {
		return exitcode.UsageError{Err: fmt.Errorf("unknown --baseline-show %q: want %s", show, baselineShowUnchanged)}
	}
	if failOn != failOnNew && failOn != failOnAny {
		return exitcode.UsageError{Err: fmt.Errorf("unknown --fail-on %q: want %s or %s", failOn, failOnNew, failOnAny)}
	}
	if baseline != "" {
		return nil
	}
	for _, name := range []string{"baseline-show", "fail-on"} {
		if cmd.Flags().Changed(name) {
			return exitcode.UsageError{Err: fmt.Errorf("--%s compares with an earlier check: name one with --baseline", name)}
		}
	}
	return nil
}

// snapshotPath is --snapshot, or the active project's snapshot. Naming a file
// needs no project at all, which is what lets CI check a snapshot it was handed.
func snapshotPath(deps *Deps, flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	project, err := deps.ActiveProject()
	if err != nil {
		return "", err
	}
	return defaultSnapshotPath(deps, network.Source{Project: project.Name, BaseURL: project.BaseURL})
}

// loadNetworkConfig reads the config file and resolves what it names by tenant
// id against the snapshot graph. The default file is optional — a check without one
// infers everything — but one named with --config must exist: a CI job that
// points at a file which is not there is misconfigured, and quietly checking
// without it would pass gaps the file exists to catch.
//
// A category reference that does not resolve is an error, not a warning: the
// profile or suppression it is in would match nothing, and a check that runs
// anyway reports a coverage it never measured.
func loadNetworkConfig(path string, named bool, graph *network.Network) (*network.LoadedFile, error) {
	loaded, err := network.ReadConfig(path)
	switch {
	case err == nil:
		if problems := loaded.ResolveCategories(graph); len(problems) > 0 {
			return nil, &network.ConfigError{Path: path, Problems: problems}
		}
		return loaded, nil
	case network.IsNotExist(err) && !named:
		return nil, nil
	case network.IsNotExist(err):
		return nil, &network.ConfigError{Path: path, Problems: []network.Problem{{
			Message: "there is no config file there; write one with fft network infer"}}}
	default:
		return nil, err
	}
}

// networkSettings is the config file's settings as of now, or the defaults when
// there is no file to follow.
func networkSettings(cmd *cobra.Command, configPath string, graph *network.Network) (network.Config, error) {
	networkConfig := network.DefaultConfig()
	loaded, err := loadNetworkConfig(configPath, cmd.Flags().Changed("config"), graph)
	if err != nil {
		return networkConfig, err
	}
	if loaded != nil {
		networkConfig = loaded.Settings(time.Now())
	}
	return networkConfig, nil
}

// describeConfig says on stderr what the config file changes, and warns about
// what in it has stopped doing anything.
func describeConfig(deps *Deps, loaded *network.LoadedFile, graph *network.Network) {
	inForce := len(loaded.Settings(time.Now()).Suppress)
	name := loaded.Path
	if loaded.Base != "" {
		name += " (extends " + loaded.Base + ")"
	}
	deps.Printer.Notef("Config %s: %s, %s in force.", name,
		countOf(len(loaded.Expect), "expectation"), countOf(inForce, "suppression"))
	for _, problem := range loaded.Expired(time.Now()) {
		deps.Printer.Warnf("%s: %s", loaded.Path, problem)
	}
	for _, problem := range loaded.Unmatched(graph) {
		deps.Printer.Warnf("%s: %s", loaded.Path, problem)
	}
}

func countOf(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(count) + " " + noun + "s"
}

// maxSetAside is how many facilities set aside as hubs the stderr note names,
// each with its reason; 'fft network infer' writes all of them out.
const maxSetAside = 3

// describeCheck tells the person on stderr what the check assumed. A finding is
// only as good as the roles and kinds of order behind it, and those were guessed.
func describeCheck(deps *Deps, path string, graph *network.Network, networkConfig network.Config, report network.Report) {
	snapshot := graph.Snapshot()
	note := deps.Printer.Notef

	scope := ""
	if snapshot.Scoped() {
		scope = ", scope " + snapshot.ScopeName()
	}
	note("Snapshot %s, taken %s (%s ago%s): %d facilities, %d connections.", path,
		snapshot.CreatedAt.Format(time.DateTime), time.Since(snapshot.CreatedAt).Round(time.Minute), scope,
		len(snapshot.Facilities), len(snapshot.Edges))

	switch hubs := report.Roles.Hubs.Count(); {
	case report.Roles.HubCut == 0 && hubs > 0:
		note("Hubs: %d, as the config pins them.", hubs)
	case hubs > 0:
		note("Hubs: %d, the facilities reaching %d or more others, %.1f× the next one down.",
			hubs, report.Roles.HubCut, report.Roles.HubJump)
	default:
		note("Hubs: none. No facility's connections reach %g× more facilities than the next one's.", networkConfig.HubRatio)
	}
	if aside := report.Roles.HubsSetAside; len(aside) > 0 {
		reasons := make([]string, 0, min(len(aside), maxSetAside))
		for _, setAside := range aside[:min(len(aside), maxSetAside)] {
			reasons = append(reasons, fmt.Sprintf("%s (%s)", graph.Facility(setAside.Index).Label(), setAside.Reason))
		}
		if more := len(aside) - len(reasons); more > 0 {
			reasons = append(reasons, fmt.Sprintf("%d more", more))
		}
		note("Set aside as hubs: %d, reaching as far through one slow connection each: %s.",
			len(aside), strings.Join(reasons, "; "))
	}
	note("Stores: %d. Suppliers: %d.", report.Roles.Stores.Count(), report.Roles.Suppliers.Count())
	describeCustomRoles(deps, report.Roles)

	groups := make([]string, 0, len(report.Peers))
	for _, group := range report.Peers {
		groups = append(groups, fmt.Sprintf("%s %d", group.Key, group.Size))
	}
	by := "by country"
	if networkConfig.PeerBy != network.DefaultConfig().PeerBy {
		by = "by " + networkConfig.PeerBy
	}
	note("Peer groups, %s: %s (fewer than %d stores: not compared).", by, strings.Join(groups, ", "), networkConfig.PeerMinSize)

	source, orders := network.ProfileOriginOf(networkConfig, report.Profiles)
	note("Order profiles: %d, %s.", len(report.Profiles), source.Describe(orders))

	labels := newProfileLabels(report.Profiles)
	for _, coverage := range report.Coverage {
		note("Coverage: a %s reaches %d of %d stores in %s (%s, for %s).",
			coverage.Kind, coverage.Have, coverage.Size, coverage.Group, pct(coverage.Have, coverage.Size), labels.of(coverage.Profile))
	}
	if len(report.Suppressed) > 0 {
		note("Suppressed by the config: %s.", countOf(len(report.Suppressed), "finding"))
	}
}

// describeCustomRoles counts the user-defined roles on stderr, in name order. A
// role that selects nothing says so with a 0, which is how a mistyped selector
// shows up in the summary as well as in `config validate`.
func describeCustomRoles(deps *Deps, roles network.Roles) {
	for _, name := range roles.CustomNames() {
		deps.Printer.Notef("Custom role %s: %d.", name, roles.Custom[name].Count())
	}
}

// describeSkipped names on stderr the rules that did not run, and those that
// ran on part of the network only, one line per reason. It is never on stdout,
// and not in -o json, whose shape is the findings: "skipped" is how the check
// went, like the roles it assumed.
func describeSkipped(deps *Deps, skipped []network.Skipped) {
	type key struct {
		reason  string
		partial bool
	}
	var keys []key
	byKey := map[key][]string{}
	for _, entry := range skipped {
		reasonKey := key{entry.Reason, entry.Partial}
		if _, ok := byKey[reasonKey]; !ok {
			keys = append(keys, reasonKey)
		}
		byKey[reasonKey] = append(byKey[reasonKey], entry.Rule)
	}
	for _, reasonKey := range keys {
		if reasonKey.partial {
			deps.Printer.Warnf("Checked %s only on the connections the snapshot holds: %s.",
				strings.Join(byKey[reasonKey], ", "), reasonKey.reason)
			continue
		}
		deps.Printer.Warnf("Skipped %s: %s.", strings.Join(byKey[reasonKey], ", "), reasonKey.reason)
	}
}

func pct(have, size int) string {
	if size == 0 {
		return "-"
	}
	return strconv.Itoa(have*100/size) + "%"
}

// renderFindings prints the findings and turns their presence into exit 11.
func renderFindings(deps *Deps, report network.Report) error {
	if len(report.Findings) == 0 {
		if err := deps.Printer.Empty("problems"); err != nil {
			return err
		}
		return nil
	}

	labels := newProfileLabels(report.Profiles)
	rows := make([][]string, 0, len(report.Findings))
	for _, finding := range report.Findings {
		rows = append(rows, []string{finding.Rule, finding.Subject, profilesCell(finding.Profiles, len(report.Profiles), labels), finding.Detail})
	}
	table := output.Rows{Headers: []string{"RULE", "SUBJECT", "PROFILES", "DETAIL"}, Rows: rows}
	if err := deps.Printer.Render(table, report.Findings); err != nil {
		return err
	}
	return &problemsError{findings: len(report.Findings)}
}

// describeBaseline counts on stderr what a comparison with the baseline found,
// in the words 'check --baseline' and 'report --baseline' share.
func describeBaseline(deps *Deps, baseline string, counts network.BaselineCounts, notCompared, nowSuppressed int) {
	note := deps.Printer.Notef
	note("Baseline %s: %d new, %d resolved, %d unchanged.", baseline, counts.New, counts.Resolved, counts.Unchanged)
	if notCompared > 0 {
		note("Not compared: %s of the baseline whose rule did not run in full.", countOf(notCompared, "finding"))
	}
	if nowSuppressed > 0 {
		note("Now suppressed by the config: %s of the baseline.", countOf(nowSuppressed, "finding"))
	}
}

// renderComparison prints what changed since the baseline and turns a new
// finding into exit 11. The unchanged are counted on stderr, and listed only on
// request: the point of a baseline is that they do not drown the news.
func renderComparison(deps *Deps, report network.Report, comparison network.Comparison, baseline, show, failOn string) error {
	note := deps.Printer.Notef
	describeBaseline(deps, baseline, comparison.Counts, comparison.NotCompared, comparison.NowSuppressed)

	labels := newProfileLabels(report.Profiles)
	var rows [][]string
	row := func(status string, finding network.Finding) {
		rows = append(rows, []string{status, finding.Rule, finding.Subject, profilesCell(finding.Profiles, len(report.Profiles), labels), finding.Detail})
	}
	comparedRows := func(status string) {
		for _, compared := range comparison.Findings {
			if compared.Baseline == status {
				row(compared.Baseline, compared.Finding)
			}
		}
	}
	comparedRows(network.BaselineNew)
	for _, finding := range comparison.Resolved {
		row(network.BaselineResolved, finding)
	}
	if show == baselineShowUnchanged {
		comparedRows(network.BaselineUnchanged)
	}

	table := output.Rows{Headers: []string{"BASELINE", "RULE", "SUBJECT", "PROFILES", "DETAIL"}, Rows: rows}
	if len(rows) == 0 && deps.Printer.Format() == output.Table {
		// Not Printer.Empty: that is for a list, and under -o json this is a
		// document with counts, which is printed below.
		note("No changes since the baseline.")
	} else if err := deps.Printer.Render(table, comparison); err != nil {
		return err
	}

	switch {
	case comparison.Counts.New > 0:
		return &problemsError{findings: comparison.Counts.New, qualifier: "new "}
	case failOn == failOnAny && len(report.Findings) > 0:
		return &problemsError{findings: len(report.Findings)}
	}
	return nil
}

// profilesCell fits a finding's order profiles in a table cell.
func profilesCell(profiles []string, of int, labels profileLabels) string {
	switch {
	case len(profiles) == 0:
		return "-"
	case len(profiles) == of && of > 1:
		return "all"
	case len(profiles) == 1:
		return labels.of(profiles[0])
	default:
		return fmt.Sprintf("%s +%d", labels.of(profiles[0]), len(profiles)-1)
	}
}

// profileLabels maps a profile, as a finding names it, to the name the config
// gives it. Only the table and the notes read it: -o json keeps the profile
// string, because that is what a suppression or a script matches on.
type profileLabels map[string]string

func newProfileLabels(profiles []network.ProfileCount) profileLabels {
	labels := profileLabels{}
	for _, profileCount := range profiles {
		if profileCount.Profile.Alias != "" {
			labels[profileCount.Profile.String()] = profileCount.Profile.Alias
		}
	}
	return labels
}

// of is what the person reads for profile: its name when the config gives it
// one, otherwise the profile string itself.
func (l profileLabels) of(profile string) string {
	if name, ok := l[profile]; ok {
		return name
	}
	return profile
}

// problemsError is a check that ran and found problems: exit 11, after the
// findings are on stdout.
type problemsError struct {
	findings int
	// qualifier is "new " when only what changed since a baseline counts.
	qualifier string
}

func (e *problemsError) Error() string {
	if e.findings == 1 {
		return "the check found 1 " + e.qualifier + "problem"
	}
	return fmt.Sprintf("the check found %d %sproblems", e.findings, e.qualifier)
}

// ExitCode is 11: the check worked, and its answer is no.
func (e *problemsError) ExitCode() int { return exitcode.ProblemsFound }

// Hint points at the detail a table leaves out.
func (e *problemsError) Hint() string {
	return "-o json gives each finding's evidence and the first thing to look at."
}
