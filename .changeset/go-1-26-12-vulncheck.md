---
"fft": patch
---

Build with Go 1.26.12 and `golang.org/x/net` v0.64.0, which fix several `net/http` and `mime/multipart` vulnerabilities: GO-2026-7049, -7051 and -7052 in the HTTP client that every API command uses (including the HTTPS-proxy path), and GO-2026-7037 and -7039 in the local emulator's request parsing.
