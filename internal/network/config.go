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
		if !slices.Contains(roleNames, name) {
			if r.Custom == nil {
				r.Custom = map[string]*Selector{}
			}
			r.Custom[name] = sel
		}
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
	p := NewProfile(tags).With(d.Categories, d.Recipient)
	if d.Name != nil {
		p.Alias = *d.Name
	}
	return p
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
		*d = DeclaredProfile{Name: raw.Name, Tags: raw.Tags}
		if raw.Categories != nil {
			d.Categories = []string(*raw.Categories)
			if d.Categories == nil {
				d.Categories = []string{}
			}
		}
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
	var te *yaml.TypeError
	if !errors.As(err, &te) || len(te.Errors) == 0 {
		return false
	}
	for _, e := range te.Errors {
		if !strings.Contains(e, ": cannot unmarshal ") {
			return false
		}
	}
	return true
}

// maxAliasDepth bounds resolveAlias. yaml.v3 never makes an alias point at
// another alias, so one step is all it takes today; the bound only keeps a
// future parser or a hand-built node from looping.
const maxAliasDepth = 8

// resolveAlias returns the node an alias stands for, or n itself when it is
// not an alias. node.Decode follows aliases on its own, so this is for the
// code that looks at a node's Kind or Content before decoding it.
//
// It is not specific to declared profiles: any shape check on a node a user may
// have written as an alias should go through it rather than grow its own.
func resolveAlias(n *yaml.Node) *yaml.Node {
	for i := 0; i < maxAliasDepth && n != nil && n.Kind == yaml.AliasNode && n.Alias != nil; i++ {
		n = n.Alias
	}
	return n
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
		switch key {
		case "name":
			if kind != yaml.ScalarNode {
				return false
			}
		case "tags", "recipient":
			if kind != yaml.MappingNode {
				return false
			}
		case "categories":
			if kind != yaml.SequenceNode {
				return false
			}
		default:
			return false
		}
	}
	return described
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
		r := resolveAlias(node.Content[i+1])
		for j := 0; j+1 < len(r.Content); j += 2 {
			if k := r.Content[j]; k.Value != "country" {
				return fmt.Errorf("line %d: field %s not found in type network.Recipient", k.Line, k.Value)
			}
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
func (f File) WriteYAML(w io.Writer) error {
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(f); err != nil {
		return fmt.Errorf("render YAML: %w", err)
	}
	return enc.Close()
}

// UnmarshalJSON reads either form, by the same shape rule as the YAML.
func (d *DeclaredProfile) UnmarshalJSON(b []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return err
	}
	structured, described := true, false
	for k, v := range keys {
		first := byte(0)
		if t := bytes.TrimSpace(v); len(t) > 0 {
			first = t[0]
		}
		described = described || k != "name"
		switch k {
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
		if err := json.Unmarshal(b, &tags); err != nil {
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
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	*d = DeclaredProfile{Name: raw.Name, Tags: raw.Tags, Recipient: raw.Recipient}
	if raw.Categories != nil {
		d.Categories = []string(*raw.Categories)
		if d.Categories == nil {
			d.Categories = []string{}
		}
	}
	return nil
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
func (d *Date) UnmarshalYAML(n *yaml.Node) error {
	t, err := time.Parse(time.DateOnly, n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %q is not a date: write it as YYYY-MM-DD", n.Line, n.Value)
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
	y, m, day := now.Date()
	return !time.Date(y, m, day, 0, 0, 0, 0, time.UTC).Before(d.AddDate(0, 0, 1))
}

// MarshalYAML writes the date as YYYY-MM-DD.
func (d Date) MarshalYAML() (any, error) { return d.Format(time.DateOnly), nil }

// MarshalJSON writes the date as YYYY-MM-DD.
func (d Date) MarshalJSON() ([]byte, error) { return json.Marshal(d.Format(time.DateOnly)) }

// OneOrMany is a list of strings that may be written as a single scalar:
// `orderType: restock` and `orderType: [restock, transfer]` are the same shape.
type OneOrMany []string

// UnmarshalYAML reads a scalar or a sequence of scalars.
func (o *OneOrMany) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		*o = OneOrMany{n.Value}
		return nil
	case yaml.SequenceNode:
		out := make(OneOrMany, 0, len(n.Content))
		for _, c := range n.Content {
			if c.Kind != yaml.ScalarNode {
				return fmt.Errorf("line %d: write a tag value as a string", c.Line)
			}
			out = append(out, c.Value)
		}
		*o = out
		return nil
	}
	return fmt.Errorf("line %d: write a tag value as a string or a list of strings", n.Line)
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
func (o *OneOrMany) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*o = OneOrMany{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return errors.New("write a tag value as a string or a list of strings")
	}
	*o = many
	return nil
}

// matchesProfile reports whether the expectation is evaluated for p: always
// when it names no profiles, otherwise when any entry matches.
func (e Expectation) matchesProfile(p Profile) bool {
	if len(e.Profiles) == 0 {
		return true
	}
	return slices.ContainsFunc(e.Profiles, func(m ProfileMatcher) bool { return m.Matches(p) })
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
	for _, b := range roleNames {
		switch {
		case name == b:
			return fmt.Sprintf("%q is a built-in role; it is set by its own key, not defined again", name)
		case strings.EqualFold(name, b):
			return fmt.Sprintf("role names are lower case, and %q would not name the built-in %q", name, b)
		}
	}
	switch {
	case name == string(KindAny):
		return fmt.Sprintf("%q is reserved for the coverage matrix's every-source column", name)
	case !customRoleName.MatchString(name):
		return fmt.Sprintf("%q is not a role name: use lower case letters, digits and hyphens, starting with a letter", name)
	}
	for _, b := range roleNames {
		if withinOneTypo(name, b) {
			return fmt.Sprintf("%q is one typo away from the built-in role %q, and would be read as a new role "+
				"rather than as %s; spell it %q, or choose a name that cannot be mistaken for it", name, b, b, b)
		}
	}
	return ""
}

// withinOneTypo reports whether a and b differ by one inserted or deleted
// letter, by two neighbouring letters swapped, or, in a word of five letters or
// more, by one replaced letter. A replaced letter in "hub" makes "pub" or "tub",
// which are other words rather than slips of the keyboard.
func withinOneTypo(a, b string) bool {
	if a == b {
		return false
	}
	if len(a) < len(b) {
		a, b = b, a
	}
	switch len(a) - len(b) {
	case 0:
		var diff []int
		for i := range a {
			if a[i] != b[i] {
				diff = append(diff, i)
			}
		}
		return (len(diff) == 1 && len(b) >= minReplaceLen) || (len(diff) == 2 && diff[1] == diff[0]+1 && a[diff[0]] == b[diff[1]] && a[diff[1]] == b[diff[0]])
	case 1:
		i := 0
		for i < len(b) && a[i] == b[i] {
			i++
		}
		return a[i+1:] == b[i:]
	}
	return false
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
	var b strings.Builder
	switch {
	case p.File != "" && p.Line > 0:
		fmt.Fprintf(&b, "line %d of %s: ", p.Line, p.File)
	case p.File != "":
		fmt.Fprintf(&b, "in %s: ", p.File)
	case p.Line > 0:
		fmt.Fprintf(&b, "line %d: ", p.Line)
	}
	if p.Path != "" {
		b.WriteString(p.Path)
		b.WriteString(": ")
	}
	b.WriteString(p.Message)
	return b.String()
}

// ConfigError is a config file that cannot be used. It exits 3, like any
// config fft cannot use.
type ConfigError struct {
	Path     string
	Problems []Problem
}

func (e *ConfigError) Error() string {
	parts := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		parts[i] = p.String()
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
	if k, v := topKey(&root, keyExtends); k != nil {
		return parseExtending(data, path, &root, k, v)
	}
	return ParseConfig(data, path)
}

// ParseConfig decodes a config file strictly and checks what it says. path
// names it in errors. It reads one file: a file that extends another is read
// with [ReadConfig], which can open the base.
func ParseConfig(data []byte, path string) (*LoadedFile, error) {
	lf := &LoadedFile{Path: path}

	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, &ConfigError{Path: path, Problems: yamlProblems(err)}
	}
	lf.root = &root
	// The decoder would call these unknown fields; say what they need instead.
	var layered []Problem
	if k, _ := topKey(&root, keyExtends); k != nil {
		layered = append(layered, Problem{Line: k.Line, Path: keyExtends,
			Message: "a file that extends another is read from disk, where its base can be found"})
	}
	for _, key := range []string{keyExpectAppend, keySuppressAppend} {
		if k, _ := topKey(&root, key); k != nil {
			layered = append(layered, Problem{Line: k.Line, Path: key,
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
	if err := dec.Decode(&lf.File); err != nil && !errors.Is(err, io.EOF) {
		return nil, &ConfigError{Path: path, Problems: yamlProblems(err)}
	}

	if problems := lf.Validate(); len(problems) > 0 {
		return nil, &ConfigError{Path: path, Problems: problems}
	}
	return lf, nil
}

var yamlLine = regexp.MustCompile(`^(?:yaml: )?line (\d+): (.*)$`)

// yamlProblems turns the YAML library's errors into problems with lines.
func yamlProblems(err error) []Problem {
	var te *yaml.TypeError
	msgs := []string{err.Error()}
	if errors.As(err, &te) {
		msgs = te.Errors
	}
	out := make([]Problem, 0, len(msgs))
	for _, m := range msgs {
		if g := yamlLine.FindStringSubmatch(m); g != nil {
			line, _ := strconv.Atoi(g[1])
			out = append(out, Problem{Line: line, Message: g[2]})
			continue
		}
		out = append(out, Problem{Message: strings.TrimPrefix(m, "yaml: ")})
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
func sortProblems(ps []Problem) {
	slices.SortStableFunc(ps, func(a, b Problem) int {
		return cmp.Or(strings.Compare(a.File, b.File), a.Line-b.Line, strings.Compare(a.Path, b.Path))
	})
}

// Validate reports what is wrong with the file on its own, without a
// snapshot: values out of range, names that clash, a suppression with no
// reason. Expired suppressions are not among them — see [LoadedFile.Expired].
func (lf *LoadedFile) Validate() []Problem {
	var out []Problem
	bad := func(path, format string, args ...any) {
		out = append(out, Problem{Line: lf.line(path), Path: path, Message: fmt.Sprintf(format, args...)})
	}
	f := lf.File

	if f.Version != ConfigVersion {
		bad("version", "must be %d, the format this fft reads; got %d", ConfigVersion, f.Version)
	}
	for i, r := range f.Rules {
		if !slices.Contains(RuleIDs(), r) {
			bad(fmt.Sprintf("rules[%d]", i), "unknown rule %q: want one of %s", r, strings.Join(RuleIDs(), ", "))
		}
	}

	for _, name := range sortedStrings(lf.Roles.Custom) {
		if msg := customRoleProblem(name); msg != "" {
			bad("roles."+name, "%s", msg)
		} else if lf.Roles.Custom[name] == nil {
			bad("roles."+name, "say which facilities the role is, such as type: MANAGED_FACILITY")
		}
	}
	for _, r := range lf.roleSelectors() {
		name, sel := r.name, r.sel
		if sel == nil {
			continue
		}
		path := "roles." + name
		if sel.Type != "" && sel.Type != TypeManaged && sel.Type != TypeSupplier {
			bad(path+".type", "must be %s or %s, not %q", TypeManaged, TypeSupplier, sel.Type)
		}
		if sel.OutDegree != "" && sel.OutDegree != OutDegreeRelative {
			bad(path+".outDegree", "must be %q, not %q", OutDegreeRelative, sel.OutDegree)
		}
		if sel.OutDegree != "" && name != "hub" {
			bad(path+".outDegree", "only the hub role is chosen by reach")
		}
		if sel.OutDegree != "" && len(sel.Facilities) > 0 {
			bad(path, "pin the facilities or choose them by reach, not both")
		}
		out = append(out, lf.hubOnlyProblems(name, sel)...)
		for key := range sel.Where {
			if !validField(key) {
				bad(path+".where."+key, "unknown field: want address.country, address.postalCode, group or customAttributes.<key>")
			}
		}
	}

	if p := f.Peers; p != nil {
		if p.By != "" && (!validField(p.By) || p.By == "group") {
			bad("peers.by", "must be address.country, address.postalCode or customAttributes.<key>, not %q", p.By)
		}
		if p.MinSize != nil && *p.MinSize < 1 {
			bad("peers.minSize", "must be at least 1")
		}
		if p.Share != nil && (*p.Share <= 0 || *p.Share > 1) {
			bad("peers.share", "must be a fraction above 0 and at most 1, such as 0.9")
		}
	}

	if p := f.Profiles; p != nil {
		switch p.From {
		case "", ProfilesFromDecisionLogs:
			if len(p.Declared) > 0 {
				bad("profiles.declared", "is read only with from: declared")
			}
		case ProfilesDeclared:
			if len(p.Declared) == 0 {
				bad("profiles.declared", "from: declared needs at least one profile")
			}
			named := map[string]int{}
			byProfile := map[string]int{}
			for i, d := range p.Declared {
				path := fmt.Sprintf("profiles.declared[%d]", i)
				lf.validateDeclared(path, d, bad)
				// Two columns under one name could not be told apart, which is
				// the one thing the name is for.
				if d.Name == nil || strings.TrimSpace(*d.Name) == "" {
					continue
				}
				// Trimmed, because "Restock" and "Restock " head the same
				// column as far as a reader can tell.
				name := strings.TrimSpace(*d.Name)
				if j, ok := named[name]; ok {
					bad(path+".name", "%q already names profiles.declared[%d]; give each profile its own name", name, j)
					continue
				}
				named[name] = i
				// The check labels findings by profile string, so one profile
				// under two names would show only the last of them.
				key := d.Profile().String()
				if j, ok := byProfile[key]; ok {
					bad(path+".name", "profiles.declared[%d] already declares this profile under another name; one profile takes one name", j)
					continue
				}
				byProfile[key] = i
			}
		default:
			bad("profiles.from", "must be %s or %s, not %q", ProfilesFromDecisionLogs, ProfilesDeclared, p.From)
		}
	}

	names := map[string]bool{}
	valid := lf.validRoles()
	for i, e := range f.Expect {
		path := fmt.Sprintf("expect[%d]", i)
		switch {
		case e.Name == "":
			bad(path+".name", "every expectation needs a name, which its findings and suppressions use")
		case slices.Contains(RuleIDs(), e.Name):
			bad(path+".name", "%q is a rule id; name the expectation something else", e.Name)
		case names[e.Name]:
			bad(path+".name", "%q names two expectations", e.Name)
		}
		names[e.Name] = true
		if !slices.Contains(valid, e.For.Role) {
			bad(path+".for.role", "must be one of %s, not %q", strings.Join(valid, ", "), e.For.Role)
		}
		for key := range e.For.Where {
			if !validField(key) {
				bad(path+".for.where."+key, "unknown field: want address.country, address.postalCode, group or customAttributes.<key>")
			}
		}
		switch {
		case e.ReachableFrom.given():
			rf := *e.ReachableFrom
			out = append(out, lf.validReachableFrom(path+".reachableFrom", rf)...)
			validateBounds(rf, path+".reachableFrom", bad)
			if d := rf.MaxTransitDays; d != nil && *d < 0 {
				bad(path+".reachableFrom.maxTransitDays", "must not be negative")
			}
			if c := rf.MaxCost; c != nil && *c < 0 {
				bad(path+".reachableFrom.maxCost", "must not be negative")
			}
		case e.Has == nil:
			bad(path, "say what the facilities must meet: reachableFrom, has, or both")
		case len(e.Profiles) > 0:
			// A facility's fields are the same for every order, so there is no
			// profile to scope a has to.
			bad(path+".profiles", "scopes reach to order profiles: add reachableFrom, or leave profiles out")
		}
		if e.Has != nil {
			lf.validateHas(path+".has", e.Has, bad)
		}
		lf.validateMatchers(path, e.Profiles, bad)
	}

	if o := f.Offline; o != nil && o.ClosedSince != "" {
		if msg := closedSinceProblem(o.ClosedSince); msg != "" {
			bad("offline.closedSince", "%s", msg)
		}
	}

	for i, s := range f.Suppress {
		path := fmt.Sprintf("suppress[%d]", i)
		if !slices.Contains(RuleIDs(), s.Rule) && !names[s.Rule] {
			bad(path+".rule", "%q is neither a rule id nor the name of an expectation", s.Rule)
		}
		lf.validateSuppressionSubject(s, path, bad)
		if strings.TrimSpace(s.Reason) == "" {
			bad(path+".reason", "say why the finding is accepted, so the next person can judge whether it still is")
		}
		if s.Until.IsZero() {
			bad(path+".until", "give the date it stops applying, as YYYY-MM-DD")
		}
	}
	return lf.locate(out)
}

// validReachableFrom checks that an expectation names its sources one way: a
// role, or a selector.
func (lf *LoadedFile) validReachableFrom(path string, rf ExpectFrom) []Problem {
	var out []Problem
	bad := func(path, format string, args ...any) {
		out = append(out, Problem{Line: lf.line(path), Path: path, Message: fmt.Sprintf(format, args...)})
	}
	lf.validateEnd(path, "the sources", rf.end(), bad)
	// Only a bare list bounds the set: with type or where the set is whatever
	// they match, which the snapshot decides.
	if n := len(rf.Facilities); rf.Role == "" && n > 0 && rf.Type == "" && rf.Where == nil && rf.AtLeast > n {
		bad(path+".atLeast", "is %d, but facilities names only %d: no store could ever have that many", rf.AtLeast, n)
	}
	return out
}

// validateEnd checks that an end names its facilities one way, a role or a
// selector, and that what it names can be read. what is the end as the
// messages call it: "the sources", "the target".
func (lf *LoadedFile) validateEnd(path, what string, e ConnectionEnd, bad func(path, format string, args ...any)) {
	switch {
	case e.Role != "" && e.namesSet():
		bad(path, "name a role, or select facilities with facilities, where or type, not both")
	case e.Role == "" && !e.namesSet():
		bad(path, "name %s: a role (one of %s), or facilities, where or type", what, strings.Join(lf.validRoles(), ", "))
	case e.Role != "":
		if !slices.Contains(lf.validRoles(), e.Role) {
			bad(path+".role", "must be one of %s, not %q", strings.Join(lf.validRoles(), ", "), e.Role)
		}
	default:
		// An empty list pins nothing, so on its own it would select every facility;
		// it is a mistake whether or not type or where is also given.
		if e.Facilities != nil && len(e.Facilities) == 0 {
			bad(path+".facilities", "is empty: list a facility, or leave it out and select with where or type")
		}
		// where: {} is the same mistake: no field to match, so every facility.
		if e.Where != nil && len(e.Where) == 0 {
			bad(path+".where", "is empty: name a field to match, or leave it out and select with facilities or type")
		}
		if e.Type != "" && e.Type != TypeManaged && e.Type != TypeSupplier {
			bad(path+".type", "must be %s or %s, not %q", TypeManaged, TypeSupplier, e.Type)
		}
		for key := range e.Where {
			if !validField(key) {
				bad(path+".where."+key, "unknown field: want address.country, address.postalCode, group or customAttributes.<key>")
			}
		}
	}
}

// validateMatchers checks an expectation's profile matchers on their own; see
// [ProfileMatcher.validate].
func (lf *LoadedFile) validateMatchers(path string, matchers []ProfileMatcher, bad func(path, format string, args ...any)) {
	for j, m := range matchers {
		m.validate(fmt.Sprintf("%s.profiles[%d]", path, j), bad)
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
func (lf *LoadedFile) validateSuppressionSubject(s Suppression, path string, bad func(path, format string, args ...any)) {
	hasFacility, hasWhere, hasConnection := strings.TrimSpace(s.Facility) != "", len(s.Where) > 0, s.Connection != nil
	switch given := btoi(hasFacility) + btoi(hasWhere) + btoi(hasConnection); {
	case given > 1:
		bad(path, "name the finding's subject one way, with facility, where or connection, not several")
	case given == 0:
		bad(path+".facility", "name the finding's subject: the facility's tenant id or the reference, or select facilities with where, "+
			"or, for a connection-* rule, the connections with connection")
	}
	if hasConnection {
		lf.validateConnectionMatch(s, path+".connection", bad)
	}
	for key := range s.Where {
		if !validField(key) {
			bad(path+".where."+key, "unknown field: want address.country, address.postalCode, group or customAttributes.<key>")
		}
	}
	// An expectation's findings are about facilities, and its name is never a
	// rule id, so only a rule id outside the list can be refused here; an
	// unknown rule is reported on its own.
	if hasWhere && !hasConnection && slices.Contains(RuleIDs(), s.Rule) && !slices.Contains(facilitySubjectRules, s.Rule) {
		instead := "name the subject with facility"
		if slices.Contains(connectionRuleIDs, s.Rule) {
			instead = "name the connections with connection, or the source with facility"
		}
		bad(path+".where", "%s findings are not about a facility, so no facility field can match them: %s", s.Rule, instead)
	}
}

// validateConnectionMatch checks a suppression's connection: only a
// connection-* rule reports a connection, and a match that says nothing, or
// says it emptily, would accept every one.
func (lf *LoadedFile) validateConnectionMatch(s Suppression, path string, bad func(path, format string, args ...any)) {
	m := s.Connection
	// An expectation's findings are about stores, not connections. A rule that is
	// neither is reported on its own, and saying twice that it is wrong helps
	// nobody find the typo.
	known := slices.Contains(RuleIDs(), s.Rule) ||
		slices.ContainsFunc(lf.Expect, func(e Expectation) bool { return e.Name == s.Rule })
	if known && !slices.Contains(connectionRuleIDs, s.Rule) {
		bad(path, "%s findings are not about a connection: connection is only for %s",
			s.Rule, strings.Join(connectionRuleIDs, ", "))
	}
	if m.empty() {
		bad(path, "is empty: describe the connections with from, to or categories")
		return
	}
	if m.From != nil {
		lf.validateEnd(path+".from", "the source", *m.From, bad)
	}
	if m.To != nil {
		lf.validateEnd(path+".to", "the target", *m.To, bad)
	}
	if m.Categories != nil && len(m.Categories) == 0 {
		bad(path+".categories", "is empty: list a category id, or leave categories out")
	}
	for i, c := range m.Categories {
		if msg := categoryProblem(c); msg != "" {
			bad(fmt.Sprintf("%s.categories[%d]", path, i), "%s", msg)
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Expired is every suppression whose date has passed on now: they no longer
// suppress anything, and validate reports them so they are renewed or removed.
func (lf *LoadedFile) Expired(now time.Time) []Problem {
	var out []Problem
	for i, s := range lf.Suppress {
		if !s.Until.IsZero() && s.Until.Passed(now) {
			path := fmt.Sprintf("suppress[%d].until", i)
			out = append(out, Problem{Line: lf.line(path), Path: path,
				Message: fmt.Sprintf("expired on %s: renew it with a reason that still holds, or remove it", s.Until.Format(time.DateOnly))})
		}
	}
	return lf.locate(out)
}

// ExpiredSuppressions are the suppressions [LoadedFile.Settings] leaves out on
// now because their date has passed, in the file's order.
func (lf *LoadedFile) ExpiredSuppressions(now time.Time) []Suppression {
	var out []Suppression
	for _, s := range lf.Suppress {
		if s.Until.Passed(now) {
			out = append(out, s)
		}
	}
	return out
}

// Unmatched is every selector, pinned facility and suppression that names
// nothing in the snapshot: almost always a typo, or a facility since retired.
func (lf *LoadedFile) Unmatched(n *Network) []Problem {
	var out []Problem
	miss := func(path, format string, args ...any) {
		out = append(out, Problem{Line: lf.line(path), Path: path, Message: fmt.Sprintf(format, args...)})
	}
	for _, r := range lf.roleSelectors() {
		name, sel := r.name, r.sel
		if sel == nil {
			continue
		}
		for i, ref := range sel.Facilities {
			if _, ok := n.lookupAny(ref); !ok {
				miss(fmt.Sprintf("roles.%s.facilities[%d]", name, i), "%s is not a facility in the snapshot", ref)
			}
		}
		out = append(out, lf.notHubProblems(n, name, sel)...)
		if n.Select(sel).Empty() {
			miss("roles."+name, "selects no facility in the snapshot")
		}
		if g, ok := sel.Where["group"]; ok && !n.HasGroup(g) {
			miss("roles."+name+".where.group", "%s is not a facility group in the snapshot", g)
		}
	}
	out = append(out, lf.unmatchedCategories(n)...)
	profiles := n.InferProfiles(Config{Declared: lf.declaredProfiles()})
	for i, e := range lf.Expect {
		if n.Select(&Selector{Where: e.For.Where}).Empty() {
			miss(fmt.Sprintf("expect[%d].for.where", i), "selects no facility in the snapshot")
		}
		lf.unmatchedHas(n, i, e, miss)
		// Entries are ORed, so one dead entry leaves the expectation running for the
		// others: "never runs" is true only when every entry is dead.
		var dead []int
		for j, m := range e.Profiles {
			if slices.ContainsFunc(m.Categories, isTenantCategory) {
				continue // unresolved: ResolveCategories has said why
			}
			if !slices.ContainsFunc(profiles, func(pc ProfileCount) bool { return m.Matches(pc.Profile) }) {
				dead = append(dead, j)
			}
		}
		for _, j := range dead {
			msg := "matches none of the snapshot's profiles"
			// A category or recipient no profile has is the typo to look for, so say
			// which, and where those come from when the profiles are not declared.
			if why := e.Profiles[j].missingFrom(profiles); why != "" {
				msg += " (" + why
				if lf.Profiles == nil || lf.Profiles.From != ProfilesDeclared {
					msg += "; categories and the recipient come only from profiles.declared"
				}
				msg += ")"
			}
			if len(dead) == len(e.Profiles) {
				msg += ", so this expectation never runs"
			}
			miss(fmt.Sprintf("expect[%d].profiles[%d]", i, j), "%s", msg)
		}
	}
	if o := lf.Offline; o != nil && o.ClosedSince != "" && !n.anyFacilityHas(o.ClosedSince) {
		miss("offline.closedSince", "no facility in the snapshot carries %s, so every offline-ref finding stays unknown", o.ClosedSince)
	}
	out = append(out, lf.unmatchedSources(n)...)
	// Roles are inferred only when an end names one: inference reads the whole
	// network, and most files have no such suppression.
	var roles *Roles
	inferred := func() Roles {
		if roles == nil {
			r := n.InferRoles(lf.Settings(time.Now()))
			roles = &r
		}
		return *roles
	}
	for i, s := range lf.Suppress {
		if s.Connection != nil {
			lf.unmatchedConnection(n, fmt.Sprintf("suppress[%d].connection", i), s.Connection, inferred, miss)
			continue
		}
		if len(s.Where) > 0 {
			if n.Select(&Selector{Where: s.Where}).Empty() {
				miss(fmt.Sprintf("suppress[%d].where", i), "selects no facility in the snapshot")
			}
			continue
		}
		_, isFacility := n.lookupAny(s.Facility)
		known := isFacility || n.mentions(s.Facility) ||
			(s.Rule == RuleConfigDrift && lf.isProfile(n, s.Facility))
		if !known {
			miss(fmt.Sprintf("suppress[%d].facility", i), "%s is neither a facility nor a reference in the snapshot", s.Facility)
		}
	}
	return lf.locate(out)
}

// unmatchedCategories is every declared category id that no connection's
// CATEGORY entry names: such a profile can match no CATEGORY entry, which is
// almost always a typo or a category since renamed.
func (lf *LoadedFile) unmatchedCategories(n *Network) []Problem {
	p := lf.Profiles
	if p == nil || p.From != ProfilesDeclared {
		return nil
	}
	var named map[string]bool
	var out []Problem
	for i, d := range p.Declared {
		for j, c := range d.Categories {
			if _, unresolved := tenantCategory(c); unresolved {
				continue // ResolveCategories has said why
			}
			if named == nil {
				named = n.categoryNames()
			}
			if !named[c] {
				path := fmt.Sprintf("profiles.declared[%d].categories[%d]", i, j)
				out = append(out, Problem{Line: lf.line(path), Path: path,
					Message: fmt.Sprintf("%s is not named by any connection's CATEGORY entry in the snapshot", c)})
			}
		}
	}
	return out
}

// unmatchedSources is what the reachableFrom selectors name that the snapshot
// does not have: a facility id that matches nothing, or a selector that picks
// no facility at all.
func (lf *LoadedFile) unmatchedSources(n *Network) []Problem {
	var out []Problem
	miss := func(path, format string, args ...any) {
		out = append(out, Problem{Line: lf.line(path), Path: path, Message: fmt.Sprintf(format, args...)})
	}
	for i, e := range lf.Expect {
		sel := e.reach().selector()
		if sel == nil {
			continue
		}
		lf.unmatchedSelector(n, fmt.Sprintf("expect[%d].reachableFrom", i), sel, miss)
	}
	return out
}

// unmatchedSelector is what a selector names that the snapshot does not have.
func (lf *LoadedFile) unmatchedSelector(n *Network, path string, sel *Selector, miss func(path, format string, args ...any)) {
	for j, ref := range sel.Facilities {
		if _, ok := n.lookupAny(ref); !ok {
			miss(fmt.Sprintf("%s.facilities[%d]", path, j), "%s is not a facility in the snapshot", ref)
		}
	}
	if n.Select(sel).Empty() {
		miss(path, "selects no facility in the snapshot")
	}
	if g, ok := sel.Where["group"]; ok && !n.HasGroup(g) {
		miss(path+".where.group", "%s is not a facility group in the snapshot", g)
	}
}

// unmatchedConnection is what a suppression's connection names that the
// snapshot does not have: a facility, a role no facility plays, a category no
// connection is limited to. Any of them leaves the suppression silencing
// nothing, which is the typo to catch before the findings come back.
func (lf *LoadedFile) unmatchedConnection(n *Network, path string, m *ConnectionMatch, roles func() Roles,
	miss func(path, format string, args ...any)) {
	for _, end := range []struct {
		key string
		e   *ConnectionEnd
	}{{"from", m.From}, {"to", m.To}} {
		if end.e == nil {
			continue
		}
		at := path + "." + end.key
		if sel := end.e.selector(); sel != nil {
			lf.unmatchedSelector(n, at, sel, miss)
			continue
		}
		if set, ok := roles().set(end.e.Role); ok && set.Empty() {
			miss(at+".role", "no facility in the snapshot plays %s", end.e.Role)
		}
	}
	var named map[string]bool
	for j, c := range m.Categories {
		if _, unresolved := tenantCategory(c); unresolved {
			continue // ResolveCategories has said why
		}
		if named == nil {
			named = n.limitingCategories()
		}
		if !named[c] {
			miss(fmt.Sprintf("%s.categories[%d]", path, j), "%s is not named by any connection's CATEGORY entry in the snapshot", c)
		}
	}
}

// notHubProblems is what the snapshot adds to the notHubs checks: a facility it
// does not have, and one that is pinned under another spelling of its id, which
// Validate cannot see without the snapshot.
func (lf *LoadedFile) notHubProblems(n *Network, name string, sel *Selector) []Problem {
	var out []Problem
	for i, ref := range sel.NotHubs {
		path := fmt.Sprintf("roles.%s.notHubs[%d]", name, i)
		at, ok := n.lookupAny(ref)
		if !ok {
			out = append(out, Problem{Line: lf.line(path), Path: path, Message: fmt.Sprintf("%s is not a facility in the snapshot", ref)})
			continue
		}
		for j, pin := range sel.Facilities {
			if pinned, ok := n.lookupAny(pin); ok && pinned == at {
				out = append(out, Problem{Line: lf.line(path), Path: path,
					Message: fmt.Sprintf("%s is the facility pinned as %s in roles.%s.facilities[%d]: a facility is a hub or it is not", ref, pin, name, j)})
			}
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
	for _, e := range n.snap.Edges {
		for _, c := range e.Context {
			if c.Type != ContextCategory || (positiveOnly && c.Operator != "") {
				continue
			}
			for _, v := range n.Values(c) {
				names[v] = true
			}
		}
	}
	return names
}

// isProfile reports whether subject is an order profile a config-drift finding
// can be about. drift reports only a profile that was routed and that
// profiles.declared does not list, so the subject is always one the snapshot's
// decision logs routed; a profile the file declares, or one a tag implies that
// no order carried, can never be a subject.
func (lf *LoadedFile) isProfile(n *Network, subject string) bool {
	for _, pc := range n.InferProfiles(Config{}) {
		if pc.Orders > 0 && pc.Profile.String() == subject {
			return true
		}
	}
	return false
}

// declaredProfiles are the profiles profiles.declared lists.
func (lf *LoadedFile) declaredProfiles() []Profile {
	p := lf.Profiles
	if p == nil || p.From != ProfilesDeclared {
		return nil
	}
	out := make([]Profile, 0, len(p.Declared))
	for _, d := range p.Declared {
		out = append(out, d.Profile())
	}
	return out
}

// validateDeclared reports a declared profile that says nothing it could mean:
// an empty name, an empty category list, an empty recipient, a country that is
// not a code.
func (lf *LoadedFile) validateDeclared(path string, d DeclaredProfile, bad func(path, format string, args ...any)) {
	if d.Name != nil && strings.TrimSpace(*d.Name) == "" {
		bad(path+".name", "is empty: name the profile, or leave name out")
	}
	if d.Categories != nil && len(d.Categories) == 0 {
		bad(path+".categories", "is empty: list the category ids the order's items are in, or leave categories out")
	}
	for i, c := range d.Categories {
		if msg := categoryProblem(c); msg != "" {
			bad(fmt.Sprintf("%s.categories[%d]", path, i), "%s", msg)
		}
	}
	if r := d.Recipient; r != nil {
		switch {
		case r.Country == "":
			bad(path+".recipient", "is empty: give the recipient's country, as recipient.country, or leave recipient out")
		case !ValidCountry(r.Country):
			bad(path+".recipient.country", "must be a two-letter upper-case country code such as DE, not %q", r.Country)
		}
	}
}

// ValidCountry reports whether s is a country code a profile can declare: two
// upper-case ASCII letters, an ISO 3166 alpha-2 code as the API writes one.
func ValidCountry(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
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
	if n := lf.node(path); n != nil {
		return n.Line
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
		switch {
		case node.Kind == yaml.MappingNode && part.key != "":
			var next *yaml.Node
			for i := 0; i+1 < len(node.Content); i += 2 {
				if node.Content[i].Value == part.key {
					last, next = node.Content[i], node.Content[i+1]
					break
				}
			}
			if next == nil {
				return last
			}
			node = next
		case node.Kind == yaml.SequenceNode && part.index >= 0 && part.index < len(node.Content):
			node = node.Content[part.index]
			last = node
		default:
			return last
		}
	}
	return last
}

// locate names the base file in each problem whose path is written there, and
// sorts the problems, so that a base's come together after the file's own.
func (lf *LoadedFile) locate(ps []Problem) []Problem {
	if lf.Base != "" {
		for i := range ps {
			if ps[i].File == "" && ps[i].Path != "" && lf.baseNodes[lf.node(ps[i].Path)] {
				ps[i].File = lf.Base
			}
		}
	}
	sortProblems(ps)
	return ps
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
		key, idx, hasIdx := strings.Cut(seg, "[")
		out = append(out, pathPart{key: key, index: -1})
		if hasIdx {
			i, _ := strconv.Atoi(strings.TrimSuffix(idx, "]"))
			out = append(out, pathPart{index: i})
		}
	}
	return out
}

// Settings turns the file into what a check runs with, over the defaults.
func (lf *LoadedFile) Settings(now time.Time) Config {
	cfg := DefaultConfig()
	cfg.FromFile = true
	cfg.Rules = lf.Rules
	cfg.Hub, cfg.Store, cfg.Supplier = lf.Roles.Hub, lf.Roles.Store, lf.Roles.Supplier
	cfg.Custom = lf.Roles.Custom
	if h := lf.Roles.Hub; h != nil && h.MinJump > 0 {
		cfg.HubRatio = h.MinJump
	}
	if p := lf.Peers; p != nil {
		if p.By != "" {
			cfg.PeerBy = p.By
		}
		if p.MinSize != nil {
			cfg.PeerMinSize = *p.MinSize
		}
		if p.Share != nil {
			cfg.PeerShare = *p.Share
		}
	}
	cfg.Declared = append(cfg.Declared, lf.declaredProfiles()...)
	cfg.Expect = lf.Expect
	if o := lf.Offline; o != nil {
		cfg.OfflineClosedSince = o.ClosedSince
	}
	cfg.Now = now
	for _, s := range lf.Suppress {
		if !s.Until.Passed(now) {
			cfg.Suppress = append(cfg.Suppress, s)
		}
	}
	return cfg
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
	for _, e := range n.snap.Edges {
		if e.Target.FacilityRef == ref || slices.Contains(e.Target.ExcludedFacilities, ref) ||
			slices.Contains(e.Target.ExcludedGroups, ref) {
			return true
		}
		for _, c := range e.Context {
			if slices.Contains(n.Values(c), ref) {
				return true
			}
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
		pinned = map[int]bool{}
		for _, ref := range sel.Facilities {
			if i, ok := n.lookupAny(ref); ok {
				pinned[i] = true
			}
		}
	}
	for i := range n.snap.Facilities {
		f := n.Facility(i)
		if sel.Type != "" && f.Type != sel.Type {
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
		if !n.fieldVal(i, key).is(want) {
			if key == "group" && n.groups[want].Has(i) {
				continue
			}
			return false
		}
	}
	return true
}

// field is a facility's value for a config field name.
func (n *Network) field(i int, key string) string { return n.fieldVal(i, key).text }

// fieldVal is field with the type the document held it as, so where and has
// compare a number by value, and a string as the text it is.
func (n *Network) fieldVal(i int, key string) fieldVal {
	f := n.Facility(i)
	switch key {
	case "address.country":
		return fieldVal{text: f.Country}
	case "address.postalCode":
		return fieldVal{text: f.PostalCode}
	}
	if attr, ok := strings.CutPrefix(key, "customAttributes."); ok && len(f.CustomAttributes) > 0 {
		if root, ok := decodeAttrs(f.CustomAttributes); ok {
			if attrs, ok := root.(map[string]any); ok {
				if v, ok := attrs[attr]; ok && v != nil {
					return attrValue(v)
				}
			}
		}
	}
	return fieldVal{}
}

// IsNotExist reports whether err is a config file that is not there.
func IsNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
