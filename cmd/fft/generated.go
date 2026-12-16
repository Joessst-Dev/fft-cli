package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// Tier 2: a command for every operation nobody has curated.
//
// # Shadowing
//
// A curated command declares the operation it calls in its Annotations, and an
// operation a curated command has claimed gets **no** generated twin. So
// `fft facility list` is the hand-written command, always — and promoting an
// endpoint from Tier 2 to Tier 1 is a pure upgrade rather than a breaking rename,
// because the generated command it replaces disappears the moment the curated one
// declares the same operationId.
//
// The generated commands still land *inside* the curated group: `fft facility` ends
// up holding both the eight hand-written commands and the facility operations
// nobody has curated. One noun, everything under it.
//
// # Grouping
//
// The group is the operation's first tag, singularised: "Facilities" → facility,
// "Operations Validations (Operations)" → operations-validation. The command within
// it is the operationId, kebab-cased: getPickJob → `fft picking get-pick-job`. That
// is verbose, and it is the point — an operationId is unique across the whole spec,
// so no two generated commands can ever collide, and the short spelling
// (`fft api getPickJob`) is one command away.

// The cobra groups the root command's help is organised into. Without them, 60
// generated groups and 6 hand-written commands would be one undifferentiated list.
const (
	groupCore      = "core"
	groupResource  = "resource"
	groupComponent = "component"
)

// reservedFlags are the flag names a generated command must not derive, because
// something else already owns them.
//
// It is *read off the root command* rather than listed here, and that is the point.
// A hand-copied list would go stale the day someone adds a persistent flag, and the
// failure would not be loud: pflag panics only on a redefine within one FlagSet, and
// cobra merges the root's persistent flags with AddFlagSet, which silently **skips**
// a name the local set already has. So a duplicated `--region` would not crash — the
// generated parameter flag would quietly win, and the global one would never be set.
// A silently shadowed global flag is worse than a panic.
//
// Only the four names cobra and fft add per-command are spelled out, because they
// exist on no FlagSet at the time this runs.
func reservedFlags(root *cobra.Command) map[string]bool {
	taken := map[string]bool{
		"help": true, "file": true, "data": true, "example": true,
	}
	root.PersistentFlags().VisitAll(func(flag *pflag.Flag) { taken[flag.Name] = true })
	root.Flags().VisitAll(func(flag *pflag.Flag) { taken[flag.Name] = true })

	return taken
}

// addGeneratedCommands registers a command for every operation the curated tree has
// not claimed. It must run *after* the curated commands are added, because what it
// registers depends on what they claimed.
func addGeneratedCommands(deps *Deps, root *cobra.Command) {
	claimed := claimedOperations(root)
	reserved := reservedFlags(root)

	byGroup := make(map[string][]api.Operation)
	for _, operation := range api.Operations() {
		if claimed[operation.ID] {
			continue
		}
		group := groupFor(operation)
		byGroup[group] = append(byGroup[group], operation)
	}

	for _, name := range slices.Sorted(maps.Keys(byGroup)) {
		addGroupCommands(deps, resourceGroup(root, name), byGroup[name], reserved)
	}
}

// addGroupCommands adds a generated command under parent for each operation whose
// name no command there has already taken.
func addGroupCommands(deps *Deps, parent *cobra.Command, operations []api.Operation, reserved map[string]bool) {
	for _, operation := range operations {
		// An operationId is unique, so its kebab form is too — but a curated command
		// could still have taken the name for itself, and the curated one wins.
		if child, _, err := parent.Find([]string{commandName(operation)}); err == nil && child != parent {
			continue
		}
		parent.AddCommand(newGeneratedCmd(deps, operation, reserved))
	}
}

// claimedOperations collects the operationIds the curated commands and the
// installed components have declared.
//
// Two annotations, because they are two different promises. annotationOperationID
// says "fft builds this request", which is what the read-only gate acts on;
// annotationClaims says "somebody else's command covers this endpoint now", which
// is only ever about shadowing. Both suppress the generated twin, and only the
// first is something the gate may rely on.
func claimedOperations(root *cobra.Command) map[string]bool {
	claimed := make(map[string]bool)

	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		if id := cmd.Annotations[annotationOperationID]; id != "" {
			claimed[id] = true
		}
		for _, id := range componentClaims(cmd) {
			claimed[id] = true
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(root)

	return claimed
}

// componentClaims reads the operationIds a component command supersedes.
func componentClaims(cmd *cobra.Command) []string {
	raw := strings.TrimSpace(cmd.Annotations[annotationClaims])
	if raw == "" {
		return nil
	}

	var ids []string
	for id := range strings.SplitSeq(raw, ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// resourceGroup returns the command generated operations of this group hang off,
// reusing the curated one where there is one — which is what puts `fft facility
// get-all-facilities` next to the hand-written `fft facility list`.
func resourceGroup(root *cobra.Command, name string) *cobra.Command {
	for _, child := range root.Commands() {
		if child.Name() == name {
			return child
		}
	}

	group := &cobra.Command{
		Use:     name,
		Short:   fmt.Sprintf("%s operations", name),
		GroupID: groupResource,
		Long: fmt.Sprintf(`%s operations of the fulfillmenttools API.

Every command here is generated from the OpenAPI spec: its flags are the
endpoint's parameters, its --help is the endpoint's own documentation, and — for a
command that takes a body — --example prints one you can edit and send.

  fft %s <command> --help
  fft %s <command> --example > body.json`, name, name, name),

		// A group is a namespace, not a command. Running it prints its commands.
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
		Args: usageArgs(cobra.NoArgs),
	}
	root.AddCommand(group)

	return group
}

// groupFor is the command group an operation lands in: its first tag, stripped of
// the parenthetical and singularised. "Operations Validations (Operations)" →
// operations-validation.
func groupFor(operation api.Operation) string {
	tag := operation.Tag()
	if tag == "" {
		return "other"
	}

	tag, _, _ = strings.Cut(tag, "(")

	name := kebab(strings.TrimSpace(tag))
	if name == "" {
		return "other"
	}
	return singular(name)
}

// commandName is an operation's command: its operationId, kebab-cased.
func commandName(operation api.Operation) string { return kebab(operation.ID) }

// commandPath is how a user would invoke an operation — the curated command where
// there is one, the generated command otherwise.
//
// It is resolved from the tree rather than computed, so it cannot drift from what
// is actually registered. "" means the operation has no command at all, which
// should not happen and is not worth crashing over.
func commandPath(root *cobra.Command, operation api.Operation) string {
	if cmd := commandFor(root, operation); cmd != nil {
		return cmd.CommandPath()
	}
	return ""
}

// commandFor is the command behind commandPath, for a caller that needs its flags
// and not just its name.
func commandFor(root *cobra.Command, operation api.Operation) *cobra.Command {
	if root == nil {
		return nil
	}

	var found *cobra.Command

	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		if found != nil {
			return
		}
		if cmd.Annotations[annotationOperationID] == operation.ID {
			found = cmd
			return
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(root)

	return found
}

// singular drops the plural from a group name's last word: facilities → facility,
// processes → process, stocks → stock. Only the last word, so
// "carriers-configuration" keeps its carriers.
func singular(name string) string {
	head, last := "", name
	if i := strings.LastIndex(name, "-"); i >= 0 {
		head, last = name[:i+1], name[i+1:]
	}

	switch {
	case len(last) > 3 && strings.HasSuffix(last, "ies"):
		return head + last[:len(last)-3] + "y"

	case strings.HasSuffix(last, "sses"), strings.HasSuffix(last, "shes"),
		strings.HasSuffix(last, "ches"), strings.HasSuffix(last, "xes"),
		strings.HasSuffix(last, "zes"):
		return head + last[:len(last)-2]

	// A word that is not a plural, or one whose singular is itself: status, analysis.
	case !strings.HasSuffix(last, "s"),
		strings.HasSuffix(last, "ss"), strings.HasSuffix(last, "us"), strings.HasSuffix(last, "is"):
		return head + last

	default:
		return head + last[:len(last)-1]
	}
}

// newGeneratedCmd builds the command for one operation: a flag per parameter, and
// the body flags where the operation takes a body.
func newGeneratedCmd(deps *Deps, operation api.Operation, reserved map[string]bool) *cobra.Command {
	var (
		file    string
		data    string
		example bool
	)

	cmd := &cobra.Command{
		Use:   commandName(operation),
		Short: shortOf(operation),
		Args:  usageArgs(cobra.NoArgs),

		// The annotation is what --help reads the endpoint's purpose, permissions and
		// sample body out of, and what tells a curated command from a generated one.
		Annotations: map[string]string{
			annotationOperationID: operation.ID,
			annotationGenerated:   "true",
		},
	}

	flags := registerParamFlags(cmd, operation, reserved)

	var page pageFlags
	if operation.Paged {
		registerGeneratedPaging(cmd, &page, flags)
	}

	if operation.HasBody {
		flagSet := cmd.Flags()
		flagSet.StringVar(&file, "file", "", "JSON file holding the request body ('-' for stdin)")
		flagSet.StringVar(&data, "data", "", "Request body: inline JSON, @file, or '-' for stdin")
		flagSet.BoolVar(&example, "example", false, "Print a sample request body and exit")

		cmd.MarkFlagsMutuallyExclusive("file", "data")
		cmd.MarkFlagsMutuallyExclusive("file", "example")
		cmd.MarkFlagsMutuallyExclusive("data", "example")
	}

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return runGenerated(cmd, deps, operation, flags, page, generatedBody{file: file, data: data, example: example})
	}

	return cmd
}

// generatedBody is the body flags of a generated command, as the user gave them.
type generatedBody struct {
	file    string
	data    string
	example bool
}

// runGenerated is a generated command's RunE.
func runGenerated(cmd *cobra.Command, deps *Deps, operation api.Operation, flags []*opFlag, page pageFlags, body generatedBody) error {
	// --example is answered before anything else: it needs no project, no
	// credentials and no network, and the user reaching for it usually has none of
	// the three set up yet.
	if body.example {
		return printExample(cmd, operation)
	}

	// The deprecation notice is fft's, not cobra's, and that is deliberate: cobra
	// prints its Deprecated field with c.Printf, which goes to **stdout**. For the
	// 21 deprecated operations in the spec that would put an English sentence at the
	// top of `-o json`, and break the pipe into jq for exactly those commands — the
	// kind of bug that ships because nobody runs the deprecated ones.
	if operation.Deprecated {
		deps.Printer.Warnf("%s is deprecated: the API may remove it.", operation.ID)
	}

	payload, err := requestBody(deps, body.file, body.data)
	if err != nil {
		return err
	}

	in := opInput{
		Path:   make(map[string]string),
		Query:  make(map[string][]string),
		Header: make(map[string]string),
		Body:   payload,
	}

	for _, paramFlag := range flags {
		values := paramFlag.values(cmd.Flags())
		if len(values) == 0 {
			continue
		}
		if err := setGeneratedParam(&in, paramFlag, values); err != nil {
			return err
		}
	}

	// Everything is validated before the client is built, so a missing required
	// parameter exits 2 without signing in and without sending a request.
	request, err := buildRequest(operation, in, deps.Printer.Warnf)
	if err != nil {
		return err
	}
	if operation.Paged {
		if err := checkMaxItems(cmd, page); err != nil {
			return err
		}
		if page.all {
			return runGeneratedAll(cmd, deps, operation, request, flags, page)
		}
	}
	return runOperation(cmd, deps, operation, request)
}

// setGeneratedParam puts one parameter flag's values where its parameter goes.
func setGeneratedParam(in *opInput, paramFlag *opFlag, values []string) error {
	switch paramFlag.param.In {
	case api.InPath:
		in.Path[paramFlag.param.Name] = values[0]

	case api.InHeader:
		// The spec declares no array header today. If it ever does, the extra values
		// must not vanish into a map[string]string without a word — that is the
		// silent-drop class again, and a header fft cannot send is one it must
		// refuse to send.
		if len(values) > 1 {
			return exitcode.UsageError{Err: fmt.Errorf(
				"--%s takes one value, not %d: fft cannot send a repeated %s header",
				paramFlag.name, len(values), paramFlag.param.Name)}
		}
		in.Header[paramFlag.param.Name] = values[0]

	case api.InQuery:
		in.Query[paramFlag.param.Name] = values
	}
	return nil
}

// registerGeneratedPaging adds --all and --max-items to a paged list. They are only
// added when nothing else owns the name — a parameter flag that took "all" first
// keeps it, and the command then simply has no --all, which is the honest answer.
func registerGeneratedPaging(cmd *cobra.Command, page *pageFlags, flags []*opFlag) {
	flagSet := cmd.Flags()
	for _, paramFlag := range flags {
		if paramFlag.name == "all" || paramFlag.name == "max-items" {
			return
		}
	}
	if flagSet.Lookup("all") != nil || flagSet.Lookup("max-items") != nil {
		return
	}

	flagSet.BoolVar(&page.all, "all", false, "Follow startAfterId to the end and return every item, not just one page")
	flagSet.IntVar(&page.maxItems, "max-items", client.DefaultMaxItems, "With --all, stop after this many items")
}

// runGeneratedAll walks a paged list through [client.ListAll], so a generated
// command keeps the guarantees the curated ones have: bounded by --max-items, and a
// truncation said on stderr.
//
// What it prints is the array of entities — the same thing under -o json whether
// the API wrapped them in an envelope or not, since the envelope's key and total
// describe one page and there is no single page here.
func runGeneratedAll(cmd *cobra.Command, deps *Deps, operation api.Operation, request client.RawRequest, flags []*opFlag, page pageFlags) error {
	sizeFlag, err := generatedSizeParam(cmd, flags)
	if err != nil {
		return err
	}

	// The page size is fft's to choose unless the user chose it, and the spec's
	// maximum is a ceiling on that choice: --all's usual page of 100 would be a 400
	// on an endpoint that stops at 25.
	size := client.PageSize
	if sizeFlag.param.Max != 0 && sizeFlag.param.Max < size {
		size = sizeFlag.param.Max
	}
	walk, err := generatedAllQuery(request.Query, sizeFlag.name, size)
	if err != nil {
		return err
	}
	request.Query = walk.query

	apiClient, err := tenantClient(deps)
	if err != nil {
		return err
	}
	ctx, cancel := deps.Context(cmd)
	defer cancel()

	list := client.RawListOp(apiClient, operationName(operation), operation.ItemsKey, request)

	collected, err := collectItems(ctx, apiClient, list, walk.size, page.maxItems)
	if err != nil {
		return err
	}

	if collected.truncated != nil {
		deps.Printer.Warnf("%s. %s", collected.truncated, collected.truncated.Hint())
	}
	if len(collected.items) == 0 {
		return deps.Printer.Empty("items")
	}

	doc, err := json.Marshal(collected.items)
	if err != nil {
		return fmt.Errorf("encode the items: %w", err)
	}
	return deps.Printer.RenderDocument(doc)
}

// generatedSizeParam finds the flag that carries the size parameter of a paged
// list, and refuses a --startAfterId given with --all. A list without one still
// names the flag "size", for the messages that mention it.
func generatedSizeParam(cmd *cobra.Command, flags []*opFlag) (opFlag, error) {
	sizeFlag := opFlag{name: "size"}
	for _, paramFlag := range flags {
		if paramFlag.param.Name == "startAfterId" && cmd.Flags().Changed(paramFlag.name) {
			return opFlag{}, exitcode.UsageError{Err: fmt.Errorf(
				"--%s and --all cannot be combined: --all pages from the start", paramFlag.name)}
		}
		if paramFlag.param.Name == "size" {
			sizeFlag = opFlag{param: paramFlag.param, name: paramFlag.name}
		}
	}
	return sizeFlag, nil
}

// pageWalk is what --all sends on every page: the query and the page size.
type pageWalk struct {
	query []client.QueryParam
	size  int
}

// generatedAllQuery is the query --all sends on every page: the request's own,
// less the paging parameters the walk sets itself, and the page size it walks by.
func generatedAllQuery(params []client.QueryParam, sizeFlagName string, size int) (pageWalk, error) {
	query := params[:0:0]
	for _, param := range params {
		if param.Name == "startAfterId" {
			continue
		}
		if param.Name != "size" {
			query = append(query, param)
			continue
		}
		requested, err := generatedAllSize(param, sizeFlagName)
		if err != nil {
			return pageWalk{}, err
		}
		size = requested
	}
	return pageWalk{query: query, size: size}, nil
}

// generatedAllSize is the page size the user asked --all to walk by.
func generatedAllSize(param client.QueryParam, sizeFlagName string) (int, error) {
	requested, err := strconv.Atoi(param.Values[0])
	if err != nil {
		// A `type: number` size accepts 2.5 as a flag; a walk pages by whole
		// items, and dropping the value would page at the default without a word.
		return 0, exitcode.UsageError{Err: fmt.Errorf(
			"--%s with --all must be a whole number, not %s", sizeFlagName, param.Values[0])}
	}
	// The spec's maximum (checked with the flag, and shown in --help) can
	// exceed fft's own page ceiling, which client.List enforces on every
	// page --all fetches. Left to client.List, a size between the two would
	// be refused with a range that contradicts --help and names no flag, so
	// refuse it here, naming both.
	if requested < client.MinSize || requested > client.MaxSize {
		return 0, exitcode.UsageError{Err: fmt.Errorf(
			"--%s with --all must be between %d and %d, not %d: fft fetches at most %d items per request",
			sizeFlagName, client.MinSize, client.MaxSize, requested, client.MaxSize)}
	}
	return requested, nil
}

// collectedItems is what a walk gathered, and why it stopped short if it did.
type collectedItems struct {
	items     []json.RawMessage
	truncated *client.TruncatedError
}

// collectItems walks list to the end, or to maxItems. Reaching maxItems is not an
// error: what was gathered so far is the answer, and truncated says so.
func collectItems(ctx context.Context, apiClient *client.Client, list client.ListOp[json.RawMessage], size, maxItems int) (collectedItems, error) {
	var collected collectedItems
	for item, err := range client.ListAll(ctx, apiClient, list, size, client.MaxItems(maxItems)) {
		if errors.As(err, &collected.truncated) {
			break
		}
		if err != nil {
			return collectedItems{}, err
		}
		collected.items = append(collected.items, item)
	}
	return collected, nil
}

// shortOf is the one-line description in the parent's command list. A deprecated
// operation says so here, because this is the line a user reads when choosing.
func shortOf(operation api.Operation) string {
	summary := operation.Summary
	if summary == "" {
		summary = operation.Method + " " + operation.Path
	}
	if operation.Deprecated {
		return "(deprecated) " + summary
	}
	return summary
}

// opFlag binds a spec parameter to the cobra flag that carries it.
type opFlag struct {
	param api.Param
	name  string

	// One of these holds the value, according to the parameter's type. They are kept
	// apart rather than folded into a string so that --help says "int" where the API
	// wants an int, and so that a value pflag would refuse is refused by pflag.
	str  string
	strs []string
	num  int64
	dec  float64
	yes  bool
}

// values is what the user gave, or nil when they gave nothing.
//
// The question is asked of pflag's Changed and never of the value, because every
// zero value here is something a user might legitimately mean. `--size 0` is a
// request for zero results and `--anonymized false` is a filter; reading either as
// "not given" is how a flag comes to silently do nothing.
func (f *opFlag) values(flags *pflag.FlagSet) []string {
	if !flags.Changed(f.name) {
		return nil
	}

	switch f.param.Type {
	case api.TypeArray:
		return f.strs
	case api.TypeBoolean:
		return []string{strconv.FormatBool(f.yes)}
	case api.TypeInteger:
		return []string{strconv.FormatInt(f.num, 10)}
	case api.TypeNumber:
		return []string{strconv.FormatFloat(f.dec, 'f', -1, 64)}
	default:
		return []string{f.str}
	}
}

// registerParamFlags gives the command a flag per spec parameter. reserved is the
// set of names something else already owns; see [reservedFlags].
func registerParamFlags(cmd *cobra.Command, operation api.Operation, reserved map[string]bool) []*opFlag {
	taken := make(map[string]bool, len(reserved)+len(operation.Params))
	maps.Copy(taken, reserved)

	out := make([]*opFlag, 0, len(operation.Params))
	flags := cmd.Flags()

	for _, param := range operation.Params {
		paramFlag := &opFlag{param: param, name: flagName(param, taken)}
		taken[paramFlag.name] = true

		usage := flagUsage(param)

		switch param.Type {
		case api.TypeArray:
			flags.StringArrayVar(&paramFlag.strs, paramFlag.name, nil, usage)
		case api.TypeBoolean:
			flags.BoolVar(&paramFlag.yes, paramFlag.name, false, usage)
		case api.TypeInteger:
			flags.Int64Var(&paramFlag.num, paramFlag.name, 0, usage)
		case api.TypeNumber:
			flags.Float64Var(&paramFlag.dec, paramFlag.name, 0, usage)
		default:
			flags.StringVar(&paramFlag.str, paramFlag.name, "", usage)
		}

		if len(param.Enum) > 0 {
			registerEnumCompletion(cmd, paramFlag.name, param.Enum)
		}
		if param.Required {
			// Not cobra's MarkFlagRequired: buildRequest already refuses a missing
			// parameter, as a usage error that names it. This only tells the TUI's form
			// to mark the field.
			annotateFlag(cmd, paramFlag.name, flagAnnotationRequired, []string{"true"})
		}
		out = append(out, paramFlag)
	}

	return out
}

// flagName is a parameter's flag, kebab-cased and disambiguated.
//
// Two things can take the name first: a root flag (--timeout, --output) and another
// parameter of the same operation — a name can appear both in the path and in the
// query. Either way the suffix says which parameter this is rather than which one
// it lost to.
func flagName(param api.Param, taken map[string]bool) string {
	base := kebab(param.Name)

	for _, candidate := range []string{base, base + "-" + string(param.In)} {
		if !taken[candidate] {
			return candidate
		}
	}

	for suffix := 2; ; suffix++ {
		candidate := fmt.Sprintf("%s-%d", base, suffix)
		if !taken[candidate] {
			return candidate
		}
	}
}

// flagUsage is the flag's one-line help: what the parameter is, and the two things
// about it a user cannot guess — whether it is required, and how a list is encoded.
func flagUsage(param api.Param) string {
	var builder strings.Builder

	if param.Description != "" {
		builder.WriteString(truncateAt(param.Description, 100))
	} else {
		fmt.Fprintf(&builder, "%s parameter %s", param.In, param.Name)
	}

	if len(param.Enum) > 0 {
		fmt.Fprintf(&builder, " (one of %s)", strings.Join(param.Enum, ", "))
	}

	if param.Min != 0 || param.Max != 0 {
		fmt.Fprintf(&builder, " (%s)", boundsText(param))
	}

	if param.Type == api.TypeArray {
		// The encoding of a repeated flag is the one thing about it that is silently
		// wrong when it is wrong, so it is in the flag's own help and not just the
		// command's.
		if param.Explode {
			builder.WriteString(" (repeatable; sent as repeated parameters)")
		} else {
			builder.WriteString(" (repeatable; sent comma-joined)")
		}
	}

	if param.Required {
		builder.WriteString(" (required)")
	}
	return builder.String()
}
