---
"fft": minor
---

`fft-network.yaml` can extend a shared base, so tenants share their profiles and expectations and each file holds only what differs: `extends: fft-network.base.yaml`, relative to the file.

- A key the file does not write is the base's. Where both write a mapping (`roles`, `peers`, `profiles`, `offline`), each key the file writes under it replaces the base's value for that key (`roles.hub` replaces the base's hub and keeps its store). A list or scalar replaces the base's, and `null` removes it.
- `expectAppend` and `suppressAppend` add to the base's `expect` and `suppress` instead of replacing them.
- `extends` is one level deep, and the base is a relative path that leads to a regular `.yaml` or `.yml` file. A problem in the base is reported with the base's file and line, and `fft network config validate -o json` adds a `file` field for it.

New: `fft network config show` prints the config a run uses, the file merged with its base, as YAML (`-o json` for JSON). With `--resolved`, it also resolves categories named by `tenantCategoryId` against the snapshot and prints the platform ids a check of that snapshot uses. It sends no request.
