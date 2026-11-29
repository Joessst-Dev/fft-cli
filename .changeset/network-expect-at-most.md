---
"fft": minor
---

`fft-network.yaml` can now say that a facility must not be reached. An `expect` entry's `reachableFrom` takes `atMost` — alone, as `atMost: 0` for an exclusion, or beside `atLeast` — and `fft network check` reports every facility that more sources reach than that. The finding names the sources that reach it and lists the connections that carry them, so `fft network reach --to` explains each one. This catches the invariants `atLeast` cannot: a default lane that excludes a warehouse group with `NOT`, where dropping the `NOT` used to leave every expectation met. A connection that depends on an item's category or the recipient is not counted, as for `atLeast`. `fft network config validate` rejects a negative `atMost` and one below `atLeast`, and the JSON Schema knows the new key.
