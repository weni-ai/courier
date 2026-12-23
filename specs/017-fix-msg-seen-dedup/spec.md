# Engineering Specification: Fix Short-Window Inbound Dedup

**Repository**: courier (weni-ai/courier) — backend

**Feature Branch**: `017-fix-msg-seen-dedup`

**Created**: 2026-12-23

**Status**: Draft

**Cycle**: SDD lite (this spec, then implement directly; no plan/tasks).

## Origin Without Product Spec

- Product Spec: none
- Problem: Courier's short Redis seen-window (`checkMsgSeen` in `backends/rapidpro/msg.go`) treats two inbound messages from the same channel and contact as duplicates when their text is equal, even when the provider assigned distinct `external_id`s, so WhatsApp Cloud carousel taps that share the title `Agregar` are dropped after the first: HTTP 200 returns the first UUID, `WriteMsg` is a no-op, and Mailroom never sees the later item. The same collapse hits every other inbound type whose visible text can repeat whenever the handler calls `NewIncomingMsg` before `WithExternalID`.
- Acceptance criteria:
  - **AC-01**: Reproducing the 2026-11-27 WhatsApp Cloud carousel (three `button_reply` taps with title `Agregar`, button ids `21742#1`, `3790#1` and `3796#1`, distinct wamids, all inside the short window) persists three `msgs_msg` rows, each with its own UUID and `msg_id`, and queues three `msg_event` tasks.
  - **AC-02**: Two WhatsApp inbound messages from the same contact, same text, distinct wamids, inside the short window, are both persisted. This holds for `button_reply` and for at least one other type (`text` or `list_reply`), on WAC (`handlers/facebookapp`) and on WA (`handlers/whatsapp`; D3 and TXW share that handler).
  - **AC-03**: A real Meta redelivery (same wamid, same text) stays deduplicated: HTTP 200, no second `msgs_msg` row.
  - **AC-04**: The existing WAC duplicate fixture (`handlers/facebookapp/testdata/wac/duplicateWAC.json`, label `Receive Duplicate Valid Message`) still passes. The existing `No Duplicate Receive Message` cases of FBA, IG and FB still pass.
  - **AC-05**: On WWC, Telegram, Facebook (FBA and FB), Instagram and e-mail, two distinct inbound messages from the same contact, same text, distinct `external_id`s, inside the short window, are both persisted when the handler sets `external_id`. A retry that reuses the same `external_id` stays deduplicated on the channels that already call `CheckExternalIDSeen` (WAC, WA/D3/TXW, FBA, IG, FB).
  - **AC-06**: Inbound messages that reach `WriteMsg` with an empty `external_id` keep the current text-window collapse: a second message with the same channel, URN and text inside the window is a no-op. This covers WWC without a valid `Message.ID`, e-mail without a usable `Message-ID`, Instagram `messaging_feedback`, Instagram handoff triggers that carry no `mid`, and the WAC handover empty message.
  - **AC-07**: Existing receive tests of handlers outside the channel list in this spec still pass (`go test -p=1 ./...`).

## Scope in This Repository

**This repository implements**:

- A new short-window duplicate criterion in the RapidPro backend: when the inbound message has a non-empty `external_id` at write time, identity is channel + URN + `external_id`; when `external_id` is empty, identity remains channel + URN + text.
- Moving that check from `NewIncomingMsg` (text only, `external_id` not yet set) to the write path (`WriteMsg` and `WriteIGDMHandoff`), after handlers have called `WithExternalID`.
- Keeping `CheckExternalIDSeen` / `WriteExternalIDSeen` unchanged as the 24-hour Meta (and FBA/IG/FB) redelivery guard.
- Backend tests against Postgres and Redis that reproduce AC-01, AC-02, AC-05 and AC-06, plus the existing handler duplicate fixtures for AC-03 and AC-04.
- A `WENI-CHANGELOG.md` entry for the user-visible inbound fix.

**Out of scope here**:

- Mailroom / manager grouping of inbound messages, and any cart or catalog logic that consumes those messages. Courier's job is to persist the three WhatsApp rows and queue the three `msg_event`s.
- Changing WhatsApp `button_reply` / `list_reply` text from the button title to the button id. Flows and Mailroom already match on the stored title.
- Accepting Telegram `callback_query` (`handlers/telegram/telegram.go` still ignores `MessageID == 0`).
- Turning Facebook or Instagram postbacks into `msgs_msg` rows (they stay `WriteChannelEvent`).
- Adding `CheckExternalIDSeen` to WWC, Telegram or e-mail. Those handlers do not call it today; this spec does not add a 24-hour window for them.
- Surveying every remaining channel handler, unless an existing receive test fails after the backend change.
- The operational Slack reply to the CX report. That follow-up happens after the fix is in production.

**Depends on**:

- Mailroom already consumes one `msg_event` per persisted inbound `msgs_msg`. No Mailroom change is required for the three WhatsApp taps to reach the agent once Courier writes them.
- Postgres schema stays owned by Weni Flows. This change writes the same `msgs_msg` columns Courier already writes.

## Current State

Survey of the RapidPro backend and of the handlers named in the request. Every listed handler calls `NewIncomingMsg` before `WithExternalID`.

### Short-window seen check

- `backends/rapidpro/backend.go` `NewIncomingMsg` (L234–L252) builds the `DBMsg`, then calls `checkMsgSeen`. On a hit it copies the previous UUID and sets `alreadyWritten = true`. At this point `ExternalID_` is still empty and `Attachments_` is still nil: the handler has not chained `WithExternalID` yet.
- `checkMsgSeen` (`backends/rapidpro/msg.go` L681–L710) looks up Redis hash `seen:msgs:<UTC minute>:<even second>` under field `urnFingerprint()` = `channelUUID:urnIdentity` (`msg.go` L976–L978). It reads the current 2-second bucket and the previous one (`now` and `now-2s`), so the effective window is about 2–4 seconds. Lua `luaMsgSeen` (L666–L677) returns the stored value or nil. Redis errors are discarded (`found, _ := redis.String(...)`).
- Duplicate rule today:
  - Stored value is `UUID|text`, or `UUID|text|external_id` when `writeMsgSeen` saw both a non-empty `ExternalID_` and a non-nil `Attachments_` (`msg.go` L726–L730).
  - If the stored value has three `|`-separated fields and the stored text is empty, the third field is compared with the *current* `msg.ExternalID_`. During `NewIncomingMsg` that field is empty, so this branch almost never matches an inbound retry.
  - Otherwise the message is a duplicate when `found[37:] == msg.Text()`. `external_id` and button payload are not part of the comparison.
- `writeMsgSeen` (`msg.go` L719–L736) runs at the end of `writeMsg` (`msg.go` L90), after the insert (or spool). TTL of the hash is 5 seconds (`luaWriteMsgSeen` L712–L714). `clearMsgSeen` (`msg.go` L739–L748) deletes the contact's field when an outbound message is popped (`backends/rapidpro/backend.go` L287).
- `WriteMsg` / `writeMsg` (`msg.go` L56–L61) returns nil immediately when `alreadyWritten` is true: no insert, no `msg_event`, `ID_` stays 0. `LogMsgReceived` (`log.go` L28–L38) then logs `msg_id` as 0 / null. No Sentry event is raised.
- `CheckExternalIDSeen` (`backend.go` L622–L631, `checkExternalIDSeen` in `msg.go` L764–L788) is a separate 24-hour window keyed by `channelUUID:urnIdentity|external_id`. It is not the cause of this bug on WhatsApp: the three carousel taps had distinct wamids. It must keep dropping a real Meta redelivery of the same wamid.
- `TestDupes` and `TestWriteMsg` (`backends/rapidpro/backend_test.go` L1285–L1336 and L1630–L1696) lock the current text-window behaviour for messages created without `external_id`. `TestEmptyHandoverMsgsCollapseInSeenWindow` (`backends/rapidpro/wa_conversation_handover_test.go` L390–L404) records that two empty-text messages in the window collapse.
- `MockBackend.NewIncomingMsg` (`test.go` L258–L260) does not implement the seen window. Handler tests through `RunChannelTestCases` (`handlers/test.go` L467) therefore cannot observe this bug. `MockBackend.CheckExternalIDSeen` (`test.go` L1019–L1028) only remembers `external_id`s, which is why `duplicateWAC.json` still passes today.

### Handler order and identity, per channel

| Channel | Handler | `NewIncomingMsg` text | `external_id` | `CheckExternalIDSeen` | Same collapse today? |
|---------|---------|----------------------|---------------|----------------------|----------------------|
| WAC | `handlers/facebookapp/facebookapp.go` `processCloudWhatsAppPayload` L1410 then L1426 | `button_reply` / `list_reply` use `Title` (L1374–L1377). Button id is not copied into text. | wamid `msg.ID` | yes, after `WithExternalID` | yes, when titles match |
| WA, D3, TXW | `handlers/whatsapp/whatsapp.go` L335–L336 | same `Title` rule (L305–L308) | wamid `msg.ID` | yes | yes |
| WAC handover empty message | `handlers/facebookapp/wa_handover_message.go` L176 | empty text, no `WithExternalID` | empty on purpose | no | yes (already recorded) |
| WWC | `handlers/weniwebchat/weniwebchat.go` L140–L158 | `payload.Message.Text` | only if `acceptInboundMessageID` (`human_support.go` L84–L86, pattern `^[A-Za-z0-9_-]{1,64}$`) | no | yes for two taps with the same text; a missing or rejected id leaves only the text window |
| TG | `handlers/telegram/telegram.go` L131 | `text` or `caption` | `message_id` as decimal string | no | yes for two messages with the same text. `callback_query` never reaches `NewIncomingMsg` (`MessageID == 0`, L57–L58) |
| FBA | `handlers/facebookapp/facebookapp.go` L2059–L2060 | `message.text` (quick-reply title arrives here) | `mid` | yes | yes for two quick replies with the same title and distinct mids |
| FB | `handlers/facebook/facebook.go` L383–L384 | `message.text` | `mid` | yes | yes, same as FBA |
| IG DM | same FBA messaging branch | `message.text` | `mid` | yes | yes |
| IG comments | `facebookapp.go` L1801–L1802 | comment text | comment id | yes | yes if two comments share text and have distinct ids |
| IG `messaging_feedback` | `facebookapp.go` L2124–L2125 | joined payloads | none | called, but `ExternalID` is empty so the 24 h key is weak | yes, text window only |
| IG handoff | `handlers/facebookapp/ig_dm_handoff.go` L162–L169; content in `igDMHandoffContent` L193–L240 | trigger-specific | `mid` for message-shaped and postback; empty for opt-in, referral, unknown, messaging_feedback | yes | message-shaped with distinct mids collapse on text today; triggers without `mid` stay on the text window |
| E-mail | `handlers/email/email.go` L111–L118 | inbound body | normalised `Message-ID` when present and `<= maxExternalIDLength` | no | yes for two mails with the same body; no `Message-ID` leaves only the text window |

Facebook and Instagram postbacks call `WriteChannelEvent`, not `NewIncomingMsg`. The message seen-window does not apply to them.

`WriteIGDMHandoff` (`backends/rapidpro/msg.go` L186–L189) honours `alreadyWritten` but does not call `writeMsgSeen`. After this change the write path of the handoff must apply the same seen check as `WriteMsg`, otherwise IG secondary rows would lose the empty-id text window that `NewIncomingMsg` applies today.

### Authenticity already in place (unchanged)

- WAC / FBA / IG: `validateSignature` (`facebookapp.go`, `X-Hub-Signature`, `hmac.Equal`). WAC also accepts `X-Router-Token` on `receiveEvent` (L1106–L1118).
- WA / D3 / TXW, Telegram, WWC receive, FB receive, e-mail receive: channel resolved by type + UUID in the route (`handlers/base.go` `GetChannel`). Unknown or inactive channels never reach `NewIncomingMsg`. This spec adds no route and changes no authenticity check.

## Technical Approach

### Components Affected

| Component | Change | Why |
|-----------|--------|-----|
| `backends/rapidpro/backend.go` `NewIncomingMsg` | modified | Stop calling `checkMsgSeen` here. `external_id` is not set yet, so a text-only check is what drops distinct WhatsApp taps. |
| `backends/rapidpro/msg.go` `checkMsgSeen` / `writeMsgSeen` | modified | New identity rule. Encode whether the stored sighting used `external_id` or text. Keep the 2-second buckets, the previous-window lookup, the 5-second TTL, and `urnFingerprint()`. |
| `backends/rapidpro/msg.go` `writeMsg` | modified | Run the seen check at the start of the write, after the handler has set `ExternalID_`. On a hit, set `alreadyWritten`, copy the previous UUID, return nil. On a miss, insert as today and then `writeMsgSeen`. |
| `backends/rapidpro/msg.go` `writeIGDMHandoff` | modified | Same seen check and `writeMsgSeen` as `WriteMsg`, so IG handoff rows keep a write-time window. |
| `backends/rapidpro/backend_test.go` | modified | Update `TestDupes` / `TestWriteMsg` so they still prove the empty-id text window, now observed after `WriteMsg`. Add cases for distinct `external_id`s with equal text, and for a repeated `external_id`. |
| `backends/rapidpro/wa_conversation_handover_test.go` | modified | Keep `TestEmptyHandoverMsgsCollapseInSeenWindow` passing under the write-time check. |
| Handler packages listed in Current State | unchanged | They already set `external_id` when the provider sends one. The backend change covers them. |
| `handlers/facebookapp/facebookapp_test.go`, `handlers/whatsapp/whatsapp_test.go`, `handlers/facebook/facebook_test.go` | unchanged unless a fixture must be added | Existing duplicate labels stay the Meta/Facebook redelivery proof (AC-03, AC-04). |
| `WENI-CHANGELOG.md` | modified | User-visible inbound fix. |

### Flow

WhatsApp Cloud carousel tap (`POST /c/wac/receive`):

1. `receiveEvent` resolves the WAC channel and verifies `X-Hub-Signature` or `X-Router-Token`.
2. `processCloudWhatsAppPayload` sets `text` to `button_reply.Title` (`Agregar`) and builds `NewIncomingMsg(channel, urn, text)`. After this change the call always returns a fresh UUID and `alreadyWritten == false`.
3. The handler chains `WithExternalID(wamid)`, optional metadata, then `CheckExternalIDSeen`. A repeated wamid still becomes `alreadyWritten` here.
4. `WriteMsg` runs the short-window check:
   - First tap, wamid A: miss, insert `msgs_msg`, queue `msg_event`, `writeMsgSeen` stores identity `id:A`.
   - Second tap, same title, wamid B: `CheckExternalIDSeen` misses; short window sees a previous sighting for this channel+URN whose identity is `id:A`, which is not `id:B`, so it inserts a second row and queues a second `msg_event`.
   - Meta redelivers wamid A: `CheckExternalIDSeen` hits (24 h). Even if that key had expired, the short window would hit only while `id:A` is still the stored identity. HTTP 200, no second row.
5. The HTTP body still returns one receive datum per webhook message, now with three distinct UUIDs for the three taps.

The same write-time check runs for WA/D3/TXW, WWC, Telegram, FBA, FB, IG, e-mail, and any other handler that ends in `WriteMsg`. Handlers do not change.

Empty `external_id` at `WriteMsg`:

1. `NewIncomingMsg` still does not consult Redis.
2. `WriteMsg` compares channel + URN + text with the previous sighting.
3. Equal text inside the window: `alreadyWritten`, previous UUID, no insert. Different text: insert.

IG handoff with both routing flags on uses `WriteIGDMHandoff` instead of `WriteMsg`. That function applies the same check before insert.

### Channel survey outcome (required by the request)

| Channel | Same discard today? | Covered by the new criterion without regression? |
|---------|---------------------|--------------------------------------------------|
| WAC | Yes. `button_reply` and `list_reply` store the title; two taps with the same title and distinct wamids collapse. Plain text with the same body collapses too. | Yes. Distinct wamids persist. Same wamid still dropped by `CheckExternalIDSeen`. |
| WA / D3 / TXW | Yes, same title rule and same `NewIncomingMsg` order. | Yes, same as WAC. |
| WWC | Yes when two payloads share `Message.Text`. Distinct valid `Message.ID`s do not save them today. | Yes when `acceptInboundMessageID` accepts both ids. When the id is missing or rejected, AC-06 keeps the text window, which is the retry path this channel has (no `CheckExternalIDSeen`). |
| Telegram | Yes for two messages with the same text or caption and distinct `message_id`s. `callback_query` is ignored and stays out of scope. | Yes. Distinct `message_id`s persist. A Telegram retry of the same `message_id` inside the short window is dropped by the new id rule. After the window, Telegram still has no 24 h guard; that is today's behaviour and is not widened here. |
| FBA | Yes for two DMs or quick replies with the same `message.text` and distinct mids. Postback is a channel event and is unaffected. | Yes. Distinct mids persist. Same mid stays dropped by `CheckExternalIDSeen`. |
| FB | Yes, same as FBA. | Yes, same as FBA. |
| IG | Yes for DMs and comments with distinct ids and equal text. `messaging_feedback` has no `external_id`. | DMs and comments: yes. `messaging_feedback` and handoff triggers without `mid`: AC-06 text window. |
| E-mail | Yes for two mails with the same body. Distinct `Message-ID`s do not save them today. | Yes when both mails carry a usable `Message-ID`. Without `Message-ID`, AC-06 text window. |

Handlers outside this list keep calling `NewIncomingMsg` then `WriteMsg`. Those that set `external_id` pick up the id rule; those that do not keep the text window. Existing receive tests are the regression net (AC-07).

### Rejected Alternatives

- **Put the button id into WhatsApp message text**: would make carousel taps unique, but would change the text Mailroom and flows already match, would miss plain-text and `list_reply` collisions, and would leave WWC/Telegram/Facebook/e-mail on the text window. Rejected.
- **Skip the short window whenever the channel is WhatsApp**: other channels call the same `NewIncomingMsg`, and WhatsApp text messages with equal bodies would still need a rule. Rejected.
- **Keep the check in `NewIncomingMsg` and add `external_id` as a new argument**: every handler would have to change, including handlers outside this spec's list. The write path already sees the finished `DBMsg`. Rejected (Principle XVIII).
- **Drop the short window entirely and rely only on `CheckExternalIDSeen`**: WWC, Telegram and e-mail never call `CheckExternalIDSeen`, and messages without `external_id` would lose retry protection. Rejected.
- **Call `CheckExternalIDSeen` from WWC, Telegram and e-mail in this change**: useful later, but it is a new 24-hour contract those handlers do not have today, and it is not required to stop dropping distinct ids. Rejected for this hotfix (Principle XVI).
- **Key the Redis hash field by `external_id` instead of channel+URN**: would remember more than the last sighting per contact, but the reported bug is last-write text equality, and `CheckExternalIDSeen` already remembers each wamid for 24 hours on Meta channels. Changing the key shape is unnecessary for the acceptance criteria. Rejected.

## Contracts

| Interface | Change | Version impact | Backward compatible |
|-----------|--------|----------------|---------------------|
| Inbound webhook routes (`POST /c/wac/receive`, `/c/wa|d3|txw/<uuid>/receive`, `/c/wwc/<uuid>/receive`, `/c/tg/<uuid>/receive`, `/c/fba/receive`, `/c/ig/receive`, `/c/fb/<uuid>/receive`, `/c/em/<uuid>/receive`) | unchanged request and response shapes | patch | yes |
| HTTP 200 body of a collapsed duplicate | still returns the UUID of the first write; `WriteMsg` stays a no-op | patch | yes. Distinct messages that used to collapse now return their own UUID, which is the bug fix |
| `msgs_msg` row and Redis `msg_event` payload consumed by Mailroom | unchanged fields. Distinct inbound messages that used to be dropped now produce the row and the task Mailroom already knows how to consume | patch | yes |
| Redis `seen:msgs:*` hashes | internal to Courier. Value encoding changes; TTL stays 5 seconds | patch | yes. Keys expire within 5 seconds, so a rolling deploy cannot leave a stuck key. During the overlap, an old instance may still drop a distinct tap; a new instance treats an old `UUID\|text` value as a text sighting only when the incoming message has an empty `external_id` |
| `CheckExternalIDSeen` / `seen:externalid:*` | unchanged | none | yes |
| `courier.Backend` Go interface | unchanged method set | none | yes |

**Consumers affected**: Mailroom receives more `msg_event`s in the burst cases that used to lose messages. No Mailroom deploy is required. Operators see a non-zero `msg_id` on those receives.

## Data Model and Migrations

- **`msgs_msg`**: no column change. The fix inserts rows that the current schema already accepts (`uuid`, `text`, `external_id`, `channel_id`, contact linkage).
- **Redis `seen:msgs:<minute>:<even second>`**: same key, same field (`channelUUID:urnIdentity`), new value encoding decided in Implementation Decisions. TTL remains 5 seconds.
- **Redis `seen:externalid:<day>`**: unchanged.

**Migrations**: none. Courier does not own the Postgres schema (`backends/rapidpro/schema.sql` is the test fixture and is not changed). The previously deployed Courier continues to read and write the same tables. Rolling Courier back restores the text-window collapse; rows already inserted by the new binary stay valid incoming messages. Redis seen keys from either binary expire within 5 seconds.

## Non-Functional Requirements

### Peak Load

Service-wide inbound peak, the same series specs 005 through 016 declare: **242.9 req/s** (1-minute rate) at 2026-10-28 14:06 UTC, from Mimir `istio_requests_total{destination_workload="courier", reporter="destination"}` over 2026-10-07 to 2026-11-06. Istio has no path label, so WhatsApp receive is not a separate series. The per-route peak used here is that service peak.

- Each inbound `WriteMsg` still does one Redis lookup of the current and previous 2-second buckets and, on a successful insert, one `HSET`+`EXPIRE`. That is the same Redis command count `NewIncomingMsg`+`writeMsgSeen` already pay, moved to write time.
- Worst case at the peak: **242.9** extra short-window lookups/s on the write path, replacing the **242.9** lookups/s that `NewIncomingMsg` does today. No second lookup is added on the success path.
- A burst of distinct WhatsApp taps that used to collapse now produces one insert and one `msg_event` per tap. At the service peak that is at most 242.9 inserts/s, which is already the inbound write bound when every request is a unique message.
- No new process memory that outlives a request, and no new local-disk state.

The request context times out at 30 seconds (`server.go`). `WriteMsg` uses `backendTimeout` (20 seconds). Those timeouts are unchanged.

### Observability

Structured logrus. New or changed log lines MUST NOT include URN paths, phone numbers, e-mail addresses, or message text (Principle III). The pre-existing `LogMsgReceived` line still logs `msg_urn` and `msg_text`; this spec does not change that wrapper (Principle XVI).

| `event` | Level | When | Fields |
|---------|-------|------|--------|
| `msg_seen_duplicate` | INFO | short-window hit at write time | `event`, `channel_uuid`, `msg_uuid` (the reused UUID), `external_id` (empty string when the text window matched), `seen_by` (`external_id` or `text`) |
| `msg_seen_redis_error` | ERROR | Redis lookup or write of the seen hash failed | `event`, `channel_uuid`, `msg_uuid`, `error` |

Correlation identifiers: `channel_uuid`, `msg_uuid`, `external_id` when present. A Redis error is logged and the write proceeds (fail open, same effective outcome as today's discarded Redis error), so a Redis blip does not drop inbound messages. Contact UUID is not yet assigned at seen-check time.

After the fix, a persisted carousel tap logs `LogMsgReceived` with a real `msg_id` instead of 0.

### Failure Handling

| Dependency | Timeout | On failure | Retry |
|------------|---------|------------|-------|
| Redis seen lookup / write | pool `Dial` as today; command runs inside the request / `backendTimeout` | log `msg_seen_redis_error`; treat as unseen and continue the insert | provider redelivery. WhatsApp/FBA/IG/FB remain idempotent through `CheckExternalIDSeen` after a successful first write |
| Postgres insert | `backendTimeout` 20s | error returned, HTTP 400, spool fallback already in `writeMsg` | provider redelivery |
| Redis `msg_event` push | existing queue client | existing `writeMsgToDB` error path | Mailroom / spool as today |

Idempotency:

- Same `external_id` inside the short window: no second insert.
- Same wamid / mid inside 24 hours on channels that call `CheckExternalIDSeen`: no second insert, even after the short window.
- Empty `external_id` and same text inside the short window: no second insert.
- Distinct `external_id`s: insert, even when text matches.

No new retry loop is introduced. Courier does not retry the provider webhook; the provider redelivers.

### Security and Authorization

Inbound webhooks remain the trust boundary. This change adds no route and no new input field. Handlers still validate payloads before `WriteMsg`. Channel resolution by type and UUID still happens before any write (Principle XX). Authenticity stays the existing per-handler check listed in Current State. Redis seen values store UUID, a mode tag, and either `external_id` or message text; they stay in Redis with a 5-second TTL and are not written to application logs. No new secret is required.

## Test Strategy

Handler tests use `MockBackend`, which does not implement the short window. The bug and the new criterion are proved in `backends/rapidpro` against Postgres and Redis, using the same `NewIncomingMsg` → `WithExternalID` → `WriteMsg` sequence the handlers use. Handler tests prove that each listed channel still accepts a normal receive, still drops a same-id redelivery where it already did, and still passes the existing duplicate fixtures.

| Success / acceptance criterion | How this repository proves it |
|--------------------------------|-------------------------------|
| AC-01 | `BackendTestSuite` test `TestWhatsAppCarouselAgregarTapsPersist`: three inbound writes, text `Agregar`, distinct wamids as `external_id`, no sleep between writes. The production button ids `21742#1`, `3790#1` and `3796#1` are not stored as `external_id`; the wamid is. Assert three distinct UUIDs, three non-zero `msg_id`s, three `msgs_msg` rows, three `msg_event` tasks. |
| AC-02 | Same suite: `TestSeenWindowDistinctExternalIDsSameText` for `button_reply` text `Agregar` and for `text` / `list_reply` text. Repeat the pair on a WA URN. Both writes persist. |
| AC-03 | Existing `TestExternalIDDupes` plus handler labels `Receive Duplicate Valid Message` (WAC `testdata/wac/duplicateWAC.json`) and `Receive Duplicate Valid Message` (WA `duplicateMsg`). Backend case: two writes with the same wamid and same text; second is `alreadyWritten` after `CheckExternalIDSeen` and `WriteMsg` inserts nothing. |
| AC-04 | Existing handler cases: WAC `Receive Duplicate Valid Message`; FBA, IG, FB `No Duplicate Receive Message`. |
| AC-05 | Backend pair writes with equal text and distinct external ids, named for WWC, TG, FBA, FB, IG, e-mail identity shapes (WWC client id, Telegram decimal id, Meta mid, RFC Message-ID). Same-id retry: backend write twice with the same external id; second is a no-op. Handler duplicate labels remain the `CheckExternalIDSeen` proof for FBA, IG, FB, WAC, WA. |
| AC-06 | Backend: two writes, same text, empty external id, both inside the window; second is `alreadyWritten` and inserts nothing. Keep `TestEmptyHandoverMsgsCollapseInSeenWindow`. Keep `TestDupes` / `TestWriteMsg` asserting the empty-id text window after `WriteMsg`. |
| AC-07 | `go test -p=1 ./...` including every existing `RunChannelTestCases` receive suite. |

**Flow coverage**:

- WhatsApp carousel: three `button_reply` writes with equal title and distinct wamids, through `WriteMsg` to `msgs_msg` and `msg_event` (AC-01). This is the production incident.
- WhatsApp text or list reply with equal text and distinct wamids (AC-02).
- Meta redelivery of one wamid (AC-03, AC-04).
- Non-WhatsApp channels with distinct provider ids and equal text (AC-05).
- Empty-id retry with equal text (AC-06).

A webhook-to-Postgres flow test is not added: `RunChannelTestCases` is wired to `MockBackend`, and standing up a second harness is outside this hotfix. The backend suite is the persistence proof; the handler suites are the HTTP proof. Together they cover entry, authenticity (existing signature / channel cases) and persistence.

**Failure paths covered**:

- Same `external_id` redelivery (no second row).
- Empty `external_id` same-text collapse.
- Existing invalid-signature / unknown-channel cases on WAC, FBA, IG, FB stay green (AC-04, AC-07).
- Redis seen error: unit-level expectation that the write still proceeds after `msg_seen_redis_error` (fail open). If injecting a Redis failure is impractical in the suite, the implementation still logs the error and the spec records fail-open; the test then asserts the log helper does not include text or URN.

**Stubbed at the boundary**: handler tests keep `MockBackend` and `testdata` fixtures. Backend tests use the CI Postgres and Redis containers. No live Meta, Telegram, Facebook or SMTP call.

## Rollout and Rollback

- Deploy Courier only. Mailroom and Flows do not need a coordinated release.
- No feature flag. The new criterion is the inbound write path.
- Rolling deploy: mixed old/new instances. An old instance can still drop a distinct tap that lands on it. The fix is complete when every Courier instance runs the new binary. Redis keys from either encoding expire in 5 seconds.
- Rollback: redeploy the previous Courier image. The text-window collapse returns. Rows already written by the new binary remain valid. No schema rollback.
- Production confirmation: replay the carousel scenario (three `Agregar` taps, distinct products, under 2 seconds) on a WAC channel and verify three `msgs_msg` rows and three agent-visible items. Done means that production check, not only a merged pull request.

## Constitution Alignment

| Principle | How this spec complies | Exception + justification |
|-----------|------------------------|---------------------------|
| I. Reviewed Changes on a Protected Main Branch | Spec and implementation land through a PR on `weni-ai/courier`. Diff stays well under 2,000 counted lines. | none |
| III. Structured, Privacy-Safe Observability | New events use logrus fields `channel_uuid`, `msg_uuid`, `external_id`. No URN, no text. Redis errors are logged, not discarded with `_`. | none. `LogMsgReceived` still logs URN and text; that wrapper is pre-existing and out of scope (XVI). |
| IV. Versioned Contracts | Webhook, `msgs_msg` and `msg_event` shapes stay the same. Patch-level behaviour change: previously dropped distinct messages now persist. | none |
| V. Specification Traceability | Origin Without Product Spec, constitution format, field for field. | none |
| VII. Conventional, Atomic Commits | Implementation commits will follow Conventional Commits. | none |
| VIII. Release Changelog | `WENI-CHANGELOG.md` gains a user-facing fix line on the release that ships this change. | none |
| IX. Never Trust the Client | No new input. Existing handler validation and authenticity checks stay in front of `WriteMsg`. | none |
| X. Fail Gracefully and Predictably | Seen-window Redis errors are logged and fail open so inbound writes continue. Insert failures keep the existing HTTP 400 / spool path. Timeouts unchanged. | none |
| XII. Stateless, Peak-Sized Services | Seen state stays in Redis with TTL. Peak declared as 242.9 req/s over the 1-minute window of 2026-10-28. | none |
| XIII. Diagnosable Errors | `msg_seen_redis_error` carries `channel_uuid` and `msg_uuid`. No personal data. | none |
| XIV. Tests Exercise Flows | Backend tests cover the write path to Postgres and Redis. Handler tests cover HTTP receive, including existing refusal cases. | The short window is invisible to `MockBackend`, so the persistence proof lives in `BackendTestSuite` rather than in a new webhook+Postgres harness. Existing receive suites remain the HTTP flow net. |
| XV. Explicit Over Clever | Window length 2 seconds, previous-window offset, hash TTL 5 seconds stay named in code. Mode tags `id` / `txt` are explicit. | none |
| XVI. Contained Changes | Backend seen-window and its tests only. Handler text, Mailroom grouping, Telegram callbacks and Facebook postbacks stay untouched. | none |
| XVII. Code Clarity and Language | Spec, identifiers and comments in English. | none |
| XVIII. Proportional Design | One write-time check, no new `Backend` method, no new `COURIER_*` flag, no per-channel special case. | none |
| XIX. Verification Integrity | Tests use real Redis/Postgres in `BackendTestSuite` and existing hermetic handler fixtures. | none |
| XX. Explicit, Scoped Authorization | No new route. Channel UUID resolution and existing authenticity checks unchanged. | none |
| XXI. Backward-Compatible Data Evolution | No schema change. Redis seen keys are Courier-internal and expire in 5 seconds. Previous Courier still works against the same tables. | none |

Principles II, VI, XI are not touched: no secret, no Product Spec to diverge from, no new REST propagation.

## Implementation Decisions

- **Write-time check**: `checkMsgSeen` moves from `NewIncomingMsg` to the start of `writeMsg` and `writeIGDMHandoff`. That is the first moment `ExternalID_` is populated for every listed handler.
- **Identity rule**: if `msg.ExternalID()` is non-empty, the sighting matches only when the stored mode is `id` and the stored id equals `msg.ExternalID()`. Equal text is ignored. If `msg.ExternalID()` is empty, the sighting matches only when the stored mode is `txt` and the stored text equals `msg.Text()`. A previous sighting in the other mode is not a duplicate.
- **Stored value**: `<uuid>|id|<external_id>` or `<uuid>|txt|<text>`. UUID remains the first 36 characters so a hit can reuse it. Text may contain `|`; the `txt` mode takes everything after the second `|`.
- **Empty-id policy (AC-06)**: keep the text window. It is the only retry guard for WWC without a valid id, e-mail without `Message-ID`, IG `messaging_feedback`, IG handoff without `mid`, WAC handover empty messages, and SMS-style handlers that never set `external_id`. Distinct user messages with empty ids and equal text inside 2–4 seconds can still collapse; that limit is accepted and tested.
- **Do not add `CheckExternalIDSeen` to WWC, Telegram or e-mail** in this change. Same-id retries on those channels are covered inside the short window by the new id rule. Longer provider retries stay as today.
- **Last sighting per contact**: the hash field stays `urnFingerprint()`. A later distinct message overwrites the previous sighting. WhatsApp/FBA/IG/FB still remember every wamid/mid for 24 hours through `CheckExternalIDSeen`. Telegram/WWC/e-mail same-id retry is guaranteed when the retried id is still the stored sighting, which matches today's last-write shape.
- **`alreadyWritten` timing**: `NewIncomingMsg` no longer sets it. `CheckExternalIDSeen` still can. `WriteMsg` sets it on a short-window hit and copies the previous UUID so the HTTP response still returns that UUID. Backend tests that today assert `alreadyWritten` immediately after `NewIncomingMsg` move the assertion to after `WriteMsg`.
- **Old Redis values during rolling deploy**: a value that does not contain `|id|` or `|txt|` after the UUID is treated as the legacy `UUID|text` encoding. Incoming empty `external_id`: collapse when the legacy text matches. Incoming non-empty `external_id`: do not collapse on legacy text, so a distinct tap is not dropped by an old instance's leftover key. TTL 5 seconds bounds the overlap.
- **Redis fail-open**: a seen-window Redis error is logged as `msg_seen_redis_error` and treated as unseen. Dropping the inbound message would be worse than a possible duplicate.
- **Handler text unchanged**: WhatsApp continues to store the button title. Uniqueness comes from the wamid.
- **IG handoff**: `writeIGDMHandoff` applies the same check and calls `writeMsgSeen` after a successful insert, so empty-id handoff retries keep the text window.

## Open Questions

None. The empty-id policy, the write-time move, and the decision not to add `CheckExternalIDSeen` to WWC/Telegram/e-mail are recorded in Implementation Decisions.
