---
title: fft network status
editLink: false
---

# fft network status

Say where the snapshot, the crawl's journal, the report and the config are

Say where the network's files are, and which of them exist.

  fft network status
  fft network status -o json | jq -r .snapshot.path

It names the snapshot, the journal an interrupted crawl leaves behind (if there
is one, 'fft network snapshot --resume' continues it), the report page, and the
config file. Of the snapshot it reads the header only: when it was taken, by
which fft, and its scope ("all", or "managed" for a crawl that read only the
managed facilities' connections). It sends no request.

## Usage

```
fft network status [flags]
```

## Flags

```
      --config string     The config file to report on (default "fft-network.yaml")
      --snapshot string   Report on this snapshot instead of the project's file in the cache directory
```

## See also

- [fft network](./fft_network.md) — parent command

> This command also accepts the [global flags](./fft.md#flags).
