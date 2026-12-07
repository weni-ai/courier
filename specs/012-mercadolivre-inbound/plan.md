# Implementation Plan: Mercado Livre Inbound Messages (Post-Sale and Pre-Sale)

**Branch**: `feat/meli-msgs` | **Date**: 2026-12-04 | **Spec**: [spec.md](./spec.md)

**Input**: Feature specification from `/specs/012-mercadolivre-inbound/spec.md`

## Summary

A new `ML` handler receives every seller's Mercado Livre notifications on `POST /c/ml/receive`. The webhook checks the body and the `application_id`, puts the raw body into a Redis queue owned by the handler, and answers 200 without calling ML. Four workers per instance then claim items with a lease and resolve the channel by seller address. They check `oauth_status`, the topic switch and the token, take an atomic reservation per ML resource, and read the message, pack and order (post-sale) or the question and user (pre-sale) from the ML API. Each worker writes one message with the URN `mercadolivre:{buyer_id}`, `metadata.ml` and, for post-sale, the attachment URLs that `WriteMsg` downloads through the handler's `BuildDownloadMediaRequest`. Failures that could succeed later go back to the queue with backoff; exhausted items land in a dead-letter list.

The work splits into two pull requests:

- **Shared fixes**: each with its own test, mergeable on its own.
- **The handler**: cannot merge until gocommon ships the `mercadolivre` scheme (research R1; released 2026-12-07, goflow needs no change).

Phase 0 changed the spec in four places, all recorded under the spec's Clarifications:

- `/orders` 206 is retried (R5);
- a builder error is not a retry cause (R4);
- after a crash, an item takes over its own reservation;
- a 2xx body that does not parse is dropped.

Artifacts: [research.md](./research.md), [data-model.md](./data-model.md), [contracts/](./contracts/), [quickstart.md](./quickstart.md).

## Technical Context

**Language/Version**: Go 1.24 (`go.mod`, toolchain `go1.24.x`); module path `github.com/nyaruka/courier`.

**Primary Dependencies**:

- Already in the repository: `go-chi/chi` (routing through `AddHandlerRoute`), `github.com/gomodule/redigo v2.0.0+incompatible` (`DoWithTimeout`, `NewScript`), `logrus`, `prometheus/client_golang` (`promauto`), `courier/utils` (`MakeHTTPRequest`, shared client), `courier/handlers` (`BaseHandler`, `ReadBody`, test harness), `gocommon/uuids`.
- Dependency change: the `github.com/nyaruka/gocommon` `replace` moves from `weni-ai/gocommon v1.18.0-a1-staging` to the next tag on that line with the `mercadolivre` scheme (research R1). No other module.

**Storage**:

- Redis (shared pool `Backend().RedisPool()`): the inbound queue (`ml:inbound:*`) and reservation keys, see [contracts/redis-keys.md](./contracts/redis-keys.md).
- Postgres through `Backend().WriteMsg` and `LookupMsgByExternalID` only; no schema change.
- Attachments are stored in S3 through the existing `downloadMediaToS3`.

**Testing**:

- `go test -p=1 ./handlers/mercadolivre/... ./backends/rapidpro/ .` against the CI Postgres and Redis 3.2.4 containers.
- ML API stubbed with `httptest`, fixtures in `handlers/mercadolivre/testdata/`.
- `courier.MockBackend` plus thin wrappers that embed it to inject failures.
- Logs asserted with `handlers.CaptureLogs`.
- Concurrency tests run locally with `-race` too (research R9).

**Target Platform**: Linux Courier service, several stateless instances behind Istio.

**Project Type**: backend messaging gateway (one new channel handler plus minimal shared fixes).

**Performance Goals**:

- Webhook: answer within 500 ms at the declared proxy peak of 242.9 req/s (spec, Peak Load), with one Redis script call per request.
- Workers: bounded by ML's 500 requests/min per application, not by Courier. That is about 2.8 post-sale messages/s or 4.2 questions/s before 429s.

**Constraints**:

- No ML call and no database query inside the webhook request.
- Redis 3.2 command set only, and no `TIME` inside scripts (research R6).
- An explicit timeout on every Redis, ML and backend call.
- No new `Backend` method and no new `COURIER_*` setting besides `COURIER_MERCADOLIVRE_APP_ID`.
- Application logs never contain a buyer ID, nickname, URN path or text.
- Channel logs redact `Authorization`.

**Scale/Scope**:

- New package `handlers/mercadolivre/`: 8 source files, test files, `testdata/` and `doc.md`.
- Shared files: `config.go`, `log.go`, `server.go`, `backends/rapidpro/channel.go`, `backends/rapidpro/backend.go`, `handlers/test.go`, `metrics/metrics.go`, `go.mod`, `go.sum` and `WENI-CHANGELOG.md`.
- Flows, Mailroom and gocommon changes belong to their own repositories.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Gate | Notes |
|-----------|------|-------|
| I. Reviewed Changes on a Protected Main Branch | PASS | Two PRs on `weni-ai/courier`, each naming [spec.md](./spec.md) |
| II. Secrets and Supply Chain | PASS | The token comes from the channel config and is never logged; channel logs store `Authorization: [REDACTED]`; `COURIER_MERCADOLIVRE_APP_ID` is injected at runtime; fixtures use fake tokens and IDs. The only dependency change is the gocommon `replace`, the fork already in use, tagged from the pinned commit (R1) |
| III. Structured, Privacy-Safe Observability | PASS | Logrus fields only; correlation by `item_id`, `channel_uuid`, `msg_uuid`; `msg_urn` and `msg_text` deliberately left out of the worker log (spec, Constitution Alignment); every error ends as an explicit outcome or is logged with context. A lost confirm or a lease mismatch is logged, never discarded |
| IV. Versioned Contracts | PASS | Additive: route, env var, `metadata.ml` ([schema](./contracts/metadata-ml.schema.json)), URN scheme, Redis keys with envelope `v: 1`. Shared Go changes keep their signatures and error texts (PATCH) |
| V. Specification Traceability | PASS | The spec opens with `## Origin Without Product Spec` in the required format |
| VI. No Silent Divergence | PASS (n/a) | No Product Spec, so nothing is inherited. The spec changes found in Phase 0 are recorded under Clarifications |
| VII. Conventional, Atomic Commits | PASS | One commit per shared fix, then one commit per handler step (Delivery Sequence) |
| VIII. Release Changelog | PASS | `WENI-CHANGELOG.md` `1.84.0`, the last step |
| IX. Never Trust the Client | PASS (documented exception) | Boundary validation in `GetChannel` and again in the worker; strict regexes before any ID reaches a URL; `url.Values` for queries. ML does not sign notifications: the replacing mechanism is in the spec's Security section and in Complexity Tracking |
| X. Fail Gracefully and Predictably | PASS (recorded limits) | `DoWithTimeout` on every Redis call (R7), `mlRequestTimeout`, `itemProcessingTimeout`, backend context; each queue and reservation transition is one Lua script; panics are recovered per item. Recorded limits: the write and the confirm cannot share a transaction (the pre-write check covers that window); acquiring a pool connection has no timeout of its own |
| XI. Bounded Retry Over REST | PASS (justified departure) | Queue-level retry, `maxItemAttempts = 12`, exponential backoff with jitter, dead-letter on exhaustion. 401 and an `/orders` 206 are retried, see Complexity Tracking |
| XII. Stateless, Peak-Sized Services | PASS | All cross-request state lives in Redis or Postgres; caps on the queue and the dead-letter list; peak declared (242.9 req/s proxy); reservation keys scoped by channel UUID with explicit TTLs; the global `ml:inbound:*` queue is a capped work queue, not a cache, written before any channel is resolved, with scope enforced by the worker before any read or write; work is asynchronous and idempotent |
| XIII. Diagnosable Errors | PASS (justified exception) | Error entries carry `item_id`, `ml_resource`, `topic` and `channel_uuid` once known, with no personal data. No org identifier and no contact UUID, see Complexity Tracking |
| XIV. Tests Exercise Flows | PASS (justified harness) | Real router, then `processNext`, then `WriteMsg`, for both topics; refusal paths (invalid body, app ID unset or mismatched, unknown or inactive channel, `needs_reconnect`); every failure path in the spec |
| XV. Explicit Over Clever | PASS | Every limit, timeout, key format, query parameter, status and reason is a named constant (spec XV row); comments only for ML quirks |
| XVI. Contained Changes | PASS (justified shared edits) | The shared edits listed in the spec's XVI row, each needed and each with its own commit and test. `downloadMediaToS3` is not changed (R4) |
| XVII. Code Clarity and Language | PASS | English code, comments and docs |
| XVIII. Proportional Design | PASS (justified seam) | No new `Backend` method or pool; one script helper (R7); root-cause fix in `getChannelByAddress`. `startWorkers` exists for deterministic tests, see Complexity Tracking |
| XIX. Verification Integrity | PASS | Real Redis for the queue and reservation, `httptest` for ML, the real router; no stub of the mechanism under test; the latency test is labelled as a guard |
| XX. Explicit, Scoped Authorization | PASS (justified departure) | Deny by default when the app ID is unset; the worker re-checks channel type, activity, `oauth_status`, switches and seller ownership before any ML call or write. The route enqueues before resolving the channel, see Complexity Tracking |
| XXI. Backward-Compatible Data Evolution | PASS | No schema change; Redis keys are new and versioned; deploy order in the Rollout plan |

**Post-Phase 1 re-check**: PASS. The design needs nothing outside the package beyond the shared edits the spec lists. `metrics/metrics.go` was named only under Observability and is now also in the spec's Scope, Components and XVI row. Research turned up four behaviours the spec described wrongly or not at all (R4, R5, the reservation takeover, unparseable 2xx). The spec was corrected rather than the plan diverging from it. No new exception was introduced.

## Project Structure

### Documentation (this feature)

```text
specs/012-mercadolivre-inbound/
├── spec.md
├── plan.md                        # This file
├── research.md                    # Phase 0
├── data-model.md                  # Phase 1
├── quickstart.md                  # Phase 1
├── contracts/
│   ├── webhook.md                 # POST /c/ml/receive
│   ├── metadata-ml.schema.json    # msgs_msg.metadata.ml (Mailroom)
│   ├── ml-api-reads.md            # outbound ML calls and status mapping
│   └── redis-keys.md              # queue, dead-letter, reservation keys and scripts
├── checklists/
│   └── requirements.md
└── tasks.md                       # Phase 2 (/speckit-tasks, not created here)
```

### Source Code (repository root)

```text
handlers/mercadolivre/
├── mercadolivre.go        # new: registration (ML, route without UUID), constants, GetChannel, webhook, Initialize/worker start
├── notification.go        # new: notification parse/validate (shared by webhook and worker)
├── queue.go               # new: runScript helper, enqueue/claim/complete/reschedule/dead-letter scripts, backoff
├── reservation.go         # new: reserve/confirm/release scripts, key formats
├── worker.go              # new: worker loop, processNext, outcome handling, logs, metrics, billing
├── api.go                 # new: ML GET builder, Authorization redaction for channel logs, status classification
├── media.go               # new: attachment URL building, BuildDownloadMediaRequest
├── postsale.go            # new: message (both shapes), pack, order, attachments, metadata
├── presale.go             # new: question, user, metadata
├── doc.md                 # new: keys, dead-letter re-drive, config contract
├── *_test.go              # new: notification, queue, reservation, api, media, webhook, worker, postsale, presale tests
└── testdata/              # new: ML fixtures (current and legacy message, pack, order 200/206, question, user)
backends/rapidpro/
├── channel.go             # modified: waiter exit + ErrChannelNotFound wrap
├── backend.go             # modified: LookupMsgByExternalID → ErrMsgNotFound
└── backend_test.go        # modified: tests for both
config.go                  # modified: MercadolivreAppID
log.go                     # modified: nil-safe LogRequestIgnored/LogRequestHandled
log_test.go                # new or modified: nil-channel test
server.go                  # modified: HandleReceivedMsgBilling exported, wrapper calls it
handlers/test.go           # modified: fake MercadolivreAppID in NewTestServer
metrics/metrics.go         # modified: ml_inbound_pending gauge, ml_inbound_outcomes_total counter
cmd/courier/main.go        # modified: blank import of handlers/mercadolivre
go.mod, go.sum             # modified: gocommon replace bump
WENI-CHANGELOG.md          # modified: 1.84.0
```

**Structure Decision**: one new handler package, following Courier's one-package-per-channel layout. The queue and reservation sit in the package because only this handler uses them (Principle XVIII). `notification.go`, `queue.go`, `reservation.go` and `api.go` do not depend on each other, so each can be tested alone. `worker.go` composes them, and `postsale.go`/`presale.go` hold the topic rules.

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|-----------|------------|-------------------------------------|
| IX: unsigned provider on a route without a channel UUID | ML signs nothing and allows one callback per application, so the usual "unguessable UUID" anchor does not exist. Replaced by: `application_id` match, content fetched only from ML with the seller's token, seller cross-check, format checks and a body cap | No signature exists to verify; an IP allow-list is spoofable behind the proxies (spec, Rejected Alternatives) |
| XI: 401 and `/orders` 206 retried | A 401 here is an expired or rotated token that RP-04 replaces, not a defect in the request; a 206 missing `buyer`/`seller` means ML could not fill the data this time (R5). Both are GETs, so retries are idempotent | Dropping on 401 loses every message during a token rotation; continuing on 206 discards the message as `buyer_not_resolved` |
| XIII: no org identifier and no contact UUID in error reports | `courier.Channel` does not expose the org (only `backends/rapidpro.DBChannel` has `OrgID`), and every channel belongs to exactly one org, so `channel_uuid` locates it. Reported failures (dead-letter, invalid config, drops) happen before a contact exists | Adding `OrgID` to the `Channel` interface changes every backend and mock for one log field (Principle XVIII); looking up or creating the contact to report an error would write data on a failure path |
| XIV: flow test is router + `processNext`, not `RunChannelTestCases` alone | The write happens after the HTTP response, in the worker | Starting real worker goroutines in tests makes assertions depend on timing |
| XVI: shared edits outside the package | Each is needed by this feature: the waiter hang would block a worker forever on the first unknown seller seen concurrently; nil-safe logging lets the webhook log without a channel; billing parity; a not-found sentinel for the pre-write check; the app ID config and its test value; the two Prometheus series in `metrics/metrics.go`; the standard blank import in `cmd/courier/main.go` | A handler-side workaround for the waiter hang hides a defect that also affects FBA, IG, WAC and TPH (Principle XVIII: fix the root cause) |
| XVIII: `startWorkers` field | Lets tests build the handler without background goroutines and drive `processNext` | A `COURIER_*` flag would be a runtime switch with no production use |
| XX: enqueue before resolving the channel; 200 for unknown sellers | ML requires one callback for all sellers and a 200 within 500 ms; the queue is capped and holds only the notification; the channel is resolved and verified before anything is written | Resolving in the request adds a database read to the 500 ms budget and exposes today's waiter hang to ML |

## Inherited Context

- Product Spec: none
- Engineering Spec: `specs/012-mercadolivre-inbound/spec.md`

## Delivery Sequence

Tests come before implementation inside every step, and each step ends with `go test -p=1` green for the touched packages and the existing tests.

**PR 1: shared fixes.** Independent of gocommon; can merge and deploy first, with no behaviour change for existing channels.

1. **`getChannelByAddress` waiter fix** (`backends/rapidpro/channel.go`, tests in `backend_test.go`). The waiters return when the concurrent load ends without caching a channel, or when `ctx` is done. The not-found error wraps `courier.ErrChannelNotFound` with the same text. It goes first because it is the riskiest shared change (FBA, IG, WAC and TPH share it) and has value on its own.
2. **`LookupMsgByExternalID` → `ErrMsgNotFound`** (`backends/rapidpro/backend.go`). The only current caller (email) treats any error as "no parent", so nothing else changes.
3. **Nil-safe `LogRequestIgnored` / `LogRequestHandled`** (`log.go`).
4. **`HandleReceivedMsgBilling`** (`server.go`); `TestServer` stays green.
5. **`Config.MercadolivreAppID`** (`config.go`) and the fake value in `handlers.NewTestServer` (`handlers/test.go`). Unused until PR 2.

**PR 2: the handler.** Steps 6 to 9 can be written against a local gocommon `replace`. PR 2 merges only after step 10.

6. **Notification parsing and constants** (`notification.go`, `mercadolivre.go` constants). Everything else uses them.
7. **Queue and reservation** (`queue.go`, `reservation.go`, tests on real Redis):
   - `runScript` (R7) and every script in [contracts/redis-keys.md](./contracts/redis-keys.md), tested with a fixed `now_ms`;
   - backoff computation and its cap.

   Needs step 6 for the envelope.
8. **Webhook** (`mercadolivre.go`: registration, `GetChannel`, the handler; `RunChannelTestCases` plus a closed-port Redis backend for 503). Covers AC-06 and the webhook half of AC-05. Needs steps 3, 5 and 7. Without step 9 no worker exists, but with the app ID unset in production the route answers 503 anyway.
9. **ML client, worker and topic logic**:
   - `api.go` (request builder, redaction, status mapping including 206);
   - `media.go` (URL building, `BuildDownloadMediaRequest`);
   - `postsale.go`, `presale.go` and `worker.go` (claim loop, pipeline, outcomes, dead-letter, logs, metrics in `metrics/metrics.go`, Librato gauge, billing).

   Flow tests cover AC-01 to AC-05, AC-07 and AC-08. Needs steps 1, 2, 4, 7 and 8, plus the scheme (local `replace` until step 10).
10. **gocommon bump** (`go.mod`, `go.sum`), once the tag exists. Blocks the merge of PR 2.
11. **`doc.md` and `WENI-CHANGELOG.md` `1.84.0`**.
12. **Verification**: the [quickstart.md](./quickstart.md) section 1 commands, `-race` on the concurrency tests, `go vet` and `gofmt`.

**Cross-repository coordination**:

- **gocommon** (blocks the merge of PR 2): the scheme `mercadolivre` with a digits-only path, tagged on the `v1.18.0-a1-staging` line (R1). Done on 2026-12-07: a staging tag carries only that change. goflow needs no change (R1 outcome). Mailroom needs the same tag to read these contacts.
- **Flows** 024/025: channel type `ML`, the address uniqueness constraint and the config keys. They must be deployed before any `ML` channel exists; they do not block Courier's deploy.
- **Mailroom** MR-01/MR-02 (accept `ML`, keep `metadata.ml`) and MR-05 (no Live Desk handoff for `pre_sale`): deployed before any switch is turned on.
- **RP-04**: token refresh at least 7 minutes ahead, needed before the pilot runs unattended. **RP-05**: switches (or config edited directly for the pilot).
- **FND-01**: the DevCenter callback points at `/c/ml/receive` only after Courier `1.84.0` runs with the app ID set.

## Peak Load Plan

- Declared peak: **242.9 req/s** (1-minute rate at 2026-10-28 14:06 UTC, window 2026-10-07 to 2026-11-06), the Courier service-wide figure from Mimir `istio_requests_total{destination_workload="courier", reporter="destination"}` used by specs 003 to 011. It is a ceiling for `/c/ml/receive`, not a measurement: no ML traffic exists yet and Istio has no path label.
- How this plan sustains it:
  - Webhook: no database or ML work. One Redis script call per accepted notification, under `enqueueRedisTimeout = 200 ms`, on the shared pool.
  - Workers: 4 per instance, holding no Redis connection during ML calls. Throughput is capped by ML's 500 rpm, not by Courier; a 429 becomes backoff.
  - Backlog: `maxPendingItems = 100000` (about 60 MiB) absorbs bursts. Past the cap the webhook answers 503 and ML redelivers for 1 hour, then keeps up to 2 days in `missed_feeds`. That is the designed degradation (spec, Peak Load).
  - No in-process state across items, so adding instances adds workers.
- How it is verified:
  - `TestWebhookLatency`: 200 sequential accepted POSTs, each under 500 ms on CI Redis. It is a guard against blocking work, not a load test.
  - Pilot: watch webhook p99, `ml_inbound_pending` and `ml_inbound_outcomes_total{outcome="retry"}` on one seller ([quickstart.md](./quickstart.md) section 3).
  - The proxy is replaced by an ML-specific figure (accepted notifications/s from `ml_inbound_outcomes_total` and webhook request counts) in a later amendment, once real traffic exists; the cap and worker count are resized from that figure.

## Observability Plan

- Structured logs added:
  - Webhook: `courier.LogRequestIgnored(r, nil, reason)` for ignored requests. 503s get an error-level entry with `comp=mercadolivre` and `reason` (`app_id_unset`, `queue_full`, `enqueue_failed`).
  - Worker: one entry per item outcome with `comp=mercadolivre`, `item_id`, `topic`, `ml_user_id`, `ml_resource`, `attempts`, `outcome`, `reason`, `elapsed_ms` and `channel_uuid` once known. On write, the entry is `msg received` with `channel_uuid`, `msg_uuid`, `msg_id`, `msg_attachments`. Each skipped attachment is logged with its reason.
  - Lease lost, confirm failed and unknown envelope version are logged at warning or error level.
- Channel logs: one `Fetch ML Resource` per ML call (redacted `Authorization`), plus `Message Received` holding the stored notification for each written message.
- Correlation identifier: `item_id` is created at enqueue and kept in the envelope across attempts and into the dead-letter list. It is linked to `channel_uuid` once the channel is resolved, and to `msg_uuid`/`msg_id` and the channel logs once the message is written. `ml_resource` ties back to ML support.
- Error reports: Sentry receives dead-letter, drop, `config_invalid` and unknown-version entries with `item_id`, `ml_resource`, `topic` and `channel_uuid` when known. No buyer ID, nickname or text.
- Metrics: the same `SetMsgReceiveByType`/`ByUUID` and Librato `courier.msg_receive_ML` series as the HTTP wrapper; new `ml_inbound_pending` (gauge, sampled every minute by one worker per instance) and `ml_inbound_outcomes_total{outcome}`.
- Signals watched after rollout:
  - `ml_inbound_pending` trend;
  - dead-letter rate;
  - retry rate by reason (from logs);
  - webhook p99 latency and 503 count;
  - ML topic-deactivation notices;
  - billing messages for `ML`.

## Rollout and Rollback Plan

- Rollout:
  1. PR 1 deploys (no behaviour change).
  2. gocommon tag is released.
  3. Courier `1.84.0` deploys with `COURIER_MERCADOLIVRE_APP_ID` unset (route answers 503, no workers).
  4. Flows 024/025 and Mailroom MR-01/MR-02/MR-05 are confirmed deployed.
  5. Set the app ID and restart; point the DevCenter callback at `/c/ml/receive`.
  6. Turn on the switches on one pilot channel, watch, then widen.
- Backward compatibility window: no schema change and no change to existing channels. A previous Courier version has no route (404, which ML treats like 503) and ignores the `ml:*` keys, which stay intact until a version with the worker runs again.
- Rollback:
  - Per channel: turn the switches off. The webhook keeps answering 200 and the worker discards. This is preferred, because the ML topic stays active.
  - Whole feature: unset the app ID. The webhook answers 503 and ML redelivers, then holds notifications in `missed_feeds`. Only for short periods.
  - Code: deploy the previous version.
  - PR 1 can stay deployed in every case.
- Migration reversibility: no migration. Redis keys need no cleanup for a rollback; `doc.md` describes how to inspect and drain them.
