---
"fft": minor
---

New `fft network diff --base A --other B` compares two network snapshots — two tenants, or one tenant over time — by tenant ids: facilities on one side only or with changed fields (`--fields`), connections per source (count, transit, context; a shorter `FACILITY` list names the facilities it misses), and how many stores each hub (`--from`) reaches per peer group and order profile, with the stores that differ. `-o json` gives both sides' values. It exits 0 whatever it finds.
