---
"fft": minor
---

In `fft-network.yaml`, an expectation's `reachableFrom` can now name the facilities a store must be reachable from, instead of a role. Give it `facilities`, `where` or `type`, the same fields a role selector has, and `atLeast` counts within that set: `reachableFrom: {facilities: [HUB-01, HUB-02], atLeast: 2}` means both hubs, so a store that only `HUB-02` reaches is no longer covered by a hub that happens to serve it. The finding names the members of the set that do not reach the store, and the order profiles they miss it for, in its detail and in `evidence.missing`. A role and a selector exclude each other, and `fft network config validate` rejects both together, neither, and (with a snapshot) a facility id that matches nothing. `fft network config schema`, the comments `fft network infer` writes and the agent skill describe the new form.

When a named facility is offline and the set falls short of `atLeast`, the finding says the set is too small and `evidence.offline` names the offline members, instead of a detail with no subject. A store the selector also picks is no longer counted as a source of itself, and `fft network config validate` now rejects an empty `where` and an `atLeast` larger than a bare `facilities` list.
