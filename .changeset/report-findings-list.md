---
"fft": minor
---

`fft network report` now lists the findings themselves, not only how many each rule has. Each rule under "Findings by rule" opens into its findings, every one `fft network check` reports for the same snapshot and config: the facility's id and name (linked to its connections where the page explains it), the detail line, the evidence that matters for the rule (for `offline-ref` the closing date, state and connections; for `facility-ungrouped` the groups its peers are in), the kinds of order it holds for, and the next step. A rule filter and a search over facility ids and names narrow the list, and a long rule shows its first 50 findings until asked for the rest. Under `-o json` the same list is the new `findingList` field, each entry shaped like a finding of `fft network check -o json`.
