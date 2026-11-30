---
"fft": minor
---

A declared order profile in `fft-network.yaml` can now carry a `name`, such as `name: Hazmat restock DE`. `fft network report` shows it in the heatmap's columns, the kind-of-order picker and the detail headings, and `fft network check` shows it in the `PROFILES` column and the coverage notes, in place of the long `orderType=restock category=HAZMAT recipient.country=DE` string. The name is a label only: `-o json` findings, suppressions and `expect[].profiles` still match on the profile string, and `fft network config validate` rejects an empty or repeated name.
