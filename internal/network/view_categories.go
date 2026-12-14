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
	for _, itemCategory := range n.snap.ItemCategories {
		viewed := ViewCategory{ID: itemCategory.ID, Ref: itemCategory.ID, Name: categoryName(itemCategory.Names)}
		if itemCategory.TenantID != "" && len(byTenant[itemCategory.TenantID]) == 1 {
			viewed.Ref = TenantCategoryPrefix + itemCategory.TenantID
		}
		out[itemCategory.ID] = viewed
	}
	return out
}

// written is profile as a config file writes it, and its categories as a reader
// knows them. A category the snapshot does not know keeps its platform id: it
// is the only name fft has for it.
func (vc viewCategories) written(profile Profile) (string, []ViewCategory) {
	if len(profile.Categories) == 0 {
		return profile.String(), nil
	}
	refs, spelled := vc.spell(profile.Categories)
	// Categories is replaced, never written in place: its backing array is the
	// check's, while profile itself is this call's own copy.
	profile.Categories = spelled
	return profile.String(), refs
}

// categoryName picks one name from a category's localized names. The page is
// in English, so an English name wins; otherwise the first locale in sorted
// order, so the same snapshot always gives the same report.
func categoryName(names map[string]string) string {
	if len(names) == 0 {
		return ""
	}
	if name := names["en_US"]; name != "" {
		return name
	}
	locales := make([]string, 0, len(names))
	for locale, name := range names {
		if name != "" {
			locales = append(locales, locale)
		}
	}
	slices.Sort(locales)
	for _, locale := range locales {
		if strings.HasPrefix(locale, "en") {
			return names[locale]
		}
	}
	if len(locales) == 0 {
		return ""
	}
	return names[locales[0]]
}

// spell is each of ids as a reader knows it, and as the config spells it. A
// category the snapshot does not know keeps its id: it is the only name fft
// has for it.
func (vc viewCategories) spell(ids []string) (refs []ViewCategory, spelled []string) {
	refs = make([]ViewCategory, len(ids))
	spelled = make([]string, len(ids))
	for i, id := range ids {
		viewCategory, ok := vc[id]
		if !ok {
			viewCategory = ViewCategory{ID: id, Ref: id}
		}
		refs[i], spelled[i] = viewCategory, viewCategory.Ref
	}
	return refs, spelled
}
