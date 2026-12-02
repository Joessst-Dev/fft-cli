---
"fft": minor
---

`fft network report`'s heatmap gains a transit filter: "Reached within [any | 1 | 2 | 3 | 5] days". At a limit, every cell counts what `fft network coverage --from <source> --max-transit-days N` counts for its group and kind of order, so a hub that reaches a country in 4 days no longer shows the same 100 % as one that reaches it in 1. The filter follows you when you switch the source, and folded columns fold again at each limit.

- The limits are 1, 2, 3 and 5 days plus every `maxTransitDays` your expectations use, up to 8. A network whose connections carry no transit time gets no filter.
- At any transit time each cell shows its transit range, as `coverage` prints it (`1–2 d`).
- At a limit, the cell detail lists the stores reached only beyond it, slowest first with each one's fastest transit, apart from the stores not reached at all. Stores that only a connection without a transit time reaches are counted, since no limit counts them.
- The check's flags (⚑, with their count by rule) stay with the stores not reached at all, at every limit: a store reached only beyond the limit carries no flag, even where an expectation with a `maxTransitDays` reports it as too slow (the Expectations section and `fft network check` list it).
- Kinds of order that reach the same stores in different times no longer fold into one column, as `fft network coverage` already kept them apart. This shows in `coverage[].folds` of `-o json` too.
- In `-o json`, the view gains `transitLimits`, `transitLimitsLeftOut` (the expectations' limits the cap of 8 left out), each matrix `within` (its counts and folds at each limit), and each cell `transit`, `untimed` and `beyond`.
