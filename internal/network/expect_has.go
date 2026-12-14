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
		if keyNode := node.Content[i]; !slices.Contains(predicateNames, keyNode.Value) {
			return fmt.Errorf("line %d: unknown predicate %q: want %s", keyNode.Line, keyNode.Value, listOr(predicateNames))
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
	count := 0
	for _, set := range []bool{p.Equals != nil, p.Contains != nil, p.In != nil, p.Exists != nil, p.NotExists != nil} {
		if set {
			count++
		}
	}
	return count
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
func (p Predicate) holds(vals []fieldVal) bool {
	switch {
	case p.Equals != nil:
		return len(vals) > 0 && !slices.ContainsFunc(vals, func(value fieldVal) bool { return !value.is(*p.Equals) })
	case p.Contains != nil:
		return slices.ContainsFunc(vals, func(value fieldVal) bool { return value.is(*p.Contains) })
	case p.In != nil:
		return len(vals) > 0 && !slices.ContainsFunc(vals, func(value fieldVal) bool {
			return !slices.ContainsFunc(p.In, value.is)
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

// fieldVal is a value a facility's field holds: its text, and whether the
// document held it as a number or a boolean rather than as a string.
type fieldVal struct {
	text string
	// byValue is what lets 1.0 meet 1 and TRUE meet true. It is the field's type,
	// not its spelling, that decides: a string "2.10" is text, and is not 2.1.
	byValue bool
}

// attrValue is a custom attribute as a config value spells it: a string as it
// is, anything else as its JSON, so `true` and `5` can be written in the file.
func attrValue(value any) fieldVal {
	switch t := value.(type) {
	case string:
		return fieldVal{text: t}
	case json.Number, bool:
		data, _ := json.Marshal(t)
		return fieldVal{text: string(data), byValue: true}
	}
	encoded, _ := json.Marshal(value)
	return fieldVal{text: string(encoded)}
}

// jsonNumber is a number as JSON spells it. It is what decides that a text is
// one, so that "0x10", "inf" and "1/2", which big.Rat would read, are not. The
// exponent is capped at three digits because big.Rat materialises it: "1e999999999"
// would allocate hundreds of megabytes.
var jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]{1,3})?$`)

// is reports whether the field holds want, as the file's author would see it.
// A number the document holds is its value, whatever its spelling (1 and 1.0
// and 1e0), and a boolean is true or false in any case, since YAML reads True
// as a boolean and the file can say it so. Anything else, a string above all,
// is text compared as it is. Numbers go through big.Rat, never float64, so a
// 64-bit id keeps its digits.
func (f fieldVal) is(want string) bool {
	if f.text == want {
		return true
	}
	if !f.byValue {
		return false
	}
	have, ok := canonValue(f.text)
	if !ok {
		return false
	}
	wanted, ok := canonValue(want)
	return ok && have == wanted
}

// canonValue is a spelling-independent key for a text that is a number or a
// boolean, and false for any other text.
func canonValue(text string) (string, bool) {
	switch {
	case strings.EqualFold(text, "true"):
		return "bool:true", true
	case strings.EqualFold(text, "false"):
		return "bool:false", true
	case len(text) <= 64 && jsonNumber.MatchString(text):
		if number, ok := new(big.Rat).SetString(text); ok {
			return "num:" + number.String(), true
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
func (n *Network) fieldValues(i int, path string) []fieldVal {
	attr, ok := strings.CutPrefix(path, "customAttributes.")
	if !ok {
		if value := n.field(i, path); value != "" {
			return []fieldVal{{text: value}}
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
		level = stepPath(level, key, each)
	}
	return attrValues(level)
}

// stepPath is what one segment of a `has` path reaches from each value of
// level: key's value, or with each the elements of its list.
func stepPath(level []any, key string, each bool) []any {
	var next []any
	for _, cur := range level {
		object, ok := cur.(map[string]any)
		if !ok {
			continue
		}
		value := object[key]
		list, isList := value.([]any)
		switch {
		case !each && value != nil:
			next = append(next, value)
		case each && isList:
			// [] over something that is not a list gives nothing, rather than
			// treating the one value as a list of one.
			next = append(next, list...)
		}
	}
	return next
}

// attrValues is the values at the end of a `has` path.
func attrValues(level []any) []fieldVal {
	var vals []fieldVal
	for _, value := range level {
		// A path that ends at a list reads its elements.
		elems, ok := value.([]any)
		if !ok {
			elems = []any{value}
		}
		vals = appendAttrValues(vals, elems)
	}
	return vals
}

// appendAttrValues appends the elements of a list that have a value.
func appendAttrValues(vals []fieldVal, elems []any) []fieldVal {
	for _, element := range elems {
		if element == nil {
			continue
		}
		if converted := attrValue(element); converted.text != "" {
			vals = append(vals, converted)
		}
	}
	return vals
}

// texts is the text of each value, which is what a finding quotes.
func texts(vals []fieldVal) []string {
	out := make([]string, len(vals))
	for i, value := range vals {
		out[i] = value.text
	}
	return out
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
			if predicate := exp.Has[path]; !predicate.holds(vals) {
				fails = append(fails, hasFailure{field: path, pred: predicate, values: texts(vals), listy: strings.Contains(path, "[]")})
			}
		}
		if len(fails) == 0 {
			return
		}
		label := n.Facility(i).Label()
		parts := make([]string, len(fails))
		evidence := make([]map[string]any, len(fails))
		for j, failure := range fails {
			parts[j] = fmt.Sprintf("%s is %s, and should %s", failure.field, failure.say(), failure.pred.describe())
			shown := capped(failure.values)
			if shown == nil {
				shown = []string{}
			}
			evidence[j] = map[string]any{"field": failure.field, "predicate": failure.pred.name(), "want": failure.pred.want(), "value": shown}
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
		predicate := has[field]
		if !hasPath.MatchString(field) {
			bad(at, "unknown field: want address.country, address.postalCode or customAttributes.<key>; dots go into nested objects and [] takes each element of a list")
		}
		if predicate.count() != 1 {
			bad(at, "name one predicate: %s", listOr(predicateNames))
			continue
		}
		switch {
		case predicate.In != nil && len(predicate.In) == 0:
			bad(at, "in is empty: list the values the field may hold")
		case predicate.Exists != nil && !*predicate.Exists:
			bad(at, "write exists: true; for a field that must not be set, write notExists: true")
		case predicate.NotExists != nil && !*predicate.NotExists:
			bad(at, "write notExists: true; for a field that must be set, write exists: true")
		}
	}
}

// unmatchedHas reports a has field no facility in the snapshot carries: a typo
// in the path, or a field since renamed. Every facility the expectation is about
// then fails it, or, for notExists, passes it whatever the data.
func (lf *LoadedFile) unmatchedHas(network *Network, i int, expectation Expectation, miss func(path, format string, args ...any)) {
	for _, field := range sortedStrings(expectation.Has) {
		if !hasPath.MatchString(field) || network.anyFacilityHasValues(field) {
			continue
		}
		message := "no facility in the snapshot carries %s, so every facility the expectation is about fails it"
		if expectation.Has[field].NotExists != nil {
			message = "no facility in the snapshot carries %s, so this check always holds"
		}
		miss(fmt.Sprintf("expect[%d].has.%s", i, field), message, field)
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
