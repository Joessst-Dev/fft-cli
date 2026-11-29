package network

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// ProfileMatcher picks order profiles for an expectation: by the tags they
// carry and, when it says so, by the categories of their items and where their
// recipient lives. A profile matches when it carries, for every tag the matcher
// lists, one of the listed values, and carries every listed category, and has
// the listed recipient country.
//
// A file writes it in either of two forms, the shape [DeclaredProfile] uses
// with a list of values allowed per tag:
//
//	profiles:
//	  - { orderType: restock }                      # the plain map: tags only
//	  - tags: { orderType: restock }                # the structured form
//	    categories: [CROSSDOCK]
//	    recipient: { country: DE }
//
// The two are told apart by shape, never by guessing at intent, and never so
// that a file written for the plain form changes meaning. A plain map has only
// scalar and list values, so a mapping under tags or recipient cannot be a tag
// value: an entry is the structured form only when every key is one of tags,
// categories or recipient, each has the shape the form gives it (tags and
// recipient a mapping, categories a list) and at least one of tags and
// recipient is present. The last condition is what keeps {categories: [A, B]}
// a plain matcher on a tag that is literally named "categories", as it was
// before this form existed. A matcher on categories alone is therefore written
// with an empty tags, which names no tag and so constrains none:
//
//   - tags: {}
//     categories: [CROSSDOCK]
//
// An entry of the structured form that mixes in a key of the plain form is an
// error that says so. A YAML merge key (<<) makes an entry a plain map.
type ProfileMatcher struct {
	Tags map[string]OneOrMany
	// Categories is nil when the matcher does not name any, and non-nil but empty
	// for an explicit empty list, which Validate rejects.
	Categories []string
	Recipient  *Recipient

	// nested records that the entry was read in the structured form, whatever it
	// names: {tags: {...}} alone means what the plain map does, but it is written
	// back as it was and its problems are reported under tags.
	nested bool
}

// structured reports whether the matcher was written, or must be written, in
// the structured form.
func (m ProfileMatcher) structured() bool {
	return m.nested || m.Categories != nil || m.Recipient != nil
}

// empty reports whether the matcher names nothing to match on.
func (m ProfileMatcher) empty() bool {
	return len(m.Tags) == 0 && len(m.Categories) == 0 && m.Recipient == nil
}

// Matches reports whether p carries, for every tag m lists, one of its values,
// carries every category m lists, and has the recipient country m names.
//
// The tag is matched by id here, unlike a connection's context entry (see
// [Profile.matches]): the file's author names the tag, and `orderType=restock`
// must not also select a profile whose `channel` happens to be "restock".
// Categories and the recipient are properties a profile only has when it
// declares them, so a profile that does not say matches no matcher that names
// them: guessing it would put the expectation on a profile it was not written
// for. An empty matcher matches nothing; validation rejects it.
func (m ProfileMatcher) Matches(p Profile) bool {
	if m.empty() {
		return false
	}
	for id, values := range m.Tags {
		if !slices.ContainsFunc(p.Tags, func(t TagValue) bool {
			return t.ID == id && slices.Contains(values, t.Value)
		}) {
			return false
		}
	}
	for _, c := range m.Categories {
		if !slices.Contains(p.Categories, c) {
			return false
		}
	}
	if r := m.Recipient; r != nil && (p.Recipient == nil || p.Recipient.Country != r.Country) {
		return false
	}
	return true
}

// UnmarshalYAML reads either form; see [ProfileMatcher] for how it tells them
// apart.
func (m *ProfileMatcher) UnmarshalYAML(node *yaml.Node) error {
	node = resolveAlias(node)
	if node.Kind != yaml.MappingNode || !structuredMatcherShape(node) {
		if err := mixedMatcherError(node); err != nil {
			return err
		}
		var tags map[string]OneOrMany
		if err := node.Decode(&tags); err != nil {
			return err
		}
		*m = ProfileMatcher{Tags: tags}
		return nil
	}
	var raw struct {
		Tags       map[string]OneOrMany `yaml:"tags"`
		Categories *[]string            `yaml:"categories"`
		Recipient  *struct {
			Country string `yaml:"country"`
		} `yaml:"recipient"`
	}
	if err := node.Decode(&raw); err != nil {
		return err
	}
	if err := rejectUnknownMatcherRecipientKeys(node); err != nil {
		return err
	}
	*m = ProfileMatcher{Tags: raw.Tags, nested: true}
	if raw.Categories != nil {
		m.Categories = *raw.Categories
		if m.Categories == nil {
			m.Categories = []string{}
		}
	}
	if raw.Recipient != nil {
		m.Recipient = &Recipient{Country: raw.Recipient.Country}
	}
	return nil
}

// resolveAlias is the node an alias stands for, followed through any chain of
// aliases. A custom unmarshaler is handed the node as written: yaml.v3 resolves
// an alias before calling it only for the value being decoded, not for the
// keys and values it inspects inside it.
func resolveAlias(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}

// matcherKeyShape reports whether v has the shape the structured form gives
// the field key, and whether key is a field of that form at all.
func matcherKeyShape(key string, v *yaml.Node) (shapeOK, known bool) {
	switch key {
	case "tags", "recipient":
		return v.Kind == yaml.MappingNode, true
	case "categories":
		return v.Kind == yaml.SequenceNode, true
	}
	return false, false
}

// structuredMatcherShape reports whether a mapping is the structured form: only
// its three keys, each as a mapping or list as the form needs, and tags or
// recipient among them.
func structuredMatcherShape(node *yaml.Node) bool {
	anchored := false
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := resolveAlias(node.Content[i]).Value
		ok, _ := matcherKeyShape(key, resolveAlias(node.Content[i+1]))
		if !ok {
			return false
		}
		anchored = anchored || key != "categories"
	}
	return anchored
}

// mixedMatcherError explains an entry that holds a mapping under tags or
// recipient, which only the structured form allows, but is not the structured
// form: it would otherwise fail as "write a tag value as a string", which sends
// the writer looking at the wrong thing. It is nil for every entry the plain
// form can read, so no file that loads today gets another meaning.
func mixedMatcherError(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return nil
	}
	hasObject := false
	for i := 0; i+1 < len(node.Content); i += 2 {
		switch resolveAlias(node.Content[i]).Value {
		case "tags", "recipient":
			hasObject = hasObject || resolveAlias(node.Content[i+1]).Kind == yaml.MappingNode
		}
	}
	if !hasObject {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		k, v := resolveAlias(node.Content[i]), resolveAlias(node.Content[i+1])
		ok, known := matcherKeyShape(k.Value, v)
		switch {
		case !known:
			return fmt.Errorf("line %d: %s does not belong beside tags, categories and recipient: write a tag under tags, or drop the structured keys for a plain map of tag id to value", k.Line, k.Value)
		case !ok:
			return fmt.Errorf("line %d: %s must be %s", k.Line, k.Value, matcherKeyWant[k.Value])
		}
	}
	return nil
}

// matcherKeyWant says what each key of the structured form must hold.
var matcherKeyWant = map[string]string{
	"tags":       "a mapping of tag id to value",
	"recipient":  "a mapping with a country",
	"categories": "a list of category ids",
}

// rejectUnknownMatcherRecipientKeys makes a recipient field this fft does not
// know an error, as KnownFields does for the rest of the file: a custom
// unmarshaler is not under that setting, and a misspelt `contry:` would
// otherwise name an empty recipient.
func rejectUnknownMatcherRecipientKeys(node *yaml.Node) error {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if resolveAlias(node.Content[i]).Value != "recipient" {
			continue
		}
		for _, k := range mappingKeys(resolveAlias(node.Content[i+1])) {
			if k.Value != "country" {
				return fmt.Errorf("line %d: field %s not found in type network.Recipient", k.Line, k.Value)
			}
		}
	}
	return nil
}

// mappingKeys are the key nodes of a mapping, including those it merges in with
// <<, which the decoder applies and so must be looked at too.
func mappingKeys(node *yaml.Node) []*yaml.Node {
	var out []*yaml.Node
	for i := 0; i+1 < len(node.Content); i += 2 {
		k := resolveAlias(node.Content[i])
		if k.Value != "<<" {
			out = append(out, k)
			continue
		}
		merged := resolveAlias(node.Content[i+1])
		if merged.Kind == yaml.SequenceNode {
			for _, c := range merged.Content {
				out = append(out, mappingKeys(resolveAlias(c))...)
			}
			continue
		}
		out = append(out, mappingKeys(merged)...)
	}
	return out
}

// MarshalYAML writes the form the matcher was written in, so that each form
// round-trips.
func (m ProfileMatcher) MarshalYAML() (any, error) {
	if !m.structured() {
		return m.Tags, nil
	}
	return m.structuredForm(), nil
}

// MarshalJSON writes the form the matcher was written in.
func (m ProfileMatcher) MarshalJSON() ([]byte, error) {
	if !m.structured() {
		return json.Marshal(m.Tags)
	}
	return json.Marshal(m.structuredForm())
}

// matcherFields is the structured form as it is written. Tags is an interface
// so that an empty mapping can be told from none: a categories-only matcher
// must still write `tags: {}`, or it would read back as a plain matcher on a
// tag named "categories".
type matcherFields struct {
	Tags       any        `yaml:"tags,omitempty" json:"tags,omitempty"`
	Categories []string   `yaml:"categories,omitempty" json:"categories,omitempty"`
	Recipient  *Recipient `yaml:"recipient,omitempty" json:"recipient,omitempty"`
}

func (m ProfileMatcher) structuredForm() matcherFields {
	f := matcherFields{Categories: m.Categories, Recipient: m.Recipient}
	if len(m.Tags) > 0 || m.Recipient == nil {
		f.Tags = m.Tags
		if f.Tags == nil || len(m.Tags) == 0 {
			f.Tags = map[string]OneOrMany{}
		}
	}
	return f
}

// UnmarshalJSON reads either form, by the same shape rule as the YAML.
func (m *ProfileMatcher) UnmarshalJSON(b []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return err
	}
	structured, anchored := len(keys) > 0, false
	for k, v := range keys {
		first := byte(0)
		if t := bytes.TrimSpace(v); len(t) > 0 {
			first = t[0]
		}
		switch k {
		case "tags", "recipient":
			structured = structured && first == '{'
			anchored = anchored || first == '{'
		case "categories":
			structured = structured && first == '['
		default:
			structured = false
		}
	}
	if !structured || !anchored {
		var tags map[string]OneOrMany
		if err := json.Unmarshal(b, &tags); err != nil {
			return err
		}
		*m = ProfileMatcher{Tags: tags}
		return nil
	}
	var raw struct {
		Tags       map[string]OneOrMany `json:"tags"`
		Categories *[]string            `json:"categories"`
		Recipient  *Recipient           `json:"recipient"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	*m = ProfileMatcher{Tags: raw.Tags, Recipient: raw.Recipient, nested: true}
	if raw.Categories != nil {
		m.Categories = *raw.Categories
		if m.Categories == nil {
			m.Categories = []string{}
		}
	}
	return nil
}

// validate reports a matcher that says nothing it could mean: an entry with
// nothing to match on, which would select every profile and silently undo the
// scoping, an empty category list or id, an empty tag value list, and a
// recipient without a country code. Tag ids are not checked: the tags are
// known only with a snapshot, and [LoadedFile.Unmatched] answers for them there.
func (m ProfileMatcher) validate(path string, bad func(path, format string, args ...any)) {
	if m.empty() {
		// {} would match every profile and silently undo the scoping.
		bad(path, "an empty entry matches every profile; drop profiles: instead")
	}
	tagsPath := path
	if m.structured() {
		tagsPath += ".tags"
	}
	for _, id := range sortedStrings(m.Tags) {
		switch values := m.Tags[id]; {
		case len(values) == 0:
			bad(tagsPath+"."+id, "needs at least one value")
		case slices.Contains(values, ""):
			bad(tagsPath+"."+id, "a value must not be empty")
		}
	}
	if m.Categories != nil && len(m.Categories) == 0 {
		bad(path+".categories", "is empty: list a category id the profile must carry, or leave categories out")
	}
	for i, c := range m.Categories {
		if c == "" {
			bad(fmt.Sprintf("%s.categories[%d]", path, i), "is empty: name a category id")
		}
	}
	if r := m.Recipient; r != nil {
		switch {
		case r.Country == "":
			bad(path+".recipient", "is empty: give the recipient's country, as recipient.country, or leave recipient out")
		case !ValidCountry(r.Country):
			bad(path+".recipient.country", "must be a two-letter upper-case country code such as DE, not %q", r.Country)
		}
	}
}

// missingFrom says what in m no profile of profiles has, which is why m matches
// none of them: a category none carries, a recipient country none has. It is ""
// when every such property exists on some profile, as it always is for a tag
// value that is simply written for a profile that is not there.
func (m ProfileMatcher) missingFrom(profiles []ProfileCount) string {
	var parts []string
	for _, c := range m.Categories {
		if !slices.ContainsFunc(profiles, func(pc ProfileCount) bool { return slices.Contains(pc.Profile.Categories, c) }) {
			parts = append(parts, "category "+c)
		}
	}
	if r := m.Recipient; r != nil && !slices.ContainsFunc(profiles, func(pc ProfileCount) bool {
		return pc.Profile.Recipient != nil && pc.Profile.Recipient.Country == r.Country
	}) {
		parts = append(parts, "recipient country "+r.Country)
	}
	if len(parts) == 0 {
		return ""
	}
	return "no profile has " + strings.Join(parts, " or ")
}
