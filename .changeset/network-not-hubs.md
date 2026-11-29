---
"fft": minor
---

`fft network check` can be told that a facility is not a hub. When `roles.hub.facilities` pins the hubs, `config-drift` kept reporting a facility that reaches many others through one wide connection with a long transit time ("its connections reach N facilities, as a hub's do, but roles.hub does not pin it"), and pinning it would have counted it as a second hub towards every `atLeast`. List it under `roles.hub.notHubs` instead: it is never reported as an unpinned hub and never counted as a hub, whether the hubs are pinned or chosen with `outDegree: relative`. A facility cannot be in both lists, and `config validate` reports a `notHubs` entry the snapshot does not have, or one pinned under another spelling of its id.

`roles.hub.minJump` now works beside pinned hubs, and `config-drift` uses it: before, drift ignored it and always judged by a ratio of 5. `fft network infer` still pins the hubs it finds and now adds a comment pointing at `notHubs`.
