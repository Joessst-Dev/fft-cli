---
"fft": patch
---

`fft network report` no longer says "the snapshot has no routed orders" when the config declares the order profiles. The "Order profiles" line under "What the check assumed" now names where the profiles came from, worded as `fft network check` words it on stderr: "as the config declares them", "from N routed orders", or "one per tag value a connection asks for (the snapshot has no routed orders)". `fft network report -o json` carries the same under `decided.profilesFrom` (`declared`, `orders` or `connections`) and `decided.routedOrders`.
