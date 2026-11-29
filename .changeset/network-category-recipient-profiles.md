---
"fft": minor
---

A declared order profile in `fft-network.yaml` can now say which categories its items are in and which country its recipient lives in, so `fft network check` evaluates connections that depend on them instead of leaving them out of every coverage count. Write the profile as `tags: {...}`, `categories: [...]` and `recipient: {country: DE}`; the plain `{ orderType: restock }` form works as before. With them, a `CATEGORY` entry passes when it lists one of the categories and a `TARGET_COUNTRY` entry when it lists the country (`NOT` the other way round), so a lane served only by such connections is no longer invisible. `TARGET_POSTALCODE` entries stay conditional. `fft network reach` takes `--category` (repeatable) and `--recipient-country` to ask the same question for one store, and `fft network config validate` reports a declared category that no connection in the snapshot names.
