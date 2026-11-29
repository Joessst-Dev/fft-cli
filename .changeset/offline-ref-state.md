---
"fft": minor
---

`fft network check` can now tell a facility that is gone for good from one that is only offline for a while. Name the facility field that holds its closing date in `fft-network.yaml` (`offline: {closedSince: customAttributes.closingDate}`), and each `offline-ref` finding says whether the facility is closed (the date has passed: "closed since 2025-03-31, 12 connections still lead to it", with its connections and `context` entries to clean up), temporarily offline (the date lies ahead: nothing needs doing yet) or unknown (it carries no date). `-o json` carries the answer as `state`, `closed`, `temporary` or `unknown`, so a script can branch on it. Without `offline.closedSince` the findings read as before.

A `suppress` entry can also pick facilities with `where` instead of naming one: `where: {customAttributes.kind: technical}` accepts the finding of every matching facility, still with a `reason` and an `until` date, and the suppressed findings are still counted on stderr. `fft network config validate` refuses an entry that names both `facility` and `where`, or a `where` on a rule that is not about a facility (such as `dangling-ref`), and, given a snapshot, reports a `closedSince` field no facility carries and a `where` that matches no facility.
