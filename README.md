<div align="center">
  <img src="assets/banner.png" alt="MockStudio — External Service Simulation" width="100%" />
  <br/><br/>
  <strong>Simulate the service. Ship with confidence.</strong>
  <p>A local-first workbench for mocking external APIs, recording test traffic and verifying stateful workflows.</p>
  <img src="https://img.shields.io/badge/Go-1.23-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.23" />
  <img src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux-334155?style=flat-square" alt="Platforms" />
  <img src="https://img.shields.io/badge/version-1.0.0-0D9488?style=flat-square" alt="Version" />
  <p><a href="#quick-start">Quick start</a> · <a href="#payment-lab">Payment lab</a> · <a href="#desktop-workbench">Workbench</a> · <a href="docs/technical-guide.md">Technical guide</a> · <a href="VALIDATION.md">Validation</a></p>
</div>

## What is MockStudio?

MockStudio is a local HTTP simulation engine with an embedded desktop-style UI. Develop against predictable external services without waiting for sandbox availability. Create endpoints, match incoming requests, generate dynamic responses, maintain independent transaction lifecycles and schedule signed callbacks. Use the same rules through the UI, REST API, CLI or the experimental stdio MCP adapter.

## Why MockStudio?

External services should not dictate your development workflow. MockStudio gives developers a controlled, reproducible local environment for testing integrations, including asynchronous payments, retry behavior and state transitions.

| Use case | What to simulate |
|---|---|
| Backend & microservices | External HTTP dependencies, validation errors and retry sequences |
| Payment integrations | Payment creation, confirmation, refunds, idempotency and signed callbacks |
| Frontend development | Predictable API responses before a backend is available |
| Integration testing | Recorded fixtures, request verification and isolated state |

## Capabilities

| Area | Implemented |
|---|---|
| Services | Multiple workspace groups, per-service namespaces and environment variables |
| Matching | Methods, literal/parameterized/wildcard paths, body/query/header/cookie/path conditions, AND/OR, regex, numeric comparisons and priority |
| Responses | Status, headers, text/JSON templates, delays, ordered response sequences |
| State | Scoped state transitions, JSON entity collections, atomic put/merge/delete actions, per-rule idempotency cache |
| Record & replay | HTTP(S) upstream recording, exact method/path/query/body replay, promote recordings to rules |
| Webhooks | Delayed POST, HMAC SHA-256 signatures, persistent delivery queue, retry and manual replay |
| Verification | Recent request journal, exact counts and ordered subsequence assertions |
| Imports | OpenAPI 3 JSON examples, Postman JSON collection examples and text HAR entries |
| Automation | REST API, CLI, initial MCP stdio adapter |
| Desktop | SwiftUI/WebKit wrapper and local browser UI |

## Quick start

**Requirements:** Go 1.23+ for source builds. The engine is dependency-free (Go standard library). The macOS native wrapper requires macOS 13+ and Xcode Command Line Tools.

```bash
git clone https://github.com/abdulsalamalkhatib96/MockStudio.git
cd MockStudio
go run ./cmd/mockstudio serve
```

Open <http://127.0.0.1:18880>. The mock listener is at <http://127.0.0.1:18881>. Service base URLs use `/s/<service-id>`.

To build and run a standalone binary on your current machine:

```bash
mkdir -p bin
go build -trimpath -o bin/mockstudio ./cmd/mockstudio
./bin/mockstudio serve
```

Build the macOS app locally (Apple Silicon or Intel):

```bash
./scripts/build-macos.sh
open dist/MockStudio.app
```

The app is ad-hoc signed by the build script, not notarized. The native wrapper has not been built or exercised on macOS in the delivery environment.

## Payment lab

Choose **Load payment lab** on Overview. This creates an example service with a pending → completed → refunded lifecycle, idempotency, validation and a retry sequence.

```bash
BASE=http://127.0.0.1:18881/s/payments
curl -s -X POST "$BASE/payments" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: order-42-create' \
  -d '{"reference":"order-42","amount":500,"currency":"AED"}'
curl -s -X POST "$BASE/payments/order-42/confirm" \
  -H 'Idempotency-Key: order-42-confirm'
curl -s "$BASE/payments/order-42"
curl -s -X POST "$BASE/payments/order-42/refund" \
  -H 'Idempotency-Key: order-42-refund'
```

Reusing an idempotency key with the identical request returns the cached original response; using the key with a different payload returns 409. Refund before confirmation returns 409. GET `/unstable` returns 503, 429, then 200 on successive calls.

## Dynamic responses

Templates are Go `text/template`, not WireMock Handlebars. Always JSON-encode values when interpolating inside JSON:

```json
{
  "id": {{ uuid | json }},
  "amount": {{ .Body.amount | json }},
  "reference": {{ .Params.id | json }},
  "created_at": {{ now | json }}
}
```

Use `lookup "payments" .Params.id | json` to retrieve a stored entity and `seededInt "seed" 100` for a deterministic integer in `[0,100)`. See the technical guide for conditions and data actions.

## Recording & replay

Select a service, configure a test upstream URL in **Record & replay**, then choose `record`. Send requests to the local service base URL. Switch to `replay` to return the most recent exact matching exchange without contacting the upstream, or promote an exchange to an editable rule. Recording is text-oriented, not a transparent TLS proxy.

## Automation

Run with a known token (keep it private):

```bash
export MOCKSTUDIO_TOKEN='your-long-random-local-token'
go run ./cmd/mockstudio serve
```

From another shell with the same environment:

```bash
go run ./cmd/mockstudio api GET /api/project
go run ./cmd/mockstudio api --file examples/payment-service.json POST /api/services
```

The MCP stdio adapter exposes `list_services`, `upsert_service`, `send_mock_request`, and `verify_requests`. Start it with `mockstudio mcp` and supply `MOCKSTUDIO_TOKEN` via your MCP client's environment. The adapter requires a running engine and supports a minimal MCP handshake and tools interface; compatibility with specific clients must be verified locally.

## Desktop workbench

| Workspace view | Purpose |
|---|---|
| Overview | Local service status, metrics and recent activity |
| Services & Endpoints | Manage services, rules, matching and response templates |
| Request Lab & Journal | Send requests and inspect matching outcomes |
| Record & Replay | Capture, replay and promote exchanges into rules |
| State & Data | Inspect and reset state, collections and idempotency records |
| Webhooks | Schedule callbacks, inspect attempts and replay events |
| Verification | Assert request counts and ordered subsequences |
| Workspace | Import, export and configure automation |

## Architecture

```mermaid
graph LR
  A[Local application] --> B[HTTP mock listener]
  B --> C[Matching engine]
  C --> D[State & template engine]
  D --> E[Response]
  D --> F[Atomic local JSON store]
  D --> G[Webhook worker]
  B --> H[Record / replay]
  I[Desktop UI / CLI / MCP] --> J[Authenticated admin API]
  J --> F
```

## Safety & limitations

Both listeners bind to loopback. Remote upstreams and callbacks require `--allow-remote`. Admin requests require a bearer token. Recordings and exports may contain test secrets and raw text payloads; the engine does not silently redact them. Do not record production traffic or real payment data. Read [SECURITY.md](SECURITY.md).

The current implementation uses a single-process atomic JSON store and an embedded HTML/CSS/JS interface, rather than SQLite and React/Monaco. Import support covers selected examples rather than complete schema generation or script execution. State actions and webhook settings use JSON editors. There is no per-service listener port, transparent HTTPS interception, full visual state graph, complete JSONPath engine, binary record/replay, or production deployment guarantee. See [VALIDATION.md](VALIDATION.md) for actual test coverage.


## Repository layout

```text
MockStudio/
├── assets/                    # Brand artwork and macOS icon
├── cmd/mockstudio/            # CLI and experimental MCP adapter
├── internal/studio/           # HTTP, state, matching and recording engine
│   └── ui/                    # Embedded desktop-style web workbench
├── macos/                     # SwiftUI / WebKit wrapper
├── examples/                  # Payment gateway lab
├── scripts/                   # Local build and smoke-test scripts
├── docs/                      # Technical documentation
├── Dockerfile
├── SECURITY.md
└── VALIDATION.md
```

## Development and verification

```bash
go test -race ./...
go vet ./...
node --check internal/studio/ui/app.js
```

Node is only required for the optional JavaScript syntax check. See [VALIDATION.md](VALIDATION.md) for verified behavior and untested environments. No CI or notarized macOS release is claimed.

## Roadmap

- [ ] Validate the native macOS application and browser UI end to end.
- [ ] Add a richer JSON/template editor and graphical state machine builder.
- [ ] Expand OpenAPI, Postman and HAR import coverage.
- [ ] Improve structured matching and binary recording support.
- [ ] Validate MCP compatibility with real clients and Docker deployment.

## Documentation

[Technical guide](docs/technical-guide.md) · [Payment lab example](examples/payment-service.json) · [Security](SECURITY.md) · [Validation report](VALIDATION.md)

<div align="center">
  <img src="assets/icon.png" alt="MockStudio icon" width="72" />
  <p><strong>MockStudio</strong> — Simulate the service. Ship with confidence.</p>
</div>
