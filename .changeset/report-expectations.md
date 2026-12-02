---
"fft": minor
---

`fft network report` lists every expectation of your config in an Expectations section: the stores it is about, what it requires, the kinds of order its `profiles:` covers, and how many stores hold and fail it, counted from the same `expect` findings `fft network check` reports. Failing expectations come first; open one to see each failing store with the reason ("HUB-02 does not reach it"), suppressed failures with the suppression's reason. An expectation the check could not judge is marked not checked. Under `-o json` the same data is `expectations[]`.
