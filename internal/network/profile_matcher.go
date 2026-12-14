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
// error that says so. YAML aliases work as a whole entry or as the value of
// tags, categories or recipient, the shape being judged on what the alias stands
// for; a merge key (<<) works only in the plain form, which it makes the entry.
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

// Matches reports whether profile carries, for every tag m lists, one of its values,
// carries every category m lists, and has the recipient country m names.
//
// The tag is matched by id here, unlike a connection's context entry (see
// [Profile.matches]): the file's author names the tag, and `orderType=restock`
// must not also select a profile whose `channel` happens to be "restock".
// Categories and the recipient are properties a profile only has when it
// declares them, so a profile that does not say matches no matcher that names
// them: guessing it would put the expectation on a profile it was not written
// for. An empty matcher matches nothing; validation rejects it.
func (m ProfileMatcher) Matches(profile Profile) bool {
	if m.empty() {
		return false
	}
	for id, values := range m.Tags {
		if !slices.ContainsFunc(profile.Tags, func(tag TagValue) bool {
			return tag.ID == id && slices.Contains(values, tag.Value)
		}) {
			return false
		}
	}
	for _, category := range m.Categories {
		if !slices.Contains(profile.Categories, category) {
			return false
		}
	}
	if recipient := m.Recipient; recipient != nil && (profile.Recipient == nil || profile.Recipient.Country != recipient.Country) {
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
		Categories *CategoryList        `yaml:"categories"`
		Recipient  *struct {
			Country string `yaml:"country"`
		} `yaml:"recipient"`
	}
	if err := node.Decode(&raw); err != nil {
		return err
	}
	if err := rejectUnknownRecipientKeys(node); err != nil {
		return err
	}
	*m = ProfileMatcher{Tags: raw.Tags, nested: true}
	if raw.Categories != nil {
		m.Categories = []string(*raw.Categories)
		if m.Categories == nil {
			m.Categories = []string{}
		}
	}
	if raw.Recipient != nil {
		m.Recipient = &Recipient{Country: raw.Recipient.Country}
	}
	return nil
}

// matcherKeyShape reports whether valueNode has the shape the structured form gives
// the field key, and whether key is a field of that form at all.
func matcherKeyShape(key string, valueNode *yaml.Node) (shapeOK, known bool) {
	switch key {
	case "tags", "recipient":
		return valueNode.Kind == yaml.MappingNode, true
	case "categories":
		return valueNode.Kind == yaml.SequenceNode, true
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
		keyNode, valueNode := resolveAlias(node.Content[i]), resolveAlias(node.Content[i+1])
		ok, known := matcherKeyShape(keyNode.Value, valueNode)
		switch {
		case !known:
			return fmt.Errorf("line %d: %s does not belong beside tags, categories and recipient: a profile matcher is either a map of tag id to value, or {tags, categories, recipient}", keyNode.Line, keyNode.Value)
		case !ok:
			return fmt.Errorf("line %d: %s must be %s: a profile matcher is either a map of tag id to value, or {tags, categories, recipient}", keyNode.Line, keyNode.Value, matcherKeyWant[keyNode.Value])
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
	fields := matcherFields{Categories: m.Categories, Recipient: m.Recipient}
	if len(m.Tags) > 0 || m.Recipient == nil {
		fields.Tags = m.Tags
		if fields.Tags == nil || len(m.Tags) == 0 {
			fields.Tags = map[string]OneOrMany{}
		}
	}
	return fields
}

// UnmarshalJSON reads either form, by the same shape rule as the YAML.
func (m *ProfileMatcher) UnmarshalJSON(data []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	structured, anchored := len(keys) > 0, false
	for key, raw := range keys {
		first := byte(0)
		if t := bytes.TrimSpace(raw); len(t) > 0 {
			first = t[0]
		}
		switch key {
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
		if err := json.Unmarshal(data, &tags); err != nil {
			return err
		}
		*m = ProfileMatcher{Tags: tags}
		return nil
	}
	var raw struct {
		Tags       map[string]OneOrMany `json:"tags"`
		Categories *CategoryList        `json:"categories"`
		Recipient  *Recipient           `json:"recipient"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	*m = ProfileMatcher{Tags: raw.Tags, Recipient: raw.Recipient, nested: true}
	if raw.Categories != nil {
		m.Categories = []string(*raw.Categories)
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
	for i, category := range m.Categories {
		if problem := categoryProblem(category); problem != "" {
			bad(fmt.Sprintf("%s.categories[%d]", path, i), "%s", problem)
		}
	}
	if recipient := m.Recipient; recipient != nil {
		switch {
		case recipient.Country == "":
			bad(path+".recipient", "is empty: give the recipient's country, as recipient.country, or leave recipient out")
		case !ValidCountry(recipient.Country):
			bad(path+".recipient.country", "must be a two-letter upper-case country code such as DE, not %q", recipient.Country)
		}
	}
}

// missingFrom says what in m no profile of profiles has, which is why m matches
// none of them: a category none carries, a recipient country none has. It is ""
// when every such property exists on some profile, as it always is for a tag
// value that is simply written for a profile that is not there.
func (m ProfileMatcher) missingFrom(profiles []ProfileCount) string {
	var parts []string
	for _, category := range m.Categories {
		if _, unresolved := tenantCategory(category); unresolved {
			continue // ResolveCategories has said why
		}
		if !slices.ContainsFunc(profiles, func(counted ProfileCount) bool { return slices.Contains(counted.Profile.Categories, category) }) {
			parts = append(parts, "category "+category)
		}
	}
	if recipient := m.Recipient; recipient != nil && !slices.ContainsFunc(profiles, func(counted ProfileCount) bool {
		return counted.Profile.Recipient != nil && counted.Profile.Recipient.Country == recipient.Country
	}) {
		parts = append(parts, "recipient country "+recipient.Country)
	}
	if len(parts) == 0 {
		return ""
	}
	return "no profile has " + strings.Join(parts, " or ")
}
