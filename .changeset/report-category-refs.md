---
"fft": minor
---

`fft network report` spells categories as `tenant:<id>` in the Suppressions table and in exclusion reasons too (with the category's name where the snapshot has it), with the platform id on hover; the `reach` command to copy keeps the platform id. `-o json` gains `categories` on the view and on each suppression, and a suppression's `matches` now names a category as the config does.
