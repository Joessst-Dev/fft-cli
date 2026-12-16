package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

const routingStrategyTreeLong = `Show a routing strategy as the tree the router walks.

The API stores a strategy as a linked list of conditions; this draws it as the
tree it is. Each condition leads to a node when its rule holds, and the router
takes the first condition that holds, top to bottom. Each node shows the fences
and ratings it adds, which every node below it inherits.

  fft routing strategy tree
  fft routing strategy tree 3f9c1e77-2b4a-4f0e-9d61-8a2c5b7e4d10 --all
  fft routing strategy tree --order 0190d6e8-8c3a-7f1b-9d2e-4a6b8c0d1e2f

Without an id it shows the strategy in use. Inactive branches are folded into one
line; --all unfolds them.

--order marks the branch the router took for an order, read from the order's most
recent routing decision log: ▶ on what it took, ✗ on a condition it evaluated
and found false. A simulated routing ('fft sourcing simulate') leaves no decision
log, so it cannot be marked.

-o json prints the tree as fft draws it, marks included; 'fft routing strategy
get -o json' prints the API's own document. Every request is a read.`

func newRoutingStrategyTreeCmd(deps *Deps) *cobra.Command {
	var (
		order string
		all   bool
	)

	cmd := &cobra.Command{
		Use:   "tree [<id>]",
		Short: "Show a routing strategy as the tree the router walks",
		Long:  routingStrategyTreeLong,
		Args:  usageArgs(cobra.MaximumNArgs(1)),

		Annotations: map[string]string{
			annotationOperations: "getRoutingStrategies,getRoutingStrategy,getRoutingDecisionLogs",
		},

		RunE: func(cmd *cobra.Command, args []string) error {
			apiClient, err := tenantClient(deps)
			if err != nil {
				return err
			}
			ctx, cancel := deps.Context(cmd)
			defer cancel()

			raw, err := strategyForTree(ctx, apiClient, args)
			if err != nil {
				return err
			}
			strategy, err := network.ParseStrategy(raw)
			if err != nil {
				return err
			}

			var marks map[string]string
			if order != "" {
				if marks, err = evaluatedPath(ctx, apiClient, order); err != nil {
					return err
				}
				if !touches(strategy, marks) {
					deps.Printer.Warnf("the order's decision log names no node or condition of this strategy; "+
						"it was routed with another one (fft routing decision-logs --order %s)", order)
				}
			}

			tree := buildTree(strategy, marks, all)
			if deps.Printer.Format() == output.Table {
				drawTree(deps.Printer.Out(), deps.Printer.Style(), strategy, tree)
				return nil
			}
			return deps.Printer.Render(output.Rows{}, tree)
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&order, "order", "", "Mark the branch the router took for this order (its platform id)")
	flags.BoolVar(&all, "all", false, "Unfold inactive branches")
	return cmd
}

// strategyForTree reads the strategy named, or the one in use.
func strategyForTree(ctx context.Context, apiClient *client.Client, args []string) (json.RawMessage, error) {
	if len(args) == 1 {
		return getStrategy(ctx, apiClient, args[0])
	}
	for raw, err := range client.ListAll(ctx, apiClient, client.RoutingStrategies(), client.PageSize) {
		if err != nil {
			return nil, err
		}
		var status struct {
			InUse bool `json:"inUse"`
		}
		if json.Unmarshal(raw, &status) == nil && status.InUse {
			return raw, nil
		}
	}
	return nil, exitcode.UsageError{Err: errors.New(
		"no routing strategy is in use; name one: fft routing strategy tree <id> (fft routing strategy list shows them)")}
}

// evaluatedPath reads the order's most recent decision log and returns what
// it evaluated, by ref: CONDITION_TRUE, CONDITION_FALSE or NODE_ACTIVE.
func evaluatedPath(ctx context.Context, apiClient *client.Client, order string) (map[string]string, error) {
	page, err := client.List(ctx, apiClient, client.RoutingDecisionLogs(client.RoutingDecisionLogsFilter{OrderRef: order}), "", client.MaxSize)
	if err != nil {
		return nil, err
	}
	type log struct {
		Created    string `json:"created"`
		Evaluation struct {
			Path []struct {
				Ref    string `json:"ref"`
				Result string `json:"evaluationResult"`
			} `json:"evaluatedPath"`
		} `json:"routingStrategyEvaluationResult"`
	}
	var latest *log
	for _, raw := range page.Items {
		var entry log
		if json.Unmarshal(raw, &entry) != nil || len(entry.Evaluation.Path) == 0 {
			continue
		}
		if latest == nil || entry.Created > latest.Created {
			latest = &entry
		}
	}
	if latest == nil {
		return nil, noDecisionLogError{order: order}
	}
	marks := make(map[string]string, len(latest.Evaluation.Path))
	for _, step := range latest.Evaluation.Path {
		marks[step.Ref] = step.Result
	}
	return marks, nil
}

func touches(strategy *network.Strategy, marks map[string]string) bool {
	found := false
	var visit func(node *network.StrategyNode)
	visit = func(node *network.StrategyNode) {
		if _, ok := marks[node.ID]; ok {
			found = true
		}
		for _, condition := range node.Conditions {
			if _, ok := marks[condition.ID]; ok {
				found = true
			}
			if condition.Next != nil {
				visit(condition.Next)
			}
		}
	}
	if strategy.Root != nil {
		visit(strategy.Root)
	}
	return found
}

// treeNode is the tree as fft draws it, which -o json prints.
type treeNode struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Active          bool            `json:"active"`
	Fences          []string        `json:"fences,omitempty"`
	Ratings         []string        `json:"ratings,omitempty"`
	PriorityRatings []string        `json:"priorityRatings,omitempty"`
	Fallback        []string        `json:"fallbackFacilities,omitempty"`
	Evaluated       string          `json:"evaluated,omitempty"`
	Conditions      []treeCondition `json:"conditions,omitempty"`
}

type treeCondition struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Active    bool      `json:"active"`
	Rule      string    `json:"rule,omitempty"`
	Evaluated string    `json:"evaluated,omitempty"`
	Folded    int       `json:"folded,omitempty"`
	Next      *treeNode `json:"node,omitempty"`
}

func buildTree(strategy *network.Strategy, marks map[string]string, all bool) *treeNode {
	if strategy.Root == nil {
		return nil
	}
	active := func(items []network.ConfigItem) []string {
		var out []string
		for _, it := range items {
			if it.Active {
				out = append(out, it.Label())
			}
		}
		return out
	}
	var build func(node *network.StrategyNode) *treeNode
	build = func(node *network.StrategyNode) *treeNode {
		tree := &treeNode{ID: node.ID, Name: node.Name, Active: node.Active, Evaluated: marks[node.ID],
			Fences: active(node.Config.Fences), Ratings: active(node.Config.Ratings),
			PriorityRatings: active(node.Config.PriorityRatings)}
		if fallback := node.Config.Fallback; fallback != nil && fallback.Active {
			tree.Fallback = fallback.Facilities
		}
		for _, strategyCondition := range node.Conditions {
			condition := treeCondition{ID: strategyCondition.ID, Name: strategyCondition.Name, Active: strategyCondition.Active, Rule: ruleText(strategyCondition.Rule), Evaluated: marks[strategyCondition.ID]}
			dormant := !strategyCondition.Active || (strategyCondition.Next != nil && !strategyCondition.Next.Active)
			switch {
			case strategyCondition.Next == nil:
			case dormant && !all && marks[strategyCondition.ID] == "":
				condition.Folded = strategyCondition.Next.Count()
			default:
				condition.Next = build(strategyCondition.Next)
			}
			tree.Conditions = append(tree.Conditions, condition)
		}
		return tree
	}
	return build(strategy.Root)
}

// ruleText renders a condition's rule as one line: each predicate as path,
// operator and value, joined by the rule's connector.
func ruleText(raw json.RawMessage) string {
	var rule struct {
		Connector  string `json:"predicateConnector"`
		Predicates []struct {
			Path     string `json:"propertyPath"`
			Operator string `json:"entityOperator"`
			Expected any    `json:"expectedValue"`
		} `json:"predicates"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &rule) != nil || len(rule.Predicates) == 0 {
		return ""
	}
	parts := make([]string, len(rule.Predicates))
	for i, predicate := range rule.Predicates {
		parts[i] = strings.TrimSpace(fmt.Sprintf("%s %s %v", predicate.Path, predicate.Operator, cmp.Or(fmt.Sprint(predicate.Expected), "")))
		if predicate.Expected == nil {
			parts[i] = strings.TrimSpace(predicate.Path + " " + predicate.Operator)
		}
	}
	return strings.Join(parts, " "+cmp.Or(rule.Connector, "AND")+" ")
}

func drawTree(out io.Writer, style output.Style, strategy *network.Strategy, node *treeNode) {
	state := "not in use"
	if strategy.InUse {
		state = "in use"
	}
	fmt.Fprintf(out, "%s (%s, revision %d)\n", strategy.Name, state, strategy.Revision)
	if node == nil {
		fmt.Fprintln(out, "  (no root node)")
		return
	}
	fmt.Fprintln(out, nodeLine(style, node))
	drawConditions(out, style, node.Conditions, "")
}

func drawConditions(out io.Writer, style output.Style, conds []treeCondition, indent string) {
	for i, condition := range conds {
		branch, next := "├─ ", "│  "
		if i == len(conds)-1 {
			branch, next = "└─ ", "   "
		}
		line := indent + branch + mark(condition.Evaluated) + "when " + condition.Name
		if condition.Rule != "" {
			line += style.Faint("  (" + shorten(condition.Rule, 90) + ")")
		}
		switch {
		case condition.Folded > 0 && !condition.Active:
			line += style.Faint("  inactive; " + countOf(condition.Folded, "node") + " folded")
		case condition.Folded > 0:
			line += style.Faint("  its node is inactive; " + countOf(condition.Folded, "node") + " folded")
		case !condition.Active:
			line += style.Faint("  inactive")
		}
		fmt.Fprintln(out, line)
		if condition.Next != nil {
			fmt.Fprintln(out, indent+next+"└─ "+nodeLine(style, condition.Next))
			drawConditions(out, style, condition.Next.Conditions, indent+next+"   ")
		}
	}
}

func nodeLine(style output.Style, node *treeNode) string {
	line := mark(node.Evaluated) + node.Name
	var parts []string
	if len(node.Fences) > 0 {
		parts = append(parts, countOf(len(node.Fences), "fence"))
	}
	if len(node.Ratings) > 0 {
		parts = append(parts, countOf(len(node.Ratings), "rating"))
	}
	if len(node.PriorityRatings) > 0 {
		parts = append(parts, countOf(len(node.PriorityRatings), "priority rating"))
	}
	if len(node.Fallback) > 0 {
		parts = append(parts, "fallback "+strings.Join(node.Fallback, ", "))
	}
	if len(parts) > 0 {
		line += style.Faint("  [" + strings.Join(parts, ", ") + "]")
	}
	if !node.Active {
		line += style.Faint("  inactive")
	}
	return line
}

func mark(evaluated string) string {
	switch evaluated {
	case "CONDITION_TRUE", "NODE_ACTIVE":
		return "▶ "
	case "CONDITION_FALSE":
		return "✗ "
	}
	return ""
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit-1]) + "…"
}

// noDecisionLogError is an order with nothing to mark: no decision log, or none
// that evaluated a strategy. It exits 6, as a missing resource does.
type noDecisionLogError struct{ order string }

func (e noDecisionLogError) Error() string {
	return fmt.Sprintf("order %s has no routing decision log with an evaluated path; it may not have been routed yet", e.order)
}

// ExitCode is 6: what was asked for does not exist.
func (noDecisionLogError) ExitCode() int { return exitcode.NotFound }
