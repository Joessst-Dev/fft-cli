---
title: fft network reach
editLink: false
---

# fft network reach

Show which connections lead to a facility, and why the others do not

Show which connections lead to one facility for one kind of order, and why the
others do not.

It answers the question behind a no-source or peer-coverage finding: which
connection should reach this store, and which context entry or exclusion stops
it? It reads the snapshot and sends no request.

  fft network reach --to BER-01
  fft network reach --to BER-01 --tag orderType=express
  fft network reach --to BER-01 --tag orderType=bulky --result excluded -o json
  fft network reach --to BER-01 --category HAZMAT --recipient-country DE

--tag gives the order's tags, as id=value, once per tag; without it the order
carries none. --category gives the category ids of the order's items, once per
category, and --recipient-country the country the order goes to, as a two-letter
upper-case code. Every connection from an online source whose target could be
the facility is listed: one that names it, and every wildcard of its type.
RESULT is applies, conditional or excluded. A connection is conditional when it
depends on something the order was not said to have: an item's category (a
CATEGORY entry, unless --category is given), the recipient's country (a
TARGET_COUNTRY entry, unless --recipient-country is given), or the recipient's
postal code (TARGET_POSTALCODE, which fft never evaluates). REASON names the
first thing that rules the facility out, in the order the router meets it: the
target, its exclusions, then each context entry.

Sources are hubs, stores and suppliers as 'fft network check' decides them,
following fft-network.yaml when there is one. stdout carries the connections;
the counts go to stderr.

## Usage

```
fft network reach --to <facility> [flags]
```

## Flags

```
      --category stringArray       A category id the order's items are in (repeatable)
      --config string              The config file whose roles to use, when it exists (default "fft-network.yaml")
      --recipient-country string   The country the order goes to, as a two-letter upper-case code such as DE
      --result string              Only connections with this result: applies, conditional, excluded
      --snapshot string            Read this snapshot instead of the project's file in the cache directory
      --tag stringArray            A tag the order carries, as id=value (repeatable)
      --to string                  The facility, by tenant id or platform id
```

## See also

- [fft network](./fft_network.md) — parent command

> This command also accepts the [global flags](./fft.md#flags).
