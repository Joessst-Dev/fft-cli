---
"fft": minor
---

`fft network report` now says in its header exactly which snapshot it draws: "Snapshot taken 2026-01-15 08:14 UTC (6 h ago) by fft 0.15.0, scope all · drawn by fft 0.16.0". Before, it gave the date only, and the version of fft drawing the page rather than the one that took the snapshot.

- The time is in UTC, with the zone named, whatever the reader's locale. The age is worked out when the page is opened, so the file itself holds no clock time and two reports of one snapshot still diff clean.
- A snapshot that did not record its time or fft version says "unknown" instead of guessing.
- A snapshot taken with `--scope managed` gets a banner at the top of the page marking it incomplete: whose connections were not read (for example "2 suppliers"), which coverage columns are missing, that some rules were skipped or ran on part of the network, and that those facilities' connections are missing from each neighbourhood. Before, this was only on stderr and in one line further down the page.
- `-o json` carries the new `snapshotFftVersion`, `unread` and `leftOut` fields. Existing fields are unchanged.
