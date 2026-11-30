---
"fft": minor
---

`fft network infer` and `fft network check` no longer take a fallback catch-all for a hub. A facility can reach as many facilities as a hub does, yet reach all of them through one connection. If that connection's transit time is more than twice the median of the hubs that reach through several connections (a second connection that adds no facility to its reach does not count), the facility is now set aside, and the hubs are chosen again without it. Before, such a facility was ranked as a hub, and on networks with several fallbacks most of the hubs `infer` proposed were not hubs.

- `infer` lists the facilities it set aside under `roles.hub.notHubs`, each below a comment that gives the reason, such as `# one connection to group North, 9-12 days, over 2× the hubs' median of 2 days`. Delete an entry that is a hub after all, and pin it.
- `check` adds a `Set aside as hubs:` line on stderr after the `Hubs:` line, with how many it set aside and the first three by name and reason; `infer` writes them all.
- `config-drift` no longer reports a set-aside facility as a hub that `roles.hub` does not pin. If you pin one, it reports it with the reason.

Hubs you pin in `roles.hub.facilities` are still hubs. A connection without a transit time is never judged slow. Networks whose transit times are unknown, or where every hub has only one connection, get the same hubs as before.
