package tui

import (
	"strings"

	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// lineLog turns a streaming run's chunks into the tail of the lines it printed.
// The emulator's pane and the Network screen's crawl both show one.
//
// A chunk is not split on any boundary, so the end of each one is held until its
// newline arrives. The two streams are held apart because they are written by
// different goroutines: joining an unfinished fragment from one with the next
// chunk from the other would show a line that was never actually written.
type lineLog struct {
	// keep is how many lines the log holds. It is a tail, not a transcript: the
	// whole of the output is in the run's result.
	keep int

	// partialLimit bounds a fragment that never gets its newline. Past it, the
	// fragment is shown as it is rather than allowed to grow without bound.
	partialLimit int

	lines                  []string
	partialOut, partialErr string
}

func newLineLog(keep, partialLimit int) lineLog {
	return lineLog{keep: keep, partialLimit: partialLimit}
}

// write takes a chunk, and returns the lines it completed, sanitized, so that a
// caller can look for one it is waiting for.
func (l *lineLog) write(chunk *Chunk) []string {
	var done []string
	if chunk.Dropped {
		done = append(done, l.add("… some output was dropped while the screen was busy …"))
	}
	held := &l.partialOut
	if chunk.Stderr {
		held = &l.partialErr
	}
	pieces := strings.Split(*held+string(chunk.Bytes), "\n")
	// The last piece has no newline after it yet, and is held until it does.
	*held = pieces[len(pieces)-1]
	for _, line := range pieces[:len(pieces)-1] {
		done = append(done, l.add(line))
	}
	if len(*held) > l.partialLimit {
		done = append(done, l.add(*held))
		*held = ""
	}
	return done
}

// flush shows whatever each stream's fragment still holds. It is for a run that
// has ended, since write otherwise never learns that no more bytes are coming.
func (l *lineLog) flush() {
	for _, partial := range []*string{&l.partialOut, &l.partialErr} {
		if *partial != "" {
			l.add(*partial)
			*partial = ""
		}
	}
}

// reset empties the log for a new run.
func (l *lineLog) reset() {
	l.lines, l.partialOut, l.partialErr = nil, "", ""
}

func (l *lineLog) add(line string) string {
	line = output.SanitizeCell(strings.TrimRight(line, "\r"))
	l.lines = append(l.lines, line)
	if len(l.lines) > l.keep {
		l.lines = l.lines[len(l.lines)-l.keep:]
	}
	return line
}

// tail is the last room lines, newest last.
func (l *lineLog) tail(room int) []string {
	if len(l.lines) > room {
		return l.lines[len(l.lines)-room:]
	}
	return l.lines
}
