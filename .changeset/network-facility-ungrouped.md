---
"fft": minor
---

`fft network check` has a new rule, `facility-ungrouped`: an online store in no facility group while at least `peers.share` (90%) of the stores in its country are in one. It names the groups its peers are in. It reports alongside `peer-coverage`, and can be suppressed by `facility` or `where`. A country where no store is in a group gives no finding.
