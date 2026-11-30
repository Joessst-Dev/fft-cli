---
"fft": minor
---

`fft-network.yaml` can name a category by its `tenantCategoryId`, so one config works on every tenant: `categories: [tenant:books-general]`, or `categories: [{tenantCategoryId: books-general}]`. This works wherever a category is written: declared profiles, an expectation's `profiles`, and a suppression's `connection`.

- `fft network check`, `reach` and `report` resolve each reference against the snapshot, and exit 3 when one matches no category, more than one, or the snapshot has no categories. Findings and suppressions are the same as with the platform id written out.
- `fft network config validate` resolves them against a snapshot and lists each one that does not resolve, with its line.
- `fft network snapshot` now also reads the item categories (`GET /api/categories`). A user without `CATEGORY_READ` still gets a snapshot, without them, and stderr says so. Take a new snapshot to use category references.
