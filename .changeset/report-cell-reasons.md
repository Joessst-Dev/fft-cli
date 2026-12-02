---
"fft": minor
---

`fft network report`'s cell detail now says why each missing store is not reached, instead of only offering the `fft network reach --to` command to copy. Under "Why it is not reached", each store gets one line per source of the heatmap you are on, with the same reasons `fft network reach --to` gives for that store and kind of order: `HUB-01: no connection could lead here: none names it, and none is a wildcard of its type`, or `HUB-02: ✗ excluded: FACILITY NOT lists it`.

- A view of more than 20 sources (Suppliers, Any source, a large role) bundles them by what their connections do instead, largest bundle first, up to five lines: `4,210 suppliers (SUP-0001, SUP-0002, SUP-0003, …): no connection could lead here`. The page counts the sources in any bundles it leaves out.
- The `reach` command is still there, under "Each connection, with its id", for the connection ids. A store `--max-facilities` left unexplained keeps only the command, and the page says so.
- In `-o json`, each `neighbourhoods[label]` gains `missed`, keyed by the heatmap's `source`, and `bySource`, each listed source's reasons as indexes into the neighbourhood's bundles.
