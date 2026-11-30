---
"fft": minor
---

`fft network coverage` counts how many stores each source reaches, per group of stores and order profile, in one table: `fft network coverage --from role:hub --by address.country`. Each row says how many stores of the group the source reaches (`118/120`), the smallest and largest transit days among them (`1-2d`) and, with `--missing`, which stores it does not reach. Writing and reading an `expect` entry no longer takes a throwaway expectation per source, country and transit limit.

`--from` names the sources as `reachableFrom` does (`role:hub`, `HUB-01,HUB-02`, `address.country=DE`), `--for` the stores counted, `--by` the field they are grouped by, `--profiles orderType=restock` narrows the order profiles, and `--max-transit-days` counts only connections that arrive in time. The numbers are the matching `reachableFrom` expectation's, from the same code, and work with and without an `fft-network.yaml` (declared profiles, custom roles, `peers.by`). Profiles with identical rows are folded into "every profile" in the table; `-o json` has one record per source, group and profile. It sends no request and exits 0 whatever it finds.
