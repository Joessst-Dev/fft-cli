---
"fft": patch
---

`fft-network.yaml` declared profiles now accept YAML anchors and aliases. A profile whose `categories`, `tags` or `recipient` is an alias of an anchored one (`categories: *ordinary`) used to be read as a plain tag map and failed with `cannot unmarshal !!seq into string`, once per key and sometimes at the anchor's line. An entry that is neither a map of tag id to value nor `{tags, categories, recipient}` is now reported once by `fft network config validate`, at its own line, naming both forms.
