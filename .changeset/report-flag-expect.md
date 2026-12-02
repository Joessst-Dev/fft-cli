---
"fft": patch
---

`fft network report`'s heatmap flag (⚑ n) now counts the missing stores an `expect` finding reports, not only `peer-coverage` ones. Before, an expectation such as `reachableFrom: {facilities: [HUB-01, DC-CH], atLeast: 2}` could report five Swiss stores HUB-01 misses while the Hubs cell for CH showed 88 % with no flag, as if the check had nothing to say about them.

- A missing store is flagged when a finding names it, for that kind of order, about a source of the heatmap you are on. `no-source` is about every source. `peer-coverage` is about the kind of source it names. An `expect` finding that a store is reached too rarely is about the sources its `reachableFrom` names. So the expectation above flags the Hubs view and HUB-01's own view, but not HUB-02's. A store two rules name counts once.
- The per-hub, per-role and per-expectation views now carry flags too, by the same rule.
- The legend and the note above the heatmap say which findings the flag counts. A cell's tooltip splits the count by rule, for example `expect: 5`, and so does the cell's detail.
- In `-o json`, each cell with a flag has `flaggedBy`, the count by rule, next to `flagged`.
