# Engineering Specification: Persist WAC Seller Echoes

**Repository**: courier (weni-ai/courier) — backend

**Feature Branch**: `015-wac-seller-echoes`

**Created**: 2026-12-14

**Status**: Draft

## Inheritance from Product Spec

- Product Spec: WhatsApp Coexistence com atendimento pelo vendedor — https://github.com/weni-ai/vtex-cx-experience-specs/blob/f43c28db9e910f8029f7528159283653c0cec5f9/specs/023-wa-coexistence-seller/spec.md
- Pinned version: f43c28db9e910f8029f7528159283653c0cec5f9
- Architecture doc: none
- Inherited binding decisions: BD-003 (a message the seller already sent from the app is never sent again to the shopper); BD-006 (nothing from before the connection is stored); BD-001 and FR-028 (a reaction is not a seller message that opens attendance; every other persisted echo is handed to Mailroom); BD-005 (this version stores no display author; the metadata marker is not an author name). BD-004, BD-007, BD-008, BD-009 and BD-010 bind other repositories and are not implemented here.
- Scope of this spec: WAC webhook handling of `smb_message_echoes`, and ignoring `history` and `smb_app_state_sync` before the messages loop.
- Divergences: none

## Scope in This Repository

**This repository implements**:

- On channel type `WAC` only, a branch in `processCloudWhatsAppPayload` for `field=smb_message_echoes`, placed with the `standby` and `messaging_handovers` branches, that finishes the change before the `value.messages` loop.
- Persisting each persisted echo as an outgoing `msgs_msg` row and queueing one `seller_msg_event` on that contact's Mailroom queue.
- A shared URN helper used by that branch and by the existing `messages` loop.
- On `WAC` only, acknowledging `field=history` and `field=smb_app_state_sync` with HTTP 200 and skipping the rest of that change, including any `messages` or `message_echoes` arrays on it.
- Dedup of Meta redeliveries by echo id, and a non-200 response when the row write or the task push fails.

**Out of scope here**:

- Mailroom: handling `seller_msg_event` (open the attendance in the queue the AI agent uses for a transfer without a specific reason, FR-010, FR-011, BD-008; no second ticket, FR-013; forward the seller message to Live Desk without sending it back to the channel; never route it to flows or the AI agent; AI silence while the ticket is open, FR-012; inactivity close, FR-017, BD-004; post-ticket context in `wa_conversation_handover`, FR-020, BD-007; project without Live Desk, FR-018; Live Desk unavailable, FR-019).
- Integrations: the Coexistence marker and the "WhatsApp Business app" tag (FR-005), reconnection on the same app (FR-023), the drawer feature flag (FR-024), and any `smb_app_data` calls.
- chats-engine: no change in this version (BD-005).
- `wac:thread_owner:*`, `standby`, `messaging_handovers`, and the pending context writer from spec 006.
- `messages` with `type=unsupported`, including error 131060: the existing `continue` stays.
- Live Desk replies: they keep the existing WAC send path. Meta mirrors those API sends to the app and sends no echo for them (FR-015), so this path does not see them.

**Depends on**:

- Mailroom must accept `seller_msg_event` in production before this Courier change ships. Today `handleContactEvent` in mailroom `core/tasks/handler/worker.go` returns `unknown contact event type` for an unknown type and stops that contact's queue until a later task.
- The contract both sides implement: task type `seller_msg_event`, the body below, and the seller marker in `msgs_msg.metadata`.

## Current State

- `handlers/facebookapp/facebookapp.go` `routeWhatsAppChanges` selects the WAC channel by `phone_number_id` for every change that is not an Integrations or Flows field. `history` and `smb_app_state_sync` take that path. A `history` value that also carries `messages` is then written by the messages loop as new incoming messages.
- `processCloudWhatsAppPayload` handles `business_username_updates`, `standby` (`wa_standby.go`), and `messaging_handovers` (`wa_handover.go`), then falls through to `value.messages`. There is no branch for `smb_message_echoes`. The payload struct has `messages` and no `message_echoes` field, so an echo webhook today stores nothing and returns 200.
- The messages loop (about lines 1237–1278) resolves the shopper from `from` and `from_user_id`: phone URN preferred, BSUID kept as the secondary URN, and a phone attached with `AddURNtoContact` when a contact exists for the BSUID and not for the phone. `replaceWhatsAppBSUIDOnContact` runs after `WriteMsg`.
- `type=unsupported` logs and `continue`s. `type=reaction` logs an info and `continue`s. Media types call `resolveMediaURL` (`graph.facebook.com`, bearer `WhatsappAdminSystemUserToken`) and `WriteMsg`. `writeMsg` in `backends/rapidpro/msg.go` downloads `http` attachments to S3, inserts the row, and always calls `queueMsgHandling`, which pushes `msg_event`. A task-push error is logged and swallowed. `newMsg` sets status `P`.
- `CheckExternalIDSeen` (`backends/rapidpro/msg.go`) matches a fingerprint of channel, URN identity, external id and text, and the incoming path is the only caller. It does not dedup an outgoing row.
- `claimWACStandbySeen` in `wa_standby.go` is `SET key 1 NX EX` for 24 hours (`wac:standby:seen:<channel UUID>:<message id>`). The key is deleted when the context write returns an error.
- `queueMailroomTask` (`backends/rapidpro/task.go`) `RPUSH`es the typed task on `c:<org id>:<contact id>` and `ZADD`s `handle_contact_event` on `handler:<org id>`. That is the Mailroom contact queue. The Courier send queue is the Redis list `msgs` (`msgQueueName` in `backends/rapidpro/backend.go`), filled by `queue.PushOntoQueue`. `WriteMsg` does not push `msgs`.
- `POST /c/wac/receive` is registered without a UUID in the path (`useUUIDRoutes` false). `receiveEvent` verifies `X-Hub-Signature` with `WhatsappCloudApplicationSecret` before `processCloudWhatsAppPayload`, except the existing `X-Router-Token` branch, which skips the signature. `GetChannel` resolves an active `WAC` channel by `phone_number_id`. Unknown or inactive channels never reach the payload processor.
- `receiveDemoEvent` for channel type `WCD` calls the same `processCloudWhatsAppPayload`. `DescribeURN` for `WAC` returns an empty map, so a new contact created with an empty name does not call Graph.
- The request wrapper in `server.go` uses a 30 second timeout. A returned handler error is written as HTTP 400 by `WriteError`. If the handler called `MarkChannelLogBodyOmitted`, the wrapper strips the body before the error log and the channel log. `LogMsgReceived` and `handleBilling` run only for `Msg` values in the returned event slice. `handleBilling` publishes direction `"I"`.
- Spec 006 owns the pending `wa_conversation_handover` writer. This change does not call it.

## Technical Approach

### Components Affected

| Component | Change | Why |
|-----------|--------|-----|
| `handlers/facebookapp/facebookapp.go` | modified | WAC-only branches for the three fields, before the messages loop. The messages loop calls the shared URN helper. |
| `handlers/facebookapp/wa_seller_echo.go` | new | Echo decode, type split, Redis claim, and the call that persists the row. |
| `courier.Backend` (`backend.go`) and `backends/rapidpro/msg.go` | modified | `WriteSellerEcho` inserts the outgoing row and pushes `seller_msg_event`. `WriteMsg` always pushes `msg_event` and starts at status `P`. |
| `test.go` `MockBackend` | modified | Records seller echoes and can fail the row write and the task push separately. |
| `handlers/facebookapp/wa_seller_echo_test.go` and `handlers/facebookapp/testdata/wac/` | new | Flow tests through `POST /c/wac/receive`. |
| `backends/rapidpro` msg tests | modified | Proves the row, the contact queue, and an empty `msgs` send queue against Postgres and Redis. |

### Flow

`POST /c/wac/receive` still resolves the channel and checks the signature as today. Inside `processCloudWhatsAppPayload`, after the `messaging_handovers` branch and only when `channel.ChannelType() == "WAC"`:

1. `field=history` and `field=smb_app_state_sync`: call `courier.MarkChannelLogBodyOmitted`, append an info (`ignoring history webhook` or `ignoring smb_app_state_sync webhook`), and `continue`. `value.messages` and `value.message_echoes` on that change are not read.
2. `field=smb_message_echoes`: call `courier.MarkChannelLogBodyOmitted`, then for each `value.message_echoes[]` run the echo steps below, then `continue`. A `messages` array on that same change is not written. The first echo that returns an error stops the change: later echoes in that array are not processed, the handler returns the error, and echoes already committed in that request stay claimed.
3. Any other field, and every field when the channel type is not `WAC`, keeps today's fall-through. `WCD` therefore still writes a `history` payload that carries `messages`.

Echo steps, in order:

1. Read `type`. Persisted types are `text`, `image`, `audio`, `video`, `document`, and `sticker`. `reaction` appends `ignoring reaction seller echo`. `edit` appends `ignoring edit seller echo`. `revoke` appends `ignoring revoke seller echo`. Every other type (including `voice`, `location`, `unsupported`, `interactive`) appends `ignoring unknown seller echo type`. The item is skipped. No row, no task, no Redis claim. `edit` and `revoke` do not update an existing row (FR-029).
2. Require an echo id and a timestamp that parses as unix seconds. A missing id or a bad timestamp returns an error, takes no Redis claim, and writes no row.
3. Resolve the shopper with the shared helper. The primary identifier is `to`. The secondary is `to_user_id`. `to` is absent when the phone is unavailable. `from` on the echo is the business number and is not the contact URN. The helper is the block the messages loop uses for `from` / `from_user_id`:
   - both present: phone URN is the message URN, BSUID is the secondary URN, and `AddURNtoContact` attaches the phone when a contact exists for the BSUID and not for the phone;
   - only the phone: that URN;
   - only the BSUID: that URN;
   - neither, or an URN that `urns.NewWhatsAppURN` rejects: the error the messages loop already returns (`no sender identifier in message`, or the URN error). The echo path returns that error so the wrapper responds 400.
   The messages loop keeps its current `WriteAndLogRequestError` on that error. An `AddURNtoContact` failure is logged and does not fail the webhook, which is the messages-loop behavior the helper preserves.
4. Text is `text.body` for `text`, and `caption` for `image`, `audio`, `video`, and `document` (`wacMedia`). A sticker has no caption; its text is empty. There is no profile name on the echo. The contact name passed to the write is empty. `DescribeURN` for `WAC` already returns an empty map, so contact creation does not call Graph.
5. For a media type, `resolveMediaURL` turns the media id into a URL using the admin system-user token. That URL is the attachment. A `resolveMediaURL` error returns before any claim: no row, HTTP 400, and Meta redelivers. The shopper `messages` path stays lenient on `resolveMediaURL` (it logs and still writes). A seller echo that acknowledged without the file would not be retried, and FR-014 requires the file in the room.
6. Claim `wac:seller:echo:seen:<channel UUID>:<echo id>` with `SET NX EX` and TTL `wacSellerEchoSeenTTL` (24 hours), the same command shape as `claimWACStandbySeen`. The connection is closed before the database write. A lost claim (key already held) appends `ignoring duplicate seller echo`, writes nothing, and continues with HTTP 200.
7. `WriteSellerEcho` inserts the row and pushes the task. The S3 download inside that write is covered below. The handler does not append that message to the `events` slice returned to `channelHandleWrapper`, so `LogMsgReceived` does not log the phone and the text, and `handleBilling` does not publish a direction `"I"` create for a message the app already delivered.
8. After a successful write, the caller runs `replaceWhatsAppBSUIDOnContact` for the secondary URN, as the messages loop does, and appends `seller echo recorded`.

`WriteSellerEcho` in `backends/rapidpro`:

- Builds the row with `newMsg(MsgOutgoing, ...)`, then sets status `S` (`courier.MsgSent`), `sent_on` to the echo timestamp, `external_id` to the echo id, and metadata `{"origin":"whatsapp_business_app"}`.
- Downloads `http` attachments with the same loop `writeMsg` uses (`downloadMediaToS3`) before the insert.
- Inserts in a SQL transaction. `queueMailroomTask(rc, "seller_msg_event", orgID, contactID, body)` runs before `COMMIT`. `queueMsgHandling` is not called. `queue.PushOntoQueue` on `msgs` is not called. The spool is not used.
- `contactForURN` creates the contact when the shopper has never written (Journey 2, scenario 2). `new_contact` on the task is that contact's `IsNew_`.
- A queue error rolls the transaction back, deletes the claim, and returns the error. An insert error does the same. The handler returns that error; `server.go` writes HTTP 400. Meta redelivers, the claim is gone, and the next delivery retries both the row and the task.
- `COMMIT` after a successful push keeps the claim.

The task body, which Mailroom reads from the `task` object:

| Field | Source |
|-------|--------|
| `org_id` | channel org |
| `channel_id` | channel id |
| `contact_id` | contact created or found for the URN |
| `urn` | `URN.String()` (`whatsapp:<phone or BSUID>`) |
| `urn_id` | contact URN id |
| `msg_id` | inserted `msgs_msg.id` |
| `msg_uuid` | message UUID |
| `msg_external_id` | echo id |
| `text` | body or caption |
| `attachments` | S3 URLs after download; empty for text |
| `metadata` | `{"origin":"whatsapp_business_app"}` |
| `new_contact` | true when this write created the contact |
| `occurred_on` | echo timestamp, the same instant stored in `sent_on` |

`queueMailroomTask` also writes the outer `type` `seller_msg_event` and the `handle_contact_event` score, which is the per-contact ordering `msg_event` already uses.

This path does not call `applyWACThreadOwner`, `WriteContactLastSeen`, `CheckExternalIDSeen`, or `WriteExternalIDSeen`.

### Rejected Alternatives

- Pushing `msg_event` with the seller marker in metadata. Mailroom's `msg_event` handler treats the text as a shopper message and can route it to the AI agent.
- Reusing `CheckExternalIDSeen`. Its fingerprint is the incoming-message dedup, and an outgoing echo would not match it.
- Inserting with status `P` or `Q`. Mailroom enqueues outgoing rows in status `Q` onto Courier's send queue, which would send the echo to the shopper again (BD-003).
- A `COURIER_*` flag around the branch. Constitution XVIII forbids a flag for a single case, and the product flag lives in Integrations and only controls the drawer (FR-024). `smb_message_echoes` arrives for Coexistence numbers (FR-008, NFR-003).
- Handling echoes by copying them into `value.messages`. That loop creates an incoming message and pushes `msg_event`.
- Acknowledging a media echo when `resolveMediaURL` fails and storing the caption only. Meta would not redeliver the file.

## Contracts

| Interface | Change | Version impact | Backward compatible |
|-----------|--------|----------------|---------------------|
| `POST /c/wac/receive` | modified behavior for `field` `smb_message_echoes`, `history`, and `smb_app_state_sync` on `WAC` | minor | yes for the HTTP response (200 on success and on an ignored item; 400 when the signature is missing or the write fails, which is the existing `WriteError` status). `history` no longer creates `msgs_msg` rows. |
| Redis contact task `seller_msg_event` on `c:<org id>:<contact id>` | added | minor | no for a Mailroom that rejects unknown contact event types. The compatibility path is the rollout order: Mailroom handles the type in production first. The payload is additive; `msg_event` is unchanged. |
| `msgs_msg` row for a seller echo | added rows, no new column | minor | yes. Status `S`, direction `O`, and metadata `origin` are existing column shapes. Readers that ignore an unknown metadata key stay valid. |
| `COURIER_*` configuration | unchanged | none | yes |

`WriteSellerEcho` is an internal `Backend` method, not a network contract. The public contract Mailroom implements is the Redis task and the metadata marker.

**Seller marker**: `msgs_msg.metadata` is the JSON object `{"origin":"whatsapp_business_app"}`. The same object is `metadata` on the task. It is how Mailroom and the context builder tell a seller echo from an AI-agent message and a Live Desk message. It is not a display name (BD-005).

**Consumers affected**: Mailroom is the consumer of `seller_msg_event` and of the metadata marker. Integrations and chats-engine do not read this task. Courier's sender does not read the row, because it is never pushed onto `msgs`.

## Data Model and Migrations

- **`msgs_msg`**: one new row per persisted echo. `direction` `O`, `status` `S`, `visibility` `V`, `external_id` the echo id, `sent_on` the echo timestamp, `text` the body or caption, `attachments` the S3 URLs, `metadata` the origin object. `contact_id` and `contact_urn_id` point at the shopper contact, created on this path when none exists. No author column is written.
- **`contacts_contact` / contact URNs**: created or extended only through the existing `contactForURN`, `AddURNtoContact`, and `ReplaceWhatsAppBSUIDOnContact` paths. No new column.
- **Redis**: `wac:seller:echo:seen:<channel UUID>:<echo id>` = `1`, TTL 24 hours. The key is the dedup claim. It is deleted when the row and the task do not both commit. No other writer mutates it.

**Migrations**: none. Courier does not own the Postgres schema (`backends/rapidpro/schema.sql` is the test fixture and is not changed). The previous Courier release does not require a new column. It does not select these rows onto the send queue. Rolling Courier back leaves the committed rows in place as already-sent outgoing messages, which matches BD-003. The new Redis keys expire on their own.

## Non-Functional Requirements

### Peak Load

Service-wide inbound peak, the same series specs 005 through 012 declare: **242.9 req/s** (1-minute rate) at 2026-10-28 14:06 UTC, from Mimir `istio_requests_total{destination_workload="courier", reporter="destination"}` over 2026-10-07 to 2026-11-06. Istio has no path label, so `/c/wac/receive` is not a separate series. The per-route peak used here is that service peak.

Added work if every request at that peak were one WAC seller echo with media: **242.9** Graph media GETs/s, **242.9** S3 uploads/s, **242.9** `SET NX`/s, **242.9** inserts/s, and **242.9** contact-queue pushes/s. A webhook with several echoes repeats that once per echo. Real Coexistence traffic is the 1:1 volume of those numbers plus the seller's own messages, which is a fraction of the service peak. `history` and `smb_app_state_sync` add no write.

The product bound on this path is inherited SC-002 / NFR-001: the seller message is in the room within 10 seconds. Courier's part is the synchronous webhook. The request context times out at 30 seconds (`server.go`) and `WriteMsg` / this write use `backendTimeout` (20 seconds). `utils.GetHTTPClient` is 60 seconds and is capped in practice by those two. The Graph GET plus the S3 upload is the main cost inside the 10 seconds. This spec does not change those timeouts.

### Observability

Structured logrus fields, on the events below. Fields are `event`, `channel_uuid`, `org_id`, `external_id` (the echo id), `msg_uuid` when the row exists, `contact_uuid` when the contact was resolved, and `reason` for a skip. Logs do not include the phone, the BSUID, the message text, the caption, or the media URL.

| `event` | When |
|---------|------|
| `wac_seller_echo_persisted` | row and task committed |
| `wac_seller_echo_ignored` | reaction, edit, revoke, unknown type, or duplicate id |
| `wac_seller_echo_write_failed` | URN, media, insert, or task-push failure |

`field=history` and `field=smb_app_state_sync` do not add an error log. The HTTP info string is the record.

The handler calls `MarkChannelLogBodyOmitted` for these three fields on `WAC` before it handles them, the same call the `standby` branch makes. The channel log and the wrapper error log then omit the body, so a failure does not write the shopper phone or the seller text to logrus. A `field=messages` webhook still logs its body.

Correlation identifiers are `channel_uuid`, `msg_uuid`, and `external_id`. Sentry receives the existing handler-error path (`writeAndLogRequestError`) with those fields. The contact UUID is present once the contact has been resolved. A failure before that (bad URN, missing id) has no contact UUID; the channel UUID and the echo id are the filter. The pre-existing wrapper line that logs `msg_urn` and `msg_text` from `LogMsgReceived` does not run for this path, because the echo is not returned as a `Msg` event.

### Failure Handling

| Dependency | Timeout | On failure | Retry |
|------------|---------|------------|-------|
| `X-Hub-Signature` check | in-process | HTTP 400, no write | Meta may redeliver; still rejected until the signature is valid |
| Graph `resolveMediaURL` and S3 `downloadMediaToS3` | request 30s, write context 20s, HTTP client 60s | error returned, claim deleted if taken, no committed row, HTTP 400 | Meta redelivery. No in-process retry loop. A Graph 4xx is not retried inside the process; Meta's redelivery is what repeats it, and it stops when Meta stops |
| Postgres insert | `backendTimeout` 20s | transaction rolled back, claim deleted, HTTP 400 | Meta redelivery, idempotent because the claim was released and no row remains |
| Redis `SET` / `DEL` and `queueMailroomTask` | the Redis pool's existing command timeout | claim deleted, transaction rolled back, HTTP 400 | Meta redelivery. The task push is one attempt per delivery |

Idempotency key: the echo id scoped by channel UUID, held for 24 hours after a commit. A second delivery with the same id on the same channel does not insert a second row and does not push a second task. The same id on another channel is a different key.

A crash after `RPUSH` and before `COMMIT` can leave a task whose row rolled back. The claim is not kept unless `COMMIT` succeeded. The next Meta delivery writes the row and pushes a second task. The orphan task is Mailroom's missing-row error. This spec does not add a repair job for that window.

`history` and `smb_app_state_sync` have no downstream call. They return 200.

### Security and Authorization

The trust boundary is the Meta webhook body on `POST /c/wac/receive`. `receiveEvent` verifies `X-Hub-Signature` with `WhatsappCloudApplicationSecret` (`hmac` in `validateSignature`) before any echo side effect, except the existing `X-Router-Token` branch, which this change does not widen. `GetChannel` loads an active `WAC` channel by `phone_number_id` and rejects an unknown or inactive channel before `processCloudWhatsAppPayload`.

The handler accepts `to`, `to_user_id`, `id`, `timestamp`, `type`, text, caption, and media id. Type is an allow-list. The timestamp is parsed as unix seconds. URNs go through `urns.NewWhatsAppURN`. The media id is passed to `resolveMediaURL`, which calls Graph; the payload does not supply the URL that is fetched. `downloadMediaToS3` parses that Graph URL with the existing checks. Org, channel, direction, and status are set in `WriteSellerEcho` from the resolved channel and from constants. They are not taken from the payload.

The Graph call uses `WhatsappAdminSystemUserToken`, already injected as a `COURIER_*` variable. No new secret and no new flag.

## Test Strategy

| Success / acceptance criterion | How this repository proves it |
|--------------------------------|-------------------------------|
| Inherited SC-001 (no AI reply to the shopper after the attendance opens, except a reply already in progress) | The echo flow test asserts the contact queue receives `seller_msg_event` and does not receive `msg_event`. That is the Courier condition for SC-001. Mailroom proves the agent stays silent. |
| Inherited SC-002 (a message sent from the app is visible in the room within 10 seconds) | The text and image flow tests assert the outgoing row and the task are committed before the handler returns 200. The room and the 10 second clock include Mailroom and Live Desk. |
| Inherited SC-003 (the number is connected in under 5 minutes) | No Courier behavior. Integrations owns the funnel (FR-001 to FR-005, FR-026). This repository does not add a test that claims to prove SC-003. |

**Flow coverage**: tests in `handlers/facebookapp/wa_seller_echo_test.go` post to `/c/wac/receive` with `addValidSignatureWAC`, on the same mock-backend and Redis harness the standby tests use (`newWACStandbyHarness`). Fixtures live in `handlers/facebookapp/testdata/wac/`.

- Text echo with `to` and `to_user_id`: one outgoing message, phone URN, secondary BSUID, metadata origin, status `S`, `sent_on` equal to the echo timestamp, external id equal to the echo id, `seller_msg_event` body as in Contracts, `LenQueuedMsgs` 0 (no `WriteMsg`).
- Image echo: `graphURL` pointed at an `httptest` server, as the existing WAC media tests do. The attachment passed to `WriteSellerEcho` is the URL from the Graph response. Caption is the text. Audio, video, and document use that same Graph stub: the caption is the text. A sticker has no caption, so its text is empty, and the attachment is the Graph URL.
- Reaction, edit, revoke, and an unknown type: HTTP 200, info `ignoring reaction seller echo`, `ignoring edit seller echo`, `ignoring revoke seller echo`, or `ignoring unknown seller echo type`. No seller message, no task. The edit and revoke cases run after a stored text echo and the original text is unchanged. A persisted echo's HTTP 200 info is `seller echo recorded`.
- BSUID-only echo (`to` omitted, `to_user_id` set): the message URN is the BSUID.
- Seller-initiated echo for a shopper with no contact: the write reports `new_contact` true and the contact name is empty.
- Phone plus BSUID when the contact exists only for the BSUID: the phone is attached to that contact and the message URN is the phone. This is the shared helper's attach branch, already covered for `messages` by `Receive Message Phone and BSUID Existing BSUID Contact`, and repeated here for the echo call site.
- `field=history` whose value contains both `messages` and `message_echoes`: HTTP 200, the history info, no `WriteMsg`, no `WriteSellerEcho`.
- `field=smb_app_state_sync`: HTTP 200, the sync info, no write.
- The same echo id delivered twice: one message, one task, the seen key exists, its TTL is greater than 0 and at most 86400.
- The same echo id on a second WAC channel: a second message. The key includes the channel UUID.
- `WCD` `POST /c/wcd/<uuid>/receive` with `smb_message_echoes`: no `WriteSellerEcho`. `WCD` with a `history` body that contains `messages`: still follows today's fall-through (`WriteMsg` for those messages).
- A normal `field=messages` text webhook, the existing `helloWAC.json` case, still calls `WriteMsg`. The existing `Receive Unsupported Message Type` case (`testdata/wac/unsupportedMessageWAC.json`, `type=unsupported`) still returns 200 and does not write that message. The branch does not read the error code, so 131060 on `type=unsupported` stays on that `continue`.
- Missing `X-Hub-Signature` on `smb_message_echoes`: HTTP 400, no seller message, no Redis key.

A test in `backends/rapidpro` against the CI Postgres and Redis calls `WriteSellerEcho` and asserts direction `O`, status `S`, `sent_on`, the metadata object, a `seller_msg_event` on `c:<org>:<contact>`, no `msg_event` on that list, and no new entry on the `msgs` send queue. A media URL whose GET fails at the transport (closed `httptest` server) returns an error and leaves no row. `downloadMediaToS3` does not treat an HTTP status by itself as failure, and this change does not add that check to the shared downloader.

**Failure paths covered**:

- `resolveMediaURL` failure and S3 download failure: HTTP 400, no row, claim absent, so a second delivery can persist.
- `WriteSellerEcho` insert error and task-push error, injected on the mock the way `SetErrorOnWAHandover` injects a standby failure: HTTP 400, claim absent, no recorded seller message.
- Missing `to` and `to_user_id`, and a timestamp that does not parse: HTTP 400, no claim.
- One change with two echoes, the first valid and the second with a timestamp that does not parse: HTTP 400. The first echo is committed and its seen key remains. The second echo has no row and no seen key.

**Stubbed at the boundary**: Graph is an `httptest` server. Meta is the fixture body. The handler suite uses `MockBackend` plus the test Redis, which is the standby harness, and does not call Meta or S3. The rapidpro test uses the CI Postgres and Redis and does not stub the insert or `queueMailroomTask`. S3 in that test is the `httptest` URL fed to the existing download function.

## Rollout and Rollback

Mailroom ships a release that handles `seller_msg_event` and reads metadata `origin` = `whatsapp_business_app`, and that release is in production before this Courier change. Shipping Courier first makes Mailroom drop the task with `unknown contact event type` and stop that contact's queue.

There is no `COURIER_*` flag and no Courier feature flag. Once Courier is deployed, a Coexistence number's echoes are persisted. Numbers that are not Coexistence do not receive `smb_message_echoes` (FR-008, NFR-003). The Integrations flag only controls the drawer (FR-024) and is not read here.

Rollback is a Courier revert. Committed echo rows stay as status `S` outgoing messages and are not sent. Seen keys expire after 24 hours. Mailroom stays on the release that understands `seller_msg_event` until contact queues no longer contain that type. Reverting Mailroom while Courier still pushes the type stalls those contact queues.

The implementation pull request adds a `WENI-CHANGELOG.md` entry. `CHANGELOG.md` is not edited.

## Constitution Alignment

| Principle | How this spec complies | Exception + justification |
|-----------|------------------------|---------------------------|
| II. Secrets and Supply Chain | The Graph call uses the existing `WhatsappAdminSystemUserToken`. No new secret is committed and no new `COURIER_*` variable is added. | none |
| III. Structured, Privacy-Safe Observability | New logs are structured and carry channel UUID, org id, echo id, message UUID, and contact UUID. The three new fields call `MarkChannelLogBodyOmitted`. The echo is not returned as a `Msg`, so `LogMsgReceived` does not run. | none |
| IV. Versioned Contracts | The new task and the metadata key are versioned in Contracts. `msg_event` and `COURIER_*` are unchanged. | The task is not safe for a Mailroom that rejects unknown types. The compatibility path is Mailroom first, recorded in Rollout. |
| V. Specification Traceability | This spec opens with the mandated inheritance block, pins one product spec by commit, and does not redefine the problem, the journeys, or the success criteria. | The product commit has no exact tag (`git describe --tags --exact-match` fails). Principle V also says the product spec must be tagged before the engineering spec exists. The pin is commit `f43c28db9e910f8029f7528159283653c0cec5f9`, the local `origin/023-wa-coexistence-seller` tip, and the file is clean. Replace the pin with the tag when the product repository tags that commit. |
| VI. No Silent Divergence | `Divergences` is `none`. | none |
| VIII. Release Changelog | Rollout requires a `WENI-CHANGELOG.md` entry on the implementation pull request. | none |
| IX. Never Trust the Client | Signature and channel lookup run before the new writes. Type, timestamp, URN, and media id are checked at the handler. Direction and status are set in the backend. | The existing `X-Router-Token` skip of the signature is unchanged. |
| X. Fail Gracefully and Predictably | Graph and S3 use the shared HTTP client. The insert and the task push commit together. Failures return the existing HTTP 400. No spool write and no panic path is added. | none |
| XI. Bounded Retry Over REST | The Graph GET is a read through the existing `resolveMediaURL`, which does not retry. A failure fails the webhook. Meta redelivers. The Mailroom handoff is Redis, not REST. The dedup key makes the redelivery idempotent. | No new in-process retry constants. Adding a retry loop around `resolveMediaURL` would change the shared media fetch for shopper messages, which this spec leaves as it is. |
| XII. Stateless, Peak-Sized Services | The claim is Redis with a TTL and the channel UUID in the key. The row is Postgres. No new local-disk state and no new in-process cache. The peak is declared above. Echo handling is one item at a time, using the existing contact lookup. | Per-route peak is the service-wide series, because Istio has no path label. Same series as specs 005 through 012. |
| XIII. Diagnosable Errors | Handler errors go out through the existing error path with channel UUID, org id, echo id, and, once known, contact UUID and message UUID. | A failure before the contact exists has no contact UUID. The echo id and the channel UUID are the filter. |
| XIV. Tests Exercise Flows | The cases in Test Strategy enter through `POST /c/wac/receive`, including the signature refusal, the write failure, and the queue failure. | The handler suite uses `MockBackend`, which is the harness the WAC standby flows already use. The rapidpro test covers the real insert and the real queue. |
| XV. Explicit Over Clever | Field names, the task type, the metadata origin, the Redis prefix, and the 24 hour TTL are named constants. | none |
| XVI. Contained Changes | The new branches are WAC-only. Thread ownership, standby, handover, the pending context writer, `WCD` fall-through, and `type=unsupported` stay as they are. | none |
| XVII. Code Clarity and Language | This spec and the new identifiers are English. The product title in the inheritance block is the product document's title. | none |
| XVIII. Proportional Design | No new `COURIER_*` flag and no second media downloader. One `Backend` method, because `WriteMsg` always queues `msg_event` and always starts at status `P`, and the handler package cannot set those `DBMsg` fields. | none |
| XIX. Verification Integrity | Graph is `httptest`. Tests do not call Meta. The rapidpro test does not stub the insert or the queue push. | none |
| XX. Explicit, Scoped Authorization | The route keeps its signature check and its channel lookup. The new write is scoped by the channel loaded for that `phone_number_id`. Payload fields do not set org, channel, direction, or status. | none |
| XXI. Backward-Compatible Data Evolution | No schema change. The Redis task is a new type, deployed only after Mailroom accepts it. A Courier rollback does not drop committed rows and does not require a schema rollback. | none |

## Implementation Decisions

- **WAC gate**: the three field branches run only when the channel type is `WAC`. `processCloudWhatsAppPayload` is also the `WCD` demo handler, and that type keeps falling through to the messages loop.
- **Task name**: `seller_msg_event`, the name agreed for the Mailroom contract.
- **Metadata**: `{"origin":"whatsapp_business_app"}` on the row and on the task. One key, so Mailroom and the context builder share a single check.
- **Dedup key**: `wac:seller:echo:seen:<channel UUID>:<echo id>`, TTL 24 hours, separate from `wac:standby:seen` so a standby claim and an echo claim do not block each other.
- **Commit order**: the SQL transaction commits only after `queueMailroomTask` succeeds. The claim is deleted when that unit rolls back. A duplicate delivery after a successful commit is a 200 with no second row.
- **Events slice**: the persisted echo is not returned to `channelHandleWrapper`. Returning it would log the phone and the text and would publish a billing create with direction `"I"`.
- **Channel log body**: omitted for the three fields via the existing `MarkChannelLogBodyOmitted` hook.
- **Last seen and thread owner**: a seller echo does not update contact last seen and does not write `wac:thread_owner:*`.
- **Media failure**: fails the webhook and releases the claim. The shopper messages loop is not changed.
- **`voice` and any type outside the six persisted types**: ignored with HTTP 200. The info strings are `ignoring reaction seller echo`, `ignoring edit seller echo`, `ignoring revoke seller echo`, and `ignoring unknown seller echo type`. A persisted echo appends `seller echo recorded`. `edit` and `revoke` do not update the first row.
- **Batch**: the first echo error stops that change. Echoes already committed in the same request stay claimed.
- **Empty contact name**: the echo has no profile name, and the write passes an empty name. `DescribeURN` for `WAC` already returns nothing, so no Graph profile lookup is added.
- **Shared helper**: `resolveWhatsAppContactURNs` in `handlers/facebookapp`, used by the messages loop (`from`, `from_user_id`) and by the echo path (`to`, `to_user_id`). The messages loop's HTTP error handling stays where it is.

## Divergences

none
