---
"fft": minor
---

`fft network report`'s heatmap gains a transit filter: "Reached within [any | 1 | 2 | 3 | 5] days". At a limit, every cell counts what `fft network coverage --from <source> --max-transit-days N` counts for its group and kind of order, so a hub that reaches a country in 4 days no longer shows the same 100 % as one that reaches it in 1. The filter follows you when you switch the source, and folded columns fold again at each limit.

- The limits are 1, 2, 3 and 5 days plus every `maxTransitDays` your expectations use, up to 8. A network whose connections carry no transit time gets no filter.
- At any transit time each cell shows its transit range, as `coverage` prints it (`1–2 d`).
- At a limit, the cell detail lists the stores reached only beyond it, slowest first with each one's fastest transit, apart from the stores not reached at all. Stores that only a connection without a transit time reaches are counted, since no limit counts them.
- In `-o json`, the view gains `transitLimits`, each matrix `within` (its counts at each limit), and each cell `transit`, `untimed` and `beyond`.
