---
"fft": minor
---

`fft network report` now answers a facility it does not explain, and can explain more of them.

- Typing an id into "Connections into one facility" that the page does not explain, or opening a `#facility=` link to one, used to show nothing. It now says the facility is not in the report (or that it is a facility of the snapshot whose connections the report does not explain) and offers two lines to copy: `fft network reach --to <id>` for the chosen kind of order, and `fft network report --facility <id>` to draw the page again with it. The id is quoted for the shell the way fft quotes tenant ids elsewhere; an id no quoting keeps intact in every shell is shown without a copy button.
- New repeatable `--explain <selector>` adds every facility a selector picks, in the grammar of `fft network coverage --from`: `role:<name>`, or `type:<TYPE>`, `<field>=<value>` and facility ids, comma-separated, which all must match. Repeat the flag for any of them, as in `--explain role:hub --explain type:SUPPLIER`. A bad selector exits 2 with the same message `coverage --from` gives. The facilities it picks come first with `--facility`'s, under the same `--max-facilities` cap.
- The page says how many facilities it explains and why: asked for with `--facility` or `--explain`, named by a finding, or listed by a coverage cell. `-o json` carries the same counts as `explained` (`asked`, `findings`, `cells`).
- stderr says the same, and how large the page is. Every explained facility adds to the page, so a broad `--explain` such as `role:store` makes a large one.
