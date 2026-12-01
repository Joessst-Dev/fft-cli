---
title: fft network diff
editLink: false
---

# fft network diff

Compare two snapshots: two tenants, or one tenant over time

Compare two network snapshots: two tenants, or one tenant over time.

"What is different between test and production?" and "what changed since last
week?" are the same question. This reads two snapshot files, matches them by the
names people gave things, and says what differs. It sends no request.

  fft network diff --base prod.snapshot.json.gz --other test.snapshot.json.gz
  fft network diff --base last-week.snapshot.json.gz      # --other: the project's current snapshot
  fft network diff --base a.json.gz --other b.json.gz --fields status,customAttributes.kind
  fft network diff --base a.json.gz --other b.json.gz --from HUB-01,HUB-02 -o json

Nothing is matched by platform id, which differs between tenants. A facility is
the same facility when its tenantFacilityId is (a facility without one is matched
by its platform id), a group when its tenant group id is, and a category when its
tenantCategoryId is. Three sections follow:

  facility    a facility only one side has, or one whose fields differ; --fields
              names them (status, type, name, address.country, address.postalCode
              or customAttributes.&lt;key>; default status,type,address.country)
  connection  per source: how many connections each side has, and which differ. A
              connection has no key of its own, so it is the same connection when
              its source, its target and the kinds of entry in its context are the
              same. Among several of one shape, the ones that share the most values
              are paired. A FACILITY list that is shorter on one side names the
              facilities it misses, by tenant id, not two lists of ids.
  reach       per source, group of stores and kind of order: how many stores each
              side reaches and within how many days, and which stores only one side
              reaches. --from names the sources as 'fft network coverage' does; the
              default is the role hub, taken from either side.

Without declared profiles each side's kinds of order are inferred from its own
connections and orders, and the two are compared on the union of them, as tag-only
profiles that mean the same on any tenant. With declared profiles in --config, the
i-th profile of one side is compared with the i-th of the other, each side's
categories resolved against its own snapshot. --config (default fft-network.yaml)
is read once per side.

The table has one row per difference, with the columns SECTION SUBJECT FIELD BASE
OTHER, so 'grep ^reach' picks out one section. Reach rows whose profiles differ the
same way are folded into "every profile"; -o json has the whole document, with both
sides' values and one record per profile. A connection or reach row one side has
and the other lacks shows "-" there.

Exit 0 means the comparison ran, whatever it found: a test tenant is expected to
differ from production, and a difference is not a problem. A source whose
connections one snapshot's scope did not read is not compared, and stderr says so.

## Usage

```
fft network diff --base <snapshot> [--other <snapshot>] [flags]
```

## Flags

```
      --base string      The snapshot to compare from
      --config string    The config file whose roles, declared profiles and peers.by to use, when it exists (default "fft-network.yaml")
      --fields strings   The facility fields to compare: status, type, name, address.country, address.postalCode, customAttributes.<key> (default [status,type,address.country])
      --from strings     The sources whose reach is compared: role:<name>, or type:<TYPE>, <field>=<value> and facility ids (default: role:hub)
      --other string     The snapshot to compare with (default: the project's current snapshot)
```

## See also

- [fft network](./fft_network.md) — parent command

> This command also accepts the [global flags](./fft.md#flags).
