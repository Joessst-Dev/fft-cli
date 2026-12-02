package network

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Joessst-Dev/fft-cli/internal/atomicfile"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// SchemaVersion is the snapshot format this fft writes. [Load] reads it and every
// version below it, and refuses one above it: a newer fft may have changed what a
// field means, and a check that silently misread its input would report gaps that
// are not there, or miss ones that are.
//
// Version 2 added the connection details a check reads beyond routing: cut-off
// times, costs, non-delivery days and packaging units ([Snapshot.Schedules],
// [Edge.Costs]). A version 1 snapshot loads with those absent, which
// [Snapshot.HasConnectionDetails] tells apart from a connection that has none.
//
// Version 3 added [Snapshot.Scope]. It is a bump, not just a new field, because a
// scoped snapshot lacks connections a full one has: an fft that does not know
// about scopes would check it as if it were complete, and report a supplier's
// missing connections as gaps, or their problems as clean. It refuses it instead.
const SchemaVersion = 3

// maxSnapshot bounds what [Load] will decompress. A production-size network is
// tens of megabytes once its context values are interned; a file that inflates to
// gigabytes is not one fft wrote.
const maxSnapshot = 2 << 30

// Snapshot is a network as a crawl found it: every facility, every connection,
// and what the router needs to explain itself. It is everything `fft network
// check` reads, so a check never needs the tenant.
type Snapshot struct {
	SchemaVersion int       `json:"schemaVersion"`
	FFTVersion    string    `json:"fftVersion"`
	CreatedAt     time.Time `json:"createdAt"`
	Source        Source    `json:"source"`
	// Scope says whose connections the crawl read; empty is everyone's
	// ([ScopeAll]). Ask [Snapshot.ConnectionsRead], not this field. It sits with
	// the other header fields, ahead of the data, because [ReadHeader] stops at the
	// first field that is not one.
	Scope string `json:"scope,omitempty"`
	Stats Stats  `json:"stats"`

	Facilities []Facility `json:"facilities"`
	Edges      []Edge     `json:"edges"`

	// ValueSets holds every distinct context value list once; a [ContextEntry]
	// points into it. A large network repeats the same list of a few hundred
	// facility ids on thousands of connections, and interning is what turns
	// gigabytes of raw connections into a file that loads in seconds.
	ValueSets [][]string `json:"valueSets"`

	// Schedules holds every distinct cut-off table, non-delivery table and
	// packaging-unit list once, as canonical JSON; an [Edge] points into it. The
	// connections of one carrier repeat the same tables by the thousand, so, like
	// ValueSets, interning is what keeps the file small.
	Schedules []json.RawMessage `json:"schedules,omitempty"`

	Groups []Group `json:"groups"`
	Tags   []Tag   `json:"tags"`

	// Strategies are the routing strategies as the API returned them. They are
	// kept whole, because a strategy's tree is read by rules fft has not written
	// yet, and a projection would have to guess which fields those need.
	Strategies []json.RawMessage `json:"strategies"`

	// Categories are the routing node config categories a strategy's nodes may
	// reference. CategoriesRead says the crawl read them, so that an empty list
	// is told apart from a snapshot taken before fft read them at all.
	Categories     []Category `json:"categories,omitempty"`
	CategoriesRead bool       `json:"categoriesRead,omitempty"`

	// ItemCategories are the categories an item is in, which is what a
	// connection's CATEGORY entry names, by platform id. The config names one by
	// its tenantCategoryId to stay portable between tenants, and these resolve it.
	// ItemCategoriesRead says the crawl read them: it is false for a snapshot
	// taken before fft did, and for one whose user may not read categories.
	ItemCategories     []ItemCategory `json:"itemCategories,omitempty"`
	ItemCategoriesRead bool           `json:"itemCategoriesRead,omitempty"`

	DecisionLogs  []DecisionLog  `json:"decisionLogs"`
	OrderProfiles []OrderProfile `json:"orderProfiles"`
}

// Source says which tenant a snapshot came from, so that `--resume` cannot
// stitch two tenants into one network, and a reader can tell two snapshots apart.
type Source struct {
	Project string `json:"project"`
	BaseURL string `json:"baseUrl"`
}

// The scopes a crawl can read. A snapshot stores [ScopeAll] as an empty Scope, so
// that every snapshot from before scopes existed reads as the complete one it is.
const (
	// ScopeAll reads every facility's connections.
	ScopeAll = "all"
	// ScopeManaged reads every facility, but only the connections of managed
	// facilities: suppliers are most of a large network's facilities, and a check
	// of what the hubs cover does not need theirs.
	ScopeManaged = "managed"
)

// Scopes are the values --scope takes, in the order help lists them.
var Scopes = []string{ScopeAll, ScopeManaged}

// ParseScope checks a --scope value and returns it as a snapshot stores it.
func ParseScope(s string) (string, error) {
	switch s {
	case "", ScopeAll:
		return "", nil
	case ScopeManaged:
		return ScopeManaged, nil
	}
	return "", fmt.Errorf("--scope must be one of %s, not %q", strings.Join(Scopes, ", "), s)
}

// ScopeName is the scope as a person reads it: [ScopeAll] for a complete snapshot.
func (s *Snapshot) ScopeName() string {
	if s.Scope == "" {
		return ScopeAll
	}
	return s.Scope
}

// Scoped reports whether the crawl left some facilities' connections unread.
func (s *Snapshot) Scoped() bool { return s.Scope != "" }

// ConnectionsRead reports whether the crawl read f's connections. Where it did
// not, the snapshot holds none for f, and that says nothing about the tenant: a
// rule must not read it as "f has no connections".
func (s *Snapshot) ConnectionsRead(f Facility) bool {
	return connectionsRead(s.Scope, f)
}

func connectionsRead(scope string, f Facility) bool {
	return scope != ScopeManaged || f.Type == TypeManaged
}

// Stats is how the crawl went.
type Stats struct {
	// Duration is the wall-clock time of the run that finished the snapshot; a
	// resumed crawl's earlier runs are not in it.
	Duration time.Duration `json:"duration"`
	// Resumed is how many facilities' connections came from an earlier run.
	Resumed int `json:"resumed"`
	// Pauses is how often the crawl backed off a throttling gateway.
	Pauses int `json:"pauses"`
}

// Facility is the part of a facility a check reads.
type Facility struct {
	ID               string          `json:"id"`
	TenantFacilityID string          `json:"tenantFacilityId,omitempty"`
	Name             string          `json:"name,omitempty"`
	Type             string          `json:"type"`
	Status           string          `json:"status"`
	Country          string          `json:"country,omitempty"`
	PostalCode       string          `json:"postalCode,omitempty"`
	CustomAttributes json.RawMessage `json:"customAttributes,omitempty"`
}

// Online reports whether the facility takes part in routing.
func (f Facility) Online() bool { return f.Status == StatusOnline }

// Label names the facility for a person: its tenant id where it has one, which is
// what the people who run the network call it.
func (f Facility) Label() string {
	if f.TenantFacilityID != "" {
		return f.TenantFacilityID
	}
	return f.ID
}

// The facility and target types and the status the resolver needs to tell apart.
const (
	TypeManaged  = "MANAGED_FACILITY"
	TypeSupplier = "SUPPLIER"
	TypeCustomer = "CUSTOMER"

	StatusOnline = "ONLINE"
)

// Edge is one interfacility connection.
type Edge struct {
	ID string `json:"id"`
	// Source is the platform id of the facility whose connection list it came
	// from — authoritative, because that is where the crawl found it.
	Source  string         `json:"source"`
	Target  Target         `json:"target"`
	Context []ContextEntry `json:"context,omitempty"`
	// Transit is the connection's fallbackTransitTime, when it has one.
	Transit *Transit `json:"transit,omitempty"`

	// Costs are the connection's fallbackCosts. Unlike the tables below they are
	// a few numbers, so they stay on the edge.
	Costs []Cost `json:"costs,omitempty"`
	// Cutoffs, NonDelivery and Packaging index [Snapshot.Schedules]: the
	// connection's cutoffTimes, nonDeliveryDays and packagingUnitsByContexts. nil
	// means the connection has none (or, on a version 1 snapshot, that it was
	// not read: see [Snapshot.HasConnectionDetails]).
	Cutoffs     *int `json:"cutoffs,omitempty"`
	NonDelivery *int `json:"nonDelivery,omitempty"`
	Packaging   *int `json:"packaging,omitempty"`
}

// Cost is one of a connection's fallback costs, in major units: the API stores
// the smallest subunit (cents) with the currency's decimal places, and a check
// compares amounts, not cents.
type Cost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	// Unit is the measurement unit of the cost's coefficient when the cost is
	// charged per unit (per kilogram, say), empty for a flat cost. A per-unit
	// price and a flat one are not comparable.
	Unit string `json:"unit,omitempty"`
}

// defaultDecimalPlaces is what a cost without decimalPlaces is read with. The
// spec leaves it optional and undefaulted; two is its own example, and the
// default of the packaging-unit prices.
const defaultDecimalPlaces = 2

// Target is where a connection leads. A MANAGED_FACILITY or SUPPLIER target
// without a FacilityRef is a wildcard: every facility of that type, narrowed by
// the exclusions and by the connection's context.
type Target struct {
	Type               string   `json:"type"`
	FacilityRef        string   `json:"facilityRef,omitempty"`
	ExcludedFacilities []string `json:"excludedFacilityRefs,omitempty"`
	ExcludedGroups     []string `json:"excludedFacilityGroupRefs,omitempty"`
}

// ContextEntry is one entry of a connection's context. Values indexes
// [Snapshot.ValueSets].
type ContextEntry struct {
	Type     string `json:"type"`
	Operator string `json:"operator,omitempty"`
	Values   int    `json:"values"`
}

// The context entry types and the one operator the API defines. An entry
// without an operator is positive: one of its values must match.
const (
	ContextFacility       = "FACILITY"
	ContextFacilityGroup  = "FACILITY_GROUP"
	ContextTag            = "TAG_REFERENCE"
	ContextCategory       = "CATEGORY"
	ContextTargetPostcode = "TARGET_POSTALCODE"
	ContextTargetCountry  = "TARGET_COUNTRY"

	OperatorNot = "NOT"
)

// Transit is a connection's fallback transit time, in days.
type Transit struct {
	Min float64 `json:"minTransitDays"`
	Max float64 `json:"maxTransitDays"`
}

// Group is a facility group and its members.
type Group struct {
	ID       string   `json:"id"`
	TenantID string   `json:"tenantFacilityGroupId,omitempty"`
	Name     string   `json:"name,omitempty"`
	Members  []string `json:"facilityRefs"`
}

// Tag is a tag and the values an order may carry for it.
type Tag struct {
	ID            string   `json:"id"`
	AllowedValues []string `json:"allowedValues,omitempty"`
}

// Category is a routing node config category.
type Category struct {
	ID string `json:"id"`
}

// ItemCategory is a category an item is in: GET /api/categories, not the
// routing node config categories of [Category].
type ItemCategory struct {
	ID       string `json:"id"`
	TenantID string `json:"tenantCategoryId,omitempty"`
	// Names is the category's name by locale, as the API gives it. A report
	// shows it next to the reference, so a reader sees which category a
	// profile means without looking its id up.
	Names map[string]string `json:"nameLocalized,omitempty"`
}

// TagValue is one tag an order carries.
type TagValue struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// DecisionLog is the part of a routing decision log a check reads: which branch
// of the strategy the router took, and which connections it used.
type DecisionLog struct {
	ID       string `json:"id"`
	Created  string `json:"created,omitempty"`
	OrderRef string `json:"orderRef,omitempty"`
	// Evaluation is the log's routingStrategyEvaluationResult, as the API gave it.
	Evaluation json.RawMessage `json:"evaluation,omitempty"`
	// Connections are the facilityConnectionRefs of the transfers it chose.
	Connections []string `json:"connections,omitempty"`
}

// OrderProfile is a combination of tags that real orders carried, and how many
// of the sampled orders carried it. It is what "for this kind of order" means.
type OrderProfile struct {
	Tags   []TagValue `json:"tags"`
	Orders int        `json:"orders"`
}

// SnapshotError is a snapshot that cannot be read. It exits 3, like a config
// that cannot be: the command was fine, its input is not.
type SnapshotError struct {
	Path string
	Err  error
	hint string
}

func (e *SnapshotError) Error() string { return fmt.Sprintf("read the snapshot %s: %v", e.Path, e.Err) }

// Unwrap returns the cause.
func (e *SnapshotError) Unwrap() error { return e.Err }

// ExitCode is 3: the input is unusable.
func (e *SnapshotError) ExitCode() int { return exitcode.Config }

// Hint says what to do about it.
func (e *SnapshotError) Hint() string { return e.hint }

// Save writes s to path, gzipped, readable by its owner only: a snapshot is the
// tenant's whole network, and it is nobody else's business on a shared machine.
func Save(path string, s *Snapshot) error {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if err := json.NewEncoder(zw).Encode(s); err != nil {
		return fmt.Errorf("encode the snapshot: %w", err)
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("compress the snapshot: %w", err)
	}
	if err := atomicfile.Write(path, buf.Bytes()); err != nil {
		return fmt.Errorf("write the snapshot %s: %w", path, err)
	}
	return nil
}

// HasConnectionDetails reports whether the crawl read each connection's cut-off
// times, costs and non-delivery days. A snapshot of format 1 did not, so its
// connections look as if they had none, and a rule about them must not read that
// as a finding.
func (s *Snapshot) HasConnectionDetails() bool { return s.SchemaVersion >= 2 }

// Load reads a snapshot [Save] wrote.
func Load(path string) (*Snapshot, error) {
	zr, done, err := openSnapshot(path)
	if err != nil {
		return nil, err
	}
	defer done()

	var s Snapshot
	if err := json.NewDecoder(io.LimitReader(zr, maxSnapshot)).Decode(&s); err != nil {
		return nil, corruptSnapshot(path, err)
	}
	if err := checkVersion(path, s.SchemaVersion); err != nil {
		return nil, err
	}
	if err := s.validate(); err != nil {
		return nil, corruptSnapshot(path, err)
	}
	return &s, nil
}

// Header is the part of a snapshot that says what it is, without its network.
type Header struct {
	SchemaVersion int       `json:"schemaVersion"`
	FFTVersion    string    `json:"fftVersion"`
	CreatedAt     time.Time `json:"createdAt"`
	Source        Source    `json:"source"`
	Scope         string    `json:"scope,omitempty"`
	Stats         Stats     `json:"stats"`
}

// ScopeName is the scope as a person reads it: [ScopeAll] for a complete snapshot.
func (h Header) ScopeName() string { return (&Snapshot{Scope: h.Scope}).ScopeName() }

// ReadHeader reads a snapshot's [Header] and stops at its first data field, so
// that `fft network status`, which a terminal UI runs on every refresh, does
// not decode a production network to say when it was taken. The header fields
// come first because [Snapshot] declares them first, and encoding/json writes
// fields in declaration order.
func ReadHeader(path string) (Header, error) {
	var h Header
	zr, done, err := openSnapshot(path)
	if err != nil {
		return h, err
	}
	defer done()

	dec := json.NewDecoder(io.LimitReader(zr, maxSnapshot))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return h, corruptSnapshot(path, errors.New("it is not a JSON object"))
	}
	fields := map[string]any{
		"schemaVersion": &h.SchemaVersion,
		"fftVersion":    &h.FFTVersion,
		"createdAt":     &h.CreatedAt,
		"source":        &h.Source,
		"scope":         &h.Scope,
		"stats":         &h.Stats,
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return h, corruptSnapshot(path, err)
		}
		into, ok := fields[tok.(string)]
		if !ok {
			break
		}
		if err := dec.Decode(into); err != nil {
			return h, corruptSnapshot(path, err)
		}
	}
	if err := checkVersion(path, h.SchemaVersion); err != nil {
		return h, err
	}
	return h, nil
}

// openSnapshot opens path for reading through gzip; done closes it.
func openSnapshot(path string) (io.Reader, func(), error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, &SnapshotError{Path: path, Err: errors.New("there is no snapshot there"),
			hint: "Take one first: fft network snapshot"}
	}
	if err != nil {
		return nil, nil, &SnapshotError{Path: path, Err: err}
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, nil, corruptSnapshot(path, err)
	}
	return zr, func() { _ = f.Close() }, nil
}

func corruptSnapshot(path string, err error) error {
	return &SnapshotError{Path: path, Err: err,
		hint: "The file is not a snapshot fft wrote, or it was cut short. Take a new one: fft network snapshot"}
}

// checkVersion refuses a format this fft cannot read.
func checkVersion(path string, v int) error {
	switch {
	case v == 0:
		return corruptSnapshot(path, errors.New("it has no schema version"))
	case v > SchemaVersion:
		return &SnapshotError{Path: path,
			Err:  fmt.Errorf("it is format %d, and this fft reads up to %d", v, SchemaVersion),
			hint: "Upgrade fft, or take a new snapshot with this one: fft network snapshot"}
	}
	return nil
}

// validate refuses a snapshot whose context entries point past its value sets,
// or whose connections point past its schedules, which would otherwise panic
// the resolver or a rule half-way through a check.
func (s *Snapshot) validate() error {
	if s.Scope != "" && s.Scope != ScopeManaged {
		// A scope this fft does not know left out connections it cannot name, so
		// no rule could say which of its findings to trust.
		return fmt.Errorf("it has the unknown scope %q", s.Scope)
	}
	for _, e := range s.Edges {
		for _, c := range e.Context {
			if c.Values < 0 || c.Values >= len(s.ValueSets) {
				return fmt.Errorf("connection %s has a context entry with no value set", e.ID)
			}
		}
		for _, i := range []*int{e.Cutoffs, e.NonDelivery, e.Packaging} {
			if i != nil && (*i < 0 || *i >= len(s.Schedules)) {
				return fmt.Errorf("connection %s points at a schedule the snapshot does not have", e.ID)
			}
		}
	}
	return nil
}

// builder assembles a snapshot from raw API documents, interning each context
// value list as it goes. It is not safe for concurrent use; the crawl serialises
// on it.
type builder struct {
	snap  Snapshot
	index map[string]int
	// schedules maps a schedule's canonical JSON to its index.
	schedules map[string]int
}

func newBuilder() *builder {
	return &builder{index: map[string]int{}, schedules: map[string]int{}}
}

// interned is what one batch of connections added to the snapshot's tables, in
// index order: what the journal has to write before it writes their edges.
type interned struct {
	values, schedules []int
}

// internSchedule returns the index of raw's schedule, and whether it is new.
// An absent, null or empty value is no schedule at all: nil.
//
// The key is the value re-encoded through a generic decode, which sorts object
// keys, so two connections whose documents differ only in key order share one
// entry. Array order is kept: it can be meaningful, and a table that merely
// lists days in another order is not worth a normalisation that could be wrong.
func (b *builder) internSchedule(raw json.RawMessage) (*int, bool, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, false, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false, err
	}
	if emptyValue(v) {
		return nil, false, nil
	}
	canon, err := json.Marshal(v)
	if err != nil {
		return nil, false, err
	}
	if i, ok := b.schedules[string(canon)]; ok {
		return &i, false, nil
	}
	i := len(b.snap.Schedules)
	b.snap.Schedules = append(b.snap.Schedules, canon)
	b.schedules[string(canon)] = i
	return &i, true, nil
}

// emptyValue reports whether a decoded JSON value says nothing: null, an empty
// list, or an object all of whose members say nothing. The API sends
// {"weekdays":[],"overwrites":[]} for a connection with no cut-off.
func emptyValue(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case []any:
		return len(v) == 0
	case map[string]any:
		for _, m := range v {
			if !emptyValue(m) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// intern returns the index of values' set, and whether it is new.
func (b *builder) intern(values []string) (int, bool) {
	key := strings.Join(values, "\x00")
	if i, ok := b.index[key]; ok {
		return i, false
	}
	i := len(b.snap.ValueSets)
	b.snap.ValueSets = append(b.snap.ValueSets, slices.Clone(values))
	b.index[key] = i
	return i, true
}

// rawConnection is a connection as GET /api/facilities/{id}/connections answers
// it, reduced to what an [Edge] keeps.
type rawConnection struct {
	ID     string `json:"id"`
	Target struct {
		Type               string   `json:"type"`
		FacilityRef        string   `json:"facilityRef"`
		ExcludedFacilities []string `json:"excludedFacilityRefs"`
		ExcludedGroups     []string `json:"excludedFacilityGroupRefs"`
	} `json:"target"`
	Context []struct {
		Type     string   `json:"type"`
		Operator string   `json:"operator"`
		Values   []string `json:"values"`
	} `json:"context"`
	Transit *Transit `json:"fallbackTransitTime"`

	CutoffTimes     json.RawMessage `json:"cutoffTimes"`
	NonDeliveryDays json.RawMessage `json:"nonDeliveryDays"`
	Packaging       json.RawMessage `json:"packagingUnitsByContexts"`
	FallbackCosts   []struct {
		Value         float64 `json:"value"`
		Currency      string  `json:"currency"`
		DecimalPlaces *int    `json:"decimalPlaces"`
		Coefficient   *struct {
			MeasurementUnit string `json:"measurementUnit"`
		} `json:"deliveryCostCoefficient"`
	} `json:"fallbackCosts"`
}

// edges decodes one facility's connections, interning their context values.
// It returns the edges and the value sets and schedules that were new, in index
// order, which is what the journal needs to write before it writes the edges.
func (b *builder) edges(source string, raws []json.RawMessage) ([]Edge, interned, error) {
	out := make([]Edge, 0, len(raws))
	var fresh interned
	for _, raw := range raws {
		var c rawConnection
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, interned{}, fmt.Errorf("decode a connection of %s: %w", source, err)
		}
		e := Edge{
			ID:     c.ID,
			Source: source,
			Target: Target{
				Type:               c.Target.Type,
				FacilityRef:        c.Target.FacilityRef,
				ExcludedFacilities: c.Target.ExcludedFacilities,
				ExcludedGroups:     c.Target.ExcludedGroups,
			},
			Transit: c.Transit,
		}
		for _, ctx := range c.Context {
			i, isNew := b.intern(ctx.Values)
			if isNew {
				fresh.values = append(fresh.values, i)
			}
			e.Context = append(e.Context, ContextEntry{Type: ctx.Type, Operator: ctx.Operator, Values: i})
		}
		for _, d := range []struct {
			raw  json.RawMessage
			dst  **int
			what string
		}{{c.CutoffTimes, &e.Cutoffs, "cutoffTimes"}, {c.NonDeliveryDays, &e.NonDelivery, "nonDeliveryDays"},
			{c.Packaging, &e.Packaging, "packagingUnitsByContexts"}} {
			i, isNew, err := b.internSchedule(d.raw)
			if err != nil {
				return nil, interned{}, fmt.Errorf("decode the %s of connection %s: %w", d.what, c.ID, err)
			}
			if isNew {
				fresh.schedules = append(fresh.schedules, *i)
			}
			*d.dst = i
		}
		for _, fc := range c.FallbackCosts {
			places := defaultDecimalPlaces
			if fc.DecimalPlaces != nil {
				places = *fc.DecimalPlaces
			}
			cost := Cost{Amount: fc.Value / math.Pow10(places), Currency: fc.Currency}
			if fc.Coefficient != nil {
				cost.Unit = fc.Coefficient.MeasurementUnit
			}
			e.Costs = append(e.Costs, cost)
		}
		out = append(out, e)
	}
	return out, fresh, nil
}

// rawFacility is a facility as the facility search answers it.
type rawFacility struct {
	ID               string `json:"id"`
	TenantFacilityID string `json:"tenantFacilityId"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	Status           string `json:"status"`
	Address          struct {
		Country    string `json:"country"`
		PostalCode string `json:"postalCode"`
	} `json:"address"`
	CustomAttributes json.RawMessage `json:"customAttributes"`
}

func decodeFacility(raw json.RawMessage) (Facility, error) {
	var f rawFacility
	if err := json.Unmarshal(raw, &f); err != nil {
		return Facility{}, fmt.Errorf("decode a facility: %w", err)
	}
	if f.ID == "" {
		return Facility{}, errors.New("the API returned a facility with no id")
	}
	attrs := f.CustomAttributes
	if string(attrs) == "null" {
		attrs = nil
	}
	return Facility{
		ID:               f.ID,
		TenantFacilityID: f.TenantFacilityID,
		Name:             f.Name,
		Type:             f.Type,
		Status:           f.Status,
		Country:          f.Address.Country,
		PostalCode:       f.Address.PostalCode,
		CustomAttributes: attrs,
	}, nil
}
