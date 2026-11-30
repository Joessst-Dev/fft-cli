---
"fft": minor
---

`fft network check`: a suppression in `fft-network.yaml` can now name the connections it accepts, for the `connection-never-delivers`, `connection-no-cutoff` and `connection-cost-outlier` rules. Before, it could only name their source facility. `connection` takes `from` and `to` (a role, or `facilities`, `where` and `type`) and `categories`, and every key given must match:

```yaml
suppress:
  - rule: connection-cost-outlier
    connection:
      to: {facilities: [XD-01]}
    reason: crossdock legs are priced at zero by design
    until: 2027-03-31
```

One entry now covers a deliberate decision about a kind of connection, and a finding on the same source's other connections is still reported. `to` matches a connection only when every facility it can lead to is one that `to` names. A closed facility counts only when `to` names it, so a suppression written from a finding about a connection into a closed facility matches it. `categories` ignores a `NOT` entry. `fft network config validate` refuses `connection` on any other rule, beside `facility` or `where`, or empty. With `--snapshot`, it also names a facility, role or category that matches nothing.

Each `connection-*` finding now carries `evidence.target`, and its detail names the target. `evidence.target` holds the tenant id of the facility the connection leads to, or `*` when it can lead to several facilities or to customers. To see whether a thousand findings are one decision, run `jq 'group_by(.evidence.target)'`.
