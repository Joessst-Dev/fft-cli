---
"fft": minor
---

`fft tui` has a Network screen (9) that runs the `fft network` commands on the current project. `s` takes a snapshot and shows the crawl's progress as it goes. `x` stops the crawl and `r` resumes it. `c` lists a check's findings, and `enter` shows one in full. `t` lists the connections that lead to a facility. `p` draws the report, and `y` copies its path. `n` writes a starter `fft-network.yaml` and `v` validates it.

New `fft network status` says where the snapshot, an interrupted crawl's journal, the report and `fft-network.yaml` are, and which of them exist. It looks at the files only and sends no request.
