package network

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Strategy is a routing strategy's tree, decoded for walking. The API writes it
// as a linked list: a node's children are its nextCondition, that condition's
// nextCondition, and so on, each leading to its child through nextNode. Strategy
// turns that into ordered children, keeping the order, because the router takes
// the first condition that holds.
type Strategy struct {
	ID       string
	Name     string
	InUse    bool
	Revision int64
	Root     *StrategyNode
}

// StrategyNode is one node: where the router stops when none of its conditions
// holds, and what configuration it adds on the way.
type StrategyNode struct {
	ID          string
	Name        string
	Active      bool
	CategoryRef string
	Frames      []TimeFrame
	Config      NodeConfig
	Conditions  []*StrategyCondition
}

// StrategyCondition leads from one node to the next when its rule holds.
type StrategyCondition struct {
	ID     string
	Name   string
	Active bool
	Frames []TimeFrame
	Rule   json.RawMessage
	Next   *StrategyNode
}

// TimeFrame is an activation time frame. A node or condition applies only
// within one of its frames, when it has any.
type TimeFrame struct {
	From       string `json:"activeFrom"`
	Until      string `json:"activeUntil"`
	Recurrence string `json:"recurrence"`
}

// NodeConfig is the part of a node's configuration a check reads.
type NodeConfig struct {
	Fences          []ConfigItem
	Ratings         []ConfigItem
	PriorityRatings []ConfigItem
	Fallback        *Fallback
	// raw is the whole config, for the rules that search it.
	raw json.RawMessage
}

// ConfigItem is one fence or rating.
type ConfigItem struct {
	Type           string `json:"type"`
	Implementation string `json:"implementation"`
	ReferenceID    string `json:"referenceId"`
	Name           string `json:"name"`
	Active         bool   `json:"active"`
}

// key is what a child's item overrides its parent's by: the referenceId of a
// toolkit item, the implementation of a standard one.
func (c ConfigItem) key() string {
	switch {
	case c.ReferenceID != "":
		return "ref:" + c.ReferenceID
	case c.Implementation != "":
		return "impl:" + c.Implementation
	default:
		return "name:" + c.Type + "/" + c.Name
	}
}

// Label names the item for a person.
func (c ConfigItem) Label() string {
	switch {
	case c.Name != "":
		return c.Name
	case c.Implementation != "":
		return c.Implementation
	case c.ReferenceID != "":
		return c.ReferenceID
	default:
		return c.Type
	}
}

// Fallback is a node's fallback facility.
type Fallback struct {
	Active     bool     `json:"active"`
	Facilities []string `json:"facilityRefs"`
	After      string   `json:"fallbackAfterTime"`
}

type rawNamed struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	NameLocalized map[string]string `json:"nameLocalized"`
	Active        *bool             `json:"active"`
	Frames        []TimeFrame       `json:"activationTimeFrames"`
}

func (r rawNamed) name() string {
	if r.Name != "" {
		return r.Name
	}
	if localized := r.NameLocalized["en_US"]; localized != "" {
		return localized
	}
	for _, locale := range slices.Sorted(maps.Keys(r.NameLocalized)) {
		if r.NameLocalized[locale] != "" {
			return r.NameLocalized[locale]
		}
	}
	return r.ID
}

// active is true unless the API says false: a node written without the field
// is one nobody switched off.
func (r rawNamed) active() bool { return r.Active == nil || *r.Active }

type rawNode struct {
	rawNamed
	CategoryRef   string          `json:"categoryRef"`
	Config        json.RawMessage `json:"config"`
	NextCondition *rawCondition   `json:"nextCondition"`
}

type rawCondition struct {
	rawNamed
	Rule          json.RawMessage `json:"rule"`
	NextNode      *rawNode        `json:"nextNode"`
	NextCondition *rawCondition   `json:"nextCondition"`
}

// maxDepth bounds the tree. Real strategies are a handful of levels deep; a
// document nested thousands deep is not one the API wrote.
const maxDepth = 256

// ParseStrategy decodes a strategy as GET /api/routing/strategies answers it.
func ParseStrategy(raw json.RawMessage) (*Strategy, error) {
	var document struct {
		rawNamed
		InUse    bool     `json:"inUse"`
		Revision int64    `json:"revision"`
		RootNode *rawNode `json:"rootNode"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("decode the routing strategy: %w", err)
	}
	out := &Strategy{ID: document.ID, Name: document.name(), InUse: document.InUse, Revision: document.Revision}
	if document.RootNode != nil {
		root, err := convertNode(document.RootNode, 0)
		if err != nil {
			return nil, fmt.Errorf("routing strategy %s: %w", document.ID, err)
		}
		out.Root = root
	}
	return out, nil
}

func convertNode(raw *rawNode, depth int) (*StrategyNode, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("the tree is more than %d levels deep", maxDepth)
	}
	node := &StrategyNode{ID: raw.ID, Name: raw.name(), Active: raw.active(), CategoryRef: raw.CategoryRef, Frames: raw.Frames}
	if len(raw.Config) > 0 && string(raw.Config) != "null" {
		config, err := decodeNodeConfig(raw)
		if err != nil {
			return nil, err
		}
		node.Config = config
	}
	for condition := raw.NextCondition; condition != nil; condition = condition.NextCondition {
		if len(node.Conditions) > maxDepth {
			return nil, fmt.Errorf("node %s has more than %d conditions", raw.ID, maxDepth)
		}
		converted, err := convertCondition(condition, depth)
		if err != nil {
			return nil, err
		}
		node.Conditions = append(node.Conditions, converted)
	}
	return node, nil
}

// decodeNodeConfig decodes the config of the node raw.
func decodeNodeConfig(raw *rawNode) (NodeConfig, error) {
	var config struct {
		Fences          []ConfigItem `json:"fences"`
		Ratings         []ConfigItem `json:"ratings"`
		PriorityRatings []ConfigItem `json:"priorityRatings"`
		Fallback        *Fallback    `json:"fallbackFacility"`
	}
	if err := json.Unmarshal(raw.Config, &config); err != nil {
		return NodeConfig{}, fmt.Errorf("node %s: decode its config: %w", raw.ID, err)
	}
	return NodeConfig{Fences: config.Fences, Ratings: config.Ratings, PriorityRatings: config.PriorityRatings,
		Fallback: config.Fallback, raw: raw.Config}, nil
}

// convertCondition converts a condition of a node depth levels deep, and the
// subtree under it.
func convertCondition(condition *rawCondition, depth int) (*StrategyCondition, error) {
	converted := &StrategyCondition{ID: condition.ID, Name: condition.name(), Active: condition.active(), Frames: condition.Frames, Rule: condition.Rule}
	if condition.NextNode != nil {
		child, err := convertNode(condition.NextNode, depth+1)
		if err != nil {
			return nil, err
		}
		converted.Next = child
	}
	return converted, nil
}

// Count is the number of nodes in the subtree under n, n included.
func (n *StrategyNode) Count() int {
	if n == nil {
		return 0
	}
	total := 1
	for _, condition := range n.Conditions {
		total += condition.Next.Count()
	}
	return total
}

// Merge is the configuration in force at the end of a path: each node's fences
// and ratings override the ones above it with the same key and add the rest,
// because "all settings from a previous node are inherited by the next one".
func Merge(path []*StrategyNode) NodeConfig {
	var out NodeConfig
	merge := func(into []ConfigItem, items []ConfigItem) []ConfigItem {
		for _, item := range items {
			if i := slices.IndexFunc(into, func(existing ConfigItem) bool { return existing.key() == item.key() }); i >= 0 {
				into[i] = item
			} else {
				into = append(into, item)
			}
		}
		return into
	}
	for _, node := range path {
		out.Fences = merge(out.Fences, node.Config.Fences)
		out.Ratings = merge(out.Ratings, node.Config.Ratings)
		out.PriorityRatings = merge(out.PriorityRatings, node.Config.PriorityRatings)
		if node.Config.Fallback != nil {
			out.Fallback = node.Config.Fallback
		}
	}
	return out
}

// Paths calls visit with every path from the root to a node the router can reach
// at all: through active conditions and active nodes only.
func (s *Strategy) Paths(visit func(path []*StrategyNode)) {
	var walk func(node *StrategyNode, path []*StrategyNode)
	walk = func(node *StrategyNode, path []*StrategyNode) {
		path = append(slices.Clip(path), node)
		visit(path)
		for _, condition := range node.Conditions {
			if condition.Active && condition.Next != nil && condition.Next.Active {
				walk(condition.Next, path)
			}
		}
	}
	if s.Root != nil {
		walk(s.Root, nil)
	}
}

// expired reports whether every time frame has ended by now, so that the
// element can never apply again. Only a one-off frame ends: the API writes
// recurrence as YEARLY or NONRECURRING, and a frame repeating every year never
// does. A missing value reads as one-off (older snapshots), but any other value,
// one the API adds later included, stays "never ends" so the rule fails quiet.
func expired(frames []TimeFrame, now time.Time) bool {
	if len(frames) == 0 {
		return false
	}
	for _, frame := range frames {
		if frame.Recurrence != "" && frame.Recurrence != "NONRECURRING" {
			return false
		}
		until, err := time.Parse(time.RFC3339, frame.Until)
		if frame.Until == "" || err != nil || until.After(now) {
			return false
		}
	}
	return true
}

// The strategy rule ids.
const (
	RuleStrategyInUse     = "strategy-in-use"
	RuleStrategyCategory  = "strategy-category"
	RuleStrategyInactive  = "strategy-inactive"
	RuleStrategyExpired   = "strategy-expired"
	RuleStrategyFallback  = "strategy-fallback"
	RuleStrategyNoRating  = "strategy-no-rating"
	RuleToolkitHardcodeID = "toolkit-hardcoded-id"
)

// strategyRead is one strategy of the snapshot. Which one is in use is read from
// the document on its own, so a strategy whose tree fft cannot decode still
// counts as live and is never swapped for the drafts.
type strategyRead struct {
	ID    string
	Name  string
	InUse bool
	// S is nil when the tree could not be decoded, and Err says why.
	S   *Strategy
	Err error
}

func (n *Network) strategies() []strategyRead {
	var out []strategyRead
	for _, raw := range n.snap.Strategies {
		var head struct {
			rawNamed
			InUse bool `json:"inUse"`
		}
		// A document that is not even an object has no id or flag to keep; it
		// is read as a draft that fails to decode.
		_ = json.Unmarshal(raw, &head)
		entry := strategyRead{ID: head.ID, Name: head.name(), InUse: head.InUse}
		if entry.Name == "" {
			entry.Name = "(unreadable strategy)"
		}
		entry.S, entry.Err = ParseStrategy(raw)
		out = append(out, entry)
	}
	return out
}

// strategyTreeRules are the rules that walk a strategy's tree, and so need it
// decoded.
var strategyTreeRules = []string{RuleStrategyCategory, RuleStrategyInactive, RuleStrategyExpired,
	RuleStrategyFallback, RuleStrategyNoRating, RuleToolkitHardcodeID}

// checked is the strategies the strategy rules judge: the one in use, or every
// strategy when none is — a network with no live strategy still has a draft
// someone means to switch on. An unreadable strategy is judged like any other,
// so an unreadable live one keeps the drafts out.
func checked(all []strategyRead) []strategyRead {
	live := slices.DeleteFunc(slices.Clone(all), func(candidate strategyRead) bool { return !candidate.InUse })
	if len(live) == 0 {
		return all
	}
	return live
}

// unreadableStrategy is the id of the strategy a stand-in finding of
// strategyRules says could not be read. Every other tree-rule finding names a
// node, a condition, a facility or where it was found, which the stand-in
// alone lacks.
func unreadableStrategy(finding Finding) (string, bool) {
	if !slices.Contains(strategyTreeRules, finding.Rule) || finding.Evidence["strategy"] == nil {
		return "", false
	}
	for _, key := range []string{"node", "condition", "facility", "in"} {
		if finding.Evidence[key] != nil {
			return "", false
		}
	}
	return evidenceKey(finding.Evidence["strategy"]), true
}

// strategyRules runs the strategy-* rules.
func (n *Network) strategyRules(run func(string) bool) []Finding {
	all := n.strategies()
	judge := &strategyJudge{network: n, run: run, now: n.snap.CreatedAt}

	if run(RuleStrategyInUse) {
		if finding, ok := strategyInUse(all); ok {
			judge.out = append(judge.out, finding)
		}
	}

	judge.categories = map[string]bool{}
	for _, category := range n.snap.Categories {
		judge.categories[category.ID] = true
	}

	// An unreadable strategy is reported under the first tree rule the user
	// selected, and not at all when none was: the finding stands for the checks
	// that could not run.
	treeRule := ""
	for _, rule := range strategyTreeRules {
		if run(rule) {
			treeRule = rule
			break
		}
	}

	for _, read := range checked(all) {
		if read.S == nil {
			judge.unreadable(read, treeRule)
			continue
		}
		strategy := read.S
		if strategy.Root == nil {
			continue
		}
		judge.strategy = strategy
		judge.visit(strategy.Root, strategy.Root.Active)
		if run(RuleStrategyNoRating) {
			judge.noRating()
		}
		if run(RuleToolkitHardcodeID) {
			judge.out = append(judge.out, n.hardcodedIDs(strategy)...)
		}
	}
	return judge.out
}

// strategyInUse is the strategy-in-use finding, when not exactly one of the
// strategies is in use.
func strategyInUse(all []strategyRead) (Finding, bool) {
	var live []string
	for _, read := range all {
		if read.InUse {
			live = append(live, read.Name)
		}
	}
	if len(live) == 1 || len(all) == 0 {
		return Finding{}, false
	}
	detail := "no routing strategy is in use"
	if len(live) > 1 {
		detail = fmt.Sprintf("%d routing strategies are in use at once: %s", len(live), strings.Join(live, ", "))
	}
	return Finding{Rule: RuleStrategyInUse, Subject: "(strategies)", Detail: detail,
		Evidence: map[string]any{"inUse": len(live), "strategies": len(all)},
		Next:     "Exactly one strategy routes orders. Activate the intended one: fft routing strategy activate <id>."}, true
}

// strategyJudge collects the findings of the strategy rules, one strategy's
// tree at a time.
type strategyJudge struct {
	network *Network
	run     func(string) bool
	now     time.Time
	// categories are the ids of the node config categories.
	categories map[string]bool
	// strategy is the strategy being walked.
	strategy *Strategy
	out      []Finding
}

func (judge *strategyJudge) subject(name string) string { return judge.strategy.Name + " › " + name }

// unreadable reports the strategy read could not be decoded under treeRule,
// unless no tree rule runs.
func (judge *strategyJudge) unreadable(read strategyRead, treeRule string) {
	if treeRule == "" {
		return
	}
	judge.out = append(judge.out, Finding{Rule: treeRule, Subject: read.Name,
		Detail:   "fft cannot read this routing strategy's tree, so its tree rules did not run: " + read.Err.Error(),
		Evidence: map[string]any{"strategy": read.ID},
		Next:     "Take a new snapshot, and report it if it persists."})
}

// visit judges node and the subtree under it; live says the router can reach
// it.
func (judge *strategyJudge) visit(node *StrategyNode, live bool) {
	strategy, network, run := judge.strategy, judge.network, judge.run
	if run(RuleStrategyCategory) && network.snap.CategoriesRead && node.CategoryRef != "" && !judge.categories[node.CategoryRef] {
		judge.out = append(judge.out, Finding{Rule: RuleStrategyCategory, Subject: judge.subject(node.Name),
			Detail:   fmt.Sprintf("the node's categoryRef %s names no node config category", node.CategoryRef),
			Evidence: map[string]any{"strategy": strategy.ID, "node": node.ID, "categoryRef": node.CategoryRef},
			Next:     "Point it at an existing category (fft routing category list), or remove the reference."})
	}
	if run(RuleStrategyExpired) && live && node.Active && expired(node.Frames, judge.now) {
		judge.out = append(judge.out, Finding{Rule: RuleStrategyExpired, Subject: judge.subject(node.Name),
			Detail:   "every activation time frame of this node has ended, so it never applies again",
			Evidence: map[string]any{"strategy": strategy.ID, "node": node.ID},
			Next:     "Extend the time frame if the node is still meant to apply, or remove the node."})
	}
	if fallback := node.Config.Fallback; run(RuleStrategyFallback) && fallback != nil && fallback.Active {
		for _, ref := range fallback.Facilities {
			judge.fallbackFacility(node, ref)
		}
	}
	for _, condition := range node.Conditions {
		judge.condition(condition, live)
		if condition.Next != nil {
			judge.visit(condition.Next, live && condition.Active && condition.Next.Active)
		}
	}
}

// fallbackFacility judges ref, a fallback facility of node: one that is not
// in the network, or not online, is a finding.
func (judge *strategyJudge) fallbackFacility(node *StrategyNode, ref string) {
	network, strategy := judge.network, judge.strategy
	i, ok := network.lookupAny(ref)
	switch {
	case !ok:
		judge.out = append(judge.out, Finding{Rule: RuleStrategyFallback, Subject: judge.subject(node.Name),
			Detail:   fmt.Sprintf("the fallback facility %s is not a facility in the network", ref),
			Evidence: map[string]any{"strategy": strategy.ID, "node": node.ID, "facility": ref},
			Next:     "Orders that cannot be routed are sent to the fallback; point it at a facility that exists."})
	case !network.Facility(i).Online():
		judge.out = append(judge.out, Finding{Rule: RuleStrategyFallback, Subject: judge.subject(node.Name),
			Facilities: []string{network.Facility(i).Label()},
			Detail: fmt.Sprintf("the fallback facility %s is %s", network.Facility(i).Label(),
				strings.ToLower(network.Facility(i).Status)),
			Evidence: map[string]any{"strategy": strategy.ID, "node": node.ID, "facility": ref},
			Next:     "Orders that cannot be routed are sent to the fallback; point it at an online facility."})
	}
}

// condition judges one condition of a node the router can reach when live.
func (judge *strategyJudge) condition(condition *StrategyCondition, live bool) {
	strategy, run := judge.strategy, judge.run
	switch {
	case !condition.Active:
		if below := condition.Next.Count(); run(RuleStrategyInactive) && live && below > 0 {
			judge.out = append(judge.out, Finding{Rule: RuleStrategyInactive, Subject: judge.subject(condition.Name),
				Detail:   fmt.Sprintf("the condition is inactive, and with it the %s below it", plural(below, "node")),
				Evidence: map[string]any{"strategy": strategy.ID, "condition": condition.ID, "nodes": below},
				Next:     "If the branch is retired, remove it; if it is meant to route, activate the condition."})
		}
	case condition.Next != nil && !condition.Next.Active:
		if run(RuleStrategyInactive) && live {
			judge.out = append(judge.out, Finding{Rule: RuleStrategyInactive, Subject: judge.subject(condition.Next.Name),
				Detail: fmt.Sprintf("the node is inactive, so an order that meets %q stops above it; %s below it with it",
					condition.Name, plural(condition.Next.Count(), "node")),
				Evidence: map[string]any{"strategy": strategy.ID, "node": condition.Next.ID, "nodes": condition.Next.Count()},
				Next:     "If the branch is retired, remove it; if it is meant to route, activate the node."})
		}
	case run(RuleStrategyExpired) && live && expired(condition.Frames, judge.now):
		judge.out = append(judge.out, Finding{Rule: RuleStrategyExpired, Subject: judge.subject(condition.Name),
			Detail:   "every activation time frame of this condition has ended, so its branch is never taken again",
			Evidence: map[string]any{"strategy": strategy.ID, "condition": condition.ID},
			Next:     "Extend the time frame if the branch is still meant to route, or remove it."})
	}
}

// noRating reports each path of the strategy that ends with no active rating.
func (judge *strategyJudge) noRating() {
	strategy := judge.strategy
	strategy.Paths(func(path []*StrategyNode) {
		leaf := path[len(path)-1]
		merged := Merge(path)
		if slices.ContainsFunc(merged.Ratings, func(item ConfigItem) bool { return item.Active }) {
			return
		}
		names := make([]string, len(path))
		for i, step := range path {
			names[i] = step.Name
		}
		judge.out = append(judge.out, Finding{Rule: RuleStrategyNoRating, Subject: judge.subject(leaf.Name),
			Detail:   fmt.Sprintf("an order that ends here (%s) is routed with no active rating", strings.Join(names, " › ")),
			Evidence: map[string]any{"strategy": strategy.ID, "node": leaf.ID, "ratings": len(merged.Ratings)},
			Next:     "Without a rating, every facility the fences let through ranks the same. Activate a rating on this path."})
	})
}

// facilityFilter finds facility ids hard-coded in a JSONPath filter, such as
// $.customAttributes.x[?(@.tenantFacilityId == 'BER-01')].
var facilityFilter = regexp.MustCompile(`@\.(tenantFacilityId|facilityRef|facilityId)\s*==\s*['"]([^'"]+)['"]`)

// facilityField is a propertyPath that ends in a facility id.
var facilityField = regexp.MustCompile(`(?i)(tenantFacilityId|facilityRef|facilityId)$`)

// hardcodedIDs finds facility ids written into a strategy's toolkit rules — as
// an expectedValue compared with a facility id field, or inside a JSONPath
// filter — that name no facility. A numeric expectedValue next to a filter is
// a value, not an id, and is left alone.
func (n *Network) hardcodedIDs(strategy *Strategy) []Finding {
	finder := &idFinder{network: n, hits: map[string]*idHit{}}
	if strategy.Root != nil {
		finder.visit(strategy.Root)
	}

	var out []Finding
	hits := finder.hits
	for _, id := range sortedStrings(hits) {
		out = append(out, Finding{Rule: RuleToolkitHardcodeID, Subject: id,
			Detail: fmt.Sprintf("the routing strategy %s compares with the facility id %s, which names no facility (in %s)",
				strategy.Name, id, strings.Join(hits[id].where, ", ")),
			Evidence: map[string]any{"strategy": strategy.ID, "in": hits[id].where},
			Next:     "The rule can never match that facility. Correct the id, or remove the comparison."})
	}
	return out
}

// idHit is where a facility id that names no facility was found.
type idHit struct{ where []string }

// idFinder walks a strategy's toolkit rules for hard-coded facility ids.
type idFinder struct {
	network *Network
	hits    map[string]*idHit
}

// note records id, found in where, unless it names a facility.
func (finder *idFinder) note(id, where string) {
	if _, ok := finder.network.lookupAny(id); ok {
		return
	}
	found, ok := finder.hits[id]
	if !ok {
		found = &idHit{}
		finder.hits[id] = found
	}
	if !slices.Contains(found.where, where) {
		found.where = append(found.where, where)
	}
}

// search looks for ids in a decoded rule, found in where.
func (finder *idFinder) search(value any, where string) {
	switch typed := value.(type) {
	case map[string]any:
		finder.searchObject(typed, where)
	case []any:
		for _, child := range typed {
			finder.search(child, where)
		}
	}
}

func (finder *idFinder) searchObject(object map[string]any, where string) {
	if path, ok := object["propertyPath"].(string); ok {
		for _, match := range facilityFilter.FindAllStringSubmatch(path, -1) {
			finder.note(match[2], where)
		}
		if expected, ok := object["expectedValue"].(string); ok && facilityField.MatchString(path) && expected != "" {
			finder.note(expected, where)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(object)) {
		finder.search(object[key], where)
	}
}

// decode searches raw, found in where, when it is JSON.
func (finder *idFinder) decode(raw json.RawMessage, where string) {
	var value any
	if len(raw) > 0 && json.Unmarshal(raw, &value) == nil {
		finder.search(value, where)
	}
}

// visit searches node's config and its conditions' rules, and the subtrees
// under them.
func (finder *idFinder) visit(node *StrategyNode) {
	finder.decode(node.Config.raw, node.Name)
	for _, condition := range node.Conditions {
		finder.decode(condition.Rule, condition.Name)
		if condition.Next != nil {
			finder.visit(condition.Next)
		}
	}
}
