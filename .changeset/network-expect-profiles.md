---
"fft": minor
---

An expectation in `fft-network.yaml` can name the kinds of order it is about with `profiles:`. Each entry maps a tag id to one value or a list, such as `profiles: [{orderType: [restock, transfer]}]`, and an order profile matches when it carries one of the values for every listed tag; entries combine with OR. Only matching profiles, declared or inferred, are checked for that expectation, so a replenishment expectation no longer fails on online orders that reach the store through a slower catch-all connection, and you no longer have to loosen `maxTransitDays` to make it pass. Without `profiles`, nothing changes. `fft network config validate` rejects an empty entry, which would match every profile, and with a snapshot reports an entry that matches none of its profiles, noting that the expectation never runs when every entry is dead.
