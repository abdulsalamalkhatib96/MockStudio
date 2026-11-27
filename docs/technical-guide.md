# Technical guide

## Configuration

`mockstudio serve --admin-port 18880 --mock-port 18881 --data /path/workspace.json --allow-remote=false`

The admin and mock listeners are separate; both bind to 127.0.0.1. `--admin-port 0` or `--mock-port 0` selects an available port. Set `MOCKSTUDIO_TOKEN` for a fixed admin token; otherwise a random token is generated. Default data file is under the OS user configuration directory in `MockStudio/workspace.json`. Use separate data files and ports for parallel test instances. Do not launch two instances on one data file.

## Rules

Rules are evaluated by descending priority, stable order for equal priority. Disabled rules are skipped. Path forms: `/users/:id`, `/users/{id}`, `/files/*` (trailing wildcard). Method `*` matches all methods. Body conditions use dotted paths (`customer.id`, `items.0.name`); not a complete JSONPath implementation. Condition sources: `body`, `query`, `header`, `cookie`, `path`, `raw`; operators: `eq`, `ne`, `gt`, `gte`, `lt`, `lte`, `contains`, `exists`, `missing`, `regex`. Set `any: true` for OR. Unmatched mock requests return 404.

```json
{
  "id": "decline-large",
  "name": "Decline large payment",
  "method": "POST",
  "path": "/payments",
  "priority": 100,
  "conditions": [{"source":"body","key":"amount","op":"gt","value":10000}],
  "response": {"status":422,"headers":{"Content-Type":"application/json"},"body":"{\"error\":\"limit exceeded\"}","delay_ms":0}
}
```

Templates expose `.Body`, `.Raw`, `.Method`, `.Path`, `.Params`, `.Query`, `.Headers`, `.Vars`, `.State`. Helpers: `uuid`, `now`, `json`, `lookup`, `has`, `field`, `seededInt`. `{{ .Body.amount | json }}` is the recommended JSON interpolation style. Templates cannot execute shell commands. Use a JSON string containing a template for response bodies and data actions.

## State and idempotency

`scope` is a template resolved per request, e.g. `{{ .Body.reference }}` on create and `{{ .Params.id }}` on confirm. Each service/scope starts in `initial`. `required_state` filters a rule; `next_state` transitions it. With `actions`, put/merge/delete records in a collection. The `key` and `value` are templates; values must render valid JSON. Actions and response rendering execute as a single in-process locked transaction. A template error rolls back the state/data changes. `merge` merges top-level object properties.

`idempotency: true` uses `Idempotency-Key`, scoped per service/rule. Identical method/path/query/raw body returns the cached response without actions or duplicate callbacks; a changed request returns 409. A cached response reflects the original operation, not current state. Keys are retained until reset. Do not treat this as production financial ledger logic. Response sequence uses a counter per rule/state scope and repeats the final response.

## Webhooks

Add a rule's `webhook` object:

```json
{"url":"http://127.0.0.1:8000/webhook","body":"{\"type\":\"payment.completed\"}","secret":"test-secret","delay_ms":1000,"attempts":3}
```

POSTs use `X-MockStudio-Event-ID` and `X-MockStudio-Signature` (hex HMAC SHA-256 of exact payload). Non-2xx and network failures retry with exponential backoff. Pending jobs persist; a crash after transmission can lead to at-least-once delivery. Manual replay creates a new event ID. Use a local callback test server; non-loopback destinations require explicit `--allow-remote`. Reset cancels pending jobs, but cannot undo an already transmitted callback.

## Admin API

Send `Authorization: Bearer <token>` and JSON content type when writing.

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/health` | Health |
| GET / PUT | `/api/project` | Snapshot / replace project |
| POST | `/api/services` | Upsert complete service |
| DELETE | `/api/services/{id}` | Delete service and runtime records |
| POST | `/api/demo` | Load payment lab |
| POST | `/api/try` | Execute mock request internally |
| POST | `/api/reset` | Reset one service (`service`) |
| DELETE | `/api/journal` | Clear request journal |
| POST | `/api/verify` | Count and ordered subsequence assertion |
| PUT / DELETE | `/api/data` | Write/delete JSON entity (`key`, `value`) |
| POST | `/api/import` | Import `format`, `service`, `document` |
| POST | `/api/recordings/promote` | Create rule from recording (`id`) |
| DELETE | `/api/recordings?service=...` | Clear service recordings |
| POST | `/api/webhooks` | Schedule callback (`url`, `body`, `secret`, `due`, `max_attempts`, `service`) |
| POST | `/api/webhooks/{id}` | Replay callback |

The request journal retains 300 entries; recordings retain 100 exchanges across all services. Bodies limited to 2 MiB. Admin JSON input limited to 16 MiB. Recording is exact text request matching, not semantic JSON equality or binary streaming. The persistent state file is an atomic replacement per mutation; not intended for load testing, shared processes or large databases. Headers are simplified to a single string per name; multi-value HTTP header semantics are not fully preserved.

## Docker

Build `docker build -t mockstudio .`. Because listeners are loopback-only, use a supported host networking setup on Linux (or Docker Desktop host networking where enabled), or run the CLI in the container. The Docker image recipe is included but was not built in this environment.
