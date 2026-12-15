package emulator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
)

// entityDoc is one entity, carried as a decoded document rather than a generated
// model — the same choice the rest of fft makes, and for the same reason: a typed
// struct knows only the fields of the last spec sync, so a write that went through one
// would silently drop every field it did not know.
type entityDoc = map[string]any

// conflictError is a version mismatch on an update: the caller sent requestVersion,
// the store holds version. The handler renders it as the 409 the client's optimistic
// locking expects.
type conflictError struct {
	requestVersion int
	version        int
}

func (e *conflictError) Error() string {
	return fmt.Sprintf("version conflict: sent %d, current is %d", e.requestVersion, e.version)
}

// notFoundError is a get/update/delete of an id the collection does not hold.
type notFoundError struct{ collection, id string }

func (e *notFoundError) Error() string {
	return fmt.Sprintf("%s %q not found", e.collection, e.id)
}

// Store is the emulator's in-memory tenant: a set of collections, each a map of
// entities by id with a stable insertion order for pagination. One RWMutex guards
// the whole thing — a dev-time emulator has no need for finer locking, and one lock
// is one fewer thing to reason about.
type Store struct {
	mu    sync.RWMutex
	cols  map[string]*collectionData
	metas map[string]collectionMeta
}

type collectionData struct {
	byID   map[string]entityDoc
	order  []string
	nextID int
}

// NewStore returns an empty store that knows each collection's response metadata
// (its items-key), inferred from the spec.
func NewStore(metas map[string]collectionMeta) *Store {
	return &Store{cols: map[string]*collectionData{}, metas: metas}
}

// meta returns the collection's metadata, falling back to the segment name as the
// items-key when the spec gave nothing to infer from.
func (s *Store) meta(name string) collectionMeta {
	if meta, ok := s.metas[name]; ok {
		return meta
	}
	return collectionMeta{name: name, itemsKey: name, idField: defaultIDField}
}

// collection returns the collection, creating it lazily on first use.
func (s *Store) collection(name string) *collectionData {
	collection, ok := s.cols[name]
	if !ok {
		collection = &collectionData{byID: map[string]entityDoc{}}
		s.cols[name] = collection
	}
	return collection
}

// maxEntitiesPerCollection bounds how many entities one collection holds. The
// emulator authenticates nothing, so an unauthenticated client — loopback by
// default, LAN-wide under --host 0.0.0.0 — can loop POST /api/{coll} to grow the
// store without limit. This bounds the *count*; per-request body size is separately
// bounded by Fiber's 4 MiB default, and the set of collections is fixed at startup
// from the spec (not attacker-chosen), so together those bound the growth. It is
// deliberately generous: no real fixture set or dev session comes near it, so
// reaching it means something is looping, not working.
const maxEntitiesPerCollection = 100_000

// Create stores a new entity, assigning it an id (unless the body carries one) and
// version 1 (unless the body carries a version), and returns the stored document.
// This honors an incoming id/version so seed() can replay a fixture's captured
// values; the live HTTP create handler strips both from the body before calling
// this, matching the real API's server-assigned id/version semantics. The exported
// methods speak the concrete map[string]any rather than the internal entityDoc
// alias, which is the same type.
//
// The second return is false when the collection is at [maxEntitiesPerCollection]
// and the entity was not stored.
func (s *Store) Create(name string, doc entityDoc) (map[string]any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	collection := s.collection(name)

	// Create only ever adds — the id loop below picks a free id rather than
	// overwriting — so a full collection cannot accept another entity.
	if len(collection.order) >= maxEntitiesPerCollection {
		return nil, false
	}

	id := idOf(doc)
	for id == "" || collection.byID[id] != nil {
		collection.nextID++
		id = synthID(collection.nextID)
	}

	version, ok := versionOf(doc)
	if !ok {
		version = 1
	}

	stored := cloneDoc(doc)
	stored[defaultIDField] = id
	stored["version"] = version

	collection.byID[id] = stored
	collection.order = append(collection.order, id)
	return cloneDoc(stored), true
}

// FindBy returns the id of the first entity in the collection whose string field
// equals value, in insertion order. It backs URN path resolution: the API addresses
// a facility as urn:fft:facility:tenantFacilityId:<value>, and this is how the
// emulator turns that selector back into the entity the store keeps.
func (s *Store) FindBy(name, field, value string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	collection, ok := s.cols[name]
	if !ok {
		return "", false
	}
	for _, id := range collection.order {
		if held, ok := collection.byID[id][field].(string); ok && held == value {
			return id, true
		}
	}
	return "", false
}

// Get returns the entity, or false when the collection does not hold it.
func (s *Store) Get(name, id string) (map[string]any, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	collection, ok := s.cols[name]
	if !ok {
		return nil, false
	}
	doc, ok := collection.byID[id]
	if !ok {
		return nil, false
	}
	return cloneDoc(doc), true
}

// List returns every entity in the collection, in insertion order. It clones on
// every call — the paginators then slice the result — which is O(n) per page and so
// O(n²) across a full walk. That is deliberate simplicity: a dev emulator holds tens
// of entities, not the millions where this would matter.
func (s *Store) List(name string) []map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	collection, ok := s.cols[name]
	if !ok {
		return nil
	}
	docs := make([]entityDoc, 0, len(collection.order))
	for _, id := range collection.order {
		docs = append(docs, cloneDoc(collection.byID[id]))
	}
	return docs
}

// Update replaces (PUT) or merges (PATCH) an entity and bumps its version.
//
// It enforces the body-carried optimistic lock: when the incoming document names a
// version and it does not match the stored one, the update is refused with a
// *conflictError so the client re-reads and retries. A missing version is taken as
// "whatever is current" rather than a conflict, so a PATCH need not echo it.
func (s *Store) Update(name, id string, doc entityDoc, patch bool) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	collection, ok := s.cols[name]
	if !ok || collection.byID[id] == nil {
		return nil, &notFoundError{collection: name, id: id}
	}

	existing := collection.byID[id]
	current, _ := versionOf(existing)

	if want, ok := versionOf(doc); ok && want != current {
		return nil, &conflictError{requestVersion: want, version: current}
	}

	var result entityDoc
	if patch {
		result = cloneDoc(existing)
		maps.Copy(result, doc)
	} else {
		result = cloneDoc(doc)
	}
	result[defaultIDField] = id
	result["version"] = current + 1

	collection.byID[id] = result
	return cloneDoc(result), nil
}

// Delete removes an entity, reporting whether it was there.
func (s *Store) Delete(name, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	collection, ok := s.cols[name]
	if !ok || collection.byID[id] == nil {
		return false
	}

	delete(collection.byID, id)
	if i := slices.Index(collection.order, id); i >= 0 {
		collection.order = slices.Delete(collection.order, i, i+1)
	}
	return true
}

// idOf reads an entity's id, "" when it has none or it is not a string.
func idOf(doc entityDoc) string {
	id, _ := doc[defaultIDField].(string)
	return id
}

// synthID mints an id shaped like the platform's UUIDs, so it passes through
// client.FacilityRef unwrapped and `fft <noun> get <id>` addresses it directly. The
// counter is folded into the hex so a generated id is still legible in a log.
func synthID(number int) string {
	return fmt.Sprintf("%08x-0000-4000-8000-%012x", number, number)
}

// versionOf reads an entity's version across the several numeric shapes a decoded
// JSON document can hold it in (json.Number under UseNumber, float64 otherwise).
func versionOf(doc entityDoc) (int, bool) {
	switch version := doc["version"].(type) {
	case json.Number:
		if number, err := version.Int64(); err == nil {
			return int(number), true
		}
	case float64:
		return int(version), true
	case int:
		return version, true
	case int64:
		return int(version), true
	}
	return 0, false
}

// cloneDoc returns a deep copy so a caller cannot mutate what the store holds. The
// JSON round trip decodes with UseNumber, matching decodeDoc elsewhere in fft, so a
// 64-bit id or version is not rounded through a float.
func cloneDoc(doc entityDoc) entityDoc {
	encoded, err := json.Marshal(doc)
	if err != nil {
		return entityDoc{}
	}
	var clone entityDoc
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&clone); err != nil {
		return entityDoc{}
	}
	return clone
}
