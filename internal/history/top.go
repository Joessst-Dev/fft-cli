package history

import (
	"cmp"
	"slices"
	"time"
)

// Usage is how often one operation was used in one project.
type Usage struct {
	Project     string `json:"project"`
	OperationID string `json:"operationId"`

	// Command is the command path the operation was last reached through.
	Command string `json:"command"`

	Count    int       `json:"count"`
	LastUsed time.Time `json:"lastUsed"`
}

// Top returns the limit most used operations in entries, most used first and the
// more recently used first among equals. project narrows it to one project, and
// "" counts every project, each separately. limit <= 0 returns them all.
func Top(entries []Entry, project string, limit int) []Usage {
	type key struct{ project, operation string }

	byKey := make(map[key]*Usage)
	for _, entry := range entries {
		if project != "" && entry.Project != project {
			continue
		}
		usageKey := key{entry.Project, entry.OperationID}
		usage, ok := byKey[usageKey]
		if !ok {
			usage = &Usage{Project: entry.Project, OperationID: entry.OperationID}
			byKey[usageKey] = usage
		}
		usage.Count++
		if !entry.TS.Before(usage.LastUsed) {
			usage.LastUsed = entry.TS
			usage.Command = entry.Command
		}
	}

	out := make([]Usage, 0, len(byKey))
	for _, usage := range byKey {
		out = append(out, *usage)
	}
	slices.SortFunc(out, func(left, right Usage) int {
		return cmp.Or(
			cmp.Compare(right.Count, left.Count),
			right.LastUsed.Compare(left.LastUsed),
			cmp.Compare(left.Project, right.Project),
			cmp.Compare(left.OperationID, right.OperationID),
		)
	})

	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}
