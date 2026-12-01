---
"fft": minor
---

`fft network report` lists the suppressions your `fft-network.yaml` keeps in force. Until now the header said only "M suppressed"; it now links to a Suppressed section with one row per suppression: its rule, what it matches (the facility, the `where` selector or the connections), its reason, its `until` date and how many findings it suppressed in this snapshot. A finding two suppressions match counts for the first one in the file, so the counts add up to the header's number, and a suppression shadowed by one above it shows 0.

A suppression whose `until` falls within 30 days of the day you open the page is marked ("ends in 12 days"), since its findings come back all at once when it ends. Expired suppressions, which suppress nothing, are listed apart in a collapsed list, so they can be renewed or removed.

With `-o json`, the same data is in `suppressions[]` (`rule`, `matches`, `reason`, `until`, `count`) and `expiredSuppressions[]`.
