package main

import (
	"context"
	"encoding/json"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

const routingDecisionLogsLong = `Show why the router chose what it chose.

A decision log records one routing run: the strategy it evaluated, the sourcing
options it produced, and the refs — order, process, routing plan — that run belonged
to. It is the audit trail behind 'fft sourcing simulate' and every real order.

Filter by the thing you are investigating; the filters are exact-match ids, not
searches:

  fft routing decision-logs --order 0190d6e8-8c3a-7f1b-9d2e-4a6b8c0d1e2f
  fft routing decision-logs --tenant-order-id R456728546
  fft routing decision-logs --routing-plan <ref> -o json | jq '.[].routingStrategyEvaluationResult'

The table is a summary; -o json carries each log in full. The API cannot page
this endpoint past its first page (it rejects the ids it hands out), so --all reads
one page of up to 250 logs and warns when there are more: narrow with a filter.`

func newRoutingDecisionLogsCmd(deps *Deps) *cobra.Command {
	var (
		filter client.RoutingDecisionLogsFilter
		page   pageFlags
	)

	cmd := &cobra.Command{
		Use:     "decision-logs",
		Aliases: []string{"decisionlogs"},
		Short:   "Show routing decision logs",
		Long:    routingDecisionLogsLong,
		Args:    usageArgs(cobra.NoArgs),

		Annotations: map[string]string{annotationOperationID: "getRoutingDecisionLogs"},

		RunE: func(cmd *cobra.Command, _ []string) error {
			build := func(context.Context, *client.Client) (client.ListOp[json.RawMessage], error) {
				return client.RoutingDecisionLogs(filter), nil
			}
			return runList(cmd, deps, build, page, routingDecisionLogsView())
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&filter.OrderRef, "order", "", "Only logs for this orderRef")
	flags.StringVar(&filter.RoutingPlanRef, "routing-plan", "", "Only logs for this routingPlanRef")
	flags.StringVar(&filter.ProcessRef, "process", "", "Only logs for this processRef")
	flags.StringVar(&filter.TenantOrderID, "tenant-order-id", "", "Only logs for this tenantOrderId")
	flags.StringVar(&filter.SourcingOptionRef, "sourcing-option", "", "Only logs for this sourcingOptionRef")
	flags.StringVar(&filter.SourcingOptionsRef, "sourcing-options", "",
		"Only logs for this sourcingOptionsRef (the spec marks this filter deprecated; prefer --sourcing-option)")
	page.register(flags, "decision logs", client.DefaultListSize)

	return cmd
}

// routingDecisionLogView is the table's model of a decision log: enough to recognise
// which run a row is, with the detail left to -o json.
type routingDecisionLogView struct {
	ID          string `json:"id"`
	Created     string `json:"created"`
	RelatedRefs struct {
		OrderRef      string `json:"orderRef"`
		ProcessRef    string `json:"processRef"`
		TenantOrderID string `json:"tenantOrderId"`
	} `json:"relatedRefs"`
}

func routingDecisionLogsView() listView {
	return listView{Noun: "decision logs", Rows: routingDecisionLogRows}
}

var routingDecisionLogHeaders = []string{"ID", "TENANT ORDER", "ORDER", "PROCESS", "CREATED"}

func routingDecisionLogRows(style output.Style, items []json.RawMessage) (output.Rows, error) {
	return viewRows(items, "decision log", routingDecisionLogHeaders, func(view routingDecisionLogView) []string {
		return []string{
			field(style, view.ID),
			field(style, view.RelatedRefs.TenantOrderID),
			field(style, view.RelatedRefs.OrderRef),
			field(style, view.RelatedRefs.ProcessRef),
			field(style, view.Created),
		}
	})
}
