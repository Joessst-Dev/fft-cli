package network

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// TenantCategoryPrefix marks a category written by its tenantCategoryId rather
// than its platform id: tenant:books-general. The platform id differs on every
// tenant, so a config that names categories by it cannot be shared between a
// test and a production tenant; the tenant's own id is the same on both.
//
// The prefix cannot be mistaken for an id: the API allows a tenantCategoryId
// only letters, digits, - and _, and a platform id is a UUID, so neither holds
// a colon.
const TenantCategoryPrefix = "tenant:"

// tenantCategoryID is the API's own pattern for a tenantCategoryId.
var tenantCategoryID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// CategoryList is a list of categories as a config file writes them: each a
// platform id, tenant:<tenantCategoryId>, or {tenantCategoryId: <id>}. The
// object form is kept as the tenant: string, so everything downstream handles
// one spelling; [LoadedFile.ResolveCategories] turns it into the platform id
// before the config is used.
type CategoryList []string

// categoryFormHint is how a category may be written, for the errors that need it.
const categoryFormHint = "a category is an id, tenant:<tenantCategoryId>, or {tenantCategoryId: <id>}"

// UnmarshalYAML reads each entry in either form.
func (l *CategoryList) UnmarshalYAML(n *yaml.Node) error {
	n = resolveAlias(n)
	if n.Kind != yaml.SequenceNode {
		// Let the decoder say what it says about any other misplaced value.
		var ids []string
		return n.Decode(&ids)
	}
	out := make(CategoryList, 0, len(n.Content))
	for _, item := range n.Content {
		item = resolveAlias(item)
		if item.Kind != yaml.MappingNode {
			var id string
			if err := item.Decode(&id); err != nil {
				return err
			}
			out = append(out, id)
			continue
		}
		var ref string
		seen := false
		for i := 0; i+1 < len(item.Content); i += 2 {
			k, v := item.Content[i], resolveAlias(item.Content[i+1])
			if k.Value != "tenantCategoryId" {
				return fmt.Errorf("line %d: %s: %s is not a field of it", k.Line, categoryFormHint, k.Value)
			}
			// Walking the mapping by hand bypasses yaml.v3's duplicate-key refusal,
			// and the last key would otherwise win: in a suppression that silently
			// changes which connections are switched off.
			if seen {
				return fmt.Errorf("line %d: %s: tenantCategoryId is given more than once", k.Line, categoryFormHint)
			}
			seen = true
			if err := v.Decode(&ref); err != nil {
				return err
			}
		}
		out = append(out, TenantCategoryPrefix+ref)
	}
	*l = out
	return nil
}

// UnmarshalJSON reads each entry in either form.
func (l *CategoryList) UnmarshalJSON(b []byte) error {
	var items []json.RawMessage
	if err := json.Unmarshal(b, &items); err != nil {
		return err
	}
	if items == nil {
		*l = nil
		return nil
	}
	out := make(CategoryList, 0, len(items))
	for _, item := range items {
		if t := bytes.TrimSpace(item); len(t) == 0 || t[0] != '{' {
			var id string
			if err := json.Unmarshal(item, &id); err != nil {
				return err
			}
			out = append(out, id)
			continue
		}
		var ref struct {
			TenantCategoryID string `json:"tenantCategoryId"`
		}
		dec := json.NewDecoder(bytes.NewReader(item))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&ref); err != nil {
			return fmt.Errorf("%s: %w", categoryFormHint, err)
		}
		out = append(out, TenantCategoryPrefix+ref.TenantCategoryID)
	}
	*l = out
	return nil
}

// tenantCategory reports whether c names a category by its tenantCategoryId,
// and which.
func tenantCategory(c string) (string, bool) {
	return strings.CutPrefix(c, TenantCategoryPrefix)
}

// isTenantCategory reports whether c is still a tenantCategoryId reference.
func isTenantCategory(c string) bool {
	_, ok := tenantCategory(c)
	return ok
}

// categoryProblem is what is wrong with one category as written, or "".
func categoryProblem(c string) string {
	if strings.TrimSpace(c) == "" {
		return "is empty: name a category id"
	}
	ref, ok := tenantCategory(c)
	switch {
	case !ok:
		return ""
	case ref == "":
		return "names no tenantCategoryId: write tenant:<tenantCategoryId>"
	case !tenantCategoryID.MatchString(ref):
		return fmt.Sprintf("%q is not a tenantCategoryId, which holds only letters, digits, - and _", ref)
	}
	return ""
}

// ResolveCategories turns every category the file names by tenantCategoryId
// into the platform id the snapshot's item categories give it, in place, so that
// what the check matches, and the profile string findings and suppressions are
// keyed on, are exactly what a file naming the id would give. A reference that
// matches no category, or more than one, is a problem at its line, as is one in
// a snapshot that never read the categories at all.
//
// It is the config's last check against the snapshot before anything uses it:
// every caller that runs a check with the file runs it first.
func (lf *LoadedFile) ResolveCategories(n *Network) []Problem {
	var out []Problem
	resolved, unread := false, false
	byTenant := n.itemCategoriesByTenantID()
	resolve := func(path string, list []string) {
		for i, c := range list {
			ref, ok := tenantCategory(c)
			if !ok || categoryProblem(c) != "" {
				continue
			}
			at := fmt.Sprintf("%s.categories[%d]", path, i)
			if !n.snap.ItemCategoriesRead {
				// Once is enough: every other reference fails the same way, and
				// for the same reason.
				if !unread {
					out = append(out, Problem{Line: lf.line(at), Path: at, Message: "the snapshot has no item categories " +
						"to resolve " + c + " against: take a new one with fft network snapshot (reading them needs CATEGORY_READ)"})
				}
				unread = true
				continue
			}
			switch ids := byTenant[ref]; len(ids) {
			case 0:
				out = append(out, Problem{Line: lf.line(at), Path: at,
					Message: fmt.Sprintf("no item category in the snapshot has the tenantCategoryId %s", ref)})
			case 1:
				list[i] = ids[0]
				resolved = true
			default:
				out = append(out, Problem{Line: lf.line(at), Path: at,
					Message: fmt.Sprintf("%d item categories in the snapshot have the tenantCategoryId %s: %s; name one by its id",
						len(ids), ref, strings.Join(ids, ", "))})
			}
		}
	}

	if p := lf.Profiles; p != nil {
		for i := range p.Declared {
			resolve(fmt.Sprintf("profiles.declared[%d]", i), p.Declared[i].Categories)
		}
	}
	for i := range lf.Expect {
		for j := range lf.Expect[i].Profiles {
			resolve(fmt.Sprintf("expect[%d].profiles[%d]", i, j), lf.Expect[i].Profiles[j].Categories)
		}
	}
	for i := range lf.Suppress {
		if m := lf.Suppress[i].Connection; m != nil {
			resolve(fmt.Sprintf("suppress[%d].connection", i), m.Categories)
		}
	}
	// Two profiles may turn out to be one once their ids are known, which only
	// Validate's one-profile-one-name check can tell. Nothing else it checks
	// can have changed, and the file passed it when it was read.
	if len(out) == 0 && resolved {
		out = lf.Validate()
	}
	sortProblems(out)
	return out
}

// UsesTenantCategories reports whether the file names any category by its
// tenantCategoryId, which only a snapshot can resolve.
func (lf *LoadedFile) UsesTenantCategories() bool {
	uses := func(list []string) bool {
		return slices.ContainsFunc(list, isTenantCategory)
	}
	if p := lf.Profiles; p != nil && slices.ContainsFunc(p.Declared, func(d DeclaredProfile) bool { return uses(d.Categories) }) {
		return true
	}
	for _, e := range lf.Expect {
		if slices.ContainsFunc(e.Profiles, func(m ProfileMatcher) bool { return uses(m.Categories) }) {
			return true
		}
	}
	return slices.ContainsFunc(lf.Suppress, func(s Suppression) bool { return s.Connection != nil && uses(s.Connection.Categories) })
}

// itemCategoriesByTenantID is the platform ids of the snapshot's item
// categories by tenantCategoryId. The API means the tenant id to be unique, but
// the snapshot is what the tenant answered, so every id is kept and a clash is
// reported rather than settled by order.
func (n *Network) itemCategoriesByTenantID() map[string][]string {
	out := map[string][]string{}
	for _, c := range n.snap.ItemCategories {
		if c.TenantID != "" {
			out[c.TenantID] = append(out[c.TenantID], c.ID)
		}
	}
	return out
}
