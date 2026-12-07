# Research: Mercado Livre Inbound Messages

**Feature**: [spec.md](./spec.md) | **Plan**: [plan.md](./plan.md) | **Date**: 2026-12-04

Each entry resolves an unknown found while filling the Technical Context. R4 and R5 changed the spec; the spec records both under Clarifications.

## R1. The `mercadolivre` URN scheme does not exist in any gocommon release

- **Finding**: Courier pins `github.com/nyaruka/gocommon => github.com/weni-ai/gocommon v1.18.0-a1-staging`. No tag of `weni-ai/gocommon` (latest `v1.22.4-weni`) and no branch contains a `mercadolivre` scheme. `urns.NewURNFromParts` checks `ValidSchemes`, so Courier cannot build `mercadolivre:{buyer_id}` today, and no test that writes a message can pass.
- **Decision**: a gocommon change adds `MercadoLivreScheme = "mercadolivre"` to `ValidSchemes`, with path validation `^[0-9]{1,20}$` in `Validate`, on top of the `v1.18.0-a1-staging` commit. It ships as a new tag on that line (the gocommon owners pick the name, for example `v1.18.0-a2-staging`). Courier then changes only the `replace` line. Until the tag exists, a developer can point a local, uncommitted `replace` at a gocommon checkout. Steps that need the scheme cannot merge before the tag exists (Delivery Sequence, step 6).
- **Rationale**: a tag from the pinned commit brings in nothing except the scheme (Principle XVI). Mailroom and Flows must accept the same scheme, so it belongs in the shared library.
- **Alternatives considered**: moving to `v1.22.x` pulls in unrelated upstream changes and risks breaking other handlers. Defining the scheme only in Courier is impossible, because validation lives in gocommon and Mailroom reads the same URNs.
- **Outcome (2026-12-07)**:
  - **gocommon**: the change landed in `weni-ai/gocommon` as one commit on top of the pinned line, touching only `urns/urns.go` and `urns/urns_test.go`:
    - `MercadoLivreScheme` in `ValidSchemes`;
    - the `^[0-9]{1,20}$` case in `Validate`;
    - `TestMercadoLivreURNs` (valid IDs, display, 20-digit limit, non-digit and empty paths).

    A staging tag on that line carries it. A diff against `v1.18.0-a1-staging` shows only those two files. Courier's `replace` points at that tag, so no local `replace` was needed. `Normalize` (trim only) and `Format` need no change for a numeric path.
  - **goflow**: no change. It reads every scheme from `urns.ValidSchemes` at runtime:
    - `@urns.<scheme>` in `flows/urn.go`;
    - contact search in `contactql/visitor.go`;
    - the legacy expression context and the editor completion.

    So `@urns.mercadolivre` works as soon as the build's gocommon has the scheme, as happened with `instagram`, `teams` and `webchat`. goflow pins upstream `nyaruka/gocommon v1.15.1` without a `replace`; inside Mailroom, Mailroom's `replace` decides the gocommon version, so goflow needs no bump. Its scheme-listing tests (`flows/contact_test.go`, `flows/runs/run_test.go`) only change if goflow itself moves to that gocommon.
  - **Not covered by this feature**: `MsgIn` has no generic metadata, so `metadata.ml` is not available as `@input.*` in flows. Mailroom reads `metadata.ml` directly; exposing it to flows would be a separate goflow and Mailroom change.
  - **Mailroom** must move its gocommon `replace` to the same tag (MR-01) before ML contacts reach flows.

## R2. ML returns post-sale messages in two shapes

- **Finding**: the [post-sale messages page](https://developers.mercadolivre.com.br/pt-br/mensagens-post-venda) documents two answers for `GET /messages/{id}?tag=post_sale`:
  - **current**: `messages[]` with `id`, `text` (string), `message_date.received`, `message_moderation.status`, `message_attachments`, `message_resources`, `site_id`;
  - **legacy**: one object with `message_id`, `text.plain`, `date_received`, `moderation.status`, `attachments`, `resource`/`resource_id`, `site_id`.

  The page says a header selects the current shape but does not name it. `x-format-new` is documented for shipments and orders, not for messages.
- **Decision**: send no format header. The parser reads `text` as raw JSON (a string, or an object with `plain`), takes the message ID from `id`, else `message_id`, and takes moderation from `message_moderation.status`, else `moderation.status`. The received date comes from `message_date.received`, else `date_received`, and attachments from `message_attachments`, else `attachments`. Each shape has its own fixture in `testdata/`.
- **Rationale**: the spec already accepts both shapes (post-sale step 1 and the legacy `resource = "orders"` branch). An undocumented header could start or stop working without notice.
- **Alternatives considered**: sending `x-format-new: true` is undocumented for this endpoint. Parsing only the current shape would break on a legacy answer.

## R3. Attachment fields and download endpoint

- **Finding**: the Mercado Libre Global Selling docs for [post-sale messages](https://global-selling.mercadolibre.com/devsite/api-docs/messaging-after-sale-global-selling) and [pending messages](https://global-selling.mercadolibre.com/devsite/api-docs/pending-messages-gs) define `message_attachments[]` as `filename` (system-generated ID, for example `471826944_ba20cdf4-26b4-4c21-a689-5eabe271ddb3.png`), `original_filename`, `type` (MIME), `size`, `potential_security_threat` (bool) and `creation_date`. The download is `GET /messages/attachments/{filename}?tag=post_sale&site_id={site}` with the seller's Bearer token. A missing `site_id` returns 400. The legacy shape's `attachments` entries are not described (`[{}]` in the example).
- **Decision**: decode both lists with the same entry struct (`filename`, `potential_security_threat`). The spec's pattern `^[A-Za-z0-9._-]{1,255}$` accepts every documented `filename`. Legacy entries without a valid `filename` are skipped as `attachment_invalid_id`. `original_filename`, `type` and `size` are not read. `downloadMediaToS3` detects the MIME type from the body, then from the URL extension, and every ML `filename` has an extension.
- **Rationale**: the system ID is the only value the download needs. `original_filename` is user-controlled and would only reach the URL or the logs.
- **Alternatives considered**: using `type` for the stored MIME type is not possible, because `downloadMediaToS3` decides the MIME type itself and changing that is out of scope.

## R4. `downloadMediaToS3` does not fail on a builder error (spec corrected)

- **Finding**: `backends/rapidpro/msg.go:355-370`: when `BuildDownloadMediaRequest` returns an error, the backend logs it and builds `http.NewRequest(GET, mediaURL)` without context or credentials. It also never checks the response status.
- **Decision**: the spec no longer lists "builder error" as a retry cause. The worker builds every attachment URL itself and checks the token (worker step 8) before any read, so the builder can only error because of a defect. Even then, the fallback GET sends no token. An ML 401 body stored as the file is the inherited limitation the spec already records.
- **Rationale**: the spec has to describe what the shared code actually does. Changing the fallback would affect WhatsApp, WeChat, Rocket.Chat and Jiochat (Principle XVI).
- **Alternatives considered**: a builder that panics or blocks instead of returning an error makes the problem worse. A handler-side download before `WriteMsg` was rejected in Q1 ("store like the other channels").

## R5. `GET /orders/{id}` can answer 206 (spec corrected)

- **Finding**: the ML [orders page](https://developers.mercadolibre.com.ar/en_us/manage-sales) says orders may return HTTP 206 when some data could not be obtained, and lists the missing fields (`buyer`, `feedback`, `mediations`, `seller`, `shipping`) in `X-Content-Missing`. Under the spec's status mapping (2xx continue), a 206 without `buyer` would discard the message as `buyer_not_resolved`, and the event would be lost.
- **Decision**: a 206 whose `X-Content-Missing` lists `buyer` or `seller` is retried as `order_partial`. A 206 missing only other fields continues. The spec's post-sale step 5, failure table and AC-04 test row are updated.
- **Rationale**: the missing data is temporary on ML's side. Principle XI requires a retry for failures that could succeed on another attempt.
- **Alternatives considered**: always retrying a 206 is wasteful, because Courier only needs `buyer`, `seller` and `context`.

## R6. Lua scripts on Redis 3.2: time comes from the caller

- **Finding**: CI runs Redis 3.2.4. In 3.2, a script that calls `TIME` and then writes fails ("Write commands not allowed after non deterministic commands") unless it calls `redis.replicate_commands()`. That behaviour depends on the server version and replication mode.
- **Decision**: every queue and reservation script receives `now_ms` as an argument from the worker clock and never calls `TIME`. A claim selects `ZRANGEBYSCORE pending -inf now_ms LIMIT 0 1`, then re-scores the item to `now_ms + lease_ms`.
- **Rationale**: the scripts stay deterministic and the tests can control time. Clock skew between Courier instances (NTP, under a second) is negligible next to the 120 s lease and the 5 s minimum backoff.
- **Alternatives considered**: `redis.replicate_commands()` would make correctness depend on server configuration. Running the claim without a script, as separate commands, would not be atomic (Principle X).

## R7. Running scripts with a timeout in redigo v2.0.0

- **Finding**: `redis.Script.Do` uses `c.Do`, which has no timeout. `redis.DoWithTimeout` works on pooled connections (`activeConn` implements `ConnWithTimeout`) but bounds only the read.
- **Decision**: one helper in `queue.go`, `runScript(conn, timeout, script, keysAndArgs...)`, does what `Script.Do` does: `EVALSHA` with `script.Hash()`, then `EVAL` on `NOSCRIPT`. Both calls go through `redis.DoWithTimeout`. Webhook calls use `enqueueRedisTimeout`; worker calls use `workerRedisTimeout`.
- **Rationale**: Principle X requires an explicit timeout on every Redis call. Writes are a few hundred bytes, so the unbounded write phase is negligible, and the spec already records that limit for pool acquisition.
- **Alternatives considered**: a pool with its own dialer timeouts is a second Redis pool inside a handler, which Principle XVIII forbids. Changing the backend pool dialer affects every component.

## R8. Body size check without silent truncation

- **Finding**: `handlers.ReadBody(r, limit)` truncates silently at `limit`.
- **Decision**: `GetChannel` reads `maxNotificationBodyBytes + 1` bytes and rejects the request with 400 (`body too large`) when it got more than `maxNotificationBodyBytes`. A body within the cap goes on to the JSON checks.
- **Rationale**: the rejection reason is explicit (Principle XV). Today a truncated body happens to fail JSON parsing, but the error message would be misleading.
- **Alternatives considered**: relying on the JSON parse failure works by accident, with no clear reason in the log.

## R9. Test harness constraints

- **Finding**:
  - `MockBackend.WriteMsg` stores messages as they are, without downloading attachments, so tests see the ML attachment URLs.
  - `queueMsgs` and `contacts` are written without a mutex.
  - `MockBackend` uses Redis DB 0 and flushes it in `NewMockBackend`.
  - `RunChannelTestCases` calls `Initialize` on a server that is never started.
  - `handlers.CaptureLogs` exists for log assertions.
  - CI runs `go test -p=1` without `-race`.
- **Decision**:
  - Tests build the handler with `startWorkers = false` and call `processNext` directly.
  - The concurrent tests (AC-01, AC-02) call `processNext` from 4 goroutines. Only the reservation winner reaches `WriteMsg`, so the mutex-free mock map is written once. A broken reservation shows up as more than one message or a data race when run locally with `-race`, which the quickstart lists.
  - The ML server is an `httptest.Server` that records every request and asserts the fixed query parameters.
  - Failures are injected with thin wrappers that embed `*courier.MockBackend` and override one method each.
- **Rationale**: real Redis, the real router and the real worker path, with no stub of the mechanism under test (Principle XIX).
- **Alternatives considered**: running the worker goroutines in tests makes assertions depend on timing. Adding a mutex to `MockBackend` is a shared test-code change the feature does not need.

## R10. Billing and metrics parity

- **Finding**: `handleBilling(s *server, msg Msg)` only uses `s.Billing()`, which the `Server` interface exposes. The HTTP wrapper also emits the Librato gauge `courier.msg_receive_<type>` and the Prometheus `SetMsgReceiveByType`/`ByUUID` series.
- **Decision**: export `HandleReceivedMsgBilling(s Server, msg Msg) error` with the same body, and have the wrapper call it. After each write, the worker emits the same Librato gauge and Prometheus series as the wrapper, timed from the claim of the item.
- **Rationale**: a message written by the worker shows up in the same dashboards and billing stream as any other inbound message.
- **Alternatives considered**: copying the billing body into the handler would give the billing payload two sources of truth (Principle XVIII).
