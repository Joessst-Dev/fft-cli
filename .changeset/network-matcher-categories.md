---
"fft": minor
---

`fft-network.yaml`: an expectation's `profiles:` can now match the categories and the recipient country of a declared profile, not only its tags. Write the entry as `{tags: {orderType: restock}, categories: [CROSSDOCK], recipient: {country: DE}}` to pick one of several profiles that share their tags; the plain `{orderType: restock}` still means tags only, so existing files behave as before. `fft network config validate` rejects an empty `categories` or an invalid recipient country and, with a snapshot, names a category or country no profile has.
