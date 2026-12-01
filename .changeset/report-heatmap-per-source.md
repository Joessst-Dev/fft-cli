---
"fft": minor
---

`fft network report`'s heatmap can show one source at a time, not only "some hub". The "Hubs" view counts a store as covered when any hub reaches it, so a store HUB-02 misses stayed hidden as long as HUB-01 reached it. Beside the Hubs, Suppliers and Any source buttons, the page now has a list for each hub on its own (when there are several), one for each custom role in `fft-network.yaml`, and one for each set of sources an expectation's `reachableFrom` names by facilities, type or where. Expectations that name the same facilities share one view, called by all their names. An expectation that names a role uses that role's view.

- These views count what `fft network coverage --from <source>` counts, over the report's peer groups and kinds of order. A store counts as reached when some member of the role or set reaches it. Reach that depends on an item's category or the recipient's address does not count. A store that is itself in the set counts as missed unless another member reaches it. The expectation's `maxTransitDays` and `maxCost` are not applied.
- A cell in one of these views names at most 20 missing stores. `fft network coverage --from <source> --missing` lists them all. These views show no check flags yet.
- The page carries at most 50 such views, picking expectations first, then roles, then hubs. The page and stderr name the sources it leaves out, and the sources whose connections a `--scope managed` snapshot did not read.
- In `-o json`, each `coverage[]` matrix now has a `source` (`kind:hub`, `hub:HUB-02`, `role:<name>`, `expect:<name>`), a `label` and a `group`, and the view has `sourcesOmitted` and `sourcesUnread`. Only the kinds' matrices carry `kind`, so `jq '.coverage[] | select(.kind == "hub")'` still returns the one matrix for all hubs.
