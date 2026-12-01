---
title: fft network config show
editLink: false
---

# fft network config show

Print the effective fft-network.yaml, merged with its base

Print the config a run actually uses.

  fft network config show
  fft network config show --config fft-network.test.yaml --resolved

A file that extends a base (extends: fft-network.base.yaml) is printed merged
with it: every key the file does not write is the base's, a mapping such as roles
merges one level deep, a list replaces the base's, and expectAppend and
suppressAppend add to the base's expect and suppress. This is what a reviewer
needs to see to judge a change to either file.

Categories named by tenantCategoryId (tenant:books-general) are printed as
written, so the output stays portable. --resolved also resolves them against the
snapshot (the project's, or --snapshot) and prints the platform ids a check of
that snapshot uses; it exits 3 if one does not resolve.

stdout carries the file as YAML (-o json for JSON), and nothing else; comments are
not carried over. It sends no request.

## Usage

```
fft network config show [flags]
```

## Flags

```
      --config string           The config file to print (default "fft-network.yaml")
      --resolved[=true|false]   Resolve the categories named by tenantCategoryId against the snapshot
      --snapshot string         With --resolved, resolve against this snapshot instead of the project's
```

## See also

- [fft network config](./fft_network_config.md) — parent command

> This command also accepts the [global flags](./fft.md#flags).
