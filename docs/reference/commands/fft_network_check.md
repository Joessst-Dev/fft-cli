---
title: fft network check
editLink: false
---

# fft network check

Find the routing gaps in a network snapshot

Find the routing gaps in a network snapshot.

It reads the snapshot 'fft network snapshot' wrote and sends no request, so it
runs in CI, offline, and as often as you like against the same data.

  fft network check
  fft network check --rule no-source --rule peer-coverage
  fft network check -o json | jq -r '.[] | select(.rule == "peer-coverage") | .subject'

On a network with known gaps, keep one run and report only what changed since:

  fft network check -o json > check.json
  fft network check --baseline check.json

The rules:

  no-source           a store no online source reaches, for some kind of order
  peer-coverage       a store no hub (or supplier) reaches, although one reaches at
                      least 90% of the stores in its country (groups of 10 or more)
  facility-ungrouped  a store in no facility group, although at least 90% of the
                      stores in its country are in one (groups of 10 or more)
  dangling-ref        a target, exclusion or context value that names a facility,
                      group or tag value the network does not have
  offline-ref         an offline facility that connections still lead to
  duplicate-edge      connections of one source that are the same connection

With fft-network.yaml, also:

  expect          a facility fewer sources reach than the file declares
  config-drift    the network has moved away from what the file pins

And on the routing strategy in use:

  strategy-in-use       no strategy in use, or more than one
  strategy-category     a node's categoryRef names no node config category
  strategy-inactive     an inactive condition or node with nodes below it
  strategy-expired      a node or condition whose time frames have all ended
  strategy-fallback     a fallback facility that is missing or offline
  strategy-no-rating    a path whose merged config has no active rating
  toolkit-hardcoded-id  a facility id in a toolkit rule that names nothing

And on what each connection says beyond where it leads:

  connection-never-delivers  recurring non-delivery weekdays that cover all seven
                             days for some country
  connection-no-cutoff       no cut-off time on any day, though at least 80% of the
                             other connections of its kind of source to the same
                             type of target have one (5 or more peers)
  connection-cost-outlier    a fallback cost of zero, or more than 5x above or below
                             the median of its peers' (same kind of source, same
                             target, same currency; 5 or more peers)

A snapshot taken before fft read these fields cannot be judged by them: the three
rules are skipped, stderr names them, and 'fft network snapshot' takes a new one.

A kind of order is the tags it carries, as far as any connection reads them,
taken from the orders the snapshot's decision logs routed. Hubs are the facilities
whose connections reach far more facilities than anybody else's, unless all of
that reach comes through one connection much slower than the hubs': such a
fallback catch-all is set aside, and stderr says which and why. What the check
decided about both is printed on stderr, with how many of each country's stores a
hub and a supplier reach: a gap most of a country shares is no outlier, and only
that line shows it.

stdout carries the findings and nothing else; -o json adds each one's evidence
and next step. Exit 0 means no problems; exit 11 means the check ran and found
some. Fixing a gap is a change to the network, and that is its owner's decision.

With --baseline, stdout carries the new findings and the resolved ones, and
stderr counts the unchanged. A finding is the same as the baseline's by its rule,
its subject and its order profile, and by the connection, expectation or
strategy node where the rule has several per subject (a strategy by its ids, so
a rename is not news; a duplicate group by each connection id); its text and
counts may change. Exit 11 means a new finding, whatever else is open; --fail-on any
brings back exit 11 for any finding. -o json prints one document, with each
finding marked new or unchanged and the resolved ones listed apart, which is
also readable as the next baseline. A baseline written by an fft that kept less
cannot be matched, and is refused with exit 3.

## Usage

```
fft network check [flags]
```

## Flags

```
      --baseline string        Compare with the output of an earlier check, and report only what changed
      --baseline-show string   With --baseline, also list the findings that did not change: unchanged
      --config string          The config file; when it is the default and does not exist, the check infers everything (default "fft-network.yaml")
      --fail-on string         With --baseline, exit 11 for: new (a new finding) or any (any finding) (default "new")
      --rule stringArray       Run only this rule (repeatable): no-source, peer-coverage, facility-ungrouped, expect, dangling-ref, offline-ref, duplicate-edge, strategy-in-use, strategy-category, strategy-inactive, strategy-expired, strategy-fallback, strategy-no-rating, toolkit-hardcoded-id, connection-never-delivers, connection-no-cutoff, connection-cost-outlier, config-drift
      --snapshot string        Read this snapshot instead of the project's file in the cache directory
```

## See also

- [fft network](./fft_network.md) — parent command

> This command also accepts the [global flags](./fft.md#flags).
