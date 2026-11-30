package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

const networkReachLong = `Show which connections lead to one facility for one kind of order, and why the
others do not.

It answers the question behind a no-source or peer-coverage finding: which
connection should reach this store, and which context entry or exclusion stops
it? It reads the snapshot and sends no request.

  fft network reach --to BER-01
  fft network reach --to BER-01 --tag orderType=express
  fft network reach --to BER-01 --tag orderType=bulky --result excluded -o json
  fft network reach --to BER-01 --category HAZMAT --recipient-country DE

--tag gives the order's tags, as id=value, once per tag; without it the order
carries none. --category gives the category ids of the order's items, once per
category, and --recipient-country the country the order goes to, as a two-letter
upper-case code. Every connection from an online source whose target could be
the facility is listed: one that names it, and every wildcard of its type.
RESULT is applies, conditional or excluded. A connection is conditional when it
depends on something the order was not said to have: an item's category (a
CATEGORY entry, unless --category is given), the recipient's country (a
TARGET_COUNTRY entry, unless --recipient-country is given), or the recipient's
postal code (TARGET_POSTALCODE, which fft never evaluates). REASON names the
first thing that rules the facility out, in the order the router meets it: the
target, its exclusions, then each context entry.

Sources are hubs, stores and suppliers as 'fft network check' decides them,
following fft-network.yaml when there is one. stdout carries the connections;
the counts go to stderr.`

func newNetworkReachCmd(deps *Deps) *cobra.Command {
	var (
		snapshot   string
		configPath string
		to         string
		tags       []string
		categories []string
		country    string
		result     string
	)

	cmd := &cobra.Command{
		Use:   "reach --to <facility>",
		Short: "Show which connections lead to a facility, and why the others do not",
		Long:  networkReachLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireFlag(cmd, "to"); err != nil {
				return err
			}
			profile, err := orderProfile(tags, categories, country)
			if err != nil {
				return err
			}
			if result != "" && !slices.Contains(reachResults, result) {
				return exitcode.UsageError{Err: fmt.Errorf("unknown --result %q: want one of %s",
					result, strings.Join(reachResults, ", "))}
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
			i, ok := n.Locate(to)
			if !ok {
				return exitcode.UsageError{Err: fmt.Errorf("%s is not a facility in the snapshot %s", to, path)}
			}

			cfg := network.DefaultConfig()
			lf, err := loadNetworkConfig(configPath, cmd.Flags().Changed("config"), n)
			if err != nil {
				return err
			}
			if lf != nil {
				cfg = lf.Settings(time.Now())
			}

			roles := n.InferRoles(cfg)
			rows := n.ReachTo(i, profile, roles)
			describeCustomRoles(deps, roles)
			describeReach(deps, n.Facility(i), profile, rows)
			if result != "" {
				rows = slices.DeleteFunc(rows, func(r network.ReachRow) bool { return r.Result != result })
			}
			if len(rows) == 0 {
				return deps.Printer.Empty("connections")
			}
			return renderReach(deps, rows)
		},
	}

	f := cmd.Flags()
	f.StringVar(&to, "to", "", "The facility, by tenant id or platform id")
	f.StringArrayVar(&tags, "tag", nil, "A tag the order carries, as id=value (repeatable)")
	f.StringArrayVar(&categories, "category", nil, "A category id the order's items are in (repeatable)")
	f.StringVar(&country, "recipient-country", "", "The country the order goes to, as a two-letter upper-case code such as DE")
	f.StringVar(&result, "result", "", "Only connections with this result: "+strings.Join(reachResults, ", "))
	f.StringVar(&snapshot, "snapshot", "", "Read this snapshot instead of the project's file in the cache directory")
	f.StringVar(&configPath, "config", network.DefaultConfigFile, "The config file whose roles to use, when it exists")
	registerEnumCompletion(cmd, "result", reachResults)

	return cmd
}

var reachResults = []string{network.ResultApplies, network.ResultConditional, network.ResultExcluded}

// tagProfile turns --tag id=value flags into an order profile.
func tagProfile(tags []string) (network.Profile, error) {
	values := make([]network.TagValue, 0, len(tags))
	for _, t := range tags {
		id, value, ok := strings.Cut(t, "=")
		if !ok || id == "" || value == "" {
			return network.Profile{}, exitcode.UsageError{Err: fmt.Errorf("--tag %q: want id=value", t)}
		}
		values = append(values, network.TagValue{ID: id, Value: value})
	}
	return network.NewProfile(values), nil
}

// orderProfile is the profile --tag, --category and --recipient-country
// describe. A bad value is a usage error, before any file is read.
func orderProfile(tags, categories []string, country string) (network.Profile, error) {
	profile, err := tagProfile(tags)
	if err != nil {
		return network.Profile{}, err
	}
	for _, c := range categories {
		if strings.TrimSpace(c) == "" {
			return network.Profile{}, exitcode.UsageError{Err: fmt.Errorf("--category must not be empty")}
		}
	}
	var recipient *network.Recipient
	if country != "" {
		if !network.ValidCountry(country) {
			return network.Profile{}, exitcode.UsageError{Err: fmt.Errorf(
				"--recipient-country %q: want a two-letter upper-case country code such as DE", country)}
		}
		recipient = &network.Recipient{Country: country}
	}
	return profile.With(categories, recipient), nil
}

// describeReach counts the rows on stderr, and names the reason that excludes
// the most connections: on a real network one context entry typically shuts
// out thousands, and that line is the answer.
func describeReach(deps *Deps, f *network.Facility, p network.Profile, rows []network.ReachRow) {
	counts := map[string]int{}
	reasons := map[string]int{}
	for _, r := range rows {
		counts[r.Result]++
		if r.Result == network.ResultExcluded {
			reasons[r.Reason]++
		}
	}
	deps.Printer.Notef("%s (%s, %s), for an order with %s: %d connections could lead there; %d apply, %d conditionally, %d excluded.",
		f.Label(), strings.ToLower(f.Status), f.Type, p, len(rows),
		counts[network.ResultApplies], counts[network.ResultConditional], counts[network.ResultExcluded])

	top := make([]string, 0, len(reasons))
	for r := range reasons {
		top = append(top, r)
	}
	slices.SortFunc(top, func(a, b string) int { return cmp.Or(cmp.Compare(reasons[b], reasons[a]), strings.Compare(a, b)) })
	for _, r := range top[:min(3, len(top))] {
		deps.Printer.Notef("  %d excluded: %s", reasons[r], r)
	}
}

func renderReach(deps *Deps, rows []network.ReachRow) error {
	table := output.Rows{Headers: []string{"CONNECTION", "SOURCE", "KIND", "RESULT", "TRANSIT", "REASON"}}
	for _, r := range rows {
		transit := "-"
		if r.Transit != nil {
			transit = fmt.Sprintf("%g-%gd", r.Transit.Min, r.Transit.Max)
		}
		table.Rows = append(table.Rows, []string{r.Connection, r.Source, string(r.Kind), r.Result, transit, r.Reason})
	}
	return deps.Printer.Render(table, rows)
}
