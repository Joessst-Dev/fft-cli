---
"fft": minor
---

`fft network check --baseline check.json` reports only what changed since an earlier check. Keep a run with `fft network check -o json > check.json`, and a later check lists the findings that are new and the ones that were resolved; the unchanged are counted on stderr, and `--baseline-show unchanged` lists them too.

A finding is matched by its rule, its subject and its order profile (plus the connection, expectation or strategy node where a rule has several for one subject), not by its position or text, so a gap whose detail or counts changed is still the same gap. A routing strategy is matched by its ids, so renaming it or one of its nodes is not news, and a group of duplicate connections is matched by each connection id, so deleting one copy of three leaves the gap unchanged. A finding that now holds for one more order profile counts as new.

The exit code is 11 only when there is a new finding, and 0 when everything is unchanged or resolved; `--fail-on any` keeps today's exit 11 for any finding. With `-o json` the output is one document: every current finding marked `"baseline": "new"` or `"unchanged"`, the `resolved` findings listed apart, and the counts. That document can be the next run's baseline. Without `--baseline`, `-o json` is still the plain array of findings.

A finding is never called resolved when its rule did not run in full (left out with `--rule`, skipped on an old snapshot, run on a `--scope managed` snapshot, or a routing strategy whose tree could not be read), or when the config now suppresses it; stderr counts those. A baseline that cannot be matched reliably (not a check's output, written by a newer fft, naming a rule this fft does not know, or lacking the evidence to match a finding) is refused with exit 3 and a hint to run the check again.
