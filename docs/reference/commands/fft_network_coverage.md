---
title: fft network coverage
editLink: false
---

# fft network coverage

Count how many stores each source reaches, per group and order profile

Count how many stores each source reaches, per group of stores and kind of order.

Writing an expect entry needs numbers: how many of the stores in Germany does
HUB-01 reach, for which orders, and within how many days? This is that table,
one row per source, group and order profile, without writing an expectation per
row. It reads the snapshot and sends no request.

  fft network coverage --from HUB-01,HUB-02
  fft network coverage --from role:hub --by address.country
  fft network coverage --from HUB-01 --for role:store --profiles orderType=restock
  fft network coverage --from role:hub --max-transit-days 2 --missing -o json

--from names the sources as reachableFrom does: role:&lt;name>, or any of type:&lt;TYPE>,
&lt;field>=&lt;value> (address.country=DE) and facility ids, which all must match. A
role and a selector exclude each other. --for names the stores counted: a role
(default role:store) and &lt;field>=&lt;value> to narrow it. --by is the field they are
grouped by, the config's peers.by unless given. --profiles takes id=value pairs
(orderType=restock,channel=web: both tags must match), repeated for "or"; without
it every profile of 'fft network check' is shown.

REACHED is the stores a source reaches, over the stores in the group. TRANSIT is
the smallest and the largest maxTransitDays at which the source still reaches a
reached store: 1-2d means some store is reached by a connection that arrives in a
day, and the slowest store needs a ceiling of two. Stores reached only through
connections that declare no transit time are counted as untimed, and
--max-transit-days leaves them out, as reachableFrom's maxTransitDays does.
--missing adds the stores a source does not reach.

The numbers are the expectation's: a row is what

  for: {role: store, where: {address.country: DE}}
  profiles: [{orderType: restock}]
  reachableFrom: {facilities: [HUB-01], atLeast: 1, maxTransitDays: 2}

would report, as Size-Reached findings whose subjects are the missing stores. A
store a source reaches with a connection that depends on an item's category or
the recipient's address does not count, there or here. One difference: a source
that is itself one of the stores in the group is left out of the count, where the
expectation would report it as unreached, so it has one more finding than the row
has missing stores. A source whose connections the snapshot's scope did not read
has no rows, and an offline one has none either.

Rows whose profiles have the same numbers are folded into one in the table, as
"every profile"; -o json has one record per source, group and profile. stdout
carries the rows, the assumptions go to stderr. Exit 0 means it ran, whatever the
numbers: this measures, and 'fft network check' judges.

## Usage

```
fft network coverage --from <sources> [flags]
```

## Flags

```
      --by string                The facility field the stores are grouped by (default: the config's peers.by, or address.country)
      --config string            The config file whose roles, declared profiles and peers.by to use, when it exists (default "fft-network.yaml")
      --for strings              The stores counted: role:<name> and <field>=<value> (default [role:store])
      --from strings             The sources: role:<name>, or type:<TYPE>, <field>=<value> and facility ids, comma-separated or repeated
      --max-transit-days float   Count only connections that arrive within this many days
      --missing[=true|false]     Name the stores each source does not reach
      --profiles stringArray     Only the order profiles carrying these tags, as id=value[,id=value] (repeat for any of them)
      --snapshot string          Read this snapshot instead of the project's file in the cache directory
```

## See also

- [fft network](./fft_network.md) — parent command

> This command also accepts the [global flags](./fft.md#flags).
