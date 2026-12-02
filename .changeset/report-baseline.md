---
"fft": minor
---

`fft network report --baseline check.json` sets the page against an earlier `fft network check -o json`, exactly as `fft network check --baseline` does: the same matching rules, the same counts, and the same refusal (exit 3) for a baseline it cannot match. The findings tile reads "3 new, 2 resolved since check.json", each new finding carries a "new" badge, each rule folds away the findings it no longer makes under "Resolved since the baseline", an "Only new" filter hides everything else, and each expectation counts its new and resolved findings. Under `-o json` each `findingList` entry gains `baseline` (`new` or `unchanged`), each expectation a `baseline` count, and the view a `baseline` object with the counts and the resolved findings. Without `--baseline` the report is unchanged.
