---
"fft": minor
---

`fft network snapshot --scope managed` still reads every facility, but only the managed facilities' connections. On a network where suppliers make up most of the facilities, this skips most of the crawl. Use it when the question is what the hubs and stores reach.

A check of a scoped snapshot never reads a supplier's missing connections as a gap or as clean:

- It skips `no-source`, supplier `peer-coverage`, and any expectation whose sources include a supplier.
- It runs `dangling-ref`, `offline-ref`, `duplicate-edge` and `connection-never-delivers` on the connections it read. `connection-no-cutoff` and `connection-cost-outlier` compare a connection with its peers, so they skip any source kind with a facility whose connections were not read.
- On stderr it names each rule it skipped (`Skipped …`) or ran in part (`Checked … only on the connections the snapshot holds`).
- `fft network report` leaves out the supplier and any-source coverage columns, and lists the rules it could not fully check. `fft network reach` warns that a supplier's route is not in the snapshot.

`fft network status` now reads the snapshot's header and shows its scope (`all` or `managed`), when it was taken, and by which fft. Under `-o json` this is `snapshot.info`. It still sends no request.

Snapshots are now format 3. This fft still reads older snapshots as complete. An older fft refuses a format-3 snapshot instead of checking a scoped one as if it were complete. A `--resume` with a different `--scope` from the interrupted crawl is refused.
