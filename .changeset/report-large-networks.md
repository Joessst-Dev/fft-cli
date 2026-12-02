---
"fft": patch
---

`fft network report` is fast again on a large network. On a network of tens of thousands of suppliers, hundreds of stores and about thirty kinds of order, 0.16.0 took minutes: it worked out "why it is not reached" connection by connection for every store, kind of order and source. It now works it out once per distinct context and spreads the rest over your cores. The report, in HTML and under `-o json`, is byte for byte what it was.
