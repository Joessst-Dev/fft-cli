package network

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// ConfigVersion is the config file format this fft reads and writes.
const ConfigVersion = 1

// DefaultConfigFile is the file `fft network check` reads when --config names
// none: the one next to the code that is checked into the team's repository.
const DefaultConfigFile = "fft-network.yaml"

// maxConfig caps the config file. It is read from a working copy, which may be
// anyone's clone; a file of megabytes is not one a person wrote.
const maxConfig = 4 << 20

// File is fft-network.yaml: what a team has pinned about its network's shape,
// what it expects of it, and which findings it has accepted for now.
//
// Every field is optional. What the file does not say, the check infers, and
// says on stderr that it did.
type File struct {
	Version  int              `yaml:"version" json:"version"`
	Rules    []string         `yaml:"rules,omitempty" json:"rules,omitempty"`
	Roles    RoleSelectors    `yaml:"roles,omitempty" json:"roles,omitzero"`
	Peers    *PeerSettings    `yaml:"peers,omitempty" json:"peers,omitempty"`
	Profiles *ProfileSource   `yaml:"profiles,omitempty" json:"profiles,omitempty"`
	Offline  *OfflineSettings `yaml:"offline,omitempty" json:"offline,omitempty"`
	Expect   []Expectation    `yaml:"expect,omitempty" json:"expect,omitempty"`
	Suppress []Suppression    `yaml:"suppress,omitempty" json:"suppress,omitempty"`
}

// OfflineSettings say how offline-ref tells a facility that is gone for good
// from one that is offline for a while.
type OfflineSettings struct {
	// ClosedSince is the facility field holding the day it closed:
	// customAttributes.<key>. A date that has passed is a closed facility, one
	// that lies ahead a temporarily offline one.
	ClosedSince string `yaml:"closedSince,omitempty" json:"closedSince,omitempty"`
}

// RoleSelectors say which facilities are hubs, stores and suppliers. A nil
// selector means the default: hubs by relative reach, stores are the other
// online managed facilities, suppliers the online SUPPLIER facilities.
type RoleSelectors struct {
	Hub      *Selector `yaml:"hub,omitempty" json:"hub,omitempty"`
	Store    *Selector `yaml:"store,omitempty" json:"store,omitempty"`
	Supplier *Selector `yaml:"supplier,omitempty" json:"supplier,omitempty"`
	// Custom are the roles a team names itself, such as a webshop. They can be
	// the subject of an expectation or the source it asks for, and nothing else:
	// the heuristic rules know only the three built-in roles, so a custom role
	// never changes what they report.
	//
	// The inline map is also where a mistyped built-in (stroe:) lands instead of
	// failing as an unknown field; Validate and Unmatched catch that.
	Custom map[string]*Selector `yaml:",inline" json:"-"`
}

// IsZero is what makes the JSON tag's omitzero drop an empty roles block.
func (r RoleSelectors) IsZero() bool {
	return r.Hub == nil && r.Store == nil && r.Supplier == nil && len(r.Custom) == 0
}

// MarshalJSON writes the custom roles beside the built-in ones, as the YAML
// does; encoding/json has no inline maps. A built-in wins a name clash, as it
// does when the YAML is decoded.
func (r RoleSelectors) MarshalJSON() ([]byte, error) {
	all := make(map[string]*Selector, len(r.Custom)+3)
	maps.Copy(all, r.Custom)
	for name, sel := range map[string]*Selector{"hub": r.Hub, "store": r.Store, "supplier": r.Supplier} {
		if sel != nil {
			all[name] = sel
		} else {
			delete(all, name)
		}
	}
	return json.Marshal(all)
}

// UnmarshalJSON reads the flat form MarshalJSON writes.
func (r *RoleSelectors) UnmarshalJSON(data []byte) error {
	var all map[string]*Selector
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	*r = RoleSelectors{Hub: all["hub"], Store: all["store"], Supplier: all["supplier"]}
	for name, sel := range all {
		if slices.Contains(roleNames, name) {
			continue
		}
		if r.Custom == nil {
			r.Custom = map[string]*Selector{}
		}
		r.Custom[name] = sel
	}
	return nil
}

// Selector picks facilities. Its fields combine with AND; an empty selector
// picks every facility.
type Selector struct {
	// Type is MANAGED_FACILITY or SUPPLIER.
	Type string `yaml:"type,omitempty" json:"type,omitempty"`
	// Facilities pins the selection to these facilities, by tenant id or
	// platform id.
	Facilities []string `yaml:"facilities,omitempty" json:"facilities,omitempty"`
	// Where matches facility fields: address.country, address.postalCode,
	// group (a facility group's id it belongs to), customAttributes.<key>.
	Where map[string]string `yaml:"where,omitempty" json:"where,omitempty"`
	// OutDegree "relative" selects hubs the way the heuristics do: those whose
	// connections reach MinJump times more facilities than the next one's. Only
	// a hub selector may say it.
	OutDegree string `yaml:"outDegree,omitempty" json:"outDegree,omitempty"`
	// MinJump is the ratio the reach heuristic uses: how many times more
	// facilities a hub must reach than the next one. With outDegree: relative it
	// picks the hubs; with pinned facilities it is the ratio config-drift holds
	// the pins against. Only a hub selector may say it.
	MinJump float64 `yaml:"minJump,omitempty" json:"minJump,omitempty"`
	// NotHubs are facilities reviewed and found not to be hubs, although their
	// connections reach as many facilities as a hub's do (one wide connection with
	// a long transit time, say). They are never reported as an unpinned hub and
	// never counted as one. Only a hub selector may say it.
	NotHubs []string `yaml:"notHubs,omitempty" json:"notHubs,omitempty"`
}

// OutDegreeRelative is the one OutDegree a selector may name.
const OutDegreeRelative = "relative"

// PeerSettings say which stores are compared with each other.
type PeerSettings struct {
	// By is a facility field: address.country (the default), address.postalCode
	// or customAttributes.<key>.
	By string `yaml:"by,omitempty" json:"by,omitempty"`
	// MinSize and Share are pointers so that an explicit 0 can be told from
	// "not set": a 0 silently replaced by the default would answer a question
	// the writer did not ask.
	MinSize *int     `yaml:"minSize,omitempty" json:"minSize,omitempty"`
	Share   *float64 `yaml:"share,omitempty" json:"share,omitempty"`
}

// ProfileSource says where the kinds of order come from.
type ProfileSource struct {
	// From is "decision-logs" (the default: the tags of the orders the
	// snapshot's decision logs routed) or "declared".
	From string `yaml:"from,omitempty" json:"from,omitempty"`
	// Declared are the profiles, each a map of tag id to value or, to say more
	// about the order, an object with tags, categories and recipient, when From
	// is "declared".
	Declared []DeclaredProfile `yaml:"declared,omitempty" json:"declared,omitempty"`
}

// DeclaredProfile is one declared kind of order: the tags it carries and, when
// it says so, the categories of its items and where its recipient lives, which
// is what lets a CATEGORY or TARGET_COUNTRY context entry be evaluated instead
// of left conditional. It may also carry a name, for the report and the check's
// output to show in place of the tags.
//
// A file writes it in either of two forms:
//
//	declared:
//	  - { orderType: restock }                     # the plain map: tags only
//	  - name: Hazmat restock                       # the structured form
//	    tags: { orderType: restock }
//	    categories: [HAZMAT]
//	    recipient: { country: DE }
//
// The two are told apart by shape, never by guessing at intent: an entry is the
// structured form only when every key is one of name, tags, categories or
// recipient, each has the shape that form gives it (name a scalar, tags and
// recipient a mapping, categories a list), and at least one key is not name. A
// tag genuinely named "tags" with a scalar value, or an entry whose only key is
// a tag named "name", is then still a plain map, so no file written for the
// plain form changes meaning.
// A value may be a YAML alias of an anchored one, so a long list of profiles can
// share one category list; the shape is judged on what the alias stands for.
type DeclaredProfile struct {
	// Name is nil when the profile is not named, and non-nil but empty for
	// `name: ""`, which Validate rejects. It labels the profile and nothing
	// more: findings and suppressions still tell profiles apart by
	// [Profile.String], which a rename must not change.
	Name *string
	Tags map[string]string
	// Categories is nil when the profile does not declare any, and non-nil but
	// empty for an explicit empty list, which Validate rejects: it would not say
	// what the writer meant.
	Categories []string
	Recipient  *Recipient
}

// structured reports whether the profile was written, or must be written, in
// the structured form.
func (d DeclaredProfile) structured() bool {
	return d.Name != nil || d.Categories != nil || d.Recipient != nil
}

// Profile is the order profile the declaration stands for.
func (d DeclaredProfile) Profile() Profile {
	tags := make([]TagValue, 0, len(d.Tags))
	for _, id := range sortedStrings(d.Tags) {
		tags = append(tags, TagValue{ID: id, Value: d.Tags[id]})
	}
	profile := NewProfile(tags).With(d.Categories, d.Recipient)
	if d.Name != nil {
		profile.Alias = *d.Name
	}
	return profile
}

// UnmarshalYAML reads either form; see [DeclaredProfile] for how it tells them
// apart.
func (d *DeclaredProfile) UnmarshalYAML(entry *yaml.Node) error {
	// The entry keeps its own line for the error below: once resolved, an
	// aliased entry would report the line of the anchor it points at.
	node := resolveAlias(entry)
	if node.Kind == yaml.MappingNode && structuredShape(node) {
		var raw struct {
			Name       *string           `yaml:"name"`
			Tags       map[string]string `yaml:"tags"`
			Categories *CategoryList     `yaml:"categories"`
			Recipient  *struct {
				Country string `yaml:"country"`
			} `yaml:"recipient"`
		}
		if err := node.Decode(&raw); err != nil {
			return err
		}
		*d = DeclaredProfile{Name: raw.Name, Tags: raw.Tags, Categories: declaredCategories(raw.Categories)}
		if raw.Recipient != nil {
			d.Recipient = &Recipient{Country: raw.Recipient.Country}
		}
		return rejectUnknownRecipientKeys(node)
	}
	var tags map[string]string
	if err := node.Decode(&tags); err != nil {
		if node.Kind == yaml.MappingNode && onlyShapeMismatches(err) {
			// A type mismatch names one key at a time and, for an alias, the
			// anchor's line. Say once, at the entry, what it should have been.
			// Anything else (a duplicate key) is about a valid plain map, so
			// the decoder's own message is the accurate one.
			return fmt.Errorf("line %d: a declared profile is either a map of tag id to value, or {name, tags, categories, recipient}", entry.Line)
		}
		return err
	}
	*d = DeclaredProfile{Tags: tags}
	return nil
}

// onlyShapeMismatches reports whether err is a yaml.v3 decode failure made up
// solely of "cannot unmarshal X into Y" rows. yaml.v3 reports a duplicate key
// as a *yaml.TypeError as well, so the type alone cannot tell the two apart;
// the row text is the only discriminator it offers.
func onlyShapeMismatches(err error) bool {
	var typeError *yaml.TypeError
	if !errors.As(err, &typeError) || len(typeError.Errors) == 0 {
		return false
	}
	for _, row := range typeError.Errors {
		if !strings.Contains(row, ": cannot unmarshal ") {
			return false
		}
	}
	return true
}

// maxAliasDepth bounds resolveAlias. yaml.v3 never makes an alias point at
// another alias, so one step is all it takes today; the bound only keeps a
// future parser or a hand-built node from looping.
const maxAliasDepth = 8

// resolveAlias returns the node an alias stands for, or node itself when it is
// not an alias. node.Decode follows aliases on its own, so this is for the
// code that looks at a node's Kind or Content before decoding it.
//
// It is not specific to declared profiles: any shape check on a node a user may
// have written as an alias should go through it rather than grow its own.
func resolveAlias(node *yaml.Node) *yaml.Node {
	for i := 0; i < maxAliasDepth && node != nil && node.Kind == yaml.AliasNode && node.Alias != nil; i++ {
		node = node.Alias
	}
	return node
}

// structuredShape reports whether a mapping is the structured form: only its
// four keys, each as a scalar, mapping or list as the form needs, and at least
// one of them not name.
func structuredShape(node *yaml.Node) bool {
	described := false
	for i := 0; i+1 < len(node.Content); i += 2 {
		kind := resolveAlias(node.Content[i+1]).Kind
		key := node.Content[i].Value
		described = described || key != "name"
		if want, ok := structuredKeyKind(key); !ok || kind != want {
			return false
		}
	}
	return described
}

// structuredKeyKind is the kind of node the structured form gives key, and
// false for a key the form does not have.
func structuredKeyKind(key string) (yaml.Kind, bool) {
	switch key {
	case "name":
		return yaml.ScalarNode, true
	case "tags", "recipient":
		return yaml.MappingNode, true
	case "categories":
		return yaml.SequenceNode, true
	}
	return 0, false
}

// rejectUnknownRecipientKeys makes a recipient field this fft does not know an
// error, as KnownFields does for the rest of the file: a custom unmarshaler
// is not under that setting, and a misspelt `contry:` would otherwise declare
// an empty recipient.
func rejectUnknownRecipientKeys(node *yaml.Node) error {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value != "recipient" {
			continue
		}
		if err := rejectUnknownKeysOf(resolveAlias(node.Content[i+1])); err != nil {
			return err
		}
	}
	return nil
}

// rejectUnknownKeysOf is [rejectUnknownRecipientKeys] for one recipient mapping.
func rejectUnknownKeysOf(recipient *yaml.Node) error {
	for j := 0; j+1 < len(recipient.Content); j += 2 {
		if keyNode := recipient.Content[j]; keyNode.Value != "country" {
			return fmt.Errorf("line %d: field %s not found in type network.Recipient", keyNode.Line, keyNode.Value)
		}
	}
	return nil
}

// MarshalJSON writes the form the profile was declared in, so that each form
// round-trips.
func (d DeclaredProfile) MarshalJSON() ([]byte, error) {
	if !d.structured() {
		return json.Marshal(d.Tags)
	}
	// A profile structured only by its name must still write tags, even empty:
	// {"name":"X"} alone reads back as the plain map of one tag called name,
	// which matches different orders.
	var tags *map[string]string
	if len(d.Tags) > 0 || (d.Categories == nil && d.Recipient == nil) {
		t := d.Tags
		if t == nil {
			t = map[string]string{}
		}
		tags = &t
	}
	return json.Marshal(struct {
		Name       *string            `json:"name,omitempty"`
		Tags       *map[string]string `json:"tags,omitempty"`
		Categories []string           `json:"categories,omitempty"`
		Recipient  *Recipient         `json:"recipient,omitempty"`
	}{d.Name, tags, d.Categories, d.Recipient})
}

// MarshalYAML writes the form the profile was declared in, as MarshalJSON does.
func (d DeclaredProfile) MarshalYAML() (any, error) {
	if !d.structured() {
		return d.Tags, nil
	}
	var tags *map[string]string
	if len(d.Tags) > 0 || (d.Categories == nil && d.Recipient == nil) {
		t := d.Tags
		if t == nil {
			t = map[string]string{}
		}
		tags = &t
	}
	return struct {
		Name       *string            `yaml:"name,omitempty"`
		Tags       *map[string]string `yaml:"tags,omitempty"`
		Categories []string           `yaml:"categories,omitempty"`
		Recipient  *Recipient         `yaml:"recipient,omitempty"`
	}{d.Name, tags, d.Categories, d.Recipient}, nil
}

// WriteYAML writes the file as YAML, in the order the format documents its
// keys. It is what `fft network config show` prints: the effective file, which
// reads back as the same config. Comments are not part of it.
func (f File) WriteYAML(out io.Writer) error {
	enc := yaml.NewEncoder(out)
	enc.SetIndent(2)
	if err := enc.Encode(f); err != nil {
		return fmt.Errorf("render YAML: %w", err)
	}
	return enc.Close()
}

// UnmarshalJSON reads either form, by the same shape rule as the YAML.
func (d *DeclaredProfile) UnmarshalJSON(data []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	structured, described := true, false
	for key, value := range keys {
		first := byte(0)
		if t := bytes.TrimSpace(value); len(t) > 0 {
			first = t[0]
		}
		described = described || key != "name"
		switch key {
		case "name":
			structured = structured && first == '"'
		case "tags", "recipient":
			structured = structured && first == '{'
		case "categories":
			structured = structured && first == '['
		default:
			structured = false
		}
	}
	if !structured || !described {
		var tags map[string]string
		if err := json.Unmarshal(data, &tags); err != nil {
			return err
		}
		*d = DeclaredProfile{Tags: tags}
		return nil
	}
	var raw struct {
		Name       *string           `json:"name"`
		Tags       map[string]string `json:"tags"`
		Categories *CategoryList     `json:"categories"`
		Recipient  *Recipient        `json:"recipient"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	*d = DeclaredProfile{Name: raw.Name, Tags: raw.Tags, Categories: declaredCategories(raw.Categories), Recipient: raw.Recipient}
	return nil
}

// declaredCategories keeps a written empty list apart from no list at all:
// Validate rejects the first, which would not say what the writer meant.
func declaredCategories(list *CategoryList) []string {
	if list == nil {
		return nil
	}
	if categories := []string(*list); categories != nil {
		return categories
	}
	return []string{}
}

// The profile sources.
const (
	ProfilesFromDecisionLogs = "decision-logs"
	ProfilesDeclared         = "declared"
)

// Expectation is an invariant the team declares about the facilities a selector
// picks: each is reachable from at least AtLeast, and at most AtMost, sources
// of a role, or of a set of facilities the expectation names (ReachableFrom),
// and/or each carries the data Has says. It names at least one of the two; with
// both, a facility must meet both.
type Expectation struct {
	Name string    `yaml:"name" json:"name"`
	For  ExpectFor `yaml:"for" json:"for"`
	// Profiles scopes the expectation to the order profiles any of its entries
	// matches. Without it every profile is evaluated.
	Profiles []ProfileMatcher `yaml:"profiles,omitempty" json:"profiles,omitempty"`
	// ReachableFrom is the reach each facility must have; nil when the file
	// leaves it out. A pointer, so that the file's `reachableFrom: {}` or
	// `atLeast: 0` is told apart from it being left out: a written reach is
	// validated as written, never silently dropped beside a has.
	ReachableFrom *ExpectFrom `yaml:"reachableFrom,omitempty" json:"reachableFrom,omitempty"`
	// Has is what each facility's own fields must hold, by field path; see
	// [Predicate]. It reads the snapshot's facilities and sends no request.
	Has map[string]Predicate `yaml:"has,omitempty" json:"has,omitempty"`
}

// ExpectFor is which facilities an expectation is about.
type ExpectFor struct {
	Role  string            `yaml:"role" json:"role"`
	Where map[string]string `yaml:"where,omitempty" json:"where,omitempty"`
}

// ExpectFrom is what must reach them: the facilities of a role, or the ones a
// selector names (Type, Facilities, Where, the fields a role selector has).
// The two forms exclude each other. The selector fields are flat, not a nested
// selector, so that the file reads `reachableFrom: {facilities: [HUB-01], atLeast: 1}`.
type ExpectFrom struct {
	Role       string            `yaml:"role,omitempty" json:"role,omitempty"`
	Type       string            `yaml:"type,omitempty" json:"type,omitempty"`
	Facilities []string          `yaml:"facilities,omitempty" json:"facilities,omitempty"`
	Where      map[string]string `yaml:"where,omitempty" json:"where,omitempty"`
	// AtLeast is the lower bound, counted within the role or, with a selector,
	// within the named set: with facilities: [HUB-01, HUB-02], 2 means both. It
	// may be left out when AtMost is set, which leaves the expectation with no
	// lower bound.
	AtLeast int `yaml:"atLeast,omitempty" json:"atLeast,omitempty"`
	// AtMost is the upper bound, for an invariant that is an exclusion: a
	// facility that must not be reachable. A pointer, because atMost: 0 is the
	// main use and must be told apart from "not set".
	AtMost *int `yaml:"atMost,omitempty" json:"atMost,omitempty"`
	// MaxTransitDays, when set, counts only connections whose fallback transit
	// time is at most this many days. A connection without one does not count.
	MaxTransitDays *float64 `yaml:"maxTransitDays,omitempty" json:"maxTransitDays,omitempty"`
	// MaxCost, when set, counts only connections with a flat fallback cost of
	// at most this much, in major units (4.50, not 450 cents). A connection
	// without one does not count. The number has no currency, so it is only read
	// where the snapshot's costs are all in one.
	MaxCost *float64 `yaml:"maxCost,omitempty" json:"maxCost,omitempty"`
}

// reach is the expectation's reachableFrom, the zero value when it has none.
// Callers read it only after [ExpectFrom.given] says there is one; it spares
// them a nil check on the fields.
func (e Expectation) reach() ExpectFrom {
	if e.ReachableFrom == nil {
		return ExpectFrom{}
	}
	return *e.ReachableFrom
}

// given reports whether the file wrote a reachableFrom at all, whatever is in
// it: an empty one is a mistake to report, not a reach to ignore.
func (f *ExpectFrom) given() bool { return f != nil }

// namesSet reports whether the expectation spells out any selector field, even
// an empty one: `facilities: []` is a selector that is wrong, not a role form.
func (f ExpectFrom) namesSet() bool { return f.end().namesSet() }

// selector is the set of facilities the expectation names, or nil in the role
// form.
func (f ExpectFrom) selector() *Selector { return f.end().selector() }

// end is the sources as a [ConnectionEnd], which carries the checks the two
// share.
func (f ExpectFrom) end() ConnectionEnd {
	return ConnectionEnd{Role: f.Role, Type: f.Type, Facilities: f.Facilities, Where: f.Where}
}

// Suppression accepts one finding until a date. It needs a reason, so the next
// person can judge whether it still holds, and an expiry, so that it is judged.
type Suppression struct {
	// Rule is a rule id, or the name of an expectation.
	Rule string `yaml:"rule" json:"rule"`
	// Facility is the finding's subject: a facility's tenant id, the reference
	// a dangling-ref finding names, or, for config-drift, an order profile
	// such as orderType=express.
	Facility string `yaml:"facility,omitempty" json:"facility,omitempty"`
	// Where accepts the findings of every facility whose fields match, instead of
	// one named facility: customAttributes.kind: technical. Only a rule whose
	// subject is a facility can match.
	Where map[string]string `yaml:"where,omitempty" json:"where,omitempty"`
	// Connection accepts the findings of the connections it describes, for the
	// connection-* rules. Their subject is the source, and a decision about a
	// kind of connection (every leg into a crossdock is free) is not a decision
	// about each source: naming the sources would take one entry per source and
	// hide the source's other connections too. Exactly one of Facility, Where and
	// Connection is set.
	Connection *ConnectionMatch `yaml:"connection,omitempty" json:"connection,omitempty"`
	Reason     string           `yaml:"reason" json:"reason"`
	Until      Date             `yaml:"until" json:"until"`
}

// ConnectionMatch describes connections. Its fields combine with AND, and a
// field left out matches every connection.
type ConnectionMatch struct {
	From *ConnectionEnd `yaml:"from,omitempty" json:"from,omitempty"`
	// To matches a connection only when it leads to a facility the end names
	// and every online facility it can lead to is one the end names; a closed
	// facility the end leaves out is not one it can lead to. See
	// [Network.StaticTargets].
	To *ConnectionEnd `yaml:"to,omitempty" json:"to,omitempty"`
	// Categories matches a connection whose context has a CATEGORY entry, not
	// a NOT one, naming at least one of them.
	Categories CategoryList `yaml:"categories,omitempty" json:"categories,omitempty"`
}

// empty reports whether the match says nothing, and so would accept every
// connection: never what the writer meant.
func (m ConnectionMatch) empty() bool {
	return m.From == nil && m.To == nil && m.Categories == nil
}

// ConnectionEnd names facilities the way an expectation's reachableFrom does: a
// role, or the selector fields, flat. The two forms exclude each other.
type ConnectionEnd struct {
	Role       string            `yaml:"role,omitempty" json:"role,omitempty"`
	Type       string            `yaml:"type,omitempty" json:"type,omitempty"`
	Facilities []string          `yaml:"facilities,omitempty" json:"facilities,omitempty"`
	Where      map[string]string `yaml:"where,omitempty" json:"where,omitempty"`
}

// namesSet reports whether the end spells out any selector field, even an
// empty one: `facilities: []` is a selector that is wrong, not a role form.
func (e ConnectionEnd) namesSet() bool {
	return e.Type != "" || e.Facilities != nil || e.Where != nil
}

// selector is the set of facilities the end names, or nil in the role form.
func (e ConnectionEnd) selector() *Selector {
	if !e.namesSet() {
		return nil
	}
	return &Selector{Type: e.Type, Facilities: e.Facilities, Where: e.Where}
}

// Date is a calendar day, written 2027-01-15.
type Date struct{ time.Time }

// UnmarshalYAML reads a YYYY-MM-DD date.
func (d *Date) UnmarshalYAML(node *yaml.Node) error {
	t, err := time.Parse(time.DateOnly, node.Value)
	if err != nil {
		return fmt.Errorf("line %d: %q is not a date: write it as YYYY-MM-DD", node.Line, node.Value)
	}
	d.Time = t
	return nil
}

// Passed reports whether the day after d has begun on now's calendar, in now's
// own location. d is parsed as UTC midnight, so comparing it with the instant
// now would end a suppression at 16:00 on its last day west of UTC and an hour
// into the next day east of it; "through that day" is a calendar statement, and
// the caller's calendar is the one that counts.
func (d Date) Passed(now time.Time) bool {
	year, month, day := now.Date()
	return !time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Before(d.AddDate(0, 0, 1))
}

// MarshalYAML writes the date as YYYY-MM-DD.
func (d Date) MarshalYAML() (any, error) { return d.Format(time.DateOnly), nil }

// MarshalJSON writes the date as YYYY-MM-DD.
func (d Date) MarshalJSON() ([]byte, error) { return json.Marshal(d.Format(time.DateOnly)) }

// OneOrMany is a list of strings that may be written as a single scalar:
// `orderType: restock` and `orderType: [restock, transfer]` are the same shape.
type OneOrMany []string

// UnmarshalYAML reads a scalar or a sequence of scalars.
func (o *OneOrMany) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		*o = OneOrMany{node.Value}
		return nil
	case yaml.SequenceNode:
		values, err := scalarValues(node.Content)
		if err != nil {
			return err
		}
		*o = values
		return nil
	}
	return fmt.Errorf("line %d: write a tag value as a string or a list of strings", node.Line)
}

// scalarValues is the values of a sequence's items, every one a scalar.
func scalarValues(items []*yaml.Node) (OneOrMany, error) {
	out := make(OneOrMany, 0, len(items))
	for _, item := range items {
		if item.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("line %d: write a tag value as a string", item.Line)
		}
		out = append(out, item.Value)
	}
	return out, nil
}

// MarshalJSON writes a single value as a string and several as an array, the
// two forms the file accepts.
func (o OneOrMany) MarshalJSON() ([]byte, error) {
	if len(o) == 1 {
		return json.Marshal(o[0])
	}
	return json.Marshal([]string(o))
}

// MarshalYAML writes a single value as a scalar and several as a sequence.
func (o OneOrMany) MarshalYAML() (any, error) {
	if len(o) == 1 {
		return o[0], nil
	}
	return []string(o), nil
}

// UnmarshalJSON reads a string or an array of strings, the two forms
// [OneOrMany.MarshalJSON] writes.
func (o *OneOrMany) UnmarshalJSON(data []byte) error {
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		*o = OneOrMany{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return errors.New("write a tag value as a string or a list of strings")
	}
	*o = many
	return nil
}

// matchesProfile reports whether the expectation is evaluated for profile: always
// when it names no profiles, otherwise when any entry matches.
func (e Expectation) matchesProfile(profile Profile) bool {
	if len(e.Profiles) == 0 {
		return true
	}
	return slices.ContainsFunc(e.Profiles, func(matcher ProfileMatcher) bool { return matcher.Matches(profile) })
}

// roleNames are the built-in roles.
var roleNames = []string{string(KindHub), string(KindStore), string(KindSupplier)}

// minReplaceLen is how long a built-in role name must be for one replaced letter
// to look like a typo of it.
const minReplaceLen = 5

// customRoleName is what a user-defined role may be called.
var customRoleName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// validRoles are the role names an expectation may use: the built-in ones, then
// the custom ones in name order.
func (lf *LoadedFile) validRoles() []string {
	return append(slices.Clone(roleNames), sortedStrings(lf.Roles.Custom)...)
}

// customRoleProblem says why name cannot be a custom role, or "" when it can.
func customRoleProblem(name string) string {
	for _, builtIn := range roleNames {
		switch {
		case name == builtIn:
			return fmt.Sprintf("%q is a built-in role; it is set by its own key, not defined again", name)
		case strings.EqualFold(name, builtIn):
			return fmt.Sprintf("role names are lower case, and %q would not name the built-in %q", name, builtIn)
		}
	}
	switch {
	case name == string(KindAny):
		return fmt.Sprintf("%q is reserved for the coverage matrix's every-source column", name)
	case !customRoleName.MatchString(name):
		return fmt.Sprintf("%q is not a role name: use lower case letters, digits and hyphens, starting with a letter", name)
	}
	for _, builtIn := range roleNames {
		if withinOneTypo(name, builtIn) {
			return fmt.Sprintf("%q is one typo away from the built-in role %q, and would be read as a new role "+
				"rather than as %s; spell it %q, or choose a name that cannot be mistaken for it", name, builtIn, builtIn, builtIn)
		}
	}
	return ""
}

// withinOneTypo reports whether word and other differ by one inserted or deleted
// letter, by two neighbouring letters swapped, or, in a word of five letters or
// more, by one replaced letter. A replaced letter in "hub" makes "pub" or "tub",
// which are other words rather than slips of the keyboard.
func withinOneTypo(word, other string) bool {
	if word == other {
		return false
	}
	longer, shorter := word, other
	if len(longer) < len(shorter) {
		longer, shorter = shorter, longer
	}
	switch len(longer) - len(shorter) {
	case 0:
		return replacedOrSwapped(longer, shorter)
	case 1:
		i := 0
		for i < len(shorter) && longer[i] == shorter[i] {
			i++
		}
		return longer[i+1:] == shorter[i:]
	}
	return false
}

// replacedOrSwapped is [withinOneTypo] for two different words of one length.
func replacedOrSwapped(word, other string) bool {
	var diff []int
	for i := range word {
		if word[i] != other[i] {
			diff = append(diff, i)
		}
	}
	return (len(diff) == 1 && len(other) >= minReplaceLen) || (len(diff) == 2 && diff[1] == diff[0]+1 && word[diff[0]] == other[diff[1]] && word[diff[1]] == other[diff[0]])
}

// Problem is one thing wrong with a config file.
type Problem struct {
	// File is the base file the problem is in, when the config extends one, and
	// empty for a problem in the config file itself.
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

func (p Problem) String() string {
	var text strings.Builder
	switch {
	case p.File != "" && p.Line > 0:
		fmt.Fprintf(&text, "line %d of %s: ", p.Line, p.File)
	case p.File != "":
		fmt.Fprintf(&text, "in %s: ", p.File)
	case p.Line > 0:
		fmt.Fprintf(&text, "line %d: ", p.Line)
	}
	if p.Path != "" {
		text.WriteString(p.Path)
		text.WriteString(": ")
	}
	text.WriteString(p.Message)
	return text.String()
}

// ConfigError is a config file that cannot be used. It exits 3, like any
// config fft cannot use.
type ConfigError struct {
	Path     string
	Problems []Problem
}

func (e *ConfigError) Error() string {
	parts := make([]string, len(e.Problems))
	for i, problem := range e.Problems {
		parts[i] = problem.String()
	}
	return fmt.Sprintf("%s: %s", e.Path, strings.Join(parts, "; "))
}

// ExitCode is 3: the config is unusable.
func (e *ConfigError) ExitCode() int { return exitcode.Config }

// Hint says where to look.
func (e *ConfigError) Hint() string {
	return "fft network config validate lists every problem; fft network config schema prints the format."
}

// LoadedFile is a config file and the YAML tree it was read from, which is what
// lets a problem found after decoding still name its line.
type LoadedFile struct {
	File
	Path string
	// Base is the file Path extends, as a path fft can open, or "" when it
	// extends none. The File is then the two merged.
	Base string
	root *yaml.Node
	// baseNodes are the nodes of the merged tree that came from Base, which is
	// how a problem found after the merge names the file it is in.
	baseNodes map[*yaml.Node]bool
}

// ReadConfig reads and checks a config file, and the base it extends if it
// extends one. A missing file is fs.ErrNotExist, so a caller can tell "there is
// no config" from "the config is wrong".
func ReadConfig(path string) (*LoadedFile, error) {
	data, err := readLimited(path)
	if err != nil {
		return nil, err
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, &ConfigError{Path: path, Problems: yamlProblems(err)}
	}
	if extendsKey, extendsValue := topKey(&root, keyExtends); extendsKey != nil {
		return parseExtending(data, path, &root, extendsKey, extendsValue)
	}
	return ParseConfig(data, path)
}

// ParseConfig decodes a config file strictly and checks what it says. path
// names it in errors. It reads one file: a file that extends another is read
// with [ReadConfig], which can open the base.
func ParseConfig(data []byte, path string) (*LoadedFile, error) {
	loaded := &LoadedFile{Path: path}

	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, &ConfigError{Path: path, Problems: yamlProblems(err)}
	}
	loaded.root = &root
	// The decoder would call these unknown fields; say what they need instead.
	var layered []Problem
	if extendsKey, _ := topKey(&root, keyExtends); extendsKey != nil {
		layered = append(layered, Problem{Line: extendsKey.Line, Path: keyExtends,
			Message: "a file that extends another is read from disk, where its base can be found"})
	}
	for _, key := range []string{keyExpectAppend, keySuppressAppend} {
		if keyNode, _ := topKey(&root, key); keyNode != nil {
			layered = append(layered, Problem{Line: keyNode.Line, Path: key,
				Message: fmt.Sprintf("adds to a base's %s, and this file extends none: write %s", appendTo[key], appendTo[key])})
		}
	}
	if layered != nil {
		sortProblems(layered)
		return nil, &ConfigError{Path: path, Problems: layered}
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	// A field this fft does not know is a file written for another version, or a
	// typo — `suppres:` — that would otherwise switch a suppression off silently.
	dec.KnownFields(true)
	if err := dec.Decode(&loaded.File); err != nil && !errors.Is(err, io.EOF) {
		return nil, &ConfigError{Path: path, Problems: yamlProblems(err)}
	}

	if problems := loaded.Validate(); len(problems) > 0 {
		return nil, &ConfigError{Path: path, Problems: problems}
	}
	return loaded, nil
}

var yamlLine = regexp.MustCompile(`^(?:yaml: )?line (\d+): (.*)$`)

// yamlProblems turns the YAML library's errors into problems with lines.
func yamlProblems(err error) []Problem {
	var typeError *yaml.TypeError
	msgs := []string{err.Error()}
	if errors.As(err, &typeError) {
		msgs = typeError.Errors
	}
	out := make([]Problem, 0, len(msgs))
	for _, message := range msgs {
		if match := yamlLine.FindStringSubmatch(message); match != nil {
			line, _ := strconv.Atoi(match[1])
			out = append(out, Problem{Line: line, Message: match[2]})
			continue
		}
		out = append(out, Problem{Message: strings.TrimPrefix(message, "yaml: ")})
	}
	return out
}

// roleSelectors lists the role selectors in a fixed order: the built-in roles,
// then the custom ones by name. Ranging over a map of them would make the order
// of the problems, and so of the message `check` prints, change from run to run.
func (lf *LoadedFile) roleSelectors() []struct {
	name string
	sel  *Selector
} {
	out := []struct {
		name string
		sel  *Selector
	}{{"hub", lf.Roles.Hub}, {"store", lf.Roles.Store}, {"supplier", lf.Roles.Supplier}}
	for _, name := range sortedStrings(lf.Roles.Custom) {
		out = append(out, struct {
			name string
			sel  *Selector
		}{name, lf.Roles.Custom[name]})
	}
	return out
}

// sortProblems orders problems by line, then path, so the same file always
// gives the same report: two runs can be diffed.
func sortProblems(problems []Problem) {
	slices.SortStableFunc(problems, func(left, right Problem) int {
		return cmp.Or(strings.Compare(left.File, right.File), left.Line-right.Line, strings.Compare(left.Path, right.Path))
	})
}

// problemSink collects a check's problems in the order they are found, each
// on the line of the path it names.
type problemSink struct {
	file     *LoadedFile
	problems []Problem
}

// bad records a problem at path.
func (sink *problemSink) bad(path, format string, args ...any) {
	sink.problems = append(sink.problems, Problem{Line: sink.file.line(path), Path: path, Message: fmt.Sprintf(format, args...)})
}

// add records problems another check found, in their order.
func (sink *problemSink) add(problems ...Problem) {
	sink.problems = append(sink.problems, problems...)
}

// Validate reports what is wrong with the file on its own, without a
// snapshot: values out of range, names that clash, a suppression with no
// reason. Expired suppressions are not among them — see [LoadedFile.Expired].
func (lf *LoadedFile) Validate() []Problem {
	sink := &problemSink{file: lf}
	file := lf.File

	if file.Version != ConfigVersion {
		sink.bad("version", "must be %d, the format this fft reads; got %d", ConfigVersion, file.Version)
	}
	for i, rule := range file.Rules {
		if !slices.Contains(RuleIDs(), rule) {
			sink.bad(fmt.Sprintf("rules[%d]", i), "unknown rule %q: want one of %s", rule, strings.Join(RuleIDs(), ", "))
		}
	}

	lf.validateRoles(sink)
	validatePeers(file.Peers, sink.bad)
	lf.validateProfileSource(file.Profiles, sink.bad)
	names := lf.validateExpectations(file.Expect, sink)

	if offline := file.Offline; offline != nil && offline.ClosedSince != "" {
		if message := closedSinceProblem(offline.ClosedSince); message != "" {
			sink.bad("offline.closedSince", "%s", message)
		}
	}

	lf.validateSuppressions(file.Suppress, names, sink.bad)
	return lf.locate(sink.problems)
}

// validateRoles checks the custom roles' names and every role's selector.
func (lf *LoadedFile) validateRoles(sink *problemSink) {
	for _, name := range sortedStrings(lf.Roles.Custom) {
		if message := customRoleProblem(name); message != "" {
			sink.bad("roles."+name, "%s", message)
		} else if lf.Roles.Custom[name] == nil {
			sink.bad("roles."+name, "say which facilities the role is, such as type: MANAGED_FACILITY")
		}
	}
	for _, role := range lf.roleSelectors() {
		if role.sel == nil {
			continue
		}
		lf.validateRoleSelector(role.name, role.sel, sink)
	}
}

// validateRoleSelector checks the selector of the role called name.
func (lf *LoadedFile) validateRoleSelector(name string, sel *Selector, sink *problemSink) {
	path := "roles." + name
	if sel.Type != "" && sel.Type != TypeManaged && sel.Type != TypeSupplier {
		sink.bad(path+".type", "must be %s or %s, not %q", TypeManaged, TypeSupplier, sel.Type)
	}
	if sel.OutDegree != "" && sel.OutDegree != OutDegreeRelative {
		sink.bad(path+".outDegree", "must be %q, not %q", OutDegreeRelative, sel.OutDegree)
	}
	if sel.OutDegree != "" && name != "hub" {
		sink.bad(path+".outDegree", "only the hub role is chosen by reach")
	}
	if sel.OutDegree != "" && len(sel.Facilities) > 0 {
		sink.bad(path, "pin the facilities or choose them by reach, not both")
	}
	sink.add(lf.hubOnlyProblems(name, sel)...)
	validateWhere(path+".where.", sel.Where, sink.bad)
}

// validateWhere checks that every key of a where names a field fft can read;
// prefix is the path each key's problem is reported under.
func validateWhere(prefix string, where map[string]string, bad func(path, format string, args ...any)) {
	for key := range where {
		if !validField(key) {
			bad(prefix+key, "unknown field: want address.country, address.postalCode, group or customAttributes.<key>")
		}
	}
}

// validatePeers checks the peers settings, when the file has them.
func validatePeers(peers *PeerSettings, bad func(path, format string, args ...any)) {
	if peers == nil {
		return
	}
	if peers.By != "" && (!validField(peers.By) || peers.By == "group") {
		bad("peers.by", "must be address.country, address.postalCode or customAttributes.<key>, not %q", peers.By)
	}
	if peers.MinSize != nil && *peers.MinSize < 1 {
		bad("peers.minSize", "must be at least 1")
	}
	if peers.Share != nil && (*peers.Share <= 0 || *peers.Share > 1) {
		bad("peers.share", "must be a fraction above 0 and at most 1, such as 0.9")
	}
}

// validateProfileSource checks where the profiles come from, when the file
// says.
func (lf *LoadedFile) validateProfileSource(profileSource *ProfileSource, bad func(path, format string, args ...any)) {
	if profileSource == nil {
		return
	}
	switch profileSource.From {
	case "", ProfilesFromDecisionLogs:
		if len(profileSource.Declared) > 0 {
			bad("profiles.declared", "is read only with from: declared")
		}
	case ProfilesDeclared:
		if len(profileSource.Declared) == 0 {
			bad("profiles.declared", "from: declared needs at least one profile")
		}
		lf.validateDeclaredList(profileSource.Declared, bad)
	default:
		bad("profiles.from", "must be %s or %s, not %q", ProfilesFromDecisionLogs, ProfilesDeclared, profileSource.From)
	}
}

// validateDeclaredList checks each declared profile, and that no two share a
// name or a profile.
func (lf *LoadedFile) validateDeclaredList(declaredList []DeclaredProfile, bad func(path, format string, args ...any)) {
	named := map[string]int{}
	byProfile := map[string]int{}
	for i, declared := range declaredList {
		path := fmt.Sprintf("profiles.declared[%d]", i)
		lf.validateDeclared(path, declared, bad)
		// Two columns under one name could not be told apart, which is
		// the one thing the name is for.
		if declared.Name == nil || strings.TrimSpace(*declared.Name) == "" {
			continue
		}
		// Trimmed, because "Restock" and "Restock " head the same
		// column as far as a reader can tell.
		name := strings.TrimSpace(*declared.Name)
		if j, ok := named[name]; ok {
			bad(path+".name", "%q already names profiles.declared[%d]; give each profile its own name", name, j)
			continue
		}
		named[name] = i
		// The check labels findings by profile string, so one profile
		// under two names would show only the last of them.
		key := declared.Profile().String()
		if j, ok := byProfile[key]; ok {
			bad(path+".name", "profiles.declared[%d] already declares this profile under another name; one profile takes one name", j)
			continue
		}
		byProfile[key] = i
	}
}

// validateExpectations checks every expectation, and returns the names they
// take, which a suppression's rule may be.
func (lf *LoadedFile) validateExpectations(expectations []Expectation, sink *problemSink) map[string]bool {
	names := map[string]bool{}
	valid := lf.validRoles()
	for i, expectation := range expectations {
		lf.validateExpectation(fmt.Sprintf("expect[%d]", i), expectation, names, valid, sink)
	}
	return names
}

// validateExpectation checks one expectation, written at path. names are the
// names of the expectations before it, and it adds its own; valid are the
// roles it may be for.
func (lf *LoadedFile) validateExpectation(path string, expectation Expectation, names map[string]bool, valid []string, sink *problemSink) {
	switch {
	case expectation.Name == "":
		sink.bad(path+".name", "every expectation needs a name, which its findings and suppressions use")
	case slices.Contains(RuleIDs(), expectation.Name):
		sink.bad(path+".name", "%q is a rule id; name the expectation something else", expectation.Name)
	case names[expectation.Name]:
		sink.bad(path+".name", "%q names two expectations", expectation.Name)
	}
	names[expectation.Name] = true
	if !slices.Contains(valid, expectation.For.Role) {
		sink.bad(path+".for.role", "must be one of %s, not %q", strings.Join(valid, ", "), expectation.For.Role)
	}
	validateWhere(path+".for.where.", expectation.For.Where, sink.bad)
	switch {
	case expectation.ReachableFrom.given():
		lf.validateReach(path+".reachableFrom", *expectation.ReachableFrom, sink)
	case expectation.Has == nil:
		sink.bad(path, "say what the facilities must meet: reachableFrom, has, or both")
	case len(expectation.Profiles) > 0:
		// A facility's fields are the same for every order, so there is no
		// profile to scope a has to.
		sink.bad(path+".profiles", "scopes reach to order profiles: add reachableFrom, or leave profiles out")
	}
	if expectation.Has != nil {
		lf.validateHas(path+".has", expectation.Has, sink.bad)
	}
	lf.validateMatchers(path, expectation.Profiles, sink.bad)
}

// validateReach checks an expectation's reachableFrom, written at path.
func (lf *LoadedFile) validateReach(path string, reach ExpectFrom, sink *problemSink) {
	sink.add(lf.validReachableFrom(path, reach)...)
	validateBounds(reach, path, sink.bad)
	if days := reach.MaxTransitDays; days != nil && *days < 0 {
		sink.bad(path+".maxTransitDays", "must not be negative")
	}
	if cost := reach.MaxCost; cost != nil && *cost < 0 {
		sink.bad(path+".maxCost", "must not be negative")
	}
}

// validateSuppressions checks every suppression; names are the expectations'
// names, which a suppression's rule may be.
func (lf *LoadedFile) validateSuppressions(suppressions []Suppression, names map[string]bool, bad func(path, format string, args ...any)) {
	for i, suppression := range suppressions {
		path := fmt.Sprintf("suppress[%d]", i)
		if !slices.Contains(RuleIDs(), suppression.Rule) && !names[suppression.Rule] {
			bad(path+".rule", "%q is neither a rule id nor the name of an expectation", suppression.Rule)
		}
		lf.validateSuppressionSubject(suppression, path, bad)
		if strings.TrimSpace(suppression.Reason) == "" {
			bad(path+".reason", "say why the finding is accepted, so the next person can judge whether it still is")
		}
		if suppression.Until.IsZero() {
			bad(path+".until", "give the date it stops applying, as YYYY-MM-DD")
		}
	}
}

// validReachableFrom checks that an expectation names its sources one way: a
// role, or a selector.
func (lf *LoadedFile) validReachableFrom(path string, reach ExpectFrom) []Problem {
	var out []Problem
	bad := func(path, format string, args ...any) {
		out = append(out, Problem{Line: lf.line(path), Path: path, Message: fmt.Sprintf(format, args...)})
	}
	lf.validateEnd(path, "the sources", reach.end(), bad)
	// Only a bare list bounds the set: with type or where the set is whatever
	// they match, which the snapshot decides.
	if count := len(reach.Facilities); reach.Role == "" && count > 0 && reach.Type == "" && reach.Where == nil && reach.AtLeast > count {
		bad(path+".atLeast", "is %d, but facilities names only %d: no store could ever have that many", reach.AtLeast, count)
	}
	return out
}

// validateEnd checks that an end names its facilities one way, a role or a
// selector, and that what it names can be read. what is the end as the
// messages call it: "the sources", "the target".
func (lf *LoadedFile) validateEnd(path, what string, end ConnectionEnd, bad func(path, format string, args ...any)) {
	switch {
	case end.Role != "" && end.namesSet():
		bad(path, "name a role, or select facilities with facilities, where or type, not both")
	case end.Role == "" && !end.namesSet():
		bad(path, "name %s: a role (one of %s), or facilities, where or type", what, strings.Join(lf.validRoles(), ", "))
	case end.Role != "":
		if !slices.Contains(lf.validRoles(), end.Role) {
			bad(path+".role", "must be one of %s, not %q", strings.Join(lf.validRoles(), ", "), end.Role)
		}
	default:
		// An empty list pins nothing, so on its own it would select every facility;
		// it is a mistake whether or not type or where is also given.
		if end.Facilities != nil && len(end.Facilities) == 0 {
			bad(path+".facilities", "is empty: list a facility, or leave it out and select with where or type")
		}
		// where: {} is the same mistake: no field to match, so every facility.
		if end.Where != nil && len(end.Where) == 0 {
			bad(path+".where", "is empty: name a field to match, or leave it out and select with facilities or type")
		}
		if end.Type != "" && end.Type != TypeManaged && end.Type != TypeSupplier {
			bad(path+".type", "must be %s or %s, not %q", TypeManaged, TypeSupplier, end.Type)
		}
		validateWhere(path+".where.", end.Where, bad)
	}
}

// validateMatchers checks an expectation's profile matchers on their own; see
// [ProfileMatcher.validate].
func (lf *LoadedFile) validateMatchers(path string, matchers []ProfileMatcher, bad func(path, format string, args ...any)) {
	for j, matcher := range matchers {
		matcher.validate(fmt.Sprintf("%s.profiles[%d]", path, j), bad)
	}
}

// hubOnlyProblems checks what only the hub selector may say: minJump, the ratio
// of the reach heuristic, and notHubs, the facilities reviewed as not hubs. It is
// a function of its own so that the role loop in Validate stays a list of checks.
func (lf *LoadedFile) hubOnlyProblems(name string, sel *Selector) []Problem {
	var out []Problem
	bad := func(path, format string, args ...any) {
		out = append(out, Problem{Line: lf.line(path), Path: path, Message: fmt.Sprintf(format, args...)})
	}
	path := "roles." + name
	switch {
	case sel.MinJump != 0 && name != "hub":
		bad(path+".minJump", "only the hub role is chosen by reach")
	case sel.MinJump != 0 && sel.MinJump < 1:
		bad(path+".minJump", "must be at least 1")
	}
	if len(sel.NotHubs) > 0 && name != "hub" {
		bad(path+".notHubs", "only the hub role has facilities that are not hubs")
	}
	for i, ref := range sel.NotHubs {
		if strings.TrimSpace(ref) == "" {
			bad(fmt.Sprintf("%s.notHubs[%d]", path, i), "name a facility by its tenant id or platform id")
			continue
		}
		if j := slices.Index(sel.Facilities, ref); j >= 0 {
			bad(fmt.Sprintf("%s.notHubs[%d]", path, i), "%s is also pinned in %s.facilities[%d]: a facility is a hub or it is not", ref, path, j)
		}
	}
	return out
}

// closedSinceProblem says why key cannot name the day a facility closed, or ""
// when it can. Only a custom attribute holds a date: a group is an id and the
// address fields are a country and a postal code.
func closedSinceProblem(key string) string {
	switch {
	case key == "group" || strings.HasPrefix(key, "address."):
		return fmt.Sprintf("%q holds no date: name the custom attribute the closing date is kept in, customAttributes.<key>", key)
	case !validField(key):
		return fmt.Sprintf("must be customAttributes.<key>, the facility field holding the closing date, not %q", key)
	case !strings.HasPrefix(key, "customAttributes."):
		return fmt.Sprintf("must be customAttributes.<key>, not %q", key)
	}
	return ""
}

// facilitySubjectRules are the rules whose findings are about one facility, so
// that a where suppression can resolve the subject and match it. The others
// are about a reference, a strategy, a script or a profile, which no facility
// field describes.
var facilitySubjectRules = []string{RuleNoSource, RulePeerCoverage, RuleFacilityUngrouped, RuleExpect, RuleOfflineRef, RuleDuplicateEdge}

// validateSuppressionSubject checks that a suppression names its subject one
// way, and that a where or a connection can ever match what its rule reports.
func (lf *LoadedFile) validateSuppressionSubject(suppression Suppression, path string, bad func(path, format string, args ...any)) {
	hasFacility, hasWhere, hasConnection := strings.TrimSpace(suppression.Facility) != "", len(suppression.Where) > 0, suppression.Connection != nil
	switch given := btoi(hasFacility) + btoi(hasWhere) + btoi(hasConnection); {
	case given > 1:
		bad(path, "name the finding's subject one way, with facility, where or connection, not several")
	case given == 0:
		bad(path+".facility", "name the finding's subject: the facility's tenant id or the reference, or select facilities with where, "+
			"or, for a connection-* rule, the connections with connection")
	}
	if hasConnection {
		lf.validateConnectionMatch(suppression, path+".connection", bad)
	}
	validateWhere(path+".where.", suppression.Where, bad)
	// An expectation's findings are about facilities, and its name is never a
	// rule id, so only a rule id outside the list can be refused here; an
	// unknown rule is reported on its own.
	if hasWhere && !hasConnection && slices.Contains(RuleIDs(), suppression.Rule) && !slices.Contains(facilitySubjectRules, suppression.Rule) {
		instead := "name the subject with facility"
		if slices.Contains(connectionRuleIDs, suppression.Rule) {
			instead = "name the connections with connection, or the source with facility"
		}
		bad(path+".where", "%s findings are not about a facility, so no facility field can match them: %s", suppression.Rule, instead)
	}
}

// validateConnectionMatch checks a suppression's connection: only a
// connection-* rule reports a connection, and a match that says nothing, or
// says it emptily, would accept every one.
func (lf *LoadedFile) validateConnectionMatch(suppression Suppression, path string, bad func(path, format string, args ...any)) {
	match := suppression.Connection
	// An expectation's findings are about stores, not connections. A rule that is
	// neither is reported on its own, and saying twice that it is wrong helps
	// nobody find the typo.
	known := slices.Contains(RuleIDs(), suppression.Rule) ||
		slices.ContainsFunc(lf.Expect, func(expectation Expectation) bool { return expectation.Name == suppression.Rule })
	if known && !slices.Contains(connectionRuleIDs, suppression.Rule) {
		bad(path, "%s findings are not about a connection: connection is only for %s",
			suppression.Rule, strings.Join(connectionRuleIDs, ", "))
	}
	if match.empty() {
		bad(path, "is empty: describe the connections with from, to or categories")
		return
	}
	if match.From != nil {
		lf.validateEnd(path+".from", "the source", *match.From, bad)
	}
	if match.To != nil {
		lf.validateEnd(path+".to", "the target", *match.To, bad)
	}
	if match.Categories != nil && len(match.Categories) == 0 {
		bad(path+".categories", "is empty: list a category id, or leave categories out")
	}
	for i, category := range match.Categories {
		if message := categoryProblem(category); message != "" {
			bad(fmt.Sprintf("%s.categories[%d]", path, i), "%s", message)
		}
	}
}

func btoi(flag bool) int {
	if flag {
		return 1
	}
	return 0
}

// Expired is every suppression whose date has passed on now: they no longer
// suppress anything, and validate reports them so they are renewed or removed.
func (lf *LoadedFile) Expired(now time.Time) []Problem {
	var out []Problem
	for i, suppression := range lf.Suppress {
		if !suppression.Until.IsZero() && suppression.Until.Passed(now) {
			path := fmt.Sprintf("suppress[%d].until", i)
			out = append(out, Problem{Line: lf.line(path), Path: path,
				Message: fmt.Sprintf("expired on %s: renew it with a reason that still holds, or remove it", suppression.Until.Format(time.DateOnly))})
		}
	}
	return lf.locate(out)
}

// ExpiredSuppressions are the suppressions [LoadedFile.Settings] leaves out on
// now because their date has passed, in the file's order.
func (lf *LoadedFile) ExpiredSuppressions(now time.Time) []Suppression {
	var out []Suppression
	for _, suppression := range lf.Suppress {
		if suppression.Until.Passed(now) {
			out = append(out, suppression)
		}
	}
	return out
}

// Unmatched is every selector, pinned facility and suppression that names
// nothing in the snapshot: almost always a typo, or a facility since retired.
func (lf *LoadedFile) Unmatched(network *Network) []Problem {
	sink := &problemSink{file: lf}
	for _, role := range lf.roleSelectors() {
		if role.sel == nil {
			continue
		}
		lf.unmatchedRole(network, role.name, role.sel, sink)
	}
	sink.add(lf.unmatchedCategories(network)...)
	profiles := network.InferProfiles(Config{Declared: lf.declaredProfiles()})
	for i, expectation := range lf.Expect {
		if network.Select(&Selector{Where: expectation.For.Where}).Empty() {
			sink.bad(fmt.Sprintf("expect[%d].for.where", i), "selects no facility in the snapshot")
		}
		lf.unmatchedHas(network, i, expectation, sink.bad)
		lf.deadMatchers(i, expectation, profiles, sink.bad)
	}
	if offline := lf.Offline; offline != nil && offline.ClosedSince != "" && !network.anyFacilityHas(offline.ClosedSince) {
		sink.bad("offline.closedSince", "no facility in the snapshot carries %s, so every offline-ref finding stays unknown", offline.ClosedSince)
	}
	sink.add(lf.unmatchedSources(network)...)
	lf.unmatchedSuppressions(network, sink.bad)
	return lf.locate(sink.problems)
}

// unmatchedRole is what the selector of the role called name names that the
// snapshot does not have.
func (lf *LoadedFile) unmatchedRole(network *Network, name string, sel *Selector, sink *problemSink) {
	for i, ref := range sel.Facilities {
		if _, ok := network.lookupAny(ref); !ok {
			sink.bad(fmt.Sprintf("roles.%s.facilities[%d]", name, i), "%s is not a facility in the snapshot", ref)
		}
	}
	sink.add(lf.notHubProblems(network, name, sel)...)
	if network.Select(sel).Empty() {
		sink.bad("roles."+name, "selects no facility in the snapshot")
	}
	if group, ok := sel.Where["group"]; ok && !network.HasGroup(group) {
		sink.bad("roles."+name+".where.group", "%s is not a facility group in the snapshot", group)
	}
}

// deadMatchers is every profile entry of the i-th expectation that matches
// none of the snapshot's profiles.
func (lf *LoadedFile) deadMatchers(i int, expectation Expectation, profiles []ProfileCount, miss func(path, format string, args ...any)) {
	// Entries are ORed, so one dead entry leaves the expectation running for the
	// others: "never runs" is true only when every entry is dead.
	var dead []int
	for j, matcher := range expectation.Profiles {
		if slices.ContainsFunc(matcher.Categories, isTenantCategory) {
			continue // unresolved: ResolveCategories has said why
		}
		if !slices.ContainsFunc(profiles, func(profileCount ProfileCount) bool { return matcher.Matches(profileCount.Profile) }) {
			dead = append(dead, j)
		}
	}
	for _, j := range dead {
		message := lf.deadMatcherMessage(expectation.Profiles[j], profiles, len(dead) == len(expectation.Profiles))
		miss(fmt.Sprintf("expect[%d].profiles[%d]", i, j), "%s", message)
	}
}

// deadMatcherMessage says that matcher matches none of profiles and, when all
// of its expectation's entries are dead, that the expectation never runs.
func (lf *LoadedFile) deadMatcherMessage(matcher ProfileMatcher, profiles []ProfileCount, all bool) string {
	message := "matches none of the snapshot's profiles"
	// A category or recipient no profile has is the typo to look for, so say
	// which, and where those come from when the profiles are not declared.
	if why := matcher.missingFrom(profiles); why != "" {
		message += " (" + why
		if lf.Profiles == nil || lf.Profiles.From != ProfilesDeclared {
			message += "; categories and the recipient come only from profiles.declared"
		}
		message += ")"
	}
	if all {
		message += ", so this expectation never runs"
	}
	return message
}

// unmatchedSuppressions is every suppression whose subject names nothing in
// the snapshot.
func (lf *LoadedFile) unmatchedSuppressions(network *Network, miss func(path, format string, args ...any)) {
	// Roles are inferred only when an end names one: inference reads the whole
	// network, and most files have no such suppression.
	var roles *Roles
	inferred := func() Roles {
		if roles == nil {
			computed := network.InferRoles(lf.Settings(time.Now()))
			roles = &computed
		}
		return *roles
	}
	for i, suppression := range lf.Suppress {
		lf.unmatchedSuppression(network, i, suppression, inferred, miss)
	}
}

// unmatchedSuppression is what the i-th suppression names that the snapshot
// does not have.
func (lf *LoadedFile) unmatchedSuppression(network *Network, i int, suppression Suppression, roles func() Roles,
	miss func(path, format string, args ...any)) {
	if suppression.Connection != nil {
		lf.unmatchedConnection(network, fmt.Sprintf("suppress[%d].connection", i), suppression.Connection, roles, miss)
		return
	}
	if len(suppression.Where) > 0 {
		if network.Select(&Selector{Where: suppression.Where}).Empty() {
			miss(fmt.Sprintf("suppress[%d].where", i), "selects no facility in the snapshot")
		}
		return
	}
	_, isFacility := network.lookupAny(suppression.Facility)
	known := isFacility || network.mentions(suppression.Facility) ||
		(suppression.Rule == RuleConfigDrift && lf.isProfile(network, suppression.Facility))
	if !known {
		miss(fmt.Sprintf("suppress[%d].facility", i), "%s is neither a facility nor a reference in the snapshot", suppression.Facility)
	}
}

// unmatchedCategories is every declared category id that no connection's
// CATEGORY entry names: such a profile can match no CATEGORY entry, which is
// almost always a typo or a category since renamed.
func (lf *LoadedFile) unmatchedCategories(network *Network) []Problem {
	profileSource := lf.Profiles
	if profileSource == nil || profileSource.From != ProfilesDeclared {
		return nil
	}
	var named map[string]bool
	categoryNames := func() map[string]bool {
		if named == nil {
			named = network.categoryNames()
		}
		return named
	}
	sink := &problemSink{file: lf}
	for i, declared := range profileSource.Declared {
		unnamedCategories(fmt.Sprintf("profiles.declared[%d].categories", i), declared.Categories, categoryNames, sink.bad)
	}
	return sink.problems
}

// unnamedCategories reports each of categories, the list written at path,
// that names does not hold. names is called only once a category needs it,
// since it reads every connection of the snapshot.
func unnamedCategories(path string, categories []string, names func() map[string]bool, miss func(path, format string, args ...any)) {
	for j, category := range categories {
		if _, unresolved := tenantCategory(category); unresolved {
			continue // ResolveCategories has said why
		}
		if !names()[category] {
			miss(fmt.Sprintf("%s[%d]", path, j), "%s is not named by any connection's CATEGORY entry in the snapshot", category)
		}
	}
}

// unmatchedSources is what the reachableFrom selectors name that the snapshot
// does not have: a facility id that matches nothing, or a selector that picks
// no facility at all.
func (lf *LoadedFile) unmatchedSources(network *Network) []Problem {
	var out []Problem
	miss := func(path, format string, args ...any) {
		out = append(out, Problem{Line: lf.line(path), Path: path, Message: fmt.Sprintf(format, args...)})
	}
	for i, expectation := range lf.Expect {
		sel := expectation.reach().selector()
		if sel == nil {
			continue
		}
		lf.unmatchedSelector(network, fmt.Sprintf("expect[%d].reachableFrom", i), sel, miss)
	}
	return out
}

// unmatchedSelector is what a selector names that the snapshot does not have.
func (lf *LoadedFile) unmatchedSelector(network *Network, path string, sel *Selector, miss func(path, format string, args ...any)) {
	for j, ref := range sel.Facilities {
		if _, ok := network.lookupAny(ref); !ok {
			miss(fmt.Sprintf("%s.facilities[%d]", path, j), "%s is not a facility in the snapshot", ref)
		}
	}
	if network.Select(sel).Empty() {
		miss(path, "selects no facility in the snapshot")
	}
	if group, ok := sel.Where["group"]; ok && !network.HasGroup(group) {
		miss(path+".where.group", "%s is not a facility group in the snapshot", group)
	}
}

// unmatchedConnection is what a suppression's connection names that the
// snapshot does not have: a facility, a role no facility plays, a category no
// connection is limited to. Any of them leaves the suppression silencing
// nothing, which is the typo to catch before the findings come back.
func (lf *LoadedFile) unmatchedConnection(network *Network, path string, match *ConnectionMatch, roles func() Roles,
	miss func(path, format string, args ...any)) {
	for _, end := range []struct {
		key string
		e   *ConnectionEnd
	}{{"from", match.From}, {"to", match.To}} {
		if end.e == nil {
			continue
		}
		at := path + "." + end.key
		if sel := end.e.selector(); sel != nil {
			lf.unmatchedSelector(network, at, sel, miss)
			continue
		}
		if set, ok := roles().set(end.e.Role); ok && set.Empty() {
			miss(at+".role", "no facility in the snapshot plays %s", end.e.Role)
		}
	}
	var named map[string]bool
	limiting := func() map[string]bool {
		if named == nil {
			named = network.limitingCategories()
		}
		return named
	}
	unnamedCategories(path+".categories", match.Categories, limiting, miss)
}

// notHubProblems is what the snapshot adds to the notHubs checks: a facility it
// does not have, and one that is pinned under another spelling of its id, which
// Validate cannot see without the snapshot.
func (lf *LoadedFile) notHubProblems(network *Network, name string, sel *Selector) []Problem {
	var out []Problem
	for i, ref := range sel.NotHubs {
		path := fmt.Sprintf("roles.%s.notHubs[%d]", name, i)
		at, ok := network.lookupAny(ref)
		if !ok {
			out = append(out, Problem{Line: lf.line(path), Path: path, Message: fmt.Sprintf("%s is not a facility in the snapshot", ref)})
			continue
		}
		out = append(out, lf.pinnedNotHub(network, path, ref, at, name, sel.Facilities)...)
	}
	return out
}

// pinnedNotHub is a problem at path for each of pins, the role's pinned
// facilities, that resolves to the facility at index at, which ref lists as not
// a hub.
func (lf *LoadedFile) pinnedNotHub(network *Network, path, ref string, at int, name string, pins []string) []Problem {
	var out []Problem
	for j, pin := range pins {
		if pinned, ok := network.lookupAny(pin); ok && pinned == at {
			out = append(out, Problem{Line: lf.line(path), Path: path,
				Message: fmt.Sprintf("%s is the facility pinned as %s in roles.%s.facilities[%d]: a facility is a hub or it is not", ref, pin, name, j)})
		}
	}
	return out
}

// categoryNames is every category id some connection's CATEGORY entry lists.
func (n *Network) categoryNames() map[string]bool { return n.categories(false) }

// limitingCategories is every category id some connection is limited to: one a
// CATEGORY entry without NOT lists, which is what a suppression's categories
// match.
func (n *Network) limitingCategories() map[string]bool { return n.categories(true) }

func (n *Network) categories(positiveOnly bool) map[string]bool {
	names := map[string]bool{}
	for _, edge := range n.snap.Edges {
		for _, entry := range edge.Context {
			n.addCategoryNames(names, entry, positiveOnly)
		}
	}
	return names
}

// addCategoryNames adds the category ids a CATEGORY entry lists to names.
func (n *Network) addCategoryNames(names map[string]bool, entry ContextEntry, positiveOnly bool) {
	if entry.Type != ContextCategory || (positiveOnly && entry.Operator != "") {
		return
	}
	for _, value := range n.Values(entry) {
		names[value] = true
	}
}

// isProfile reports whether subject is an order profile a config-drift finding
// can be about. drift reports only a profile that was routed and that
// profiles.declared does not list, so the subject is always one the snapshot's
// decision logs routed; a profile the file declares, or one a tag implies that
// no order carried, can never be a subject.
func (lf *LoadedFile) isProfile(network *Network, subject string) bool {
	for _, profileCount := range network.InferProfiles(Config{}) {
		if profileCount.Orders > 0 && profileCount.Profile.String() == subject {
			return true
		}
	}
	return false
}

// declaredProfiles are the profiles profiles.declared lists.
func (lf *LoadedFile) declaredProfiles() []Profile {
	profileSource := lf.Profiles
	if profileSource == nil || profileSource.From != ProfilesDeclared {
		return nil
	}
	out := make([]Profile, 0, len(profileSource.Declared))
	for _, declared := range profileSource.Declared {
		out = append(out, declared.Profile())
	}
	return out
}

// validateDeclared reports a declared profile that says nothing it could mean:
// an empty name, an empty category list, an empty recipient, a country that is
// not a code.
func (lf *LoadedFile) validateDeclared(path string, declared DeclaredProfile, bad func(path, format string, args ...any)) {
	if declared.Name != nil && strings.TrimSpace(*declared.Name) == "" {
		bad(path+".name", "is empty: name the profile, or leave name out")
	}
	if declared.Categories != nil && len(declared.Categories) == 0 {
		bad(path+".categories", "is empty: list the category ids the order's items are in, or leave categories out")
	}
	for i, category := range declared.Categories {
		if message := categoryProblem(category); message != "" {
			bad(fmt.Sprintf("%s.categories[%d]", path, i), "%s", message)
		}
	}
	if recipient := declared.Recipient; recipient != nil {
		switch {
		case recipient.Country == "":
			bad(path+".recipient", "is empty: give the recipient's country, as recipient.country, or leave recipient out")
		case !ValidCountry(recipient.Country):
			bad(path+".recipient.country", "must be a two-letter upper-case country code such as DE, not %q", recipient.Country)
		}
	}
}

// ValidCountry reports whether code is a country code a profile can declare: two
// upper-case ASCII letters, an ISO 3166 alpha-2 code as the API writes one.
func ValidCountry(code string) bool {
	return len(code) == 2 && code[0] >= 'A' && code[0] <= 'Z' && code[1] >= 'A' && code[1] <= 'Z'
}

func validField(key string) bool {
	switch key {
	case "address.country", "address.postalCode", "group":
		return true
	}
	return strings.HasPrefix(key, "customAttributes.") && len(key) > len("customAttributes.")
}

// line finds the line a dotted path (roles.hub.facilities[2]) is written on,
// or 0 when the file does not spell it out.
func (lf *LoadedFile) line(path string) int {
	if node := lf.node(path); node != nil {
		return node.Line
	}
	return 0
}

// node is the node a dotted path is written at: the key of a mapping entry,
// an item of a list, or the nearest of them the file spells out. It is nil
// for a file with no tree.
func (lf *LoadedFile) node(path string) *yaml.Node {
	if lf.root == nil || len(lf.root.Content) == 0 {
		return nil
	}
	node := lf.root.Content[0]
	last := node
	for _, part := range splitPath(path) {
		next, at := pathStep(node, part)
		if at != nil {
			last = at
		}
		if next == nil {
			return last
		}
		node = next
	}
	return last
}

// pathStep is the node part leads to from node, and the node a problem there
// is reported at: a mapping entry's key, or a list's item. Both are nil when
// the file does not spell part out.
func pathStep(node *yaml.Node, part pathPart) (next, at *yaml.Node) {
	switch {
	case node.Kind == yaml.MappingNode && part.key != "":
		keyNode, valueNode := mappingEntry(node, part.key)
		return valueNode, keyNode
	case node.Kind == yaml.SequenceNode && part.index >= 0 && part.index < len(node.Content):
		item := node.Content[part.index]
		return item, item
	}
	return nil, nil
}

// locate names the base file in each problem whose path is written there, and
// sorts the problems, so that a base's come together after the file's own.
func (lf *LoadedFile) locate(problems []Problem) []Problem {
	for i := range problems {
		if lf.Base != "" && problems[i].File == "" && problems[i].Path != "" && lf.baseNodes[lf.node(problems[i].Path)] {
			problems[i].File = lf.Base
		}
	}
	sortProblems(problems)
	return problems
}

type pathPart struct {
	key   string
	index int
}

// splitPath splits roles.hub.facilities[2] into its keys and indices. A where
// key is itself dotted (address.country), so everything after "where." is one
// key, and so is a has key (customAttributes.suppliers[].id), whose [] must not
// read as an index. "has." names a field only directly under an expectation, so
// a role called has still splits as usual.
func splitPath(path string) []pathPart {
	var out []pathPart
	for path != "" {
		if rest, ok := strings.CutPrefix(path, "where."); ok {
			out = append(out, pathPart{key: "where", index: -1}, pathPart{key: rest, index: -1})
			return out
		}
		if rest, ok := strings.CutPrefix(path, "has."); ok && len(out) > 0 && out[len(out)-1].index >= 0 {
			out = append(out, pathPart{key: "has", index: -1}, pathPart{key: rest, index: -1})
			return out
		}
		seg, rest, _ := strings.Cut(path, ".")
		path = rest
		key, indexText, hasIdx := strings.Cut(seg, "[")
		out = append(out, pathPart{key: key, index: -1})
		if hasIdx {
			i, _ := strconv.Atoi(strings.TrimSuffix(indexText, "]"))
			out = append(out, pathPart{index: i})
		}
	}
	return out
}

// Settings turns the file into what a check runs with, over the defaults.
func (lf *LoadedFile) Settings(now time.Time) Config {
	config := DefaultConfig()
	config.FromFile = true
	config.Rules = lf.Rules
	config.Hub, config.Store, config.Supplier = lf.Roles.Hub, lf.Roles.Store, lf.Roles.Supplier
	config.Custom = lf.Roles.Custom
	if hub := lf.Roles.Hub; hub != nil && hub.MinJump > 0 {
		config.HubRatio = hub.MinJump
	}
	if peers := lf.Peers; peers != nil {
		if peers.By != "" {
			config.PeerBy = peers.By
		}
		if peers.MinSize != nil {
			config.PeerMinSize = *peers.MinSize
		}
		if peers.Share != nil {
			config.PeerShare = *peers.Share
		}
	}
	config.Declared = append(config.Declared, lf.declaredProfiles()...)
	config.Expect = lf.Expect
	if offline := lf.Offline; offline != nil {
		config.OfflineClosedSince = offline.ClosedSince
	}
	config.Now = now
	for _, suppression := range lf.Suppress {
		if !suppression.Until.Passed(now) {
			config.Suppress = append(config.Suppress, suppression)
		}
	}
	return config
}

// lookupAny finds a facility by platform id, tenant id, or URN.
func (n *Network) lookupAny(ref string) (int, bool) {
	if i, ok := n.refs[ref]; ok {
		return i, true
	}
	i, ok := n.refs[client.FacilityRef(ref)]
	return i, ok
}

// mentions reports whether any connection names ref, which is what a
// dangling-ref finding's subject is.
func (n *Network) mentions(ref string) bool {
	for _, edge := range n.snap.Edges {
		if edge.Target.FacilityRef == ref || slices.Contains(edge.Target.ExcludedFacilities, ref) ||
			slices.Contains(edge.Target.ExcludedGroups, ref) {
			return true
		}
		if n.contextMentions(edge.Context, ref) {
			return true
		}
	}
	return false
}

// contextMentions reports whether any of the context entries lists ref.
func (n *Network) contextMentions(entries []ContextEntry, ref string) bool {
	for _, entry := range entries {
		if slices.Contains(n.Values(entry), ref) {
			return true
		}
	}
	return false
}

// validateBounds holds an expectation's bounds to what the check can mean by
// them: without an upper bound the lower one is the expectation and must ask
// for something; with one, atLeast may be left out.
func validateBounds(from ExpectFrom, path string, bad func(path, format string, args ...any)) {
	switch most := from.AtMost; {
	case most == nil && from.AtLeast < 1:
		bad(path+".atLeast", "must be at least 1")
	case from.AtLeast < 0:
		bad(path+".atLeast", "must not be negative")
	case most != nil && *most < 0:
		bad(path+".atMost", "must not be negative")
	case most != nil && *most < from.AtLeast:
		bad(path+".atMost", "must be at least atLeast (%d), or the expectation can never hold", from.AtLeast)
	}
}

// withoutNotHubs removes the facilities the hub selector lists as not hubs from
// set, in place, whichever spelling of the id the file used.
func (n *Network) withoutNotHubs(set Bitset, hub *Selector) {
	if hub == nil {
		return
	}
	drop := n.empty()
	for _, ref := range hub.NotHubs {
		if i, ok := n.lookupAny(ref); ok {
			drop.Set(i)
		}
	}
	set.AndNot(drop)
}

// Select is the facilities a selector picks, online or not. OutDegree is the
// check's business, not the selector's: it is ignored here.
func (n *Network) Select(sel *Selector) Bitset {
	out := n.empty()
	if sel == nil {
		return out
	}
	var pinned map[int]bool
	if len(sel.Facilities) > 0 {
		pinned = n.pinnedIndices(sel.Facilities)
	}
	for i := range n.snap.Facilities {
		facility := n.Facility(i)
		if sel.Type != "" && facility.Type != sel.Type {
			continue
		}
		if pinned != nil && !pinned[i] {
			continue
		}
		if !n.matches(i, sel.Where) {
			continue
		}
		out.Set(i)
	}
	return out
}

// pinnedIndices is the facilities refs name, by index; a ref that names none
// adds nothing.
func (n *Network) pinnedIndices(refs []string) map[int]bool {
	pinned := map[int]bool{}
	for _, ref := range refs {
		if i, ok := n.lookupAny(ref); ok {
			pinned[i] = true
		}
	}
	return pinned
}

// anyFacilityHas reports whether any facility carries a value for the field.
func (n *Network) anyFacilityHas(key string) bool {
	for i := range n.snap.Facilities {
		if n.field(i, key) != "" {
			return true
		}
	}
	return false
}

// matches reports whether the facility at i has every field where names.
func (n *Network) matches(i int, where map[string]string) bool {
	for key, want := range where {
		if n.fieldVal(i, key).is(want) {
			continue
		}
		if key == "group" && n.groups[want].Has(i) {
			continue
		}
		return false
	}
	return true
}

// field is a facility's value for a config field name.
func (n *Network) field(i int, key string) string { return n.fieldVal(i, key).text }

// fieldVal is field with the type the document held it as, so where and has
// compare a number by value, and a string as the text it is.
func (n *Network) fieldVal(i int, key string) fieldVal {
	facility := n.Facility(i)
	switch key {
	case "address.country":
		return fieldVal{text: facility.Country}
	case "address.postalCode":
		return fieldVal{text: facility.PostalCode}
	}
	if attr, ok := strings.CutPrefix(key, "customAttributes."); ok && len(facility.CustomAttributes) > 0 {
		return customAttrValue(facility.CustomAttributes, attr)
	}
	return fieldVal{}
}

// customAttrValue is the value of the custom attribute attr in raw, a
// facility's customAttributes, or the zero fieldVal when it holds none.
func customAttrValue(raw json.RawMessage, attr string) fieldVal {
	root, ok := decodeAttrs(raw)
	if !ok {
		return fieldVal{}
	}
	attrs, ok := root.(map[string]any)
	if !ok {
		return fieldVal{}
	}
	if value, ok := attrs[attr]; ok && value != nil {
		return attrValue(value)
	}
	return fieldVal{}
}

// IsNotExist reports whether err is a config file that is not there.
func IsNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
