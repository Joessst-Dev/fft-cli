package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

const networkCoverageLong = `Count how many stores each source reaches, per group of stores and kind of order.

Writing an expect entry needs numbers: how many of the stores in Germany does
HUB-01 reach, for which orders, and within how many days? This is that table,
one row per source, group and order profile, without writing an expectation per
row. It reads the snapshot and sends no request.

  fft network coverage --from HUB-01,HUB-02
  fft network coverage --from role:hub --by address.country
  fft network coverage --from HUB-01 --for role:store --profiles orderType=restock
  fft network coverage --from role:hub --max-transit-days 2 --missing -o json

--from names the sources as reachableFrom does: role:<name>, or any of type:<TYPE>,
<field>=<value> (address.country=DE) and facility ids, which all must match. A
role and a selector exclude each other. --for names the stores counted: a role
(default role:store) and <field>=<value> to narrow it. --by is the field they are
grouped by, the config's peers.by unless given. --profiles takes id=value pairs
(orderType=restock,channel=web: both tags must match), repeated for "or"; without
it every profile of 'fft network check' is shown.

REACHED is the stores a source reaches, over the stores in the group. TRANSIT is
the smallest and the largest maxTransitDays at which the source still reaches a
reached store: 1-2d means some store is reached by a connection that arrives in a
day, and the slowest store needs a ceiling of two. Stores reached only through
connections that declare no transit time are counted as untimed, and
--max-transit-days leaves them out, as reachableFrom's maxTransitDays does.
--missing adds the stores a source does not reach.

The numbers are the expectation's: a row is what

  for: {role: store, where: {address.country: DE}}
  profiles: [{orderType: restock}]
  reachableFrom: {facilities: [HUB-01], atLeast: 1, maxTransitDays: 2}

would report, as Size-Reached findings whose subjects are the missing stores. A
store a source reaches with a connection that depends on an item's category or
the recipient's address does not count, there or here. One difference: a source
that is itself one of the stores in the group is left out of the count, where the
expectation would report it as unreached, so it has one more finding than the row
has missing stores. A source whose connections the snapshot's scope did not read
has no rows, and an offline one has none either.

Rows whose profiles have the same numbers are folded into one in the table, as
"every profile"; -o json has one record per source, group and profile. stdout
carries the rows, the assumptions go to stderr. Exit 0 means it ran, whatever the
numbers: this measures, and 'fft network check' judges.`

// maxMissingShown is how many missing stores a table cell names.
const maxMissingShown = 10

func newNetworkCoverageCmd(deps *Deps) *cobra.Command {
	var (
		snapshot   string
		configPath string
		from       []string
		forStores  []string
		by         string
		profiles   []string
		maxDays    float64
		missing    bool
	)

	cmd := &cobra.Command{
		Use:   "coverage --from <sources>",
		Short: "Count how many stores each source reaches, per group and order profile",
		Long:  networkCoverageLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireFlag(cmd, "from"); err != nil {
				return err
			}
			end, err := parseEnd(from)
			if err != nil {
				return err
			}
			target, err := parseFor(forStores)
			if err != nil {
				return err
			}
			matchers, err := parseProfileMatchers(profiles)
			if err != nil {
				return err
			}
			q := network.CoverageQuery{From: end, For: target, By: by, Profiles: matchers, Missing: missing}
			if cmd.Flags().Changed("max-transit-days") {
				if maxDays < 0 {
					return exitcode.UsageError{Err: fmt.Errorf("--max-transit-days %g: want a number of days of 0 or more", maxDays)}
				}
				q.MaxTransitDays = &maxDays
			}

			path, err := snapshotPath(deps, snapshot)
			if err != nil {
				return err
			}
			s, err := network.Load(path)
			if err != nil {
				return err
			}
			describeScope(deps, s)
			n := network.New(s)
			for _, id := range end.Facilities {
				if _, ok := n.Locate(id); !ok {
					return exitcode.UsageError{Err: fmt.Errorf("%s is not a facility in the snapshot %s", id, path)}
				}
			}

			cfg := network.DefaultConfig()
			lf, err := loadNetworkConfig(configPath, cmd.Flags().Changed("config"), n)
			if err != nil {
				return err
			}
			if lf != nil {
				cfg = lf.Settings(time.Now())
			}

			table, err := n.MeasureCoverage(cfg, q)
			if errors.Is(err, network.ErrBadQuery) {
				return exitcode.UsageError{Err: err}
			}
			if err != nil {
				return err
			}

			describeCoverage(deps, n, cfg, q, table)
			if len(table.Rows) == 0 {
				return deps.Printer.Empty("coverage rows")
			}
			return renderCoverage(deps, table, missing)
		},
	}

	f := cmd.Flags()
	f.StringSliceVar(&from, "from", nil,
		"The sources: role:<name>, or type:<TYPE>, <field>=<value> and facility ids, comma-separated or repeated")
	f.StringSliceVar(&forStores, "for", []string{"role:store"},
		"The stores counted: role:<name> and <field>=<value>")
	f.StringVar(&by, "by", "", "The facility field the stores are grouped by (default: the config's peers.by, or address.country)")
	f.StringArrayVar(&profiles, "profiles", nil,
		"Only the order profiles carrying these tags, as id=value[,id=value] (repeat for any of them)")
	f.Float64Var(&maxDays, "max-transit-days", 0, "Count only connections that arrive within this many days")
	f.BoolVar(&missing, "missing", false, "Name the stores each source does not reach")
	f.StringVar(&snapshot, "snapshot", "", "Read this snapshot instead of the project's file in the cache directory")
	f.StringVar(&configPath, "config", network.DefaultConfigFile,
		"The config file whose roles, declared profiles and peers.by to use, when it exists")

	return cmd
}

// parseEnd reads --from: role:<name>, type:<TYPE>, <field>=<value> and facility
// ids. The selector items combine with AND as in reachableFrom, and a role
// excludes them, which MeasureCoverage refuses with the same words as for a query
// built any other way.
func parseEnd(values []string) (network.ConnectionEnd, error) {
	return parseEndFlag("--from", values)
}

// parseEndFlag is [parseEnd] for a flag of another name, which its errors say.
func parseEndFlag(flag string, values []string) (network.ConnectionEnd, error) {
	var end network.ConnectionEnd
	for _, v := range values {
		v = strings.TrimSpace(v)
		switch role, isRole := strings.CutPrefix(v, "role:"); {
		case v == "":
			return end, exitcode.UsageError{Err: fmt.Errorf("%s: an item is empty", flag)}
		case isRole:
			if role == "" || end.Role != "" {
				return end, exitcode.UsageError{Err: fmt.Errorf("%s %q: name exactly one role, as role:hub", flag, v)}
			}
			end.Role = role
		case strings.HasPrefix(v, "type:"):
			if end.Type != "" {
				return end, exitcode.UsageError{Err: fmt.Errorf("%s %q: a second type", flag, v)}
			}
			end.Type = strings.ToUpper(strings.TrimPrefix(v, "type:"))
		case strings.Contains(v, "="):
			field, value, _ := strings.Cut(v, "=")
			if field == "" || value == "" {
				return end, exitcode.UsageError{Err: fmt.Errorf("%s %q: want <field>=<value>, such as address.country=DE", flag, v)}
			}
			if end.Where == nil {
				end.Where = map[string]string{}
			}
			if prev, ok := end.Where[field]; ok && prev != value {
				return end, exitcode.UsageError{Err: fmt.Errorf("%s: %s is both %s and %s, which no facility is", flag, field, prev, value)}
			}
			end.Where[field] = value
		default:
			end.Facilities = append(end.Facilities, v)
		}
	}
	return end, nil
}

// parseFor reads --for: a role, and fields the stores must have. Without a role
// the stores are the role "store", as in an expectation.
func parseFor(values []string) (network.ExpectFor, error) {
	var f network.ExpectFor
	for _, v := range values {
		v = strings.TrimSpace(v)
		switch role, isRole := strings.CutPrefix(v, "role:"); {
		case isRole:
			if role == "" || f.Role != "" {
				return f, exitcode.UsageError{Err: fmt.Errorf("--for %q: name exactly one role, as role:store", v)}
			}
			f.Role = role
		case strings.Contains(v, "="):
			field, value, _ := strings.Cut(v, "=")
			if field == "" || value == "" {
				return f, exitcode.UsageError{Err: fmt.Errorf("--for %q: want <field>=<value>, such as address.country=DE", v)}
			}
			if f.Where == nil {
				f.Where = map[string]string{}
			}
			if prev, ok := f.Where[field]; ok && prev != value {
				return f, exitcode.UsageError{Err: fmt.Errorf("--for: %s is both %s and %s, which no facility is", field, prev, value)}
			}
			f.Where[field] = value
		default:
			return f, exitcode.UsageError{Err: fmt.Errorf("--for %q: want role:<name> or <field>=<value>", v)}
		}
	}
	return f, nil
}

// parseProfileMatchers reads --profiles. One value is one matcher, whose tags
// all must be on a profile, like the keys of an expectation's profiles entry;
// repeating the flag adds matchers, any of which may match.
func parseProfileMatchers(values []string) ([]network.ProfileMatcher, error) {
	var out []network.ProfileMatcher
	for _, v := range values {
		m := network.ProfileMatcher{Tags: map[string]network.OneOrMany{}}
		for _, pair := range strings.Split(v, ",") {
			id, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if !ok || id == "" || value == "" {
				return nil, exitcode.UsageError{Err: fmt.Errorf("--profiles %q: want id=value[,id=value], such as orderType=restock", v)}
			}
			if _, dup := m.Tags[id]; dup {
				return nil, exitcode.UsageError{Err: fmt.Errorf(
					"--profiles %q: %s is named twice; repeat --profiles to match either value", v, id)}
			}
			m.Tags[id] = network.OneOrMany{value}
		}
		out = append(out, m)
	}
	return out, nil
}

// describeCoverage says on stderr what the table was measured over: a number
// means nothing without knowing which sources, which stores and which orders.
func describeCoverage(deps *Deps, n *network.Network, cfg network.Config, q network.CoverageQuery, t network.CoverageTable) {
	note := deps.Printer.Notef

	switch {
	case q.From.Role != "":
		note("Sources: role %s, %s.", q.From.Role, facilityCount(len(t.Sources)))
	default:
		note("Sources: %s: %s.", facilityCount(len(t.Sources)), labelList(t.Sources, 10))
	}

	total := 0
	groups := make([]string, 0, len(t.Groups))
	for _, g := range t.Groups {
		total += g.Size
		groups = append(groups, fmt.Sprintf("%s %d", g.Key, g.Size))
	}
	targets := "role " + cmp.Or(q.For.Role, "store")
	for _, field := range slices.Sorted(maps.Keys(q.For.Where)) {
		targets += fmt.Sprintf(", %s=%s", field, q.For.Where[field])
	}
	note("Targets: %s, %d in %s by %s: %s.", targets, total, countOf(len(t.Groups), "group"), t.By,
		labelList(groups, 10))
	describeCustomRoles(deps, t.Roles)

	all := n.InferProfiles(cfg)
	orders := 0
	for _, p := range all {
		orders += p.Orders
	}
	picked := ""
	if len(t.Profiles) != len(all) {
		picked = fmt.Sprintf(" (%d of them match --profiles)", len(t.Profiles))
	}
	switch {
	case len(cfg.Declared) > 0:
		note("Order profiles: %d, as the config declares them%s.", len(all), picked)
	case orders > 0:
		note("Order profiles: %d, from %d routed orders%s.", len(all), orders, picked)
	default:
		note("Order profiles: %d, one per tag value a connection asks for (the snapshot has no routed orders)%s.",
			len(all), picked)
	}

	if d := q.MaxTransitDays; d != nil {
		note("Counting connections with a transit time of at most %g days; one without a transit time does not count.", *d)
	}
	if len(t.Offline) > 0 {
		deps.Printer.Warnf("%s offline and %s no rows: %s.", countOf(len(t.Offline), "selected source"),
			map[bool]string{true: "has", false: "have"}[len(t.Offline) == 1], labelList(t.Offline, 10))
	}
	if t.Unread != "" {
		deps.Printer.Warnf("Some sources have no rows: %s.", t.Unread)
	}
}

// facilityCount is countOf for the one noun that does not take an s.
func facilityCount(n int) string {
	if n == 1 {
		return "1 facility"
	}
	return fmt.Sprintf("%d facilities", n)
}

// labelList names the first limit of items and counts the rest.
func labelList(items []string, limit int) string {
	if len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(items[:limit], ", "), len(items)-limit)
}

// foldedCoverage is the rows of one source and group whose numbers are the same,
// so the table can say "every profile" instead of repeating the line.
type foldedCoverage struct {
	row      network.CoverageRow
	profiles []string
}

// foldCoverage merges, within each source and group, the rows with identical
// numbers. It is the table's view only: -o json keeps one record per profile,
// because a script joins on the profile.
func foldCoverage(rows []network.CoverageRow) []foldedCoverage {
	var out []foldedCoverage
	for _, r := range rows {
		label := cmp.Or(r.Name, r.Profile)
		merged := false
		// A source and group's rows are contiguous, and a fold never reaches back
		// past them.
		for k := len(out) - 1; k >= 0 && out[k].row.Source == r.Source && out[k].row.Group == r.Group; k-- {
			if sameCoverage(out[k].row, r) {
				out[k].profiles = append(out[k].profiles, label)
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, foldedCoverage{row: r, profiles: []string{label}})
		}
	}
	return out
}

func sameCoverage(a, b network.CoverageRow) bool {
	if (a.Transit == nil) != (b.Transit == nil) || (a.Transit != nil && *a.Transit != *b.Transit) {
		return false
	}
	return a.Reached == b.Reached && a.Size == b.Size && a.Untimed == b.Untimed && slices.Equal(a.Missing, b.Missing)
}

func renderCoverage(deps *Deps, t network.CoverageTable, withMissing bool) error {
	headers := []string{"SOURCE", "GROUP", "PROFILE", "REACHED", "TRANSIT"}
	if withMissing {
		headers = append(headers, "MISSING")
	}
	table := output.Rows{Headers: headers}
	for _, f := range foldCoverage(t.Rows) {
		r := f.row
		cells := []string{r.Source, r.Group, profileCell(f.profiles, len(t.Profiles)),
			fmt.Sprintf("%d/%d", r.Reached, r.Size), coverageTransit(r.Transit, r.Untimed)}
		if withMissing {
			cells = append(cells, missingCell(r.Missing))
		}
		table.Rows = append(table.Rows, cells)
	}
	return deps.Printer.Render(table, t.Rows)
}

// profileCell names the profiles of a fold: all of them when the line holds
// every profile there is, otherwise the first few.
func profileCell(labels []string, of int) string {
	const shown = 3
	switch {
	case len(labels) == of && of > 1:
		return "every profile"
	case len(labels) <= shown:
		return strings.Join(labels, ", ")
	default:
		return fmt.Sprintf("%s +%d more", strings.Join(labels[:shown], ", "), len(labels)-shown)
	}
}

// coverageTransit is the range of transit days, and how many reached stores have
// none to speak of.
func coverageTransit(t *network.Transit, untimed int) string {
	var days string
	switch {
	case t == nil:
	case t.Min == t.Max:
		days = fmt.Sprintf("%gd", t.Max)
	default:
		days = fmt.Sprintf("%g-%gd", t.Min, t.Max)
	}
	switch {
	case days == "" && untimed == 0:
		return "-"
	case days == "":
		return fmt.Sprintf("%d untimed", untimed)
	case untimed > 0:
		return fmt.Sprintf("%s, %d untimed", days, untimed)
	}
	return days
}

func missingCell(labels []string) string {
	if len(labels) == 0 {
		return "-"
	}
	if len(labels) <= maxMissingShown {
		return strings.Join(labels, ", ")
	}
	return fmt.Sprintf("%s +%d more", strings.Join(labels[:maxMissingShown], ", "), len(labels)-maxMissingShown)
}
