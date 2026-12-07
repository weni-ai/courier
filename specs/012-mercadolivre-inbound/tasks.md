---

description: "Task list for Mercado Livre inbound messages (post-sale and pre-sale)"
---

# Tasks: Mercado Livre Inbound Messages (Post-Sale and Pre-Sale)

**Input**: Design documents from `/specs/012-mercadolivre-inbound/`

**Prerequisites**: [plan.md](./plan.md), [spec.md](./spec.md), [research.md](./research.md), [data-model.md](./data-model.md), [contracts/](./contracts/), [quickstart.md](./quickstart.md)

**Tests**: requested by the spec's Test Strategy. In every phase, tests come before the implementation they cover and must fail first.

**Organization**: the spec has acceptance criteria (AC-01 to AC-08), not user stories, so tasks follow the plan's Delivery Sequence, as in spec 011. Phases 3 to 10 are labelled by the slice of behaviour they deliver:

| Label | Slice | Criteria |
|-------|-------|----------|
| `[WH]` | webhook | AC-05 (webhook part), AC-06 |
| `[WK]` | worker core | AC-04, AC-05 (channel part) |
| `[PS]` | post-sale | AC-01, AC-05 (post-sale part), AC-07 |
| `[AT]` | attachments | AC-08 |
| `[QA]` | pre-sale | AC-02, AC-03, AC-05 (pre-sale part) |

Each task also names the criterion it serves.

## Format: `- [ ] T### [P?] [Label?] Description with file path`, then a `Commit:` line

- **[P]**: can run in parallel (different files, no dependency on an incomplete task).
- **Commit:** the Conventional Commit subject (Principle VII: `feat`, `fix`, `docs`, `refactor`, `test`, `chore`; imperative; at most 50 characters; one logical change). A task marked **no commit** only verifies or happens outside this repository.
- All paths are relative to the repository root `courier/`.

## Scope guard (Principle XVI)

Only these paths may change:

- `handlers/mercadolivre/**` (new package);
- `backends/rapidpro/channel.go`, `backends/rapidpro/backend.go`, `backends/rapidpro/backend_test.go`;
- `config.go`, `log.go`, `log_test.go` (new), `server.go`, `server_test.go`;
- `handlers/test.go`, `metrics/metrics.go`, `cmd/courier/main.go`;
- `go.mod`, `go.sum`, `WENI-CHANGELOG.md`.

`backends/rapidpro/msg.go` (`downloadMediaToS3`), `queue/`, `utils/`, `channel_log.go`, `test.go` and other handlers are not touched.

## Names the tasks rely on

**Config**: `Config.MercadolivreAppID` (env `COURIER_MERCADOLIVRE_APP_ID`; `ezconf` derives it from the field name).

**Shared Go API**:

- `courier.HandleReceivedMsgBilling(s Server, msg Msg) error`;
- `metrics.SetMLInboundPending(count float64)`;
- `metrics.IncMLInboundOutcome(outcome string)`.

**Handler** (`handlers/mercadolivre`, type `handler` embedding `handlers.BaseHandler`):

- Construction and fields: `newHandler()` sets `workersEnabled: true`; tests build `&handler{BaseHandler: ..., workersEnabled: false}` through `newTestHandler()`. The field is not named `startWorkers` because Go forbids a field and a method with the same name. The `queue *inboundQueue` field is created in `Initialize` from `Backend().RedisPool()`. `courier.ChannelHandler` requires `SendMsg`; it returns a `failed` status with a channel log, because sending is out of scope.
- `notification.go`:
  - `type notification struct { Resource, UserID, Topic, ApplicationID string; Attempts int; Actions []string }`;
  - `parseNotification(body []byte) (*notification, error)`;
  - `(*notification).resourceID() (string, bool)`: the message ID, or the digits of `/questions/{id}`.
- `queue.go`:
  - `type queueItem struct { ID, Body, ReceivedOn, Lease string; Version, Attempts int }`;
  - `runScript(conn redis.Conn, timeout time.Duration, script *redis.Script, keysAndArgs ...interface{}) (interface{}, error)`;
  - `(*inboundQueue)`: `enqueue(body []byte, now time.Time) (string, error)`, `claim(now time.Time) (*queueItem, claimStatus, error)`, `complete(item *queueItem) error`, `reschedule(item *queueItem, due time.Time) error`, `deadLetter(item *queueItem, reason string, now time.Time) error`, `pendingCount() (int, error)`;
  - errors `errQueueFull`, `errLeaseLost`;
  - `retryDelay(attempts int, jitter float64) time.Duration`, where `jitter` is in [0,1).
- `reservation.go`:
  - `reservationKey(channelUUID courier.ChannelUUID, topic, resourceID string) string`;
  - `reserve(conn, key, itemID, lease string) (reserveResult, error)` with `reserveOK`, `reserveDone`, `reserveBusy`;
  - `confirm(conn, key, itemID, lease string) (bool, error)`, `release(conn, key, itemID, lease string) (bool, error)`.
- `api.go`:
  - `var apiBaseURL = "https://api.mercadolibre.com"`;
  - `(*handler).fetch(ctx context.Context, channel courier.Channel, token, path string, query url.Values) (*utils.RequestResponse, *courier.ChannelLog, fetchStatus, error)`;
  - `classifyStatus(rr *utils.RequestResponse, err error) fetchStatus` with `fetchOK`, `fetchRetry`, `fetchNotFound`, `fetchRejected`;
  - `redactAuthorization(rr *utils.RequestResponse) *utils.RequestResponse`.
- `media.go`: `attachmentURL(filename, site string) string`, `(*handler).BuildDownloadMediaRequest(ctx, b, channel, attachmentURL) (*http.Request, error)`.
- `worker.go`:
  - `type itemResult struct { outcome, reason string; delay time.Duration; msg courier.Msg; logs []*courier.ChannelLog; channel courier.Channel }`;
  - `(*handler).processNext(ctx context.Context, now time.Time) (bool, error)`: claims one item, processes it, finishes it, and returns false when nothing was due;
  - `(*handler).processItem(ctx context.Context, item *queueItem, now time.Time) itemResult`;
  - `(*handler).startWorkers()`, `(*handler).workerLoop(index int)`.
- `postsale.go`: `parseMLMessage(body []byte, messageID string) (*mlMessage, error)` (both shapes, research R2), `(*handler).processPostSale(...) itemResult`.
- `presale.go`: `(*handler).processPreSale(...) itemResult`.

**Constants** (`mercadolivre.go` unless noted). Every value comes from the spec:

- `maxNotificationBodyBytes = 16 * 1024`;
- `enqueueRedisTimeout = 200 * time.Millisecond`, `workerRedisTimeout = 2 * time.Second`;
- `inboundWorkersPerInstance = 4`, `emptyQueuePollInterval = time.Second`;
- `itemProcessingTimeout = 90 * time.Second`, `mlRequestTimeout = 10 * time.Second`;
- `itemLeaseDuration = 120 * time.Second`;
- `reservationLeaseDuration = 3 * time.Minute`, `reservationDoneTTL = 72 * time.Hour`, `reservationBusyRetryDelay = 15 * time.Second`;
- `maxItemAttempts = 12`, `retryBaseBackoff = 5 * time.Second`, `retryMaxBackoff = 30 * time.Minute`;
- `maxPendingItems = 100000`, `deadLetterMaxLength = 10000`;
- `tokenExpirySafetyMargin = 2 * time.Minute`;
- `redactedHeaderValue = "[REDACTED]"`;
- `pendingGaugeInterval = time.Minute`;
- `envelopeVersion = 1`;
- key names, config keys, topics, actions, statuses, metadata kinds, query parameters, the attachment path prefix and every regex.

**Outcomes**: `written`, `discarded`, `dropped`, `retry`, `dead_letter`. **Reasons**: exactly the strings in the spec's Flow and Failure Handling sections (for example `channel_not_found`, `oauth_status_needs_reconnect`, `post_sale_disabled`, `duplicate`, `token_expired`, `config_invalid`, `order_partial`, `provider_invalid_body`, `write_failed`, `lease_lost`, `confirm_failed`).

**Fake values in tests and fixtures**:

| Value | Used as |
|-------|---------|
| `123456789` | seller and channel address |
| `555666777` | buyer |
| `3037675074` | messaging agent, in `from.user_id` |
| `2069392825111111` | app ID |
| `test-ml-access-token` | access token |
| `MLB1234567890` | item ID |
| `13000000000` | question ID |
| `2000000000000001` | pack and order |
| `0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b` | message ID |

**Test helpers** (`handlers/mercadolivre/helpers_test.go`):

- `newTestHandler()`;
- `newMLChannel(overrides map[string]interface{}) *courier.MockChannel`, with config `access_token`, `expires_at` = now + 1 h in RFC 3339, `oauth_status=active`, `post_sale_enabled=true`, `pre_sale_enabled=true`;
- `newMLStub(t)`, an `httptest.Server` that serves `testdata/` per path, records every request, can override status, headers and delay per path, and fails the test when a `/messages/` read lacks `tag=post_sale` and `mark_as_read=false` or a `/questions/` request lacks `api_version=4` (AC-07). It sets `apiBaseURL` and restores it in `t.Cleanup`;
- `newTestServerWithChannel(t, backend, channel)`;
- `postNotification(t, s courier.Server, body string) *httptest.ResponseRecorder` through `s.Router()`;
- `faultyBackend` embedding `*courier.MockBackend`, with optional errors for `GetChannelByAddress`, `LookupMsgByExternalID` and `WriteMsg`.

---

## Phase 1: Setup

**Purpose**: baseline and the cross-repository dependency.

- [X] T001 On branch `feat/meli-msgs`, with local Postgres (`courier_test`) and Redis 3.2.4 (`docker run --rm -d -p 6379:6379 redis:3.2.4-alpine`, see [quickstart.md](./quickstart.md)), run `go test -p=1 ./... -count=1` and record that it is green before any change.
  Commit: **no commit**
  Result (2026-12-04): green for every package that does not need RabbitMQ, run with `TZ=UTC` as in CI. Locally, `TestServer`, `billing` and `templates` fail only because RabbitMQ is not running, and `TestContactLastSeen` fails outside UTC.

- [X] T002 In `weni-ai/gocommon`, outside this repository, open a PR from tag `v1.18.0-a1-staging` that:
  - adds `MercadoLivreScheme string = "mercadolivre"` to `urns/urns.go` and to `ValidSchemes`;
  - validates the path with `^[0-9]{1,20}$` in `URN.Validate`;
  - adds tests.

  Ask the owners for a tag on that line (research R1). Nothing in PR 2 can merge before it.
  Commit: **no commit** (gocommon: `feat: add mercadolivre URN scheme`)
  Result (2026-12-07): merged and released as a staging tag on that line that changes only `urns/urns.go` and `urns/urns_test.go`. goflow needs no change (research R1 outcome).

- [X] T003 For development only, point `go.mod` at a local checkout of the T002 branch with `replace github.com/nyaruka/gocommon => ../gocommon`. Never stage this line: before every commit until T049, `git diff --cached go.mod go.sum` must be empty.
  Commit: **no commit**
  Result: not needed. The T002 tag existed before the handler work, so `go.mod` points at it directly. The bump stays unstaged during PR 1 and is committed by T049, right after T012.

---

## Phase 2: Shared fixes (PR 1)

**Purpose**: the shared-code changes the handler depends on, each with its own test. They do not depend on gocommon and change nothing for existing channels, so PR 1 can merge and deploy first (plan, Delivery Sequence steps 1 to 5).

**Checkpoint**: `go test -p=1 ./backends/rapidpro/ . -count=1` is green and the T001 suite is still green.

- [X] T004 Add `TestChannelByAddressWaiters` to `BackendTestSuite` in `backends/rapidpro/backend_test.go`, using the package-internal `lockLoadChannelByAddress` and `unlockLoadChannelByAddress`:
  - **Uncached release**: lock an unknown address, start 5 goroutines calling `getChannelByAddress(ctx, "ML", addr)`, then unlock without caching. Every call returns within 2 s, `errors.Is(err, courier.ErrChannelNotFound)` is true, and `err.Error()` equals exactly `unable to find channel with type: ML and address: <addr>`.
  - **Cancelled context**: lock the address and call with a context cancelled after 50 ms; the call returns `context.Canceled` within 1 s.
  - **Regression**: a known address still resolves through the waiter path once the loader caches it.

  It must hang or fail before T005.
  Commit: `test: cover channel address waiter exits`

- [X] T005 Fix `getChannelByAddress` in `backends/rapidpro/channel.go`:
  - the waiter loop selects on `ctx.Done()` (returning `ctx.Err()`) and on the ticker, and stops the ticker on exit;
  - when the cache is still empty and `getChannelLoadByAddressLock(address)` no longer returns a lock, it leaves the loop and goes through the normal load path;
  - the not-found return uses a small unexported error type whose `Error()` keeps the current text and whose `Unwrap()` returns `courier.ErrChannelNotFound`.

  No other behaviour changes. Makes T004 pass.
  Commit: `fix: stop channel address waiters on miss`

- [X] T006 [P] Add `TestLookupMsgByExternalIDNotFound` to `BackendTestSuite` in `backends/rapidpro/backend_test.go`: an unknown external ID on a real channel returns `errors.Is(err, courier.ErrMsgNotFound)` and a nil message. `TestLookupMsgByExternalIDWithJSONBMetadata` stays green.
  Commit: `test: cover missing external id lookup`

- [X] T007 In `LookupMsgByExternalID` (`backends/rapidpro/backend.go`), map `sql.ErrNoRows` (checked with `errors.Is`) to `courier.ErrMsgNotFound`; other errors pass through. Makes T006 pass. `handlers/email` keeps working (it treats any error as "no parent").
  Commit: `fix: return ErrMsgNotFound on missing external id`

- [X] T008 [P] Create `log_test.go` (package `courier`) with `TestRequestLogsWithNilChannel`, using `github.com/sirupsen/logrus/hooks/test`: `LogRequestIgnored(r, nil, "x")` and `LogRequestHandled(r, nil, "x")` do not panic and emit one entry each, without a `channel_uuid` field, with `details` = `x`. With a `MockChannel`, `channel_uuid` is present. It panics before T009.
  Commit: `test: cover request logs without channel`

- [X] T009 In `log.go`, make `LogRequestIgnored` and `LogRequestHandled` add `channel_uuid` only when the channel is not nil, as `LogRequestError` already does. Messages and other fields stay the same. Makes T008 pass.
  Commit: `fix: allow nil channel in request logs`

- [X] T010 [P] Add `TestHandleReceivedMsgBilling` to `server_test.go`. A fake `billing.Client` records `SendAsync` calls, and `s.SetBilling(fake)` is set on a server built with `NewServer`. `HandleReceivedMsgBilling(s, msg)` on a `MockBackend` incoming message sends one message with routing key `billing.RoutingKeyCreate`, the channel UUID, the channel type and the external ID. Compile-fails before T011.
  Commit: `test: cover received message billing`

- [X] T011 In `server.go`, rename `handleBilling(s *server, msg Msg)` to the exported `HandleReceivedMsgBilling(s Server, msg Msg) error` with the same body (it only uses `s.Billing()`), add a doc comment, and make `channelHandleWrapper` call it. Makes T010 pass; `TestServer` stays green.
  Commit: `refactor: export received message billing`

- [X] T012 [P] Add `MercadolivreAppID string` with `help:"the Mercado Livre application ID that notifications must carry; empty keeps /c/ml/receive closed"` and no default to `config.go`. Set `config.MercadolivreAppID = "2069392825111111"` in `handlers.NewTestServer` (`handlers/test.go`), next to the Facebook and WhatsApp secrets.
  Commit: `feat: add Mercado Livre app ID config`

- [X] T013 Run `go test -p=1 ./... -count=1` and `go vet ./backends/rapidpro/ .`; both green. Open PR 1 naming [spec.md](./spec.md) and listing T004 to T012.
  Commit: **no commit**
  Result (2026-12-07): `go vet` is clean. The suite, run against PR 1's `go.mod`, is green except the root, `billing` and `templates` packages, which need RabbitMQ locally (same as T001). The new root tests pass with `-run 'TestRequestLogsWithNilChannel|TestHandleReceivedMsgBilling'`. Opening PR 1 is left to the author.

---

## Phase 3: Package foundation (PR 2 starts)

**Purpose**: constants, fixtures, registration and notification parsing. Everything else in the package depends on them.

**Checkpoint**: `go test -p=1 ./handlers/mercadolivre/ -run 'TestParseNotification|TestResourceID' -count=1` is green.

- [X] T014 Create `handlers/mercadolivre/mercadolivre.go`:
  - every constant in "Names the tasks rely on" above;
  - the `handler` type with `startWorkers bool` and `queue *inboundQueue`;
  - `newHandler()` built on `handlers.NewBaseHandlerWithParams(courier.ChannelType("ML"), "Mercado Livre", false)` with `startWorkers: true`;
  - `init()` with `courier.RegisterHandler(newHandler())`;
  - an `Initialize` that only calls `SetServer` for now.

  Add the blank import `_ "github.com/nyaruka/courier/handlers/mercadolivre"` to `cmd/courier/main.go` in alphabetical order.
  Commit: `feat: register Mercado Livre handler`

- [X] T015 [P] Create the fixtures under `handlers/mercadolivre/testdata/`, copied from the ML documentation examples and using the fake values above:

  | File | Content |
  |------|---------|
  | `notification_messages.json` | `user_id` as a number, `actions: ["created"]` |
  | `notification_questions.json` | `user_id` as a string |
  | `message_current.json` | `messages[]` shape, `from.user_id` = 3037675074, `message_resources` with `packs`, `site_id` = `MLB`, `message_attachments: null` |
  | `message_current_empty_pack.json` | `packs` entry with an empty `id`, plus an `orders` entry |
  | `message_legacy.json` | `message_id`, `text.plain`, `resource = "orders"`, `resource_id` |
  | `message_attachments.json` | four entries: two valid, one with `potential_security_threat: true`, one with `filename` `"../x"` |
  | `pack.json` | |
  | `order.json` | `buyer.id` 555666777, `buyer.nickname`, `seller.id` 123456789, `context.site` `MLB` |
  | `order_partial.json` | no `buyer`; the stub serves it as 206 with `X-Content-Missing: buyer` |
  | `question_unanswered.json` | `from.id`, `item_id` `MLB1234567890`, `seller_id`, `hold: false`, `suspected_spam: false` |
  | `question_buyer_id_only.json` | |
  | `user.json` | |

  Commit: `test: add Mercado Livre API fixtures`

- [X] T016 [P] Create `handlers/mercadolivre/notification_test.go` with:
  - `TestParseNotification` (table):
    - `user_id` as a number and as a string;
    - a large `application_id` keeps its precision (`json.Number`);
    - missing `resource`, `user_id`, `topic` or `attempts`;
    - wrong types;
    - `attempts` 0;
    - `user_id` with a letter, or 21 digits;
    - non-object JSON;
    - empty body.
  - `TestResourceID`:
    - `messages` + `0d5e...` → ok;
    - `messages` + `../x` → not ok;
    - `questions` + `/questions/13000000000` → `13000000000`;
    - `questions` + `/questions/abc` → not ok;
    - `questions` + `/questions/1/answers` → not ok.

  Rules are quoted from [data-model.md](./data-model.md#notification-webhook-body-untrusted): "`user_id` ... digits only, 1 to 20 characters", "`attempts` ... ≥ 1", "For `messages`: `^[A-Za-z0-9_-]{1,64}$`. For `questions`: `^/questions/([0-9]{1,20})$`".
  Commit: `test: cover ML notification parsing`

- [X] T017 Create `handlers/mercadolivre/notification.go` with the `notification` type, `parseNotification` (decoder with `UseNumber`, the IDs normalized to decimal strings) and `resourceID`, plus the topic, action and regex constants. Makes T016 pass.
  Commit: `feat: parse ML notifications`

---

## Phase 4: Queue and reservation

**Purpose**: the durable inbound queue and the idempotency reservation, on real Redis ([contracts/redis-keys.md](./contracts/redis-keys.md), research R6 and R7).

**Checkpoint**: `go test -p=1 ./handlers/mercadolivre/ -run 'TestQueue|TestRetryDelay|TestReservation' -count=1` is green against Redis 3.2.4.

- [X] T018 [P] Create `handlers/mercadolivre/queue_test.go`, using `courier.NewMockBackend().RedisPool()` (DB 0, flushed) and fixed `now` values. Tests:
  - `TestQueueEnqueueClaimComplete`: the envelope stored in `ml:inbound:items` has `v` = 1, the raw body, `attempts` 0 and an empty lease. The claim returns it with `attempts` 1 and a lease, and its score becomes `now + 120 s`. A second claim at the same `now` returns nothing. Complete removes it from both keys.
  - `TestQueueClaimOrder`: the item due first is claimed first; an item due in the future is not claimed.
  - `TestQueueFull`: with `maxPendingItems` lowered through a package-level test override, enqueue returns `errQueueFull`.
  - `TestQueueLeaseGuard`: complete, reschedule and dead-letter with a stale lease return `errLeaseLost` and change nothing.
  - `TestQueueReschedule`: the score becomes the given due time and the lease is cleared.
  - `TestQueueDeadLetter`: the item leaves both keys, and `ml:inbound:dead` holds the envelope with `last_reason` and `dead_on`. `LTRIM` keeps at most `deadLetterMaxLength` entries (overridden low).
  - `TestQueueClaimExhausted`: an item already at `maxItemAttempts` is moved to dead at claim time.
  - `TestQueueUnknownVersion`: an envelope with `v: 2` is re-scored to `now + lease`, unchanged, and reported as an unknown version.
  - `TestQueueLeaseExpiry`: an item claimed and never completed is claimed again at `now + 121 s` with `attempts` 2 and a new lease.
  - `TestRunScriptNoScript`: after `SCRIPT FLUSH`, `runScript` still works (`EVAL` fallback).
  - `TestRetryDelay`: attempt 1 → 5 s; it doubles; it is capped at 30 min; jitter 0 and 0.999 stay within [half, full].

  (AC-04)
  Commit: `test: cover ML inbound queue scripts`

- [X] T019 Create `handlers/mercadolivre/queue.go`:
  - the key constants and `inboundQueue{pool *redis.Pool}`;
  - `runScript` (`EVALSHA` through `redis.DoWithTimeout`, then `EVAL` on a `NOSCRIPT` error, research R7);
  - the five Lua scripts (`enqueue`, `claim`, `complete`, `reschedule`, `dead_letter`). They receive `now_ms` and never call `TIME`, use only Redis 3.2 commands plus `cjson`, and compare the lease before every change;
  - the methods, using `uuids.New()` for item IDs and leases;
  - `retryDelay`: `min(retryBaseBackoff × 2^(attempts−1), retryMaxBackoff)`, keeping half and randomizing the other half;
  - `pendingCount` (`ZCARD`).

  Every connection is taken per call and closed right after. Makes T018 pass.
  Commit: `feat: add durable ML inbound queue`

- [X] T020 [P] Create `handlers/mercadolivre/reservation_test.go` with `TestReservation`, on real Redis:
  - `reserve` on a new key → `reserveOK`, value `r:{item}:{lease}`, PTTL about 3 min;
  - the same item with a new lease → `reserveOK`, value updated (takeover after a crash, spec worker step 7);
  - another item → `reserveBusy`;
  - after `confirm` with the right value → `done` with PTTL about 72 h, and later reserves → `reserveDone`;
  - `confirm` and `release` with a wrong lease → `false` and unchanged;
  - `release` with the right lease deletes the key.
  - `TestReservationKey`: `ml:{uuid}:m:{id}` and `ml:{uuid}:q:{id}`.

  (AC-01, AC-02)
  Commit: `test: cover ML reservation scripts`

- [X] T021 Create `handlers/mercadolivre/reservation.go` with the key format, `reserve`, `confirm` and `release` as Lua compare-and-set scripts through `runScript`, using the `reservationLeaseDuration` and `reservationDoneTTL` constants. Makes T020 pass.
  Commit: `feat: add ML idempotency reservation`

---

## Phase 5: Webhook `[WH]` (AC-05 webhook part, AC-06)

**Goal**: `POST /c/ml/receive` validates, filters, enqueues and answers as in [contracts/webhook.md](./contracts/webhook.md), with no ML or database call.

**Independent test**: `go test -p=1 ./handlers/mercadolivre/ -run 'TestWebhook' -count=1`. Every case answers per the contract table, and the ML stub records zero requests.

- [X] T022 [P] [WH] Create `handlers/mercadolivre/helpers_test.go` with every helper listed in "Names the tasks rely on" (`newMLStub` asserts AC-07 on every request it receives).
  Commit: `test: add ML handler test helpers`

- [X] T023 [P] [WH] Create `handlers/mercadolivre/webhook_test.go`:
  - `TestWebhookAccepted` via `handlers.RunChannelTestCases` with `NoQueueErrorCheck` and `NoInvalidChannelCheck`, for both topics: 200 with `Accepted`. Afterwards `ml:inbound:items` holds exactly the posted body, and the ML stub recorded zero requests.
  - `TestWebhookIgnored` via `RunChannelTestCases`: 200 with `Ignored` and an empty queue for `actions: ["read"]`, topic `orders_v2`, `items`, `vis_leads`, a mismatched `application_id`, a missing `application_id`, and a bad resource for each topic.
  - `TestWebhookInvalid`: 400 for invalid JSON, a missing field, `user_id` `"12a"`, and a body of `maxNotificationBodyBytes + 1` bytes (research R8). Nothing queued.
  - `TestWebhookAppIDUnset`: a test server with `MercadolivreAppID = ""` answers 503 with `service unavailable` and queues nothing.
  - `TestWebhookEnqueueFailure`: a backend wrapper whose `RedisPool()` dials a closed port answers 503.
  - `TestWebhookQueueFull`: with `maxPendingItems` overridden to 1, the second post answers 503.
  - `TestWebhookLatency`: 200 sequential accepted posts, each under 500 ms. Label it in a comment as a guard against blocking work, not a load test.
  - `TestWebhookMethods`: GET on the route is not 200.

  (AC-05, AC-06)
  Commit: `test: cover ML webhook responses`

- [X] T024 [WH] Implement the webhook in `handlers/mercadolivre/mercadolivre.go`:
  - `GetChannel` reads `maxNotificationBodyBytes + 1` with `handlers.ReadBody`, rejects an oversize body, runs `parseNotification`, returns an error so the wrapper answers 400, and otherwise returns `(nil, nil)`.
  - The handler func, registered in `Initialize` as `s.AddHandlerRoute(h, http.MethodPost, "receive", h.receive)`, follows the spec webhook steps 2.1 to 2.6 in order, using `courier.WriteDataResponse` for `Accepted` and 503 and `courier.WriteIgnored` plus `courier.LogRequestIgnored(r, nil, reason)` for ignored requests.
  - It always returns `nil, nil` to the wrapper.
  - `Initialize` creates `h.queue` from `Backend().RedisPool()`, and starts workers only when `startWorkers` is true and the app ID is set (the worker loop comes in T033 and T034).
  - 503s are logged at error level with `comp=mercadolivre` and `reason`.

  Makes T023 pass.
  Commit: `feat: add ML notification webhook`

---

## Phase 6: ML client and media builder

**Purpose**: GET building, `Authorization` redaction, status mapping and the attachment download builder, each testable without the worker ([contracts/ml-api-reads.md](./contracts/ml-api-reads.md)).

**Checkpoint**: `go test -p=1 ./handlers/mercadolivre/ -run 'TestFetch|TestClassifyStatus|TestRedact|TestBuildDownloadMediaRequest|TestAttachmentURL' -count=1` is green.

- [X] T025 [P] Create `handlers/mercadolivre/api_test.go`:
  - `TestClassifyStatus` (table):
    - 200 → ok;
    - 206 without `X-Content-Missing` → ok;
    - 401, 429, 500, 503, a transport error and a context deadline → retry;
    - 404 → not found;
    - 400 and 403 → rejected.
  - `TestFetch` against `newMLStub`:
    - the request carries `Authorization: Bearer test-ml-access-token`, the Courier `User-Agent` and the exact query (`url.Values`);
    - the request context has a deadline of at most `mlRequestTimeout`;
    - the returned channel log has the description `Fetch ML Resource`, its request dump contains `Authorization: [REDACTED]` and never the token, and it carries `Fetch ML Resource Error` on failure.
  - `TestRedactAuthorization`: the original `RequestResponse` is not modified.

  (AC-04, AC-07)
  Commit: `test: cover ML API client`

- [X] T026 Create `handlers/mercadolivre/api.go` with `apiBaseURL`, `fetch` (builds the GET with `http.NewRequestWithContext` under a `mlRequestTimeout` child context, calls `utils.MakeHTTPRequest`, builds the log with `courier.NewChannelLogFromRR` from `redactAuthorization(rr)`), `classifyStatus` and `redactAuthorization`. Makes T025 pass.
  Commit: `feat: add ML API client with redaction`

- [X] T027 [P] Create `handlers/mercadolivre/media_test.go`:
  - `TestAttachmentURL`: `{apiBaseURL}/messages/attachments/471826944_ba20cdf4-26b4-4c21-a689-5eabe271ddb3.png?site_id=MLB&tag=post_sale`.
  - `TestBuildDownloadMediaRequest`:
    - an ML attachment URL → a GET whose context is the one passed in, with `Authorization: Bearer test-ml-access-token` and the `User-Agent`;
    - `https://evil.example/messages/attachments/x`, `{apiBaseURL}/orders/1` and an `apiBaseURL` prefix trick (`https://api.mercadolibre.com.evil.example/...`) → error and no request;
    - an empty `access_token` → error.

  (AC-08)
  Commit: `test: cover ML attachment download builder`

- [X] T028 Create `handlers/mercadolivre/media.go` with `attachmentURL` and `BuildDownloadMediaRequest`, which accepts only URLs whose parsed scheme and host equal `apiBaseURL` and whose path starts with `/messages/attachments/`, and uses the `filename` and `site` regex constants. Makes T027 pass.
  Commit: `feat: build authenticated ML media requests`

---

## Phase 7: Worker core `[WK]` (AC-04, AC-05 channel part)

**Goal**: claim, the channel, `oauth_status`, switch, reservation and token checks, outcome handling, dead-letter, logs, metrics and the worker loop. These steps run before any topic call, so they are testable before post-sale exists.

**Independent test**: `go test -p=1 ./handlers/mercadolivre/ -run 'TestWorker|TestInitializeStartsWorkers' -count=1`. The post-sale `TestWorker*` tests (T038) do not exist yet at this point.

- [X] T029 [P] [WK] Add the two series to `metrics/metrics.go`, following the file's `promauto` pattern:
  - gauge `ml_inbound_pending`, set through `SetMLInboundPending(count float64)`;
  - counter vector `ml_inbound_outcomes_total{outcome}`, incremented through `IncMLInboundOutcome(outcome string)`.
  Commit: `feat: add ML inbound metrics`

- [X] T030 [P] [WK] Create `handlers/mercadolivre/worker_test.go`. Items are posted through the router with `postNotification` and processed with `processNext(ctx, now)`.
  - `TestWorkerChannelChecks` (table): unknown seller (this is also the inactive-channel case, because the real lookup filters `is_active = true` and returns `ErrChannelNotFound`; `MockBackend` has no activity flag), `oauth_status` `needs_reconnect`, `post_sale_enabled` false, `pre_sale_enabled` false, and a `faultyBackend` returning `courier.ErrChannelWrongType`. Each is discarded with the exact reason, completed, holds no reservation, and the ML stub saw zero requests. A `faultyBackend` returning a plain DB error from `GetChannelByAddress` → retry, item rescheduled with `attempts` 1. (AC-04, AC-05)
  - `TestWorkerTokenChecks`: an empty `access_token` and an `expires_at` of `"not-a-date"` → retry `config_invalid` at error level. An `expires_at` within 2 min → retry `token_expired`. Each has zero ML requests, a released reservation and the item rescheduled. (AC-04)
  - `TestWorkerReservationOutcomes`: a pre-set `done` key → discard `duplicate` with zero ML requests. A key held by another item → retry with a due time exactly `now + reservationBusyRetryDelay`. (AC-01, AC-04)
  - `TestWorkerDeadLetter`: an item failing `token_expired` `maxItemAttempts` times (by advancing `now` past each due time) lands in `ml:inbound:dead` with `last_reason=token_expired`, and `handlers.CaptureLogs` holds an error entry with `item_id`, `ml_resource`, `topic`, `ml_user_id` and `attempts` and without the token. (AC-04)
  - `TestWorkerEnvelopeVersion`: a hand-written `v: 2` envelope is left in place and logged at error level.
  - `TestWorkerPanic`: a `faultyBackend` whose `GetChannelByAddress` panics → the item is rescheduled as a retry and `processNext` returns normally.
  - `TestWorkerLogsNoPII`: across the cases above, no entry contains the buyer ID, the token or the text.
  Commit: `test: cover ML worker core outcomes`

- [X] T031 [WK] Create `handlers/mercadolivre/worker.go` with `processNext` and `processItem`, implementing spec worker steps 1 to 8 and 12:
  - claim, `itemProcessingTimeout` and `recover`;
  - re-parse (`invalid_payload`);
  - `GetChannelByAddress` (`errors.Is` with `ErrChannelNotFound` or `ErrChannelWrongType` → discard `channel_not_found`);
  - `oauth_status`, the switch, `reserve` (busy → retry with `reservationBusyRetryDelay`) and the token check;
  - finishing the item: complete, reschedule with `retryDelay`, or dead-letter at `attempts >= maxItemAttempts`;
  - release on every non-write outcome after a successful reserve;
  - one logrus entry per item with the fields in the spec's Observability section;
  - `IncMLInboundOutcome`;
  - `WriteChannelLogs` for collected logs once the channel is known.

  The topic step dispatches to `processPostSale` and `processPreSale`, which return `retry` with reason `not_implemented` until T037 and T046 replace them, so that the package compiles. Makes T030 pass.
  Commit: `feat: add ML worker pipeline core`

- [X] T032 [P] [WK] Add `TestWorkerLoop` to `handlers/mercadolivre/worker_test.go`. A handler with `startWorkers` true on a test server whose `StopChan()` is closed after one item: `workerLoop` processes the queued item, exits within 2 s after the stop signal, and `WaitGroup().Wait()` returns. The pending gauge updater runs in only one loop (index 0).
  Commit: `test: cover ML worker loop shutdown`

- [X] T033 [WK] Implement `startWorkers` and `workerLoop` in `handlers/mercadolivre/worker.go`:
  - `inboundWorkersPerInstance` goroutines, each registered on `Server().WaitGroup()`, looping until `Server().StopChan()` closes;
  - sleep `emptyQueuePollInterval` when nothing is due, log and sleep on a Redis error;
  - loop 0 calls `SetMLInboundPending(pendingCount)` every `pendingGaugeInterval`.

  Makes T032 pass.
  Commit: `feat: run ML inbound workers`

- [X] T034 [WK] Make `Initialize` in `handlers/mercadolivre/mercadolivre.go` call `startWorkers()` when `h.startWorkers` is true and `Config().MercadolivreAppID` is set. Add `TestInitializeStartsWorkers` to `handlers/mercadolivre/worker_test.go`, with a handler whose `startWorkers` is true and a test server whose `StopChan()` is closed in `t.Cleanup`:
  - **app ID set**: an item enqueued directly with `h.queue.enqueue` is claimed within 3 s (`attempts` becomes 1, or the item is gone);
  - **app ID empty**: the same item is still in `ml:inbound:items` with `attempts` 0 after 3 s (no claim ever ran).

  Both observe Redis, not goroutine internals.
  Commit: `feat: start ML workers when app ID is set`

---

## Phase 8: Post-sale `[PS]` (AC-01, AC-05 post-sale part, AC-07)

**Goal**: a buyer message is written once, with the order's buyer, the right pack, `metadata.ml` and billing parity. The ML failure paths of the topic are covered here.

**Independent test**: `go test -p=1 ./handlers/mercadolivre/ -run 'TestPostSale|TestParseMLMessage|TestWorkerRetries|TestWorkerLeaseExpiry|TestWorkerConfirmFailure' -count=1`. It needs the gocommon scheme (T049).

- [X] T035 [P] [PS] Create `handlers/mercadolivre/postsale_test.go` with `TestParseMLMessage` (both shapes, research R2):
  - current shape: ID, text string, `message_date.received`, `message_moderation.status`, `message_resources`, `site_id`, `message_attachments`;
  - legacy shape: `message_id`, `text.plain`, `date_received`, `moderation.status`, `resource`/`resource_id`;
  - `messages[]` holding another ID → "not in response";
  - malformed JSON → error.
  Commit: `test: cover ML message parsing`

- [X] T036 [P] [PS] Add to `handlers/mercadolivre/postsale_test.go`. The written message is checked through `MockBackend` (queued messages, `GetLastContactName`), and `metadata.ml` is validated against [contracts/metadata-ml.schema.json](./contracts/metadata-ml.schema.json) through a small `jsonschema`-free assertion of every key and type.
  - `TestPostSaleConcurrentRedelivery`: post `notification_messages.json` 5 times with different `id`/`attempts`. Then run rounds: in each round, 4 goroutines call `processNext(ctx, now)` concurrently until none of them finds a due item; then advance `now` by `reservationBusyRetryDelay + 1 s`. Stop when the queue is empty, failing after 5 rounds. Items that met the reservation while it was held are rescheduled as `busy` and finish as `duplicate` in a later round, so the test does not count outcomes per round. Expect:
    - exactly 1 queued message, with URN `mercadolivre:555666777` (never 3037675074);
    - external ID equal to the ML message ID, text from the fixture, `ReceivedOn` from `message_date.received`, contact name the buyer nickname;
    - `metadata.ml` with `kind` `post_sale`, `pack_id` `2000000000000001`, `order_ids` `["2000000000000001"]`, `seller_id` `123456789`, `site_id` `MLB`, `item_id` and `question_id` null;
    - reservation `done`, queue empty, and every item other than the writer finished as `discarded` with reason `duplicate`;
    - channel logs `Fetch ML Resource` ×2 or ×3 plus `Message Received`, none containing the token;
    - one billing message through a fake `billing.Client`.

    Variants: `message_current_empty_pack.json` (pack = order ID, no `/packs` call) and `message_legacy.json`.
  - `TestPostSaleDiscards` (table): `from.user_id` = seller → `seller_echo`; moderation `rejected` / `pending_review`; status `read`; empty text and no attachments → `empty_text`; no pack and no order → `pack_not_resolved`; pack without orders → `pack_without_orders`; order without `buyer.id` (200) → `buyer_not_resolved`; ML 404 → `resource_not_found`. Each: no message, item completed, reservation released.
  - `TestPostSaleDrops`: order `seller.id` ≠ the address → drop `seller_mismatch`; ML 400 → `provider_rejected_400`; 200 with body `{` → `provider_invalid_body`. Each: error log, channel log, reservation released.
  - `TestPostSalePreWriteCheck`: `MockBackend.AddMsgByExternalID` seeded with the ML message ID → no new message, reservation `done`, outcome `duplicate`.

  (AC-01, AC-05, AC-07)
  Commit: `test: cover ML post-sale flow`

- [X] T037 [PS] Create `handlers/mercadolivre/postsale.go` with `mlMessage`, `parseMLMessage` and `processPostSale`, implementing spec post-sale steps 1 to 5, 7 and 8 (attachments come in T043):
  - `GET /messages/{id}` with `tag=post_sale&mark_as_read=false`;
  - the discards in order, then the pack and orders rules, `GET /packs/{id}` when needed, and `GET /orders/{first}`, where a 206 with `buyer` or `seller` in `X-Content-Missing` → retry `order_partial` (research R5);
  - the seller check, the URN through `urns.NewURNFromParts("mercadolivre", buyerID, "", nickname)`, and the metadata map with every key always present.

  Then complete spec worker steps 10 and 11 in `handlers/mercadolivre/worker.go`:
  - `LookupMsgByExternalID` (`ErrMsgNotFound` → continue; found → confirm and discard `duplicate`; other error → retry);
  - `NewIncomingMsg` with `WithExternalID`, `WithReceivedOn`, `WithContactName` and `WithMetadata`;
  - `WriteMsg` (error → retry `write_failed`), then on success `confirm`, the `msg received` log, `metrics.SetMsgReceiveByType`/`ByUUID`, the Librato gauge `courier.msg_receive_ML` and `courier.HandleReceivedMsgBilling(h.Server(), msg)`.

  Makes T035 and T036 pass.
  Commit: `feat: write ML post-sale messages`

- [X] T038 [PS] Add `TestWorkerRetries` (table) to `handlers/mercadolivre/worker_test.go`, using the post-sale path. Cases:
  - ML 500, 503, 429 and 401 on `/messages`;
  - `/orders` 206 with `X-Content-Missing: buyer` (`order_partial`);
  - a stub delay longer than a test context deadline (pass a context that expires in 100 ms, so there is no 10 s wait);
  - `MockBackend.SetErrorOnQueue(true)` (`write_failed`);
  - a `faultyBackend` failing `LookupMsgByExternalID` with a non-not-found error.

  Each: no message, the item still in `ml:inbound:pending` with `attempts` + 1 and a due time later than `now`, the reservation released. Then a clean run of the same item, at the due time, writes exactly once.

  Also add `TestWorkerConfirmFailure`. A `faultyBackend` whose `WriteMsg` delegates to `MockBackend.WriteMsg`, calls `AddMsgByExternalID(msg)` (the mock's `WriteMsg` does not feed `LookupMsgByExternalID`), and then overwrites the reservation key with another item's value, so `confirm` returns false. Expect:
  - one message written, the item completed (not retried);
  - a warning entry with `reason=confirm_failed` and `item_id`;
  - after the reservation key expires (delete it in the test), posting the same notification again and processing it gives no second message and outcome `duplicate` from the pre-write check.

  These tests should pass on top of T037; if they do not, fix `worker.go` within this task. (AC-01, AC-04)
  Commit: `test: cover ML post-sale retries`

- [X] T039 [PS] Add `TestWorkerLeaseExpiry` to `handlers/mercadolivre/worker_test.go`. Claim an item and reserve as that item, then drop it without finishing (simulated crash). At `now + 121 s`, `processNext` claims it again, takes over its own reservation without waiting (`reserveOK`, not busy) and writes once. (AC-04)
  Commit: `test: cover ML lease expiry takeover`

- [X] T040 [PS] Run `go test -p=1 -race -run 'ConcurrentRedelivery|LeaseExpiry' ./handlers/mercadolivre/...` locally: green, no race report (research R9).
  Commit: **no commit**
  Result (2026-12-04): green with `TZ=UTC`, no race report.

---

## Phase 9: Post-sale attachments `[AT]` (AC-08)

**Goal**: post-sale attachments become ML attachment URLs on the message; `WriteMsg` downloads them through `BuildDownloadMediaRequest`.

**Independent test**: `go test -p=1 ./handlers/mercadolivre/ -run 'TestPostSaleAttachments|TestBuildDownloadMediaRequest' -count=1`.

- [X] T041 [P] [AT] Add `TestPostSaleAttachments` to `handlers/mercadolivre/postsale_test.go`:
  - `message_attachments.json` (four entries) → the message carries exactly two URLs, `{apiBaseURL}/messages/attachments/{filename}?site_id=MLB&tag=post_sale`, in API order;
  - logs show `attachment_security_threat` and `attachment_invalid_id`, without `original_filename`;
  - empty text with one valid attachment → written with empty text;
  - empty text whose only attachment is flagged → discard `empty_text`;
  - a message without `site_id` uses the order's `context.site`;
  - neither present → the text is written without attachments and `attachment_site_unknown` is logged;
  - a legacy-shape `attachments` entry `{}` → skipped as `attachment_invalid_id`.

  (AC-08)
  Commit: `test: cover ML post-sale attachments`

- [X] T042 [P] [AT] Add a `write_failed` case to `TestWorkerRetries` in `handlers/mercadolivre/worker_test.go`: a `faultyBackend` whose `WriteMsg` returns an error when the message has attachments, as a download transport failure would. Expect a retry and the reservation released. (AC-08, AC-04)
  Commit: `test: cover ML attachment write retry`

- [X] T043 [AT] Implement spec post-sale step 6 in `handlers/mercadolivre/postsale.go`:
  - decode `message_attachments`, else `attachments`, into `{filename, potential_security_threat}`;
  - skip flagged entries, entries failing `^[A-Za-z0-9._-]{1,255}$` and entries with no site (each logged with its reason, `item_id` and `channel_uuid`);
  - `WithAttachment(attachmentURL(filename, site))` in API order;
  - apply the empty-text rule after the attachments are resolved.

  Makes T041 and T042 pass.
  Commit: `feat: attach ML post-sale media`

---

## Phase 10: Pre-sale `[QA]` (AC-02, AC-03, AC-05 pre-sale part)

**Goal**: an `UNANSWERED` question is written once, with `kind = pre_sale`, on the same URN as the buyer's post-sale messages.

**Independent test**: `go test -p=1 ./handlers/mercadolivre/ -run 'TestPreSale|TestSameBuyerAcrossTopics' -count=1`.

- [X] T044 [P] [QA] Create `handlers/mercadolivre/presale_test.go`:
  - `TestPreSaleConcurrentRedelivery`: 5 posts of `notification_questions.json`, processed with the same rounds as `TestPostSaleConcurrentRedelivery` (4 concurrent `processNext` calls per round, advancing `now` by `reservationBusyRetryDelay + 1 s` between rounds, until the queue is empty). Every non-writer item finishes as `duplicate`. Expect:
    - one message with URN `mercadolivre:555666777` and external ID `13000000000`;
    - `ReceivedOn` from `date_created`, contact name the `user.json` nickname;
    - `metadata.ml`: `kind` `pre_sale`, `question_id`, `item_id` `MLB1234567890`, `site_id` `MLB`, `order_ids` `[]`, the post-sale fields null;
    - the `/questions` request has `api_version=4`.

    Variants: buyer from `buyer_id` only; `/users` returning 500 (message written, nickname null, no retry, channel log present).
  - `TestPreSaleDiscards` (table): `ANSWERED`, `UNDER_REVIEW`, `BANNED`, `DELETED`, `DISABLED`, `CLOSED_UNANSWERED` and an unknown status → `question_<status>`; `hold: true` → `question_hold`; `suspected_spam: true` → `question_suspected_spam`; empty text → `empty_text`; no `from.id` and no `buyer_id` → `buyer_not_resolved`; 404 → `resource_not_found`. Each: no message, reservation released.
  - `TestPreSaleSellerMismatch`: `seller_id` ≠ the address → drop `seller_mismatch`.
  - `TestPreSalePII`: the fixture with `from.phone`, `from.email`, `first_name`, `last_name` → none of them in the URN, contact name, metadata or logs.
  - `TestPreSaleStateChange`: an `UNDER_REVIEW` item discarded, then a new notification for the same question returning `UNANSWERED` → written once (the reservation was released).

  (AC-02, AC-05)
  Commit: `test: cover ML pre-sale flow`

- [X] T045 [P] [QA] Add `TestSameBuyerAcrossTopics` to `handlers/mercadolivre/presale_test.go`: one post-sale and one pre-sale item for buyer 555666777 on one channel → both messages have URN `mercadolivre:555666777` and `MockBackend` holds a single contact for it. (AC-03)
  Commit: `test: cover same ML buyer across topics`

- [X] T046 [QA] Create `handlers/mercadolivre/presale.go` with `processPreSale`, implementing spec pre-sale steps 1 to 8:
  - `GET /questions/{id}?api_version=4`, the seller check, the status, `hold`, `suspected_spam` and empty-text discards;
  - the buyer from `from.id`, else `buyer_id`;
  - best-effort `GET /users/{id}` (any failure leaves the nickname null, keeps the channel log, never retries);
  - `site_id` from `^([A-Z]{3})[0-9]+$` on `item_id`;
  - metadata with every key present.

  It shares the pre-write check and write from T037. Replace the `not_implemented` placeholder. Makes T044 and T045 pass.
  Commit: `feat: write ML pre-sale questions`

---

## Phase 11: Polish and release

**Purpose**: the dependency bump, operator docs, the changelog and verification.

- [X] T047 [P] Create `handlers/mercadolivre/doc.md` in English. It covers:
  - the route, the `COURIER_MERCADOLIVRE_APP_ID` behaviour (unset → 503, no workers) and the config keys read from Flows 025;
  - the Redis keys from [contracts/redis-keys.md](./contracts/redis-keys.md);
  - how to inspect `ml:inbound:pending` and `ml:inbound:dead`;
  - the dead-letter re-drive: copy an entry with a new `id`, `attempts` 0, an empty `lease`, `HSET` + `ZADD` at now;
  - the outcome and reason vocabulary;
  - the inherited attachment limitation (no status check in `downloadMediaToS3`).
  Commit: `docs: add Mercado Livre handler notes`

- [X] T048 Audit `handlers/mercadolivre/*.go` against Principle XV and XVII:
  - no meaningful literal outside the constants;
  - comments only for ML quirks (`from.user_id` is the messaging agent, the pack fallback, the notification `id` changing per redelivery, the 206 header);
  - no commented-out code;
  - no topic placeholder left: `git grep -n not_implemented handlers/mercadolivre` prints nothing.

  Fix in place.
  Commit: `refactor: name remaining ML literals`

- [X] T049 Set `replace github.com/nyaruka/gocommon => github.com/weni-ai/gocommon <T002 tag>` in `go.mod`, run `go mod tidy` and check that `go.sum` changes only for gocommon. Then run `go test -p=1 ./... -count=1`. Because the T002 tag already exists, this commit lands right after T012 (PR 1 must not carry it), before Phase 3.
  Commit: `chore: bump gocommon for mercadolivre scheme`

- [X] T050 Add the `1.84.0` entry at the top of `WENI-CHANGELOG.md`, in the file's existing format. It lists:
  - the Mercado Livre inbound handler (post-sale messages with attachments, pre-sale questions, `POST /c/ml/receive`, `COURIER_MERCADOLIVRE_APP_ID`);
  - the `getChannelByAddress` waiter fix;
  - nil-safe request logs;
  - `LookupMsgByExternalID` returning `ErrMsgNotFound`.
  Commit: `docs: add 1.84.0 changelog entry`

- [X] T051 Run [quickstart.md](./quickstart.md) section 1:
  - `go test -p=1 ./...`;
  - `go vet ./handlers/mercadolivre/... ./backends/rapidpro/... .`;
  - `gofmt -l` on the touched paths (prints nothing);
  - the `-race` command.

  Then check:
  - `git diff main --stat` touches only the scope-guard paths;
  - `git grep -n "test-ml-access-token" -- ':!handlers/mercadolivre'` is empty;
  - no application log in the tests contains a buyer ID or text.

  Open PR 2 naming [spec.md](./spec.md).
  Result (2026-12-04):
  - every package is green except the root package, `billing` and `templates`, which need a local RabbitMQ; the root tests added by this feature pass when run on their own;
  - vet, gofmt and the `-race` command are clean;
  - the local `main` lags this branch, so the scope check diffed from the feature's first commit (`dd09e75f^`, excluding `specs/`): only scope-guard paths changed;
  - the token grep matches only this file's spec text;
  - `TestWorkerLogsNoPII` and `TestPreSalePII` cover the log check;
  - PR 2 is left to the maintainer.
  Commit: **no commit**

- [ ] T052 After the merge, run [quickstart.md](./quickstart.md) sections 2 and 3 in staging (local smoke check, then the pilot seller with the three buyer actions, the 30-minute watch and the rollback drill). Record the results in the PR.
  Commit: **no commit**

---

## Dependencies & Execution Order

### Phase dependencies

| Phase | Depends on | Notes |
|-------|------------|-------|
| 1 Setup | nothing | T002 runs in another repository and gates T049 |
| 2 Shared fixes (PR 1) | T001 | independent of gocommon; merge first |
| 3 Package foundation | T012 (config field), T014 | |
| 4 Queue and reservation | T017 | |
| 5 Webhook | Phases 3 and 4, T009 (nil-safe log), T012 | |
| 6 ML client and media | T014 | can run in parallel with Phases 4 and 5 |
| 7 Worker core | Phases 4, 5 and 6, T005 (waiter fix), T029 | |
| 8 Post-sale | Phase 7, T007 (`ErrMsgNotFound`), T011 (billing), gocommon scheme (T049) | |
| 9 Attachments | Phase 8, T028 | |
| 10 Pre-sale | Phase 8 (shared write path) | independent of Phase 9 |
| 11 Polish | Phases 8 to 10; T049 needs the T002 tag | |

### Slice dependencies

- **`[WH]` webhook**: usable alone. With the app ID unset in production it answers 503, so it can ship before the worker.
- **`[WK]` worker core**: needs `[WH]` to put items in the queue in tests.
- **`[PS]` post-sale**: needs `[WK]`.
- **`[AT]`** and **`[QA]`**: both need `[PS]` (shared write path) and are independent of each other.

### Within each phase

Test tasks first; they must fail, or fail to compile, before the implementation task that follows. Constants and types before the functions that use them. Commit after each task.

---

## Parallel Opportunities

- **Phase 2**:
  - the three test-then-fix pairs touch different files and can run side by side: T006 → T007 (`backend.go`), T008 → T009 (`log.go`), T010 → T011 (`server.go`);
  - T012 can run alongside them;
  - T004 and T005 share `backend_test.go` with T006, so run T006 after T004 or in a separate commit.
- **Phase 3**: T015 and T016 alongside T014.
- **Phases 4 and 6**: different files, so T018/T019, T020/T021, T025/T026 and T027/T028 can run as four parallel tracks after T017.
- **Phase 7**: T029 alongside T030.
- **Phases 9 and 10**: they can run in parallel once Phase 8 is done. T041 and T042 are in different files from T044 and T045.

### Parallel example: queue, reservation, API client and media tests

```bash
Task: "T018 Create handlers/mercadolivre/queue_test.go (queue scripts on real Redis)"
Task: "T020 Create handlers/mercadolivre/reservation_test.go (reservation scripts)"
Task: "T025 Create handlers/mercadolivre/api_test.go (status mapping, redaction)"
Task: "T027 Create handlers/mercadolivre/media_test.go (download builder host check)"
```

### Parallel example: attachments and pre-sale after post-sale

```bash
Task: "T041 Add TestPostSaleAttachments in handlers/mercadolivre/postsale_test.go"
Task: "T044 Create handlers/mercadolivre/presale_test.go"
```

---

## Implementation Strategy

### MVP

The smallest deployable increment with value is **PR 1** (Phase 2). It fixes a waiter hang that already affects FBA, IG, WAC and TPH, and changes nothing else.

The smallest increment that delivers the feature is **Phases 3 to 8**: webhook, worker core and post-sale text messages. Stop there and run the post-sale tests and `-race` (T040) before going further.

### Incremental delivery

1. PR 1 (T004 to T013): merge and deploy.
2. T049 (gocommon bump) is the first commit after PR 1. PR 2 is developed in the order of Phases 3 to 10, with each phase checkpoint green.
3. Then T050 and T051, and PR 2 merges.
4. Deploy `1.84.0` with the app ID unset, then follow the plan's Rollout and T052.

### Notes

- A task that changes a shared file names that file. Nothing outside the scope guard may change.
- If a test passes before its implementation task (other than T038 and T039, which are expected to pass on top of T037), the test is wrong; fix it before going on (Principle XIX).
- `downloadMediaToS3` is out of scope. Do not "fix" the status check or the builder fallback (research R4).
