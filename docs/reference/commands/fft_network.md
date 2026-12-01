---
title: fft network
editLink: false
---

# fft network

Snapshot a fulfillment network and find its routing gaps

Find the gaps in a fulfillment network before an order does.

Orders reach the wrong facility mostly because the connection rules have gaps: a
store no hub reaches, a NOT filter that shuts out a kind of order, a connection to
a facility that has gone offline. Nothing in the API reports those. This group
reads the whole network once into a local snapshot, and works on that:

  fft network snapshot      read every facility and connection into a local file
  fft network check         find the routing gaps in it, offline (exit 11 if any)
  fft network reach         which connections lead to one facility, and why not
  fft network coverage      how many stores each source reaches, per group and order profile
  fft network diff          compare two snapshots: two tenants, or one over time
  fft network report        draw the coverage as a page you open in a browser
  fft network infer         write a starter fft-network.yaml from what check infers
  fft network config        validate that file, or print its JSON Schema
  fft network status        where the snapshot, journal, report and config are

Everything here only reads from the tenant. Fixing a gap is a change to the
network, and that is its owner's decision, not a linter's.

## Usage

```
fft network
```

## Subcommands

- [fft network check](./fft_network_check.md) — Find the routing gaps in a network snapshot
- [fft network config](./fft_network_config.md) — Check and describe the fft-network.yaml format
- [fft network coverage](./fft_network_coverage.md) — Count how many stores each source reaches, per group and order profile
- [fft network diff](./fft_network_diff.md) — Compare two snapshots: two tenants, or one tenant over time
- [fft network infer](./fft_network_infer.md) — Write a starter fft-network.yaml from a network snapshot
- [fft network reach](./fft_network_reach.md) — Show which connections lead to a facility, and why the others do not
- [fft network report](./fft_network_report.md) — Draw a network snapshot as a self-contained HTML page
- [fft network snapshot](./fft_network_snapshot.md) — Read every facility and connection into a local snapshot
- [fft network status](./fft_network_status.md) — Say where the snapshot, the crawl's journal, the report and the config are

## See also

- [fft](./fft.md) — parent command

> This command also accepts the [global flags](./fft.md#flags).
