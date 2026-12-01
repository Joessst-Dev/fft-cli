---
"fft": patch
---

`fft network report` now names the config file it was drawn with. Under "What the check assumed", the "Config file" line read `fft-network.yaml decided part of this` whatever `--config` named, and never mentioned a base the config `extends:`. It now reads, for example, `tenants/fft-network.test.yaml, extending ../base.yaml; 3 expectations, 2 suppressions in force`: the file as you gave it to `--config` (or the default), the base as its `extends:` writes it, and the same counts `fft network check` prints on stderr. A config named by an absolute path is shown by its file name only, so a report you pass on does not carry your home directory. Without a config file the line still reads `none; everything was inferred`.

`-o json` carries the same under `decided`: `configFile`, `configBase` (both absent without a config file), `expectations` and `suppressions`. `fromFile` is unchanged.
