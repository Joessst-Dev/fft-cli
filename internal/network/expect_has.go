package network

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Joessst-Dev/fft-cli/internal/shellquote"
)

// Predicate is what a facility field must hold, for the `has` of an
// expectation. Exactly one of its fields is set: the file says what the field
// must hold, and a second condition on the same field is a second expectation.
//
// The predicates read the field as a list of values, which is what a path with
// [] yields and what a scalar is a one-element case of. Equals and In say every
// value is the one named, so they also need a value to be there; Contains says
// some value is.
type Predicate struct {
	// Equals is the one value the field holds: the field has a value, and every
	// value it has is this.
	Equals *string `yaml:"equals,omitempty" json:"equals,omitempty"`
	// Contains is a value the field holds among others. On a scalar it is plain
	// equality, never a substring match.
	Contains *string `yaml:"contains,omitempty" json:"contains,omitempty"`
	// In is the values the field may hold: it has a value, and every value it
	// has is listed.
	In []string `yaml:"in,omitempty" json:"in,omitempty"`
	// Exists says the field has a value. A pointer, so that the file's
	// `exists: false`, which the validator refuses, is told apart from the
	// predicate being left out.
	Exists *bool `yaml:"exists,omitempty" json:"exists,omitempty"`
	// NotExists says the field has no value.
	NotExists *bool `yaml:"notExists,omitempty" json:"notExists,omitempty"`
}

// predicateNames is the predicates a file may write, in the order messages list
// them.
var predicateNames = []string{"equals", "contains", "in", "exists", "notExists"}

// UnmarshalYAML reads a predicate and refuses a key it does not know. A custom
// unmarshaler is outside the decoder's KnownFields, and a misspelt `includes:`
// would otherwise decode to an empty predicate, which reads as "no predicate".
func (p *Predicate) UnmarshalYAML(entry *yaml.Node) error {
	node := resolveAlias(entry)
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: write what the field must hold as {equals: …}, {contains: …}, {in: […]}, {exists: true} or {notExists: true}", entry.Line)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if k := node.Content[i]; !slices.Contains(predicateNames, k.Value) {
			return fmt.Errorf("line %d: unknown predicate %q: want %s", k.Line, k.Value, listOr(predicateNames))
		}
	}
	type plain Predicate
	return node.Decode((*plain)(p))
}

// listOr is "a, b or c".
func listOr(names []string) string {
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// count is how many predicates the field names; a valid one names one.
func (p Predicate) count() int {
	n := 0
	for _, set := range []bool{p.Equals != nil, p.Contains != nil, p.In != nil, p.Exists != nil, p.NotExists != nil} {
		if set {
			n++
		}
	}
	return n
}

// name is the predicate the field names, "" when it names none.
func (p Predicate) name() string {
	switch {
	case p.Equals != nil:
		return "equals"
	case p.Contains != nil:
		return "contains"
	case p.In != nil:
		return "in"
	case p.Exists != nil:
		return "exists"
	case p.NotExists != nil:
		return "notExists"
	}
	return ""
}

// want is the predicate's argument as evidence carries it.
func (p Predicate) want() any {
	switch {
	case p.Equals != nil:
		return *p.Equals
	case p.Contains != nil:
		return *p.Contains
	case p.In != nil:
		return p.In
	}
	return true
}

// holds reports whether the values a field has meet the predicate.
func (p Predicate) holds(vals []string) bool {
	switch {
	case p.Equals != nil:
		return len(vals) > 0 && !slices.ContainsFunc(vals, func(v string) bool { return !sameValue(v, *p.Equals) })
	case p.Contains != nil:
		return slices.ContainsFunc(vals, func(v string) bool { return sameValue(v, *p.Contains) })
	case p.In != nil:
		return len(vals) > 0 && !slices.ContainsFunc(vals, func(v string) bool {
			return !slices.ContainsFunc(p.In, func(want string) bool { return sameValue(v, want) })
		})
	case p.Exists != nil:
		return len(vals) > 0
	case p.NotExists != nil:
		return len(vals) == 0
	}
	return true
}

// describe is what the field should do, to complete "and should …".
func (p Predicate) describe() string {
	switch {
	case p.Equals != nil:
		return "equal " + *p.Equals
	case p.Contains != nil:
		return "contain " + *p.Contains
	case p.In != nil:
		return "be one of [" + strings.Join(p.In, ", ") + "]"
	case p.Exists != nil:
		return "be set"
	}
	return "not be set"
}

// hasPath is the fields `has` reads. Unlike where, a path goes into nested
// objects (a dot) and takes each element of a list ([]). Everything after
// customAttributes is a key; the schema carries the same pattern.
var hasPath = regexp.MustCompile(`^(address\.country|address\.postalCode|customAttributes(\.[^.\[\]]+(\[\])?)+)$`)

// attrString is a custom attribute as a config value spells it: a string as it
// is, anything else as its JSON, so `true` and `5` can be written in the file.
func attrString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// jsonNumber is a number as JSON spells it. It is what decides that a text is
// one, so that "0x10", "inf" and "1/2", which big.Rat would read, are not. The
// exponent is capped at three digits because big.Rat materialises it: "1e999999999"
// would allocate hundreds of megabytes.
var jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]{1,3})?$`)

// sameValue reports whether a field's value and a predicate's value are the
// same, as the file's author would see it: a number is its value, whatever its
// spelling (1 and 1.0 and 1e0), and a boolean is true or false in any case,
// since YAML reads True as a boolean and the file can say it so. Anything else
// is text, compared as it is. Numbers go through big.Rat, never float64, so a
// 64-bit id keeps its digits.
func sameValue(have, want string) bool {
	if have == want {
		return true
	}
	if a, ok := canonValue(have); ok {
		b, ok := canonValue(want)
		return ok && a == b
	}
	return false
}

// canonValue is a spelling-independent key for a text that is a number or a
// boolean, and false for any other text.
func canonValue(s string) (string, bool) {
	switch {
	case strings.EqualFold(s, "true"):
		return "bool:true", true
	case strings.EqualFold(s, "false"):
		return "bool:false", true
	case len(s) <= 64 && jsonNumber.MatchString(s):
		if r, ok := new(big.Rat).SetString(s); ok {
			return "num:" + r.String(), true
		}
	}
	return "", false
}

// decodeAttrs reads a facility's customAttributes document. Numbers stay
// json.Number, the digits the API sent, because a float64 holds an integer
// exactly only up to 2^53: an ERP id past that would be read as another one.
func decodeAttrs(raw json.RawMessage) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if dec.Decode(&root) != nil {
		return nil, false
	}
	// Unmarshal refuses what follows the value; so does this.
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	return root, true
}

// fieldValues is the values facility i has for a `has` path. A field with no
// value, or an empty string, has none: the same line where draws between a
// field a facility carries and one it does not. Nothing here sends a request.
func (n *Network) fieldValues(i int, path string) []string {
	attr, ok := strings.CutPrefix(path, "customAttributes.")
	if !ok {
		if v := n.field(i, path); v != "" {
			return []string{v}
		}
		return nil
	}
	raw := n.Facility(i).CustomAttributes
	if len(raw) == 0 {
		return nil
	}
	root, ok := decodeAttrs(raw)
	if !ok {
		return nil
	}
	// The walk is iterative and visits each element of the document at most
	// once per segment, so a path cannot cost more than the document is big.
	level := []any{root}
	for seg := range strings.SplitSeq(attr, ".") {
		key, each := strings.CutSuffix(seg, "[]")
		var next []any
		for _, cur := range level {
			m, ok := cur.(map[string]any)
			if !ok {
				continue
			}
			v := m[key]
			if !each {
				if v != nil {
					next = append(next, v)
				}
				continue
			}
			// [] over something that is not a list gives nothing, rather than
			// treating the one value as a list of one.
			if list, ok := v.([]any); ok {
				next = append(next, list...)
			}
		}
		level = next
	}
	var vals []string
	for _, v := range level {
		// A path that ends at a list reads its elements.
		elems, ok := v.([]any)
		if !ok {
			elems = []any{v}
		}
		for _, e := range elems {
			if e == nil {
				continue
			}
			if s := attrString(e); s != "" {
				vals = append(vals, s)
			}
		}
	}
	return vals
}

// hasFailure is one field of one facility that does not meet its predicate.
type hasFailure struct {
	field  string
	pred   Predicate
	values []string
	// listy is whether the path takes each element of a list, which decides if
	// one value is worded as a list of one.
	listy bool
}

// say is how the detail words the values the field has.
func (h hasFailure) say() string {
	switch {
	case len(h.values) == 0:
		return "not set"
	case len(h.values) == 1 && !h.listy:
		return h.values[0]
	}
	return "[" + listed(h.values) + "]"
}

// expectHas is the findings for an expectation's `has`: one per facility it is
// about that fails any of its fields, naming each field and what it holds.
// targets are the facilities the expectation is about.
func (n *Network) expectHas(exp Expectation, targets Bitset) []Finding {
	if len(exp.Has) == 0 {
		return nil
	}
	paths := sortedStrings(exp.Has)
	var out []Finding
	targets.Each(func(i int) {
		var fails []hasFailure
		for _, path := range paths {
			vals := n.fieldValues(i, path)
			if p := exp.Has[path]; !p.holds(vals) {
				fails = append(fails, hasFailure{field: path, pred: p, values: vals, listy: strings.Contains(path, "[]")})
			}
		}
		if len(fails) == 0 {
			return
		}
		label := n.Facility(i).Label()
		parts := make([]string, len(fails))
		evidence := make([]map[string]any, len(fails))
		for j, h := range fails {
			parts[j] = fmt.Sprintf("%s is %s, and should %s", h.field, h.say(), h.pred.describe())
			shown := capped(h.values)
			if shown == nil {
				shown = []string{}
			}
			evidence[j] = map[string]any{"field": h.field, "predicate": h.pred.name(), "want": h.pred.want(), "value": shown}
		}
		// A label with no portable spelling is quoted for display only, so it
		// must not be offered as a command to paste.
		next := fmt.Sprintf("Run `fft facility get <facility id>` for %s", label)
		if arg, portable := shellquote.Quote(label); portable {
			next = fmt.Sprintf("Run `fft facility get %s`", arg)
		}
		out = append(out, Finding{
			Rule:       RuleExpect,
			Subject:    label,
			Facilities: []string{label},
			Detail:     exp.Name + ": " + strings.Join(parts, "; "),
			Evidence:   map[string]any{"expectation": exp.Name, "has": evidence},
			Next: next + " to see its fields and correct the value — or, if the expectation is wrong for it, " +
				"narrow its 'for'.",
		})
	})
	return out
}

// validateHas checks what an expectation's has says on its own: that each field
// is one has can read, and that it names one thing it must hold.
func (lf *LoadedFile) validateHas(path string, has map[string]Predicate, bad func(path, format string, args ...any)) {
	if len(has) == 0 {
		bad(path, "is empty: name a field and what it must hold, or leave has out")
		return
	}
	for _, field := range sortedStrings(has) {
		at := path + "." + field
		p := has[field]
		if !hasPath.MatchString(field) {
			bad(at, "unknown field: want address.country, address.postalCode or customAttributes.<key>; dots go into nested objects and [] takes each element of a list")
		}
		if p.count() != 1 {
			bad(at, "name one predicate: %s", listOr(predicateNames))
			continue
		}
		switch {
		case p.In != nil && len(p.In) == 0:
			bad(at, "in is empty: list the values the field may hold")
		case p.Exists != nil && !*p.Exists:
			bad(at, "write exists: true; for a field that must not be set, write notExists: true")
		case p.NotExists != nil && !*p.NotExists:
			bad(at, "write notExists: true; for a field that must be set, write exists: true")
		}
	}
}

// unmatchedHas reports a has field no facility in the snapshot carries: a typo
// in the path, or a field since renamed. Every facility the expectation is about
// then fails it, or, for notExists, passes it whatever the data.
func (lf *LoadedFile) unmatchedHas(n *Network, i int, e Expectation, miss func(path, format string, args ...any)) {
	for _, field := range sortedStrings(e.Has) {
		if !hasPath.MatchString(field) || n.anyFacilityHasValues(field) {
			continue
		}
		msg := "no facility in the snapshot carries %s, so every facility the expectation is about fails it"
		if e.Has[field].NotExists != nil {
			msg = "no facility in the snapshot carries %s, so this check always holds"
		}
		miss(fmt.Sprintf("expect[%d].has.%s", i, field), msg, field)
	}
}

// anyFacilityHasValues reports whether any facility has a value for the path.
func (n *Network) anyFacilityHasValues(path string) bool {
	for i := range n.snap.Facilities {
		if len(n.fieldValues(i, path)) > 0 {
			return true
		}
	}
	return false
}
