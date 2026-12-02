---
"fft": patch
---

`fft network report` reads better on narrow screens and names categories the way your config does.

- A number and its unit no longer break across lines: a transit range such as "10–21 d" in the connection table, "120 stores", "35/40" and "⚑ 5" in the heatmap stay whole.
- On a phone every heatmap cell is at least 44 px tall and wide, so it is easy to tap. The table scrolls sideways instead of shrinking them, and a cell whose flag wraps no longer cuts off its counts.
- A kind of order with categories is shown as `category=tenant:<tenantCategoryId>` with the category's name, in the column, the cell detail, the neighbourhood and the kind-of-order menu, instead of the platform id. The platform id stays in the tooltip, and the `fft network reach` line the page offers to copy keeps it, because `reach --category` takes the id. `-o json` adds `written` and `categoryRefs` to each profile.

`fft network snapshot` now keeps each item category's localized name. A snapshot taken before this release has none, so its report shows the `tenant:` reference without the name.
