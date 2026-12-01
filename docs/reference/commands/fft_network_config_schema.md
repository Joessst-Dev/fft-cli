---
title: fft network config schema
editLink: false
---

# fft network config schema

Print the JSON Schema of fft-network.yaml

Print the JSON Schema of fft-network.yaml.

Point an editor's YAML support at it for completion and inline errors, or hand it
to an agent before it proposes a change to the file.

  fft network config schema > fft-network.schema.json

An expectation's reachableFrom names its sources one way: a role (role: hub), or
the facilities a selector picks (facilities, where, type). With a selector,
atLeast counts within that set and a finding names the members that do not reach
the store; the schema lets a role and a selector exclude each other.

An expectation may instead, or as well, say what each facility holds in its own
fields with has: a field path (address.country, address.postalCode, or
customAttributes.&lt;key>, where dots go into nested objects and [] takes each
element of a list) and one predicate: equals, contains, in, exists or notExists.
With both has and reachableFrom a facility must meet both.

The schema checks the file's shape. 'fft network config validate' also checks
what only fft can: that expectation names are unique, that suppressions have not
expired, and that what the file names exists in the network.

## Usage

```
fft network config schema
```

## See also

- [fft network config](./fft_network_config.md) — parent command

> This command also accepts the [global flags](./fft.md#flags).
