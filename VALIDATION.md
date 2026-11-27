# Validation report — v1.0.0

## Verified on Linux

- `go test -race ./...`: payment lifecycle, invalid transitions, cached idempotency, 40 concurrent requests, persistent restart, sequence and matching, rollback on template failure, record/replay without upstream calls, supported imports, webhook HMAC and retry, admin auth and count/order verification, remote connection blocking, MCP handshake/tool list and service listing.
- `go vet ./...` and `node --check internal/studio/ui/app.js`.
- Live loopback HTTP admin health, demo creation, payment request and confirmation with curl.
- Go cross-compilation for macOS arm64 and amd64.

## Not verified

- Full browser UI interaction: Chromium returned `ERR_BLOCKED_BY_ADMINISTRATOR` when opening the loopback URL. The JavaScript was syntax-checked and the API was exercised directly. No screenshot is presented as verified.
- macOS SwiftUI/WebKit wrapper compilation, launch, file dialogs and icon rendering; requires macOS and Xcode CLT.
- Docker build and native client integration (MCP with Codex or other clients).

## Scope decisions

Go standard library and embedded HTML/CSS/JS were selected to keep builds self-contained. Runtime state is a local JSON file with serialized atomic replacement, not SQLite. This is a functional local development release, not a complete WireMock replacement or a production gateway. Complex state/actions and webhook definitions use JSON editing rather than a drag-and-drop graph. The imports cover a supported subset. No independent benchmark, security audit or production-readiness certification was performed.
