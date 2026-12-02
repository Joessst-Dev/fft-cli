package network

import (
	"slices"
	"strings"
)

// ViewCategory is one category a profile names, as a reader knows it.
type ViewCategory struct {
	// ID is the platform id the check matches on.
	ID string `json:"id"`
	// Ref is how a config file names the category: tenant:<tenantCategoryId>
	// when the snapshot knows exactly one category by that tenant id, else ID.
	// A tenant id two categories share would not resolve, so it is no
	// reference a reader could write.
	Ref string `json:"ref"`
	// Name is the category's name, when the snapshot has one.
	Name string `json:"name,omitempty"`
}

// viewCategories spells the platform ids of the snapshot's item categories the
// way a config file names them.
type viewCategories map[string]ViewCategory

func (n *Network) viewCategories() viewCategories {
	out := viewCategories{}
	byTenant := n.itemCategoriesByTenantID()
	for _, c := range n.snap.ItemCategories {
		vc := ViewCategory{ID: c.ID, Ref: c.ID, Name: categoryName(c.Names)}
		if c.TenantID != "" && len(byTenant[c.TenantID]) == 1 {
			vc.Ref = TenantCategoryPrefix + c.TenantID
		}
		out[c.ID] = vc
	}
	return out
}

// written is p as a config file writes it, and its categories as a reader
// knows them. A category the snapshot does not know keeps its platform id: it
// is the only name fft has for it.
func (vc viewCategories) written(p Profile) (string, []ViewCategory) {
	if len(p.Categories) == 0 {
		return p.String(), nil
	}
	refs := make([]ViewCategory, len(p.Categories))
	spelled := make([]string, len(p.Categories))
	for i, id := range p.Categories {
		c, ok := vc[id]
		if !ok {
			c = ViewCategory{ID: id, Ref: id}
		}
		refs[i], spelled[i] = c, c.Ref
	}
	// Categories is replaced, never written in place: its backing array is the
	// check's, while p itself is this call's own copy.
	p.Categories = spelled
	return p.String(), refs
}

// categoryName picks one name from a category's localized names. The page is
// in English, so an English name wins; otherwise the first locale in sorted
// order, so the same snapshot always gives the same report.
func categoryName(names map[string]string) string {
	if len(names) == 0 {
		return ""
	}
	if s := names["en_US"]; s != "" {
		return s
	}
	locales := make([]string, 0, len(names))
	for l, s := range names {
		if s != "" {
			locales = append(locales, l)
		}
	}
	slices.Sort(locales)
	for _, l := range locales {
		if strings.HasPrefix(l, "en") {
			return names[l]
		}
	}
	if len(locales) == 0 {
		return ""
	}
	return names[locales[0]]
}
