# Engineering Specification: Mercado Livre Inbound Messages (Post-Sale and Pre-Sale)

**Repository**: courier (weni-ai/courier) — backend

**Feature Branch**: `feat/meli-msgs`

**Created**: 2026-12-04

**Status**: Draft (no open questions; Q1 answered on 2026-12-04, see Clarifications)

**Engineering sources (treated as true, not a Product Spec)**: "Integração Mercado Livre — desenho técnico e tasks" (tasks CO-01, CO-02, CO-03 for reads, CO-04, CO-05, CO-08 and the inbound half of CO-10); Flows [weni-ai/flows#940](https://github.com/weni-ai/flows/pull/940) (`specs/024-mercadolivre-channel`); Flows branch [`feat/meli-oauth`](https://github.com/weni-ai/flows/tree/feat/meli-oauth) (`specs/025-mercadolivre-oauth-claim`, `contracts/claim-and-config.md`); Mercado Livre docs [Receba notificações](https://developers.mercadolivre.com.br/pt-br/produto-receba-notificacoes), [Mensagens pós-venda](https://developers.mercadolivre.com.br/pt-br/mensagens-post-venda), [Perguntas e respostas](https://developers.mercadolivre.com.br/pt-br/gerenciamento-perguntas-respostas).

## Origin Without Product Spec

- Product Spec: none
- Problem: Courier has no Mercado Livre (ML) handler, so buyer messages in the post-sale order chat (topic `messages`) and public pre-sale questions on a listing (topic `questions`) never reach the inbox. ML sends every seller's notifications to one callback per application, carries no text, buyer or order in the notification, and demands HTTP 200 within 500 ms, so the content can only be fetched from the ML API after the request is acknowledged.
- Acceptance criteria:
  - **AC-01**: A valid post-sale message is written exactly once, with the URN of the right buyer (`buyer.id` of the order, never `from.user_id`) and the right `pack_id` in metadata, including when the same notification arrives many times at once (same `resource`, different `attempts` and notification `id`, parallel workers).
  - **AC-02**: An `UNANSWERED` pre-sale question is written exactly once, with the URN of the right buyer, `kind = pre_sale`, `question_id` and `item_id` in metadata, including under concurrent redelivery.
  - **AC-03**: The same buyer in post-sale and pre-sale lands on the same URN `mercadolivre:{buyer_id}`.
  - **AC-04**: A failure before the message is written (ML API timeout or 5xx, 429, 401 or an expired token, a Redis or database error) does not lose the event: it goes back to the queue and is processed again later, with an attempt cap and backoff. An item that exhausts its attempts is logged with its resource and kept in a dead-letter list.
  - **AC-05**: None of these produces an inbox message, and the webhook answers 200 for all of them: post-sale `read`, seller echo, `pending_review`, `rejected`; pre-sale `ANSWERED` (including the notification of our own answer), `UNDER_REVIEW`, `BANNED`, `DELETED`, `DISABLED`, `CLOSED_UNANSWERED`; both topics: unknown seller, topic switch off, channel in `needs_reconnect`, topic out of scope.
  - **AC-06**: The webhook answers 200 within 500 ms and makes no ML API call during the request.
  - **AC-07**: No read performed by Courier marks a conversation as read in ML.
  - **AC-08**: A post-sale message with attachments is written with each attachment stored the way other channels store inbound media (downloaded by `WriteMsg` into Courier's media storage, request authenticated with the channel token), including a message whose text is empty. An attachment ML flags as a potential security threat is not stored.

## Clarifications

### Session 2026-12-04

- Planning finding (2026-12-04): ML documents that `GET /orders/{id}` can answer 206 with the missing fields in `X-Content-Missing`. A 206 missing `buyer` or `seller` is now retried (`order_partial`) instead of discarding the message as `buyer_not_resolved`.
- Planning finding (2026-12-04): `downloadMediaToS3` does not fail on a `BuildDownloadMediaRequest` error; it falls back to an unauthenticated GET. The failure table no longer lists "builder error" as a retry cause.
- Planning finding (2026-12-04): after a crash, the re-claimed item found its own reservation (old lease) and waited up to 3 minutes as `busy`. The reservation now lets the same item take it over under the new lease.

- Q: A post-sale message with empty text and attachments is not discarded by the source, but attachments were listed under CO-07 (out of scope). What does Courier write? → A: Store the attachments normally, as other channels do. Inbound post-sale attachments move into this spec; outbound attachments stay in CO-06/CO-07. A message with empty text and at least one stored attachment is written; empty text with no storable attachment is discarded.

## Scope in This Repository

**This repository implements**:

- `handlers/mercadolivre/` (new package, channel type `ML`, route `POST /c/ml/receive` without channel UUID):
  - the webhook: payload validation, `application_id` check, cheap filters, durable enqueue, response;
  - a Redis-backed inbound queue with lease, backoff, attempt cap and dead-letter list;
  - the worker pool started by the handler: channel resolution, `oauth_status` and switch checks, atomic idempotency reservation, ML API reads, post-sale and pre-sale classification, message write with `metadata.ml`, channel logs, billing parity;
  - inbound post-sale attachments: each attachment becomes an ML attachment URL on the message, and the handler implements `courier.MediaDownloadRequestBuilder` so `WriteMsg` downloads it with the channel's Bearer token and stores it like any other channel's media;
  - `doc.md` with the queue keys, the dead-letter re-drive procedure and the config contract read from Flows.
- `config.go`: `MercadolivreAppID` (`COURIER_MERCADOLIVRE_APP_ID`; `ezconf` derives the variable from the field name, so `MercadoLivreAppID` would read `COURIER_MERCADO_LIVRE_APP_ID`).
- `log.go`: `LogRequestIgnored` and `LogRequestHandled` become nil-channel safe, the way `LogRequestError` already is.
- `server.go`: `handleBilling` is exposed as `HandleReceivedMsgBilling(Server, Msg)` so the worker bills received messages the same way the HTTP wrapper does; the wrapper calls the exported function, with no behaviour change.
- `backends/rapidpro/channel.go`: the waiter loop in `getChannelByAddress` stops waiting when the concurrent load finishes without caching a channel or when `ctx` is done, and the not-found error wraps `courier.ErrChannelNotFound` (message text unchanged).
- `backends/rapidpro/backend.go`: `LookupMsgByExternalID` returns `courier.ErrMsgNotFound` instead of `sql.ErrNoRows` when nothing matches (same mapping as `GetLastMsgByContactURN`).
- `handlers/test.go`: `NewTestServer` sets a fake `MercadolivreAppID`, as it already does for the Facebook and WhatsApp secrets.
- `metrics/metrics.go`: registers the `ml_inbound_pending` gauge and the `ml_inbound_outcomes_total{outcome}` counter (additive, existing `promauto` pattern).
- `cmd/courier/main.go`: blank import of `handlers/mercadolivre`, the standard registration every handler has.
- `go.mod`/`go.sum`: bump the `github.com/nyaruka/gocommon` replace to the `weni-ai/gocommon` release that adds the `mercadolivre` scheme.
- `WENI-CHANGELOG.md`: entry `1.84.0`.

**Out of scope here**:

- Post-sale send (CO-06) and pre-sale answer (`POST /answers` with the `UNANSWERED` check, outbound half of CO-10).
- Outbound attachments (CO-06/CO-07); the `missed_feeds` job (CO-09). Inbound attachments are in scope (Clarifications, Q1).
- Context enrichment for the agent (item title, attributes, description, shipment status).
- Token renewal (RP-04) and any write to `oauth_status`; Courier only reads the config.
- OAuth claim, switch screens, contact fields and copying metadata to outbound (Flows and Mailroom).
- Not triggering the Live Desk handoff for `pre_sale` (MR-05, Mailroom).
- `WriteContactLastSeen` for ML contacts (only three handlers call it today; not asked for).

**Depends on**:

- **gocommon**: the `mercadolivre` scheme with an all-digits path, same text as Flows. Courier cannot build the URN until that release exists and the replace in `go.mod` points at it.
- **Flows** spec 024 (channel type `ML`, address = `seller_id`, partial unique constraint `channels_channel_ml_active_address_uniq`, URN scheme) and spec 025 (config keys below). End-to-end tests with the switches on need RP-05; before that, tests set `post_sale_enabled` / `pre_sale_enabled` directly in the config.
- **RP-04** (token refresh job): refreshes `access_token` at least `tokenExpirySafetyMargin + localTTL` (2 + 5 = 7 minutes) before `expires_at`, so a Courier instance holding a cached config never sees a gap; writes `oauth_status = needs_reconnect` when the grant is gone.
- **Mailroom** (MR-01, MR-02, MR-05): accepts channel type `ML`, passes `metadata.ml` through untouched and uses `ml.kind` to tell post-sale from pre-sale. The format of the `ml_order_ids` contact field is agreed with Mailroom; in Courier `ml.order_ids` is an array of strings.
- **DevCenter application** (FND-01): callback `https://<courier-domain>/c/ml/receive`; subscribes to `messages` (filter `created`) and `questions`, not to `vis_leads` nor `items`.
- **CO-10** (future outbound answer): the outgoing answer MUST NOT reuse the `question_id` as its `external_id` on the same channel, because the pre-write check below looks up inbound duplicates by `external_id` on the channel.

## Current State

- No `mercadolivre` handler exists. `urns.ValidSchemes` in `github.com/weni-ai/gocommon v1.18.0-a1-staging` (`urns/urns.go`, line 85) has no `mercadolivre` scheme.
- `server.go:431` `AddHandlerRoute` builds `/{type}` without the UUID segment when `UseChannelRouteUUID()` is false. `handlers/base.go:26` `NewBaseHandlerWithParams(..., false)` sets that flag; `handlers/telephony/telephony.go:32` is an example.
- `server.go:299` `channelHandleWrapper` calls `handler.GetChannel` first. On error it writes `WriteError` (HTTP 400) and returns without touching the channel. After the handler, `channel.UUID()` is called on the error path (line 367) and in the panic recovery (line 350), so a handler that returns an error, or panics, with a nil channel crashes the wrapper. The channel-log block (line 373) already checks `channel != nil`. Received messages get `LogMsgReceived`, a channel log, Librato/Prometheus metrics and `handleBilling` (line 402), all inside the HTTP request.
- `handlers/facebookapp/facebookapp.go:852` resolves the channel from the payload with `GetChannelByAddress` and already returns `(nil, nil)` from `GetChannel` for the GET verification request.
- `handlers/facebook/facebook.go` acknowledges before processing with `go func()`, which is not durable.
- `backends/rapidpro/channel.go:203` `getChannelByAddress`: in-process cache keyed by address only (5-minute `localTTL`, line 164), a per-address load lock, and a waiter loop (lines 214-228) that polls the cache every 200 ms until a channel appears. If the concurrent load ends without caching one (unknown address, or a DB error with nothing cached), the waiters loop forever, and the loop ignores `ctx`. The not-found error is a plain `fmt.Errorf` (line 241), so callers cannot tell it from a DB error. The SQL (line 316) filters `is_active = true` but not `channel_type`; the type is checked after the read (`ErrChannelWrongType`).
- `backends/rapidpro/msg.go` deduplication: `checkMsgSeen`/`writeMsgSeen` (4-second window, same URN and text) runs inside `NewIncomingMsg`; `checkExternalIDSeen`/`writeExternalIDSeen` (24-hour hash keyed by `channel_uuid:urn_identity|external_id`, compares text) reads and writes in separate steps, so two workers can both pass. Neither is an atomic reservation.
- `backends/rapidpro/msg.go:56` `writeMsg` first downloads every attachment starting with `http` through `downloadMediaToS3` (line 343) and replaces it with `mime:storage-url`; a download error makes `WriteMsg` return the error before anything is written. It then writes to Postgres and, on failure, to the spool; it returns nil when the spool write succeeds.
- `backends/rapidpro/msg.go:351` `downloadMediaToS3` asks the channel's handler for a request when it implements `courier.MediaDownloadRequestBuilder` (`handler.go:37`); if the builder returns an error it logs it and falls back to an unauthenticated GET. It uses the shared client (60 s timeout) and does not check the HTTP status, so an error body would be stored as the file. `handlers/whatsapp/whatsapp.go:434`, `handlers/wechat/wechat.go:318`, `handlers/rocketchat/rocketchat.go:92` and `handlers/jiochat/jiochat.go:309` are existing builders that add credentials.
- `backends/rapidpro/backend.go:1070` `LookupMsgByExternalID` → `GetMsgByExternalID` (`WHERE channel_id = $1 AND external_id = $2 ... LIMIT 1`) returns `sql.ErrNoRows` when nothing matches. The same predicate drives status updates by external ID (`status.go:187`), a hot path in production.
- `queue/queue.go`: `PopFromQueue` removes the item from the sorted set inside the Lua script (`zremrangebyrank`), and `MarkComplete` only decrements a worker counter. An item popped by a worker that dies is lost, and values are JSON arrays split per pop. It does not meet "an unconfirmed item goes back to the queue", so it is not reused.
- `backends/rapidpro/backend.go:788` Redis pool: `MaxActive: 8`, `Wait: true`, connections dialed without read/write timeouts. `redis.DoWithTimeout` is available in the pinned `redigo v2.0.0+incompatible`. CI runs Redis `3.2.4` (`.github/workflows/ci.yml`), so `LMOVE`, `ZPOPMIN` and `ZADD GT/LT` are not available; `SET NX PX`, `HSETNX`, `ZADD`, `ZRANGEBYSCORE` and Lua with `cjson` are.
- `log.go:53` `LogRequestIgnored` and `log.go:63` `LogRequestHandled` call `channel.UUID()` without a nil check; `LogRequestError` (line 73) has one. `LogMsgReceived` (line 28) logs `msg_urn` and `msg_text` and takes an `*http.Request`.
- `channel_log.go:56` `NewChannelLogFromRR` stores the request dump as is, including `Authorization`.
- `utils/http.go:57` `MakeHTTPRequest` uses the shared client (60 s timeout) and returns a `RequestResponse` even on error; `shouldRetryTransient` (line 279) does not retry HTTP 500.
- `server.go:100` `Start` starts the backend, then `initializeChannelHandlers` (handlers' `Initialize`), then the HTTP server. `Stop` closes `StopChan()` and waits on `WaitGroup()`; `spool.go:46` is the pattern for a background loop tied to both.
- `handlers/test.go:224` `NewTestServer` builds the config with fake provider secrets; `RunChannelTestCases` (line 467) calls `handler.Initialize(s)` on a server that is never started or stopped, and for valid cases also checks "unable to queue message" and "channel not found" unless `NoQueueErrorCheck` is set. `courier.MockBackend` (`test.go:107`) uses a real Redis (`REDIS_HOST`, DB 0, flushed on creation).
- `specs/011-externalv2-oauth2-refresh/spec.md` is the nearest precedent for `Authorization` redaction in a handler's own channel logs and for the service-wide peak proxy.

## Technical Approach

### Components Affected

| Component | Change | Why |
|-----------|--------|-----|
| `handlers/mercadolivre/mercadolivre.go` | new | Handler registration (`ML`, "Mercado Livre", route without UUID), `GetChannel`, the webhook, worker start/stop. |
| `handlers/mercadolivre/notification.go` | new | Notification envelope parse and validation (`user_id` number or string, `resource` formats, topics, actions). Shared by webhook and worker. |
| `handlers/mercadolivre/queue.go` | new | Redis inbound queue: enqueue, claim with lease, complete, retry with backoff, dead-letter; Lua scripts compatible with Redis 3.2. |
| `handlers/mercadolivre/reservation.go` | new | Atomic idempotency reservation: reserve, confirm, release (Lua compare-and-set on a lease token). |
| `handlers/mercadolivre/worker.go` | new | Worker pool loop, per-item processing pipeline, outcome handling, logs, metrics, billing. |
| `handlers/mercadolivre/api.go` | new | ML API client: request building with fixed query parameters, `Authorization` redaction for channel logs, status classification. |
| `handlers/mercadolivre/media.go` | new | Attachment URL building and `BuildDownloadMediaRequest` (Bearer token only for ML attachment URLs). |
| `handlers/mercadolivre/postsale.go`, `presale.go` | new | Topic-specific fetch, classification and metadata. |
| `handlers/mercadolivre/doc.md` | new | Operator notes: keys, dead-letter re-drive, config contract. |
| `handlers/mercadolivre/*_test.go`, `handlers/mercadolivre/testdata/` | new | Flow, worker and unit tests; ML API fixtures copied from the documentation examples. |
| `config.go` | modified | `MercadolivreAppID string` (no default). |
| `log.go` | modified | Nil-channel check in `LogRequestIgnored` and `LogRequestHandled`. |
| `server.go` | modified | `handleBilling` → exported `HandleReceivedMsgBilling(s Server, msg Msg)`; the wrapper calls it. |
| `backends/rapidpro/channel.go` | modified | Waiter loop exit and `ErrChannelNotFound` wrapping in `getChannelByAddress`. |
| `backends/rapidpro/backend.go` | modified | `LookupMsgByExternalID` maps `sql.ErrNoRows` to `courier.ErrMsgNotFound`. |
| `handlers/test.go` | modified | `NewTestServer` sets `MercadolivreAppID`. |
| `metrics/metrics.go` | modified | `ml_inbound_pending` gauge and `ml_inbound_outcomes_total` counter. |
| `cmd/courier/main.go` | modified | Blank import of `handlers/mercadolivre`, as for every handler, so `init()` registers it. |
| `go.mod`, `go.sum` | modified | gocommon replace bump for the `mercadolivre` scheme. |
| `WENI-CHANGELOG.md` | modified | `1.84.0` entry. |

### Flow

**Webhook (`POST /c/ml/receive`)**

1. `GetChannel` reads the body (`handlers.ReadBody` with `maxNotificationBodyBytes + 1`, so a body over `maxNotificationBodyBytes = 16 KiB` is rejected as too large instead of silently truncated; body restored for the handler) and validates it: JSON object with non-empty `resource` (string), `user_id` (JSON number or string, digits only, 1 to 20 characters), non-empty `topic` (string) and `attempts` (integer ≥ 1). On failure it returns an error, so the wrapper answers 400 without touching a channel. Otherwise it returns `(nil, nil)`: the channel is resolved only in the worker (see Implementation Decisions).
2. The handler, which never returns an error and always writes its own response:
   1. `COURIER_MERCADOLIVRE_APP_ID` empty: answer 503 and log at error level (deny by default; ML redelivers and later keeps the notification in `missed_feeds`).
   2. `application_id` missing or different from the configured app ID (compared as decimal strings, decoded with `json.Number` to keep precision): answer 200 ignored, log `reason=application_mismatch`.
   3. `topic` not in {`messages`, `questions`}: 200 ignored, `reason=topic_out_of_scope`.
   4. `messages` whose `actions` does not contain `created` (for example only `read`): 200 ignored, `reason=action_not_created`.
   5. `resource` not matching the topic format (`messages`: `^[A-Za-z0-9_-]{1,64}$`; `questions`: `^/questions/([0-9]{1,20})$`): 200 ignored, `reason=invalid_resource`.
   6. Enqueue the raw body (Redis, `enqueueRedisTimeout = 200 ms`). Success: 200 `Accepted`. Queue at `maxPendingItems`: 503, `reason=queue_full`. Redis error or timeout: 503, `reason=enqueue_failed`. Only these 503s leave ML without a 200.
3. Ignored requests are logged through `courier.LogRequestIgnored(r, nil, reason)` (nil-safe after this change, same format as every handler). No ML API call and no database query happen in the request.

**Worker (per item)**

Started by `Initialize` when the app ID is configured: `inboundWorkersPerInstance = 4` goroutines per Courier instance, each looping until `StopChan()` closes and registered on `WaitGroup()`. Each Redis operation takes a pooled connection and returns it immediately; no connection is held across an ML API call.

1. **Claim** the next due item (lease `itemLeaseDuration = 120 s`, longer than the processing timeout; attempts incremented at claim). Nothing due: sleep `emptyQueuePollInterval = 1 s`. An item whose attempts already exceed `maxItemAttempts` at claim time (repeated lease expiry after crashes) goes straight to the dead-letter list.
2. Run the pipeline under `itemProcessingTimeout = 90 s` (room for the ML reads plus attachment downloads inside `WriteMsg`), with panic recovery per item (a panic is a retriable failure). Each step ends the item with one of: **write**, **discard(reason)** (complete, no message), **retry(reason[, delay])**, **drop(reason)** (permanent provider rejection: complete, error log, channel log).
3. Re-parse and re-validate the stored notification (Principle XX). Invalid: discard `invalid_payload`.
4. `GetChannelByAddress(ctx, "ML", user_id)`. `ErrChannelNotFound` or `ErrChannelWrongType`: discard `channel_not_found`. Any other error: retry.
5. `oauth_status` (`StringConfigForKey`) different from `active`: discard `oauth_status_<value>` (for example `oauth_status_needs_reconnect`). No ML call.
6. Topic switch: `messages` needs `post_sale_enabled = true`, `questions` needs `pre_sale_enabled = true` (`BoolConfigForKey`, default false). Off: discard `post_sale_disabled` / `pre_sale_disabled`.
7. **Reserve** `ml:{channel_uuid}:m:{message_id}` or `ml:{channel_uuid}:q:{question_id}` with value `r:{item_id}:{lease_token}` (`SET NX PX`, `reservationLeaseDuration = 3 min`, longer than the item lease). Value `done`: discard `duplicate` (no ML call). Held by the same item under an older lease (the item was claimed again after a crash; `itemProcessingTimeout` < `itemLeaseDuration` guarantees the old run stopped): taken over with the new lease. Held by another item: retry after `reservationBusyRetryDelay = 15 s`. Every non-write outcome after this point releases the reservation (compare-and-delete on the token), so a later notification for the same resource can still enter.
8. **Token check**: `access_token` non-empty and `expires_at` parseable as RFC 3339 with `now + tokenExpirySafetyMargin (2 min) < expires_at`. Otherwise retry `token_expired` or `config_invalid` (error level). Courier never refreshes.
9. **Fetch and classify** (topic sections below). Every ML call uses `utils.MakeHTTPRequest` with a request context bounded by `mlRequestTimeout = 10 s` and `Authorization: Bearer <access_token>`, and adds a channel log built from a copy of the `RequestResponse` whose `Authorization` value is replaced by `redactedHeaderValue`. Status mapping, shared by every call except `/users`: 2xx continue; 401, 429, 5xx, timeout or connection error → retry; 404 → discard `resource_not_found`; any other 4xx → drop `provider_rejected_<status>`.
10. **Pre-write check**: `LookupMsgByExternalID(ctx, channel, external_id)`. Found: confirm the reservation and discard `duplicate` (closes the window where a previous attempt wrote the message but could not confirm). `ErrMsgNotFound`: continue. Other error: retry.
11. **Write**: `NewIncomingMsg(channel, urn, text)` → `WithExternalID`, `WithReceivedOn` (ML timestamp when parseable, else now), `WithContactName(nickname)` when known, `WithMetadata({"ml": {...}})` → `Backend().WriteMsg`. Error: retry. Success (including the spool fallback): confirm the reservation (`done`, `reservationDoneTTL = 72 h`), write the channel logs with the message ID, log `msg received` with the worker field set (Observability), record `metrics.SetMsgReceiveByType/ByUUID`, call `courier.HandleReceivedMsgBilling`. A failed confirm is logged; the pre-write check keeps a redelivery from writing twice.
12. **Finish the item**: complete (write, discard, drop) or reschedule (retry) with `min(retryBaseBackoff (5 s) × 2^(attempts−1), retryMaxBackoff (30 min))` plus jitter, or the explicit delay. A retry at `attempts ≥ maxItemAttempts (12)` moves the item to the dead-letter list (`LPUSH` + `LTRIM` to `deadLetterMaxLength = 10000`) and logs at error level with item ID, topic, `user_id`, resource, channel UUID when known, attempts and last reason. Complete, reschedule and dead-letter only act when the item still carries this worker's lease token.

**Post-sale (`topic = messages`)**

1. `GET {apiBaseURL}/messages/{resource}?tag=post_sale&mark_as_read=false`. Accept a single message object or a `messages` array; take the element whose `id` equals `resource` (none: discard `message_not_in_response`).
2. Discard, in this order: `from.user_id` equal to the channel address → `seller_echo`; moderation status `rejected` → `moderation_rejected`; `pending_review` → `moderation_pending`; `status` other than `available` (open set) → `status_<value>`. The empty-text check runs after attachments are resolved (step 6).
3. Resolve the pack and orders:
   - new body: `message_resources[]` entry with `name = "packs"` gives `pack_id`; when it is empty, the `orders` entry's `id` is used as `pack_id` (ML documentation rule) and the order list is `[that order]`;
   - legacy body: `resource = "orders"` with `resource_id` gives the order; `pack_id` is that order ID and the order list is `[that order]`;
   - neither: discard `pack_not_resolved`.
4. When the order list is still unknown: `GET {apiBaseURL}/packs/{pack_id}` → `orders[].id` (empty: discard `pack_without_orders`).
5. `GET {apiBaseURL}/orders/{first_order_id}` → `buyer.id`, `buyer.nickname`, `seller.id`, `context.site`. HTTP 206 whose `X-Content-Missing` header lists `buyer` or `seller` (ML could not fill those fields this time): retry `order_partial`. `seller.id` different from the channel address: drop `seller_mismatch`. Missing `buyer.id` on a complete answer: discard `buyer_not_resolved`. `from.user_id` is never used as the buyer: since 2026-02-02 in MLB and MLC it carries the messaging agent ID (Brazil: 3037675074).
6. Attachments, from `message_attachments[]`:
   - skip an entry with `potential_security_threat = true` (logged, `reason=attachment_security_threat`) and an entry whose `filename` does not match `^[A-Za-z0-9._-]{1,255}$` (`reason=attachment_invalid_id`);
   - site for the download: the message's `site_id`, else the order's `context.site`; when neither exists the entry is skipped (`reason=attachment_site_unknown`);
   - every kept entry becomes `{apiBaseURL}/messages/attachments/{filename}?tag=post_sale&site_id={site}` added with `WithAttachment`, in API order. `WriteMsg` downloads each one through `BuildDownloadMediaRequest` and stores it like any other channel's media;
   - empty `text` (after trim) and no kept attachment → discard `empty_text`. Empty text with at least one kept attachment is written with empty text.
7. URN `mercadolivre:{buyer.id}` (decimal string), display and contact name = `buyer.nickname`. External ID = `resource` (the ML message ID), never the notification `id`.
8. Metadata: `kind = "post_sale"`, `message_id = resource`, `pack_id`, `order_ids` (every order of the pack as strings, in API order), `buyer_id`, `nickname`, `seller_id` (channel address), `site_id` (order `context.site`, else null), `conversation_status` / `conversation_substatus` when present in a payload already fetched (else null; no extra call), `item_id = null`, `question_id = null`.

**Attachment download (`BuildDownloadMediaRequest`)**

Called by `downloadMediaToS3` inside `WriteMsg` with the worker's item context. It accepts only URLs that start with `{apiBaseURL}/messages/attachments/`; any other URL returns an error, so the channel token is never sent to another host. It reads `access_token` from the channel config (empty → error) and returns a GET built with `http.NewRequestWithContext(ctx, ...)` carrying `Authorization: Bearer <token>` and the Courier `User-Agent`. A transport failure of the download (connection error, timeout) makes `WriteMsg` fail, and the item is retried (attachments are downloaded again on the next attempt). A builder error does not fail the write: `downloadMediaToS3` logs it and falls back to an unauthenticated GET (inherited behaviour). The worker builds every attachment URL itself and checks the token in step 8 before any read, so the builder only errors on a programming defect, and even then the token is not sent.

**Pre-sale (`topic = questions`)**

1. `question_id` from `resource` (`/questions/{id}`).
2. `GET {apiBaseURL}/questions/{question_id}?api_version=4`.
3. `seller_id` different from the channel address: drop `seller_mismatch`.
4. Only `status = UNANSWERED` continues. Discard `question_<status>` for `ANSWERED` (the notification of our own or the merchant's answer, the pre-sale echo), `UNDER_REVIEW`, `BANNED`, `DELETED`, `DISABLED`, `CLOSED_UNANSWERED` and any unknown value. Then discard `question_hold` when `hold = true`, `question_suspected_spam` when `suspected_spam = true`, `empty_text` when `text` is empty after trim.
5. Buyer = `from.id`, else `buyer_id`; neither: discard `buyer_not_resolved`. `from.phone`, `from.email`, `first_name`, `last_name` are never read into the URN, the contact or the metadata.
6. Nickname: `GET {apiBaseURL}/users/{buyer_id}` with the channel token, best effort: any failure (including 401/429/5xx) leaves the nickname null, writes its channel log and does not change the outcome. It is not retried.
7. URN `mercadolivre:{buyer_id}`, display and contact name = nickname when known. External ID = `question_id`.
8. Metadata: `kind = "pre_sale"`, `message_id = null`, `pack_id = null`, `order_ids = []`, `buyer_id`, `nickname` (or null), `seller_id`, `site_id` (prefix of `item_id` matching `^([A-Z]{3})[0-9]+$`, else null), `conversation_status = null`, `conversation_substatus = null`, `item_id`, `question_id`.

### Rejected Alternatives

- **Reuse `queue/queue.go`**: it deletes the item at pop and only tracks worker counts, so a crash loses the item, and its JSON-array batching does not fit single notifications.
- **`go func()` after the response (as `handlers/facebook`)**: not durable; a restart or crash loses the event after ML got its 200.
- **Redis list with `BRPOPLPUSH` and a processing list**: needs a separate reaper for stuck items and has no native delay for backoff; the sorted set gives lease, delay and crash recovery with one structure on Redis 3.2.
- **RabbitMQ**: Courier only publishes to it (billing, templates); adding a consumer, its connection lifecycle and a delay mechanism is heavier than a Redis sorted set the handler can own.
- **Resolve the channel in the HTTP request (for channel logs)**: adds a database read to a 500 ms budget (`backendTimeout` is 20 s), and today's waiter loop in `getChannelByAddress` can hang the request for an unknown seller. The worker resolves and re-verifies anyway, so the HTTP lookup would only add a request channel log.
- **Deduplicate at enqueue (deterministic item ID)**: a notification arriving while an earlier one for the same question is in flight would be dropped even when it reports a state change (for example `UNDER_REVIEW` → `UNANSWERED`). With one item per delivery, the second item waits on the busy reservation and reads the new state.
- **Rely on `CheckExternalIDSeen`/`WriteExternalIDSeen`**: read and write are separate steps, the key depends on the URN (unknown before the API calls) and it compares text.
- **Retry inside the item with `MakeHTTPRequestWithRetry`**: holds a worker while sleeping, excludes HTTP 500, and duplicates the queue's backoff.
- **IP allow-list of ML notification sources**: Courier sits behind proxies and `middleware.RealIP` trusts forwarded headers, so the check would be spoofable in the application; it belongs to the network layer if ever wanted.
- **Extra call to `/messages/packs/{pack}/sellers/{seller}` for `conversation_status`**: one more call per message against a shared 500 rpm limit, for a field the source accepts as null.

## Contracts

| Interface | Change | Version impact | Backward compatible |
|-----------|--------|----------------|---------------------|
| `POST /c/ml/receive` (inbound webhook, channel type `ML`) | added | minor | yes: new route. Responses: 200 `Accepted` / 200 `Ignored` (courier JSON envelope), 400 for an invalid body, 503 when unconfigured, queue full or Redis unavailable |
| `COURIER_MERCADOLIVRE_APP_ID` | added, no default | minor | yes: unset keeps the route closed (503) and starts no worker |
| Channel config keys read (`access_token`, `expires_at`, `oauth_status`, `post_sale_enabled`, `pre_sale_enabled`), owned by Flows spec 025 | consumed, unchanged | none | yes. Renaming or removing a key, or changing the `expires_at` format, is a breaking change on the Flows side |
| `msgs_msg.metadata.ml` (read by Mailroom) | added | minor | yes: new top-level key. Fields: `kind` (`post_sale` \| `pre_sale`), `message_id`, `pack_id`, `order_ids` (array of strings), `buyer_id`, `nickname`, `seller_id`, `site_id`, `conversation_status`, `conversation_substatus`, `item_id`, `question_id`; every field always present, null when not applicable (`order_ids` is `[]`). Never written under `order` |
| URN scheme `mercadolivre:{buyer_id}` | added (from gocommon) | minor | yes |
| `msgs_msg.external_id` for `ML` | added | minor | yes: post-sale = ML message ID, pre-sale = `question_id` |
| `msgs_msg.attachments` for `ML` post-sale | added | minor | yes: same `mime:storage-url` format every channel writes; no new metadata field |
| Outbound GET to `{apiBaseURL}/messages/attachments/{filename}?tag=post_sale&site_id={site}` | added | minor | yes: only for `ML` channels |
| Redis `ml:inbound:pending` (ZSET), `ml:inbound:items` (HASH), `ml:inbound:dead` (LIST) | added, internal to Courier | minor | yes: the item envelope carries `"v": 1`; a worker that meets an unknown `v` leaves the item untouched and logs at error level, so mixed versions during a rolling deploy never drop items |
| Redis `ml:{channel_uuid}:m:{message_id}`, `ml:{channel_uuid}:q:{question_id}` | added, internal | minor | yes: values `r:{item_id}:{token}` or `done` |
| `courier.HandleReceivedMsgBilling(Server, Msg)` | added (exported form of `handleBilling`) | minor | yes: internal Go API; billing payload unchanged |
| `LogRequestIgnored` / `LogRequestHandled` with a nil channel | modified: log without `channel_uuid` instead of panicking | patch | yes |
| `getChannelByAddress` waiter / not-found error | modified: waiters return when the load ends uncached or `ctx` is done; error wraps `ErrChannelNotFound` with the same text | patch | yes: success paths unchanged; callers comparing the error text see the same text |
| `LookupMsgByExternalID` not-found error | modified: `courier.ErrMsgNotFound` instead of `sql.ErrNoRows` | patch | yes: the only caller (email) treats any error as "no parent" |

**Consumers affected**: Mailroom (new channel type and `metadata.ml`, coordinated through MR-01/MR-02/MR-05), Flows (config contract it already owns), the ML DevCenter application (callback URL). No deprecation path is needed: nothing is removed or renamed.

## Data Model and Migrations

- **Postgres**: no schema change. Messages go to `msgs_msg` through `WriteMsg` with `external_id`, `attachments` (stored media URLs, as for every channel) and `metadata` as above; contacts and URNs through `contactForURN`. Courier does not write the `ml_*` contact fields (Mailroom fills them from `metadata.ml`).
- **Inbound queue (Redis)**:
  - `ml:inbound:pending` ZSET: member = item ID (UUID), score = due time in ms since epoch (claim moves it to `now + lease`).
  - `ml:inbound:items` HASH: item ID → envelope `{"v":1,"id":"…","body":"<raw notification JSON>","received_on":"<RFC 3339>","attempts":N,"lease":"<token>"}`.
  - `ml:inbound:dead` LIST: envelopes of exhausted items plus `last_reason` and `dead_on`, capped at `deadLetterMaxLength`.
  - Enqueue (`HSET` + `ZADD`, refused when `ZCARD ≥ maxPendingItems`), claim (pick lowest due ≤ now, re-score to lease, increment attempts, set lease token), complete (`ZREM` + `HDEL`), reschedule and dead-letter are each one Lua script, so no partial state is visible. Complete/reschedule/dead-letter compare the lease token first.
  - No TTL on queue keys: they are bounded by `maxPendingItems` and `deadLetterMaxLength`. They are a work queue, not a cache, so they are not scoped by channel: at enqueue time the seller has not been resolved to a channel (the webhook does no lookup), the item holds only the raw notification (resource path, seller ID, topic), and channel and org scope are enforced by the worker before any read of ML data or any write. A TTL would drop unprocessed notifications, which is what the queue exists to prevent.
- **Reservation keys (Redis)**: `ml:{channel_uuid}:m:{message_id}` / `ml:{channel_uuid}:q:{question_id}`, value `r:{item_id}:{token}` with TTL `reservationLeaseDuration` while in flight, `done` with TTL `reservationDoneTTL = 72 h` after the write (covers ML's 1-hour redelivery plus the 2-day `missed_feeds` replay of CO-09, with margin). Reserve, confirm and release are Lua compare-and-set scripts. After 72 h the pre-write check (`LookupMsgByExternalID`) is the backstop.

**Migrations**: none. The previously deployed Courier version has no `/c/ml/receive` route and ignores the new Redis keys; items left in `ml:inbound:*` stay there until a version with the worker runs again.

## Non-Functional Requirements

### Peak Load

**Declared peak (webhook): 242.9 req/s (1-minute rate) at 2026-10-28 14:06 UTC, window 2026-10-07 to 2026-11-06.** This is the Courier service-wide peak from Mimir `istio_requests_total{destination_workload="courier", reporter="destination"}` already declared by specs 003 to 011. It is used as the ceiling for `/c/ml/receive` because no ML traffic exists yet and Istio has no path label; it is a proxy, not an ML measurement.

- **Webhook cost**: one Lua `EVAL` per accepted notification (sub-millisecond on Redis), no database query, no ML call. At 242.9 req/s that is 242.9 Redis calls/s on the shared pool (`MaxActive: 8`).
- **Queue memory**: an envelope is about 0.6 KiB (notification ≤ 0.4 KiB plus envelope fields). `maxPendingItems = 100000` caps the queue at about 60 MiB; `deadLetterMaxLength = 10000` at about 7 MiB; reservation keys at the same rate as written messages, each about 0.1 KiB for 72 h.
- **Worker throughput is bounded by the ML API, not by Courier**: the source states a 500 rpm limit shared by the message GETs (8.3 req/s). A post-sale message costs 2 to 3 GETs (message, pack when needed, order), so at most about 2.8 messages/s app-wide before 429s, plus one download GET per attachment (counted against the same limit here, conservatively, since the documentation does not say otherwise); a pre-sale question costs 2 GETs (question, user), about 4.2 questions/s. Excess load becomes 429 → backoff, and the queue absorbs the burst.
- **At the proxy peak** (if every one of 242.9 req/s were an accepted ML notification) the backlog grows about 240 items/s and reaches the cap in about 7 minutes; from then on the webhook answers 503 and ML keeps redelivering for 1 hour, then holds the rest in `missed_feeds` for 2 days. This is the designed degradation, not the expected load; the `ml_inbound_pending` gauge is the signal to measure real volume and resize the cap or the worker count.
- **Concurrency**: `inboundWorkersPerInstance = 4` per Courier instance, so in-flight ML calls are 4 × instances; each worker holds no Redis connection during ML calls.

### Observability

- **Webhook** (no channel): `courier.LogRequestIgnored(r, nil, reason)` for every ignored request (fields `url`, `elapsed_ms`, `details`); error-level logrus entry for 503 with `comp=mercadolivre`, `reason` (`app_id_unset`, `queue_full`, `enqueue_failed`) and the error. The wrapper writes no request channel log because there is no channel.
- **Worker** (logrus fields, never interpolated): `comp=mercadolivre`, `item_id` (correlation across attempts), `topic`, `ml_user_id` (seller account ID = channel address), `ml_resource` (message ID or question ID, opaque), `attempts`, `outcome` (`written`, `discarded`, `dropped`, `retry`, `dead_letter`), `reason`, `elapsed_ms`, and `channel_uuid` once known. On `written`, the entry is `msg received` with `channel_uuid`, `msg_uuid`, `msg_id`, `msg_attachments` (the `LogMsgReceived` fields that are not personal data). `msg_urn` and `msg_text` are **not** logged (Principle III; see Constitution Alignment). Buyer ID, nickname and question/message text never appear in application logs.
- **Levels**: `discarded` info; `retry` warning; `dropped`, `dead_letter`, `config_invalid` and unknown envelope version error (reported to Sentry by the existing hook).
- **Channel logs**: one per ML API call (`courier.NewChannelLogFromRR`, description `Fetch ML Resource`, `WithError("Fetch ML Resource Error", err)` on failure), with the `Authorization` value replaced by `redactedHeaderValue = "[REDACTED]"`. They are written for every outcome once the channel is known, with the message ID when a message was written. A written message also gets a `Message Received` channel log holding the stored notification as its request, so the inbound event is visible per channel as for other handlers. Attachment downloads happen inside `WriteMsg`, as for every channel, and get no channel log of their own; a download error surfaces as the write error (worker `retry` entry with `reason=write_failed` and the error) and skipped attachments are logged with their `reason`.
- **Metrics**: on write, `metrics.SetMsgReceiveByType` / `ByUUID` and the Librato gauge `courier.msg_receive_ML`, the same series the HTTP wrapper emits, timed from the claim of the item; new gauge `ml_inbound_pending` (ZCARD sampled every `pendingGaugeInterval` = 1 minute by one worker per instance) and counter `ml_inbound_outcomes_total{outcome}` in `metrics/metrics.go`, following its `promauto` pattern.
- **Correlation**: `item_id` → `channel_uuid` → `msg_uuid`/`msg_id` and the channel logs; `ml_resource` ties back to ML.

### Failure Handling

| Situation | Webhook answer | Worker outcome |
|-----------|----------------|----------------|
| Invalid JSON or missing required field | 400 | none (not enqueued) |
| App ID unset | 503 | workers not started |
| `application_id` mismatch, topic out of scope, `read`, bad resource format | 200 ignored | none |
| Redis error/timeout on enqueue, queue full | 503 | none (ML redelivers) |
| Seller unknown or channel inactive/released | 200 | discard `channel_not_found` |
| `getChannelByAddress` DB error | 200 | retry |
| `oauth_status` not `active` | 200 | discard |
| Switch off | 200 | discard |
| Reservation `done` | 200 | discard `duplicate` |
| Reservation held by another lease | 200 | retry after 15 s |
| Token empty, `expires_at` unparseable | 200 | retry `config_invalid` (error log) |
| Token expired or within 2 min of expiry | 200 | retry `token_expired` |
| ML 401, 429, 5xx, timeout, connection error | 200 | retry (backoff) |
| ML 404 | 200 | discard `resource_not_found` |
| `/orders` 206 with `buyer` or `seller` in `X-Content-Missing` | 200 | retry `order_partial` |
| ML other 4xx | 200 | drop `provider_rejected_<status>` (error log, channel log) |
| ML 2xx whose body does not parse as the expected JSON | 200 | drop `provider_invalid_body` (error log, channel log) |
| Seller mismatch on order or question | 200 | drop `seller_mismatch` |
| `/users` fails | 200 | write without nickname |
| `LookupMsgByExternalID` error | 200 | retry |
| `WriteMsg` error | 200 | retry |
| Confirm fails after write | 200 | complete; warning `confirm_failed`; pre-write check covers a redelivery |
| Attachment download fails inside `WriteMsg` (connection error, timeout) | 200 | retry; attachments downloaded again next attempt |
| `BuildDownloadMediaRequest` returns an error (defect only: URL and token are checked before) | 200 | backend logs it and falls back to an unauthenticated GET (inherited); no token sent |
| Attachment flagged as security threat, invalid ID or unknown site | 200 | attachment skipped (logged); message written if text or another attachment remains, else discard `empty_text` |
| Worker crash or panic mid-item | 200 | lease expires (120 s), item claimed again; panic counted as a retry |
| Attempts exhausted | 200 | dead-letter list + error log |

- **Timeouts**: Redis calls through `redis.DoWithTimeout` (`enqueueRedisTimeout = 200 ms` on the webhook, `workerRedisTimeout = 2 s` in the worker); ML calls `mlRequestTimeout = 10 s` per call inside `itemProcessingTimeout = 90 s`; attachment downloads use the item context through `BuildDownloadMediaRequest` (and the shared client's 60 s timeout); backend calls inherit the item context (they also apply `backendTimeout`). A message whose downloads do not fit in the item timeout fails and is retried; a file that never fits ends in the dead-letter list.
- **Known limitation inherited from `downloadMediaToS3`**: it does not check the HTTP status of the download, so a non-2xx answer from the ML attachments endpoint (for example a token revoked between the token check and the download) would be stored as the file. This is the same behaviour as every other channel and is not changed here (Principle XVI); the token check right before the reads makes it unlikely. `pool.Get()` waits for a free connection (`Wait: true`, no context in this redigo version); since every operation on a borrowed connection is time-bounded, the wait is bounded by other holders' timeouts. Under pool exhaustion the webhook can exceed 500 ms; that is the main residual risk to AC-06 and is watched through webhook latency.
- **Retry policy** (named constants): `maxItemAttempts = 12`, `retryBaseBackoff = 5 s`, `retryMaxBackoff = 30 min`, full jitter on half the delay; about 2.2 h of total retry before dead-letter, enough to outlast an RP-04 delay. Retriable: 401, 429, any 5xx, timeouts and connection errors, Redis and database errors. Never retried: 404 and other 4xx.
- **Idempotency**: every ML call is a GET. The write is guarded by the reservation (concurrent workers), the `done` marker (redeliveries for 72 h) and the pre-write check on `external_id` (crash between write and confirm, and redeliveries after 72 h).
- **Ordering**: not guaranteed. Parallel workers and retries can write two messages of one buyer out of order; `WithReceivedOn` carries the ML timestamp.
- **Config staleness**: the channel cache keeps a config for up to 5 minutes (`localTTL`), so a switch turned off, a release or a token refreshed by RP-04 can take that long to reach a worker. An old token yields 401 → retry until the cache refreshes.
- **Shutdown**: each worker checks `StopChan()` between items, so `Stop` waits for the item in flight to finish (at most `itemProcessingTimeout`, 90 s) before `WaitGroup()` returns; no new item is claimed after the signal. If the process is killed before that (for example a termination grace period shorter than 90 s), the item keeps its lease and is claimed again after 120 s.

### Security and Authorization

- **Trust boundary**: the notification body is untrusted. It is validated at the handler boundary (types, formats, body cap) and re-validated in the worker. Only `user_id` (digits), the topic-validated `resource`, and IDs read from authenticated ML API responses (pack, order, buyer, attachment `filename`, site) are interpolated into outbound URLs, each after a regex check; the base URL is a package variable set to the ML API host.
- **Attachment downloads**: `BuildDownloadMediaRequest` adds the Bearer token only to URLs under `{apiBaseURL}/messages/attachments/` and refuses any other URL, so neither a crafted attachment entry nor a future change can send the seller's token to another host. Attachments flagged `potential_security_threat` are not downloaded.
- **Authenticity (Principle IX exception for unsigned providers)**: ML does not sign notifications and the route has no channel UUID. The mechanism that replaces a signature is: (1) `application_id` must equal `COURIER_MERCADOLIVRE_APP_ID`; (2) the notification carries no content; everything written is read from the ML API with the seller's own OAuth token, so a forged notification cannot inject text, buyer or metadata; (3) `seller_id` of the fetched order or question must equal the channel address; (4) strict format checks and a 16 KiB body cap. The worst a forger can do is enqueue items (capped at `maxPendingItems`) and spend ML API quota on GETs for resources the seller can read anyway.
- **Authorization per route (Principle XX)**: the route's check is the `application_id` match; with the app ID unset the route rejects every request (503). The channel is resolved by type `ML` and address `user_id` in the worker, which rejects unknown, inactive (`is_active = true` in the lookup), released (no tokens, inactive) and `needs_reconnect` channels before any ML call or write. Server-owned fields (org, channel, contact ownership) come from the resolved channel, never from the payload. Redis keys are scoped by channel UUID.
- **Secrets**: the access token comes from the channel config (Flows) and is never logged; channel logs store `Authorization: [REDACTED]`. `COURIER_MERCADOLIVRE_APP_ID` is injected at runtime like the other `COURIER_*` values. Test fixtures use fake tokens and IDs.
- **Personal data**: `from.phone`, `from.email`, `first_name`, `last_name` are never read into URN, contact or metadata. Buyer nickname and IDs go only to the message, contact and channel logs, as other handlers do with provider payloads.

## Test Strategy

| Success / acceptance criterion | How this repository proves it |
|--------------------------------|-------------------------------|
| AC-01 post-sale once, right buyer and pack, concurrent redelivery | `TestPostSaleConcurrentRedelivery`: POST the same notification 5 times through the router (different `id`/`attempts`), then rounds of 4 goroutines calling the worker's `processNext` concurrently against real Redis, an `httptest` ML API (message, pack, order) and `MockBackend`, advancing the test clock past `reservationBusyRetryDelay` between rounds until the queue is empty. Exactly one queued message; every other item ends as `duplicate`; URN `mercadolivre:{buyer.id}` while the fixture's `from.user_id` is 3037675074; `metadata.ml.pack_id` and `order_ids` as in the fixtures; queue empty; reservation `done`. Variants: pack from `message_resources`, empty pack with order fallback, legacy `resource = "orders"`. |
| AC-02 pre-sale once under concurrent redelivery | `TestPreSaleConcurrentRedelivery`: same harness with `/questions/{id}` and `/users/{id}`: one message, `kind = pre_sale`, `question_id`, `item_id`, `site_id = "MLB"`, nickname as display. Variants: buyer from `from.id`, buyer from `buyer_id`, `/users` returning 500 (message written, nickname null). |
| AC-03 same buyer, same URN | `TestSameBuyerAcrossTopics`: one post-sale and one pre-sale for the same buyer ID on one channel give the same URN and the same `MockBackend` contact. |
| AC-04 failures go back to the queue | `TestWorkerRetries` (table, post-sale path): ML 500, 503, 429, 401, an `/orders` 206 with `X-Content-Missing: buyer`, a slow ML response with the test passing a context that expires (timeout path, no 10 s wait), `MockBackend.SetErrorOnQueue` (write error), a backend wrapper whose `LookupMsgByExternalID` fails. Each: no message, item still in `ml:inbound:pending` with `attempts + 1` and a future due time, reservation released. Then a success run of the same item writes once. `TestWorkerTokenChecks`: token expired, `expires_at` invalid, empty token. `TestWorkerChannelChecks`: a backend wrapper whose `GetChannelByAddress` returns a DB error is retried. `TestWorkerConfirmFailure`: confirm lost after the write completes the item and the pre-write check stops the redelivery. `TestWorkerDeadLetter`: an item failing `maxItemAttempts` times lands in `ml:inbound:dead` with `last_reason`, leaves the queue, and an error-level entry carries the resource (`handlers.CaptureLogs`). `TestWebhookEnqueueFailure`: a backend whose Redis pool dials a closed port makes the webhook answer 503. `TestWorkerLeaseExpiry`: a claimed item that reserved and never completed is claimed again after the lease, takes over its own reservation and writes once. |
| AC-05 discards, webhook 200 | `TestWebhookIgnored` via `RunChannelTestCases` (`NoQueueErrorCheck`, `NoInvalidChannelCheck`): `read`, `orders_v2`, `items`, `vis_leads`, mismatched `application_id`, bad resource → 200 `Ignored`, queue empty. Discard tables, one item each: `TestWorkerChannelChecks` (unknown seller, inactive channel, wrong type, switch off for both topics, `needs_reconnect`); `TestPostSaleDiscards` and `TestPostSaleDrops` (seller echo, `pending_review`, `rejected`, non-`available` status, empty text, ML 404, seller mismatch); `TestPreSaleDiscards` and `TestPreSaleSellerMismatch` (`ANSWERED`, `UNDER_REVIEW`, `BANNED`, `DELETED`, `DISABLED`, `CLOSED_UNANSWERED`, unknown status, `hold`, `suspected_spam`, ML 404, seller mismatch). An inactive channel reaches the worker as `ErrChannelNotFound`, because the backend lookup filters `is_active = true`, so in the handler tests it is the unknown-seller case. Each: webhook 200 `Accepted`, no message, item completed, reservation absent (released or never taken), expected `reason` logged. For `needs_reconnect`, unknown seller and switch off, the ML server records zero requests. |
| AC-06 200 within 500 ms without ML calls | `TestWebhookAccepted` via `RunChannelTestCases`: both topics → 200 `Accepted`, one item in `ml:inbound:items` holding the raw body, the `httptest` ML server records zero requests during the HTTP phase. `TestWebhookLatency`: 200 sequential accepted POSTs, each answered under 500 ms against the CI Redis (a guard against accidental blocking work, not a load test). `TestWebhookAppIDUnset`: 503. |
| AC-07 never marks as read | Every test's ML server asserts that each `/messages/...` read has `tag=post_sale` and `mark_as_read=false` and each `/questions/...` request has `api_version=4`; a request without them fails the test. Attachment URLs carry `tag=post_sale` and `site_id`. |
| AC-08 attachments stored like other channels | `TestPostSaleAttachments` (full flow harness): a message with four entries (two valid, one flagged `potential_security_threat`, one with an invalid `filename`) is written with exactly the two expected `{apiBaseURL}/messages/attachments/{filename}?tag=post_sale&site_id=MLB` URLs, in API order. A message with no `site_id` falls back to the order's `context.site`; when neither exists, its text is written without attachments (`attachment_site_unknown` logged). A message with empty text and one valid attachment is written with empty text; empty text whose only attachment is flagged is discarded `empty_text`. `TestBuildDownloadMediaRequest`: ML attachment URL → GET with `Authorization: Bearer <token>` and the given context; a URL on another host or path → error; empty token → error. `TestWorkerRetries` gains a case where a backend wrapper fails `WriteMsg` as a download failure would, proving the item is retried. The download into storage itself is the existing `downloadMediaToS3` path, not re-tested here. |

**Flow coverage**: notification POST through the real router (`GetChannel`, filters, enqueue) → claim → channel resolution and checks → reservation → ML reads → classification → `WriteMsg` with URN, external ID, contact name, attachment URLs and `metadata.ml` → confirm → channel logs → item completed. The HTTP-only cases use `RunChannelTestCases`; the complete flow needs the worker step after the request, so it uses a test server from `handlers.NewTestServer`, `s.Router()` for the POST and the handler's `processNext` for the worker step.

**Failure paths covered**: invalid body (400), app ID unset (503), Redis down on enqueue (503), ML 401/404/429/4xx/5xx, timeout, invalid token config, expired token, channel lookup error, unknown channel, write error, lookup error, worker crash (lease expiry), dead-letter, busy reservation, confirm after write with a pre-existing message (pre-write check), confirm failing after a successful write (item completed, `confirm_failed` logged, redelivery stopped by the pre-write check), unknown envelope version.

**Unit tests**: notification parsing (`user_id` number and string, missing fields, both topics), resource regexes, `site_id` from `item_id`, backoff computation and cap, `Authorization` redaction, status classification, each Lua script on real Redis (enqueue cap, claim order and lease, token-guarded complete/reschedule, reservation reserve/confirm/release with wrong token).

**Shared-code tests**: `backends/rapidpro` test for `getChannelByAddress` with concurrent lookups of an unknown address (all return `ErrChannelNotFound` within a bound, no goroutine left spinning) and with a cancelled context; `LookupMsgByExternalID` returns `ErrMsgNotFound` on no match; `LogRequestIgnored` with a nil channel does not panic; existing `server_test.go` billing behaviour stays green with `HandleReceivedMsgBilling`.

**Stubbed at the boundary**: the ML API (`httptest` server; `apiBaseURL` is a package variable the tests point at it, as other handlers do with send URLs), fixtures copied from the ML documentation examples into `handlers/mercadolivre/testdata/`. The backend is `courier.MockBackend` (plus thin wrappers for failure injection). Redis is the CI service container, used for real (queue, reservation): the mechanisms under test are not mocked. Tests build the handler with workers disabled and drive `processNext` directly, so background goroutines never race the assertions.

## Rollout and Rollback

1. **gocommon** release with the `mercadolivre` scheme; Courier bumps the replace (the Courier PR depends on it).
2. **Flows** 024 and 025 deployed (channel type, address uniqueness, config keys). **Mailroom** MR-01/MR-02 deployed before any channel has a switch on, so it accepts `ML` messages and keeps `metadata.ml`.
3. Deploy Courier `1.84.0` with `COURIER_MERCADOLIVRE_APP_ID` unset: the route answers 503, no worker runs, no other channel is affected (the shared-code changes are covered by their own tests).
4. Set `COURIER_MERCADOLIVRE_APP_ID`, restart; point the DevCenter callback at `/c/ml/receive` with `messages` (`created`) and `questions`.
5. Turn on `post_sale_enabled` / `pre_sale_enabled` on one pilot channel (RP-05, or the config directly), watch `ml_inbound_pending`, `ml_inbound_outcomes_total`, dead-letter size, webhook latency, then widen.

- **Done means in production**: a buyer message (including one with a photo) and a buyer question on a pilot seller reach the inbox once, with the right contact, the attachment viewable and `metadata.ml`, and the webhook keeps answering under 500 ms with no topic deactivation by ML.
- **Rollback**:
  - Per channel: turn the switches off. The webhook keeps answering 200 and the worker discards. This is the preferred path because ML keeps the topic active.
  - Whole feature: unset `COURIER_MERCADOLIVRE_APP_ID`. The webhook answers 503 and ML redelivers for 1 hour, then keeps up to 2 days in `missed_feeds` (CO-09). Prolonged 503s risk ML deactivating the topic, so this is a short-term measure.
  - Code: deploy the previous version. The route returns 404 (same ML behaviour as 503), and items left in `ml:inbound:*` stay until a version with the worker runs again. No migration to reverse.
- **Release**: `WENI-CHANGELOG.md` entry `1.84.0` (MINOR).

## Constitution Alignment

| Principle | How this spec complies | Exception + justification |
|-----------|------------------------|---------------------------|
| II. Secrets and Supply Chain | Token read from the channel config only, never logged; channel logs redact `Authorization`; `COURIER_MERCADOLIVRE_APP_ID` injected at runtime; fake fixtures. Only new dependency change is the gocommon replace (trusted fork already in use); `govulncheck` unchanged. | none |
| III. Structured, Privacy-Safe Observability | Logrus fields only; `item_id`, `channel_uuid`, `msg_uuid` as correlation IDs; no URN path, nickname, buyer ID or text in application logs; `Authorization` redacted in channel logs; every error is either an explicit outcome or logged with context. | none. The source asked to reproduce all `LogMsgReceived` fields; `msg_urn` and `msg_text` are left out of the worker log because this principle forbids them. The existing `LogMsgReceived` in the HTTP wrapper is outside this change (XVI). |
| IV. Versioned Contracts | New route, env var, `metadata.ml`, URN scheme and Redis keys are additive (MINOR); queue envelope versioned with `"v": 1`; shared-code edits keep signatures and messages (PATCH). | none |
| VIII. Release Changelog | `1.84.0` entry in `WENI-CHANGELOG.md`; `CHANGELOG.md` untouched. | none |
| IX. Never Trust the Client | Boundary validation in `GetChannel` and again in the worker; only regex-checked IDs reach outbound URLs; no SQL built from input (backend uses bound parameters). | Documented exception for unsigned providers, with the replacing mechanism recorded in Security and Authorization: `application_id` match + content fetched only from the ML API with the seller's token + seller cross-check + format checks. The exception's usual anchor (channel UUID in the route) does not exist here, because ML allows one callback per application; the content-fetch model is what keeps a forged notification from writing anything. |
| X. Fail Gracefully and Predictably | Explicit timeouts on every Redis call, every ML call and the item; shared HTTP client; each queue and reservation transition is one Lua script; errors become explicit outcomes and 503/400 responses, never panics leaking to ML. | The message write (Postgres) and the reservation confirm (Redis) cannot share a transaction. The pre-write check on `external_id` makes Postgres the deciding store, so a confirm lost after a write cannot produce a second message. Pool acquisition has no own timeout (redigo limitation), bounded indirectly as described in Failure Handling. |
| XI. Bounded Retry Over REST | Queue-level retry with `maxItemAttempts = 12`, exponential backoff with jitter (`retryBaseBackoff`, `retryMaxBackoff`), retriable classes 5xx/429/timeouts/connection; exhaustion is logged and kept in `ml:inbound:dead` with a documented re-drive. All ML calls are idempotent GETs. | Departure: 401 (a 4xx) is retried. A 401 here means an expired or rotated token that RP-04 replaces, not a defect in the request; the source requires it to be recoverable. |
| XII. Stateless, Peak-Sized Services | All state outliving a request is in Redis (queue, reservations) or Postgres; caps bound memory; peak declared (242.9 req/s proxy) with ML API bound and degradation described; reservation keys include channel UUID and have explicit TTLs. The `ml:inbound:*` queue keys are global and have no TTL: they are a work queue, not a cache, written before any channel is resolved and holding only the raw notification; caps bound them, and the worker enforces channel scope before any ML read or write (Data Model). Worker goroutines hold no state across items. | none |
| XIII. Diagnosable Errors | Error-level entries (Sentry) carry `channel_uuid` when known, `item_id`, `ml_resource`, `topic`; no personal data. | Departure: no org identifier, no contact UUID and, before the channel is resolved, no channel UUID. `courier.Channel` does not expose the org (only `backends/rapidpro.DBChannel` has `OrgID`, and handlers cannot import the backend package); each channel belongs to exactly one org, so `channel_uuid` locates it. The contact is only known after the write, and the failures reported before it (dead-letter, config invalid) happen before any contact exists. |
| XIV. Tests Exercise Flows | Complete flow from the real router to `WriteMsg` through the worker; `RunChannelTestCases` for HTTP acceptance and refusal (invalid body, app ID unset/mismatch); failure paths per Test Strategy. | The full flow cannot run inside `RunChannelTestCases` alone, because the write happens after the HTTP response; the spec uses the test server's router plus `processNext`, which keeps the real entry point and persistence layer. |
| XV. Explicit Over Clever | Named constants for every limit, timeout, key, query parameter and vocabulary item listed in this spec (`maxNotificationBodyBytes`, `enqueueRedisTimeout`, `workerRedisTimeout`, `inboundWorkersPerInstance`, `emptyQueuePollInterval`, `pendingGaugeInterval`, `itemProcessingTimeout`, `mlRequestTimeout`, `itemLeaseDuration`, `reservationLeaseDuration`, `reservationDoneTTL`, `reservationBusyRetryDelay`, `maxItemAttempts`, `retryBaseBackoff`, `retryMaxBackoff`, `maxPendingItems`, `deadLetterMaxLength`, `tokenExpirySafetyMargin`, `redactedHeaderValue`, the attachment path prefix and `filename` pattern, config keys, topics, statuses, `tag=post_sale`, `api_version=4`, `mark_as_read=false`, metadata kinds, Redis key formats). Comments only for ML quirks (`from.user_id` is the messaging agent, pack fallback rule, notification `id` changes per redelivery). | none |
| XVI. Contained Changes | Everything new lives in `handlers/mercadolivre`. | Shared edits, each needed by this feature and each kept minimal: `config.go` (new field); `handlers/test.go` (fake app ID, existing pattern); `log.go` (nil-safe ignore/handled logs so the webhook can log without a channel, same format); `server.go` (export billing so worker-written messages are billed like every other inbound message); `backends/rapidpro/channel.go` (waiters that never return for unknown addresses would block a worker forever on the first unknown seller seen concurrently; the not-found sentinel lets the worker tell "unknown seller" from a DB error); `backends/rapidpro/backend.go` (not-found sentinel for the pre-write check); `metrics/metrics.go` (two new series registered where every Prometheus series lives); `cmd/courier/main.go` (the blank import that registers every handler). Each ships as its own commit with its own test. |
| XVII. Code Clarity and Language | Code, identifiers, comments and this spec in English; `doc.md` in English. | none |
| XVIII. Proportional Design | No new `Backend` method: queue and reservation use `Backend().RedisPool()` inside the handler package; one env var (needed for authenticity); root-cause fix in `getChannelByAddress` instead of a handler-side workaround. | The handler has a `startWorkers` field (true in `newHandler()`, false in tests). It exists so tests drive `processNext` deterministically; it is not a runtime flag. |
| XIX. Verification Integrity | Real Redis for queue and reservation, `httptest` for ML, `MockBackend` for persistence; no stub of the mechanism under test; the latency test is a guard and is labelled as such. | none |
| XX. Explicit, Scoped Authorization | Route guarded by the `application_id` check, deny by default when unset; worker re-verifies channel type, activity, `oauth_status`, switches and seller ownership before any ML call or write; Redis keys scoped by channel UUID; only POST is registered. | Departure: the route does not resolve the channel before its side effect (the enqueue) and answers 200 for unknown sellers. ML requires one callback for all sellers and a 200 within 500 ms; the enqueue is capped and holds no tenant data beyond the notification; the channel is resolved and verified before anything is persisted, and an unknown seller produces no message. `handlers/facebookapp` is the existing precedent for address-resolved routes. |
| XXI. Backward-Compatible Data Evolution | No Postgres schema change; Redis keys are new and versioned; the previous Courier version ignores them; deploy order stated in Rollout. | none |

## Implementation Decisions

- **Channel resolved only in the worker** (source left this open): `GetChannel` returns `(nil, nil)` after validation, and the webhook handler never returns an error, so the wrapper never reaches `channel.UUID()` with a nil channel. Reasons: keeps the request free of database work for the 500 ms budget and avoids the `getChannelByAddress` waiter hang on the request path.
- **`application_id` check** (source left this open): enforced against `COURIER_MERCADOLIVRE_APP_ID`; mismatch → 200 ignored; unset → 503 and no workers.
- **`hold` and `suspected_spam`** (source left this open): both are treated as moderation and discarded, like `UNDER_REVIEW`. The reservation is released, so if ML later notifies the same question in a clean state, it enters.
- **Nickname for pre-sale** (source left this open): fetched with `GET /users/{buyer_id}` using the channel token, best effort, not retried, failure → no display and `nickname = null`.
- **Display and contact name**: the nickname is the URN display and, when the contact is created, its name (Courier only sets the name on creation). It is not part of the identity.
- **One queue item per delivery** (UUID item ID), deduplication at the reservation, so state changes that arrive while an earlier item is in flight are not lost.
- **Webhook filters before enqueue** only use the payload (topic, `created`, resource format, `application_id`); everything needing the channel happens in the worker.
- **Reservation values carry the item ID and a lease token**, and every release/confirm compares the token, so a worker whose lease expired cannot release or confirm someone else's reservation.
- **Pre-write check on `external_id`** before every write (indexed path shared with status updates), to make Postgres the deciding store.
- **Release on every non-write outcome**, confirm only after `WriteMsg`: discards never consume the idempotency key.
- **`mark_as_read=false` on every `/messages/...` GET**, not only on the pack conversation endpoint, so no read can mark a chat as read.
- **No call for `conversation_status`**: read only if present in payloads already fetched.
- **Inbound attachments through the standard path** (Q1): the worker only puts ML attachment URLs on the message; `WriteMsg` downloads and stores them through `BuildDownloadMediaRequest`, as WhatsApp, WeChat, Rocket.Chat and Jiochat do. No new metadata field, no handler-side upload.
- **Attachment skips**: `potential_security_threat = true`, an invalid `filename` or an unknown site skip that attachment only; the message is still written when text or another attachment remains.
- **Workers start only when the app ID is set**, so environments without ML do not poll Redis.
- **Billing parity**: worker-written messages call the same billing function as the HTTP wrapper.
- **`ErrChannelWrongType` treated as not found**: the address cache and SQL are not type-scoped, so a numeric `seller_id` equal to another channel's address would surface as wrong type; the item is discarded with `channel_not_found` and logged, not retried forever. Collision is unlikely (different ID spaces) and is not fixed here.
- **Token margin 2 minutes**, with RP-04 asked to refresh at least 7 minutes ahead (margin + cache TTL).

## Open Questions

None. Q1 was answered on 2026-12-04 (see Clarifications): inbound attachments are stored like other channels.
