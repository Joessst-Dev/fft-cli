---
"fft": minor
---

`fft network report` folds the heatmap's columns the way `fft network coverage` folds its lines: kinds of order whose cells are the same in every peer group share one column, labelled "every profile" or "restock DE, restock AT +3 more", with a count of the kinds of order it holds and their names on hover. Thirty kinds of order that differ in two are three columns, so the one that differs is on screen without scrolling sideways. "Show every profile" gives each kind of order its own column again, exactly as before, and the chosen cell stays chosen. A folded cell's detail names every kind of order in it; its `fft network reach` command asks for the first, which reaches the same stores as the rest. Columns fold only when they miss the very same stores, not merely the same first 200 names a cell lists. `-o json` carries the folds as `coverage[].folds`.
