---
"fft": patch
---

Build with Go 1.26.12 and `golang.org/x/net` v0.64.0, which fix several `net/http` and `mime/multipart` vulnerabilities (GO-2026-7037, -7039, -7049, -7051, -7052) reachable through the local emulator server.
