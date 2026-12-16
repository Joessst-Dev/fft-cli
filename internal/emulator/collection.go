package emulator

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/Joessst-Dev/fft-cli/internal/api"
)

// defaultIDField is the property the whole API — and every part of fft that reads an
// entity's id — keys entities by. RawID hardcodes it too.
const defaultIDField = "id"

// collectionMeta is what the emulator needs to know about a collection to answer a
// list or a search: the name of the array field the client looks the entities up by.
//
// That field is not the collection's path segment. The connections collection lives
// at /api/facilities/{id}/connections but its list envelope keys the array as
// "interFacilityConnections", and the client looks it up by that exact name. So the
// key is inferred from the operation's synthesized response, where it comes straight
// from the schema, and only falls back to the segment when there was nothing to read.
type collectionMeta struct {
	name     string
	itemsKey string
	idField  string
}

// inferCollections builds the per-collection metadata from the operation table.
//
// For every top-level list and search operation it reads the array property out of
// the synthesized response body and records it as that collection's items-key. A
// list operation's answer wins over a search's when both are present — they agree in
// practice, but the list envelope is the one the GET paginator decodes.
func inferCollections(operations []api.Operation) map[string]collectionMeta {
	metas := map[string]collectionMeta{}

	set := func(collection, key string, preferred bool) {
		if collection == "" || key == "" {
			return
		}
		meta, ok := metas[collection]
		if !ok {
			meta = collectionMeta{name: collection, itemsKey: collection, idField: defaultIDField}
		}
		// The segment-name default is always overridable; a real key only yields to a
		// preferred one.
		if meta.itemsKey == collection || preferred {
			meta.itemsKey = key
		}
		metas[collection] = meta
	}

	for _, operation := range operations {
		route := classify(operation)
		switch route.kind {
		case kindList:
			set(route.collection, arrayKey(operation.SampleResponse, route.collection), true)
		case kindSearch:
			set(route.collection, arrayKey(operation.SampleResponse, route.collection), false)
		}
	}
	return metas
}

// arrayKey returns the name of the top-level property whose value is a JSON array —
// the entities in a list or search envelope. pageInfo is skipped; it is an object, so
// it would not be picked anyway, but naming it says why. "" when the response has no
// array property (or is not an object).
//
// Most envelopes carry exactly one array, but some (getRerouteDescriptions: both
// "reasons" and "rerouteDescriptions") carry more than one. When that happens, the
// array whose key matches collection (the collection's path segment, case-insensitively —
// "reroutedescriptions" vs. "rerouteDescriptions") wins; sorted key order is only the
// fallback tie-break for the rest.
func arrayKey(sampleResponse, collection string) string {
	if sampleResponse == "" {
		return ""
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(sampleResponse), &fields); err != nil {
		return ""
	}

	var first string
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		if key == "pageInfo" || !isJSONArray(fields[key]) {
			continue
		}
		if first == "" {
			first = key
		}
		if strings.EqualFold(key, collection) {
			return key
		}
	}
	return first
}

func isJSONArray(raw json.RawMessage) bool {
	for _, character := range raw {
		switch character {
		case ' ', '\t', '\n', '\r':
			continue
		case '[':
			return true
		default:
			return false
		}
	}
	return false
}
