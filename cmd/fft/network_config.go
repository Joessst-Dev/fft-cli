package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

func newNetworkConfigCmd(deps *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Check and describe the fft-network.yaml format",
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newNetworkConfigSchemaCmd(deps), newNetworkConfigValidateCmd(deps), newNetworkConfigShowCmd(deps))
	return cmd
}

const networkConfigSchemaLong = `Print the JSON Schema of fft-network.yaml.

Point an editor's YAML support at it for completion and inline errors, or hand it
to an agent before it proposes a change to the file.

  fft network config schema > fft-network.schema.json

An expectation's reachableFrom names its sources one way: a role (role: hub), or
the facilities a selector picks (facilities, where, type). With a selector,
atLeast counts within that set and a finding names the members that do not reach
the store; the schema lets a role and a selector exclude each other.

An expectation may instead, or as well, say what each facility holds in its own
fields with has: a field path (address.country, address.postalCode, or
customAttributes.<key>, where dots go into nested objects and [] takes each
element of a list) and one predicate: equals, contains, in, exists or notExists.
With both has and reachableFrom a facility must meet both.

The schema checks the file's shape. 'fft network config validate' also checks
what only fft can: that expectation names are unique, that suppressions have not
expired, and that what the file names exists in the network.`

func newNetworkConfigSchemaCmd(deps *Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema of fft-network.yaml",
		Long:  networkConfigSchemaLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(_ *cobra.Command, _ []string) error {
			return deps.Printer.RenderDocument(network.ConfigSchema)
		},
	}
}

const networkConfigValidateLong = `Check fft-network.yaml and list every problem in it.

  fft network config validate
  fft network config validate --config ops/fft-network.yaml -o json

It reports, each with its line:

  - what the format does not allow: an unknown field, a value out of range, an
    expectation named like a rule, a suppression without a reason or a date, an
    expectation's has with an unknown predicate or field path, or with none or
    several predicates on a field;
  - suppressions that have expired, which no longer suppress anything;
  - with a snapshot (the project's, or --snapshot), every pinned facility,
    selector and suppression that names nothing in the network, every has field
    that no facility carries, and every category named by tenantCategoryId
    (tenant:books-general) that matches no item category in it, or more than one.

stdout carries the problems and nothing else. Exit 0 means the file is fine; exit
3 means it has problems. It sends no request.`

// configProblem is one row of `config validate`'s answer.
type configProblem struct {
	File    string `json:"file,omitempty" yaml:"file,omitempty"`
	Line    int    `json:"line,omitempty" yaml:"line,omitempty"`
	Path    string `json:"path,omitempty" yaml:"path,omitempty"`
	Message string `json:"message" yaml:"message"`
}

func newNetworkConfigValidateCmd(deps *Deps) *cobra.Command {
	var (
		configPath string
		snapshot   string
	)

	cmd := &cobra.Command{
		Use:   "validate",
		Short: "List every problem in fft-network.yaml",
		Long:  networkConfigValidateLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(_ *cobra.Command, _ []string) error {
			loaded, err := network.ReadConfig(configPath)
			var configErr *network.ConfigError
			var problems []network.Problem
			switch {
			case errors.As(err, &configErr):
				problems = configErr.Problems
			case network.IsNotExist(err):
				problems = []network.Problem{{Message: "there is no config file there; write one with fft network infer"}}
			case err != nil:
				return err
			default:
				problems = configFileProblems(deps, loaded, snapshot)
			}
			// The file's own problems first, then its base's, each by line.
			slices.SortStableFunc(problems, func(left, right network.Problem) int {
				return cmp.Or(strings.Compare(left.File, right.File), left.Line-right.Line)
			})

			if len(problems) == 0 {
				deps.Printer.Notef("%s is valid.", configPath)
				return deps.Printer.Empty("problems")
			}
			rows := make([][]string, len(problems))
			data := make([]configProblem, len(problems))
			for i, problem := range problems {
				rows[i] = []string{problemLine(problem), problem.Path, problem.Message}
				data[i] = configProblem(problem)
			}
			if err := deps.Printer.Render(output.Rows{Headers: []string{"LINE", "PATH", "PROBLEM"}, Rows: rows}, data); err != nil {
				return err
			}
			return &network.ConfigError{Path: configPath, Problems: problems}
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&configPath, "config", network.DefaultConfigFile, "The config file to check")
	flags.StringVar(&snapshot, "snapshot", "", "Check what the file names against this snapshot instead of the project's")
	return cmd
}

// configFileProblems is what is wrong with a config file that parsed: what has
// expired, and what it names that the snapshot, when there is one, does not have.
func configFileProblems(deps *Deps, loaded *network.LoadedFile, snapshot string) []network.Problem {
	problems := loaded.Expired(time.Now())
	if graph := validationNetwork(deps, snapshot); graph != nil {
		// Resolved first, so that what Unmatched checks is the id a
		// run would use.
		problems = append(problems, loaded.ResolveCategories(graph)...)
		problems = append(problems, loaded.Unmatched(graph)...)
	} else {
		deps.Printer.Notef("No snapshot to check it against, so what it names in the network is not checked.")
		if loaded.UsesTenantCategories() {
			deps.Printer.Notef("Nor are the categories it names by tenantCategoryId resolved.")
		}
	}
	return problems
}

// problemLine is the LINE cell of a problem.
func problemLine(problem network.Problem) string {
	line := "-"
	if problem.Line > 0 {
		line = strconv.Itoa(problem.Line)
	}
	if problem.File == "" {
		return line
	}
	// A problem in the base is at a line of that file, which the
	// LINE column must not pass off as one of this file's. One with
	// no line (a scanner error, an oversized file) is of the file.
	if problem.Line > 0 {
		return problem.File + ":" + line
	}
	return problem.File
}

// validationNetwork is the snapshot to check a config's names against: the one
// --snapshot names, or the project's if it has one. Without either, validate
// still checks the file itself.
func validationNetwork(deps *Deps, flag string) *network.Network {
	path, err := snapshotPath(deps, flag)
	if err != nil {
		return nil
	}
	snapshot, err := network.Load(path)
	if err != nil {
		if flag != "" {
			deps.Printer.Warnf("%v", err)
		}
		return nil
	}
	return network.New(snapshot)
}

const networkConfigShowLong = `Print the config a run actually uses.

  fft network config show
  fft network config show --config fft-network.test.yaml --resolved

A file that extends a base (extends: fft-network.base.yaml) is printed merged
with it: every key the file does not write is the base's, a mapping such as roles
merges one level deep, a list replaces the base's, and expectAppend and
suppressAppend add to the base's expect and suppress. This is what a reviewer
needs to see to judge a change to either file.

Categories named by tenantCategoryId (tenant:books-general) are printed as
written, so the output stays portable. --resolved also resolves them against the
snapshot (the project's, or --snapshot) and prints the platform ids a check of
that snapshot uses; it exits 3 if one does not resolve.

stdout carries the file as YAML (-o json for JSON), and nothing else; comments are
not carried over. It sends no request.`

func newNetworkConfigShowCmd(deps *Deps) *cobra.Command {
	var (
		configPath   string
		snapshotFlag string
		resolved     bool
	)

	cmd := &cobra.Command{
		Use:   "show",
		Short: "Print the effective fft-network.yaml, merged with its base",
		Long:  networkConfigShowLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(_ *cobra.Command, _ []string) error {
			loaded, err := network.ReadConfig(configPath)
			switch {
			case network.IsNotExist(err):
				return &network.ConfigError{Path: configPath, Problems: []network.Problem{{
					Message: "there is no config file there; write one with fft network infer"}}}
			case err != nil:
				return err
			}
			if loaded.Base != "" {
				deps.Printer.Notef("%s extends %s; this is the two merged.", loaded.Path, loaded.Base)
			}
			if resolved {
				path, err := snapshotPath(deps, snapshotFlag)
				if err != nil {
					return err
				}
				snapshot, err := network.Load(path)
				if err != nil {
					return err
				}
				if problems := loaded.ResolveCategories(network.New(snapshot)); len(problems) > 0 {
					return &network.ConfigError{Path: configPath, Problems: problems}
				}
				deps.Printer.Notef("Categories resolved against the snapshot %s.", path)
			}

			if deps.Printer.Format() == output.JSON {
				raw, err := json.Marshal(loaded.File)
				if err != nil {
					return err
				}
				return deps.Printer.RenderDocument(raw)
			}
			return loaded.WriteYAML(deps.Printer.Out())
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&configPath, "config", network.DefaultConfigFile, "The config file to print")
	flags.BoolVar(&resolved, "resolved", false, "Resolve the categories named by tenantCategoryId against the snapshot")
	flags.StringVar(&snapshotFlag, "snapshot", "", "With --resolved, resolve against this snapshot instead of the project's")
	return cmd
}
