package network

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// JournalSuffix is appended to a snapshot's path to name the journal of the
// crawl writing it.
const JournalSuffix = ".partial.jsonl"

// journalVersion is the journal's own format. A journal is never read by
// anything but the crawl that resumes it, so it does not follow SchemaVersion.
//
// Version 2 added schedules and the connection details on an edge. A version 1
// journal is refused rather than resumed: its edges would carry none of them, and
// the finished snapshot, which says it has them, would report every connection
// as having no cut-off.
const journalVersion = 2

// journal records each facility's connections as the crawl finishes them, so
// that a crawl cut short — by a token that expired, a gateway that gave up, or
// a laptop lid — resumes where it stopped instead of starting the hour over.
//
// It is JSON lines: a header, then value sets and facilities in the order they
// were interned. A value set is always written before the first facility whose
// edges point at it, so replaying the lines in order rebuilds the same indices.
type journal struct {
	path string
	f    *os.File
	w    *bufio.Writer
}

type journalHeader struct {
	Journal int    `json:"journal"`
	Source  Source `json:"source"`
	// Scope is the crawl's [Snapshot.Scope]. A journal from before scopes has
	// none, which is the complete crawl it was.
	Scope string `json:"scope,omitempty"`
}

type journalLine struct {
	Set      *int     `json:"set,omitempty"`
	Values   []string `json:"values,omitempty"`
	Facility string   `json:"facility,omitempty"`
	Edges    []Edge   `json:"edges,omitempty"`
	// Schedule is a schedule, at index Sched, interned before the first facility
	// that points at it, like a value set.
	Sched    *int            `json:"sched,omitempty"`
	Schedule json.RawMessage `json:"schedule,omitempty"`
}

// openedJournal is a journal ready to append to, and the facilities whose
// connections it already holds: none unless it was resumed.
type openedJournal struct {
	journal *journal
	done    map[string]bool
}

// openJournal starts a fresh journal at path, or with resume replays the one
// there into snapshotBuilder.
//
// A journal from another tenant is refused rather than merged: two networks
// stitched together would report every gap between them. So is one of another
// scope, whose snapshot would say it read connections it did not, or the reverse.
func openJournal(path string, header journalHeader, snapshotBuilder *builder, resume bool) (openedJournal, error) {
	header.Journal = journalVersion
	if !resume {
		return freshJournal(path, header)
	}

	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return freshJournal(path, header)
	}
	if err != nil {
		return openedJournal{}, fmt.Errorf("read the crawl journal: %w", err)
	}

	done := map[string]bool{}
	good, err := replay(data, header, snapshotBuilder, done)
	if err != nil {
		return openedJournal{}, fmt.Errorf("resume from %s: %w", path, err)
	}

	file, err := os.OpenFile(path, os.O_WRONLY, 0o600)
	if err != nil {
		return openedJournal{}, fmt.Errorf("open the crawl journal: %w", err)
	}
	// A crawl killed mid-write leaves half a line. Cut it off, or the next line
	// appended would be glued to it and the journal would be unreadable.
	if err := file.Truncate(good); err != nil {
		return openedJournal{}, errors.Join(fmt.Errorf("repair the crawl journal: %w", err), file.Close())
	}
	if _, err := file.Seek(good, io.SeekStart); err != nil {
		return openedJournal{}, errors.Join(fmt.Errorf("repair the crawl journal: %w", err), file.Close())
	}
	return openedJournal{journal: &journal{path: path, f: file, w: bufio.NewWriter(file)}, done: done}, nil
}

// freshJournal is a new journal at path, which holds no facility yet.
func freshJournal(path string, header journalHeader) (openedJournal, error) {
	created, err := createJournal(path, header)
	if err != nil {
		return openedJournal{}, err
	}
	return openedJournal{journal: created, done: map[string]bool{}}, nil
}

func createJournal(path string, header journalHeader) (*journal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create the snapshot directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create the crawl journal: %w", err)
	}
	j := &journal{path: path, f: file, w: bufio.NewWriter(file)}
	if err := j.write(header); err != nil {
		return nil, errors.Join(err, j.close())
	}
	if err := j.w.Flush(); err != nil {
		return nil, errors.Join(fmt.Errorf("write the crawl journal: %w", err), j.close())
	}
	return j, nil
}

// replay feeds data's lines into snapshotBuilder and returns the length of the part that
// parsed: everything after it is the torn tail of an interrupted write.
func replay(data []byte, want journalHeader, snapshotBuilder *builder, done map[string]bool) (int64, error) {
	line, rest, ok := bytes.Cut(data, []byte("\n"))
	if !ok {
		return 0, errors.New("the journal has no header")
	}
	var header journalHeader
	if err := json.Unmarshal(line, &header); err != nil || header.Journal != journalVersion {
		return 0, errors.New("it is not a journal this fft wrote")
	}
	if header.Source != want.Source {
		return 0, fmt.Errorf("it was written for project %q at %s, not %q at %s; "+
			"run without --resume to start over",
			header.Source.Project, header.Source.BaseURL, want.Source.Project, want.Source.BaseURL)
	}
	if header.Scope != want.Scope {
		return 0, fmt.Errorf("it was written by a crawl with --scope %s, not --scope %s; "+
			"resume with --scope %[1]s, or run without --resume to start over",
			(&Snapshot{Scope: header.Scope}).ScopeName(), (&Snapshot{Scope: want.Scope}).ScopeName())
	}

	good := int64(len(line) + 1)
	for len(rest) > 0 {
		line, next, complete := bytes.Cut(rest, []byte("\n"))
		if !complete {
			break
		}
		var parsed journalLine
		if err := json.Unmarshal(line, &parsed); err != nil {
			break
		}
		if err := replayLine(&parsed, snapshotBuilder, done); err != nil {
			return 0, err
		}
		good += int64(len(line) + 1)
		rest = next
	}
	return good, nil
}

// replayLine feeds one parsed line of the journal into snapshotBuilder.
func replayLine(parsed *journalLine, snapshotBuilder *builder, done map[string]bool) error {
	switch {
	case parsed.Set != nil:
		if i, _ := snapshotBuilder.intern(parsed.Values); i != *parsed.Set {
			return fmt.Errorf("value set %d is out of order", *parsed.Set)
		}
	case parsed.Sched != nil:
		schedule, err := snapshotBuilder.internSchedule(parsed.Schedule)
		if err != nil || schedule.index == nil || *schedule.index != *parsed.Sched {
			return fmt.Errorf("schedule %d is out of order", *parsed.Sched)
		}
	case parsed.Facility != "":
		return replayFacility(parsed, snapshotBuilder, done)
	}
	return nil
}

// replayFacility is [replayLine] for the line of one facility's edges.
func replayFacility(parsed *journalLine, snapshotBuilder *builder, done map[string]bool) error {
	valueSets, schedules := len(snapshotBuilder.snap.ValueSets), len(snapshotBuilder.snap.Schedules)
	for i := range parsed.Edges {
		if missing := unwritten(&parsed.Edges[i], valueSets, schedules); missing != "" {
			return fmt.Errorf("facility %s points at %s the journal never wrote", parsed.Facility, missing)
		}
	}
	snapshotBuilder.snap.Edges = append(snapshotBuilder.snap.Edges, parsed.Edges...)
	done[parsed.Facility] = true
	return nil
}

// unwritten is what an edge points at that a journal holding valueSets value
// sets and schedules schedules never wrote, or "" when it wrote all of it.
func unwritten(edge *Edge, valueSets, schedules int) string {
	for _, entry := range edge.Context {
		if entry.Values >= valueSets {
			return "a value set"
		}
	}
	for _, i := range []*int{edge.Cutoffs, edge.NonDelivery, edge.Packaging} {
		if i != nil && *i >= schedules {
			return "a schedule"
		}
	}
	return ""
}

// record appends one facility's edges, after the value sets they introduced,
// and flushes: a facility is either in the journal whole or not at all.
func (j *journal) record(snapshotBuilder *builder, facility string, edges []Edge, fresh interned) error {
	for _, i := range fresh.values {
		if err := j.write(journalLine{Set: &i, Values: snapshotBuilder.snap.ValueSets[i]}); err != nil {
			return err
		}
	}
	for _, i := range fresh.schedules {
		if err := j.write(journalLine{Sched: &i, Schedule: snapshotBuilder.snap.Schedules[i]}); err != nil {
			return err
		}
	}
	if err := j.write(journalLine{Facility: facility, Edges: edges}); err != nil {
		return err
	}
	if err := j.w.Flush(); err != nil {
		return fmt.Errorf("write the crawl journal: %w", err)
	}
	return nil
}

func (j *journal) write(value any) error {
	line, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode the crawl journal: %w", err)
	}
	if _, err := j.w.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write the crawl journal: %w", err)
	}
	return nil
}

func (j *journal) close() error {
	if j == nil || j.f == nil {
		return nil
	}
	flushErr := j.w.Flush()
	closeErr := j.f.Close()
	j.f = nil
	return errors.Join(flushErr, closeErr)
}

// remove deletes the journal once the snapshot it was building is written.
func (j *journal) remove() error {
	if err := j.close(); err != nil {
		return err
	}
	if err := os.Remove(j.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the crawl journal: %w", err)
	}
	return nil
}
