# Engineering Specification: Instagram DM Handoff Flags

**Repository**: courier (weni-ai/courier) — backend

**Feature Branch**: `016-ig-dm-handoff`

**Created**: 2026-12-22

**Status**: Draft

**Cycle**: SDD lite (this spec, then implement directly; no plan/tasks). Phase 2 is a Mailroom-repo spec that consumes [contracts/ig-dm-handoff.md](./contracts/ig-dm-handoff.md) only.

## Origin Without Product Spec

- Product Spec: none
- Problem: Instagram `entry.messaging` events that are not a user-initiated DM (story mention, story reply, like, reaction sticker, postback, opt-in, referral, messaging feedback, unknown) currently share the same `WriteMsg` / `WriteChannelEvent` path as a user DM, so Mailroom treats them as AI/flows input. Operators need per-channel opt-in flags that keep the AI path for user DMs only and, when requested, persist those secondary actions for a human via a dedicated Mailroom task.
- Acceptance criteria:
  - **AC-01**: On an `IG` channel where `require_user_initiated_dm` is absent or JSON `false`, every existing `testdata/ig/` messaging and comments fixture behaves as today, including when `route_secondary_dm_to_human` is JSON `true`.
  - **AC-02**: On an `IG` channel where `require_user_initiated_dm` is JSON `true`, a user-initiated DM (`helloMsgIG.json`, `attachmentIG.json`) still goes through `WriteMsg` (AI/flows `msg_event`) and returns HTTP 200 `"Events Handled"`.
  - **AC-03**: On an `IG` channel where `require_user_initiated_dm` is JSON `true` and `route_secondary_dm_to_human` is absent or JSON `false`, each secondary trigger returns HTTP 200 with the documented suppress InfoData string, writes no `msgs_msg` via `WriteMsg`, writes no `WriteChannelEvent`, and pushes no `ig_dm_handoff`.
  - **AC-04**: On an `IG` channel where both flags are JSON `true`, each secondary trigger returns HTTP 200 with `ig dm handoff recorded: <trigger>`, persists one incoming `msgs_msg` whose metadata contains `ig_dm_handoff: true` and `ig_dm_trigger`, and pushes one Redis task of type `ig_dm_handoff`. It does not push `msg_event`, `new_conversation`, or `referral`.
  - **AC-05**: Instagram comments (`commentIG.json` and the other `testdata/ig/comment*.json` fixtures) are unchanged under every combination of the two flags, including `forward_comments` / `reply_on_comment`.
  - **AC-06**: FBA (`POST /c/fba/receive`, `testdata/fba/helloMsgFBA.json`, `postback.json`, `optIn.json`, `referral.json`, `thumbsUp.json`, `dlr.json`) is unchanged even when the FBA channel config contains both keys set to JSON `true`.
  - **AC-07**: An Instagram delivery report (`testdata/ig/dlrIG.json`) still writes `MsgDelivered` under every combination of the two flags.
  - **AC-08**: Echo (`echoIG.json`), deleted (`unsentMsgIG.json`), missing/invalid `X-Hub-Signature`, and invalid URN (`invalidURNIG.json`) keep today's HTTP status and InfoData / error, with no handoff write, under every combination of the two flags.
  - **AC-09**: Only a JSON boolean `true` enables a flag. The string `"true"`, `1`, and `yes` leave the channel on the legacy path (AC-01).

## Scope in This Repository

**This repository implements**:

- Two channel-config keys, `require_user_initiated_dm` and `route_secondary_dm_to_human`, read only for channel type `IG` inside `processFacebookInstagramPayload` on `entry.messaging`.
- Classification of each messaging item into user-initiated DM, secondary trigger, delivery, echo, or deleted, as in [contracts/ig-dm-handoff.md](./contracts/ig-dm-handoff.md).
- Suppression (HTTP 200 + InfoData, no persistence) when flag 1 is on and flag 2 is off.
- A dedicated backend write that inserts an incoming `msgs_msg` and queues `ig_dm_handoff` when both flags are on.
- Flow tests through `POST /c/ig/receive` against `handlers/facebookapp/testdata/ig/`, plus a rapidpro backend test that the row and the Redis task match the contract.

**Out of scope here**:

- Mailroom: consuming `ig_dm_handoff`, opening human attendance, silencing AI, Live Desk display, duplicate-ticket policy. Phase 2 is a Mailroom engineering spec against this contract only.
- weni-integrations-engine (or Flows admin): writing the two keys onto `channels_channel.config`. Courier only reads them.
- FBA, WAC, WCD, and every non-IG handler.
- Instagram comments (`handleInstagramComment`, `entry.changes` `field=comments`).
- Outbound Instagram send (`sendURL`, icebreaker replies, comment replies).
- Changing the existing `story_mention` ignore when both flags are off.

**Depends on**:

- Mailroom must accept `ig_dm_handoff` in production before any channel sets both flags to `true`. Today `handleContactEvent` returns `unknown contact event type` for an unknown type and stops that contact's queue (same constraint as `seller_msg_event` in spec 015).
- The contract both sides implement: [contracts/ig-dm-handoff.md](./contracts/ig-dm-handoff.md).

## Current State

- `handlers/facebookapp/facebookapp.go` registers `IG` and `FBA` on the same handler type. `POST /c/ig/receive` and `POST /c/fba/receive` both call `receiveEvent` (L1102). After `validateSignature` (L4042, `X-Hub-Signature` SHA-1, `hmac.Equal`, `FacebookApplicationSecret`), `GetChannel` (L903) resolves `object=instagram` to type `IG` by `entry[0].id` and `object=page` to type `FBA`. Unknown or inactive channels never reach the payload processor.
- `processFacebookInstagramPayload` (L1824) is shared. If `entry.messaging` is empty it walks `entry.changes` and, for `field=comments` only, calls `handleInstagramComment` (L1748) which `WriteMsg`s with `ig_comment` metadata. Comments never inspect messaging flags.
- One messaging item is taken (`entry.Messaging[0]`). Recipient `id` must match `channel.Address()` or the entry is skipped (`"data":[]`). URN is `urns.NewInstagramURN` for `object=instagram` and `urns.NewFacebookURN` otherwise.
- Branch order today (L1900–2121): `optin` → `WriteChannelEvent(Referral)`; `postback` → `WriteChannelEvent(NewConversation or Referral)`; `referral` → `WriteChannelEvent(Referral)`; `message` (echo ignored, deleted deleted, `story_mention` InfoData `ignoring story_mention` and no write, `sticker_id` mapped through `stickerIDToEmoji` L51 then `WriteMsg`, `reply_to.story` metadata then `WriteMsg`, `like_heart` `WriteMsg` with empty text); `delivery` → `WriteMsgStatus(MsgDelivered)`; `messaging_feedback` → `WriteMsg` of joined payloads; else InfoData `ignoring unknown entry type`.
- `WriteMsg` (`backends/rapidpro/msg.go` `writeMsgToDB` L224) always `queueMsgHandling` → Redis task `msg_event`. `WriteChannelEvent` (`channel_event.go` L98) always `queueChannelEvent` → `new_conversation` or `referral`. There is no path that persists an inbound Instagram artifact without those AI/flows task types, other than the WAC-only `WriteSellerEcho` (`seller_msg_event`).
- Channel config booleans: `BoolConfigForKey` in `backends/rapidpro/channel.go` L783 and `test.go` L1137 returns the default unless the JSON value is a Go `bool`. Existing IG keys are `forward_comments` and `reply_on_comment` (`channel.go` L64–72). In-process channel cache TTL is `localTTL` = 5 minutes (`backends/rapidpro/channel.go` L195).
- Tests: `handlers/facebookapp/facebookapp_test.go` `testCasesIG` (L127) and `testCasesIGComments` (L181) run through `RunChannelTestCases` on `POST /c/ig/receive` with `addValidSignature`. Fixtures live in `handlers/facebookapp/testdata/ig/`. There is no IG delivery fixture, no IG `sticker_id` fixture, no IG optin/referral/messaging_feedback fixture. FBA covers those shapes under `testdata/fba/` (`thumbsUp.json`, `optIn.json`, `referral.json`, `dlr.json`).
- `MockBackend.WriteMsg` records `queueMsgs`. `WriteChannelEvent` records channel events. `WriteSellerEcho` is a separate recording path; there is no Instagram-handoff recording path yet.

## Technical Approach

### Components Affected

| Component | Change | Why |
|-----------|--------|-----|
| `channel.go` (root) | modified | Constants `ConfigRequireUserInitiatedDM` and `ConfigRouteSecondaryDMToHuman` next to `ConfigForwardComments`. Single source for the key names. |
| `handlers/facebookapp/facebookapp.go` | modified | After URN build on `IG` only, classify the messaging item and branch: legacy / suppress / `WriteIGDMHandoff`. FBA and comments stay on today's code. |
| `handlers/facebookapp/ig_dm_handoff.go` | new | Classification helper, named trigger constants, InfoData strings, call into `WriteIGDMHandoff`. Keeps the flag logic out of the 200-line if/else without rewriting FBA. |
| `courier.Backend` (`backend.go`), `backends/rapidpro/msg.go`, `backends/rapidpro/task.go` | modified | `WriteIGDMHandoff` inserts incoming `msgs_msg` and `queueMailroomTask(..., "ig_dm_handoff", ...)`. `queueMsgHandling` is not called. |
| `test.go` `MockBackend` | modified | Records handoff writes; can fail the row write and the task push separately, same shape as `WriteSellerEcho`. |
| `handlers/facebookapp/facebookapp_test.go` and `handlers/facebookapp/testdata/ig/` | modified / new | Flow tests for every AC through `POST /c/ig/receive`. New fixtures listed in Test Strategy. |
| `backends/rapidpro` msg tests | modified | Proves the incoming row, metadata marker, contact queue type `ig_dm_handoff`, and an empty `msgs` send queue against Postgres and Redis. |
| `WENI-CHANGELOG.md` | modified | User-visible inbound routing change. |

### Flow

`POST /c/ig/receive` still resolves the channel and verifies `X-Hub-Signature` as today. Inside `processFacebookInstagramPayload`:

1. Empty `entry.messaging` → comments path, unchanged. Flags are not read.
2. Recipient mismatch → skip, unchanged.
3. Build the URN. Invalid URN → HTTP 400, unchanged.
4. If `channel.ChannelType() != "IG"`, run today's if/else unchanged (this is how FBA stays put even if someone copies the keys onto an FBA row).
5. If `IG`, read `require_user_initiated_dm` with `BoolConfigForKey(..., false)`. If false, run today's if/else unchanged (`route_secondary_dm_to_human` is not read).
6. Classify the item (`igDMKind` in `ig_dm_handoff.go`). Echo, deleted, and delivery execute today's branches and return.
7. User-initiated DM executes today's `WriteMsg` branch (dedup, attachments, no story/reaction metadata).
8. Secondary + `route_secondary_dm_to_human` false: append the suppress InfoData from the contract, write nothing, continue. HTTP 200.
9. Secondary + both flags true: build text/attachments/extra as the contract specifies. When a `mid` is present, `CheckExternalIDSeen` / `WriteExternalIDSeen` match today's incoming dedup. Call `WriteIGDMHandoff`. On error, return it (wrapper → HTTP 400). On success, append InfoData `ig dm handoff recorded: <trigger>`. Do not append the message to the `events` slice.

`WriteIGDMHandoff` in `backends/rapidpro`:

- `newMsg(MsgIncoming, ...)`, status `P`, `received_on` the messaging timestamp, metadata the contract object (built in one helper so the handler cannot omit `ig_dm_handoff`).
- Downloads `http` attachments with the same loop `writeMsg` uses, inside the write context (`backendTimeout` 20s). `geo:` values are stored as-is.
- Inserts in a SQL transaction. `queueMailroomTask(rc, "ig_dm_handoff", ...)` runs before `COMMIT`. `queueMsgHandling` is not called. `queue.PushOntoQueue` on `msgs` is not called. The spool is not used on this path (a failed insert returns an error; Meta redelivers).
- `contactForURN` creates the contact when none exists. `new_contact` on the task is that contact's `IsNew_`.
- A queue error rolls the transaction back and returns the error. An insert error does the same. The handler returns that error; `server.go` writes HTTP 400.

Flags are read from the cached channel only. A config change is visible after `localTTL` (5 minutes) or a process restart. There is no fresh-SQL gate: unlike WAC routing, disable does not require a Redis/SQL cleanup.

### Rejected Alternatives

- **Reusing `WriteMsg` with a metadata marker**: `writeMsgToDB` always pushes `msg_event`, which Mailroom treats as AI/flows input. Spec 015 rejected the same idea for seller echoes.
- **Reusing `WriteChannelEvent` for postback/optin/referral on the handoff path**: that always pushes `new_conversation` or `referral`, which Mailroom still runs as flow events. Unifying on an incoming row plus `ig_dm_handoff` gives Mailroom one consumer.
- **A `COURIER_*` process flag**: the need is per-channel opt-in, the same pattern as `forward_comments`. Constitution XVIII forbids a process flag for a single concrete case.
- **Evaluating the flags for FBA or for comments**: the request is IG `entry.messaging` only. Comments already have `forward_comments` / `reply_on_comment`.
- **A fresh DB read of the keys on every webhook** (WAC routing gate): no disable cleanup exists here, and a 5-minute cache is the existing channel-config behaviour. Adding `Backend` methods for a second boolean would be speculative.
- **Leaving `story_mention` ignored when both flags are on**: AC-04 requires secondary actions to be written. Legacy (flags off) keeps the ignore.

## Contracts

| Interface | Change | Version impact | Backward compatible |
|-----------|--------|----------------|---------------------|
| `POST /c/ig/receive` | modified behavior for `entry.messaging` when the two keys are JSON `true` | minor | yes when the keys are absent/false (legacy). HTTP 200 on suppress and on handoff success; HTTP 400 on signature/write failure, which is the existing `WriteError` mapping. |
| Redis contact task `ig_dm_handoff` on `c:<org id>:<contact id>` | added | minor | no for a Mailroom that rejects unknown contact event types. Compatibility path is the rollout order: Mailroom handles the type in production before any channel enables both flags. `msg_event` is unchanged. |
| `msgs_msg` row for a handoff | added rows, no new column | minor | yes. Direction `I`, status `P`, and metadata keys are existing column shapes. Readers that ignore unknown metadata keys stay valid. |
| `POST /c/fba/receive` | none | none | yes |
| `COURIER_*` configuration | unchanged | none | yes |

`WriteIGDMHandoff` is an internal `Backend` method, not a network contract. The public contract Mailroom implements is the Redis task and the metadata marker, written in [contracts/ig-dm-handoff.md](./contracts/ig-dm-handoff.md).

**Consumers affected**: Mailroom is the consumer of `ig_dm_handoff` and of `metadata.ig_dm_handoff`. Integrations writes the keys (out of scope). Courier's sender does not read the row (incoming, not on `msgs`).

## Data Model and Migrations

- **`msgs_msg`**: one new incoming row per successful handoff. `direction` `I`, `status` `P`, `visibility` `V`, `external_id` the `mid` when present, `text` and `attachments` as in the contract, `metadata` the handoff object. `contact_id` / `contact_urn_id` point at the Instagram contact, created on this path when none exists. No new column.
- **`contacts_contact` / contact URNs**: created only through the existing `contactForURN`. No new column.
- **`channels_channelevent`**: not written on the handoff path. Legacy (flags off) still writes events for postback/optin/referral.
- **Redis**: no new key space. The existing contact queue `c:<org_id>:<contact_id>` and `handler:<org_id>` gain a new `type` string. Dedup of message-shaped handoffs with a `mid` is the existing `CheckExternalIDSeen` fingerprint, not a new Redis claim.

**Migrations**: none. Courier does not own the Postgres schema (`backends/rapidpro/schema.sql` is the test fixture and is not changed). The previously deployed Courier does not require a new column. Rolling Courier back leaves committed handoff rows as ordinary incoming messages; they are not re-queued as `msg_event`. Channel config keys that the old binary does not read are ignored.

## Non-Functional Requirements

### Peak Load

Service-wide inbound peak, the same series specs 005 through 015 declare: **242.9 req/s** (1-minute rate) at 2026-10-28 14:06 UTC, from Mimir `istio_requests_total{destination_workload="courier", reporter="destination"}` over 2026-10-07 to 2026-11-06. Istio has no path label, so `/c/ig/receive` is not a separate series. The per-route peak used here is that service peak.

- **Flags off / not IG**: zero added I/O. One in-memory `ChannelType` compare.
- **Flag 1 on, secondary suppressed**: no insert, no Redis push. Less work than today's `WriteMsg` / `WriteChannelEvent` for those items.
- **Both flags on, every request at the peak an IG secondary with an `http` attachment** (deliberately conservative): **242.9** S3 downloads/s, **242.9** inserts/s, **242.9** contact-queue pushes/s — the same bound `WriteMsg` already has for inbound media. No Graph GET (IG attachments arrive as URLs).
- User-initiated DMs keep today's `WriteMsg` cost. Delivery, comments, and FBA add nothing.
- No new process memory that outlives a request, and no new local-disk state. The spool exception is not used on this path.

The request context times out at 30 seconds (`server.go`). The write uses `backendTimeout` (20 seconds). Those timeouts are unchanged.

### Observability

Structured logrus fields. Logs MUST NOT include the Instagram IGSID, URN, message text, caption, attachment URL, or postback payload.

| `event` | Level | When | Fields |
|---------|-------|------|--------|
| `ig_dm_secondary_suppressed` | INFO | flag 1 on, flag 2 off, secondary item | `event`, `channel_uuid`, `ig_dm_trigger` |
| `ig_dm_handoff_recorded` | INFO | both flags on, write committed | `event`, `channel_uuid`, `ig_dm_trigger`, `msg_uuid`, `external_id` (empty string when absent) |
| `ig_dm_handoff_write_failed` | ERROR | insert or task-push error | `event`, `channel_uuid`, `ig_dm_trigger`, `error`, `external_id` (empty string when absent), `msg_uuid` when the message UUID is assigned |

Correlation identifiers: `channel_uuid`, `msg_uuid` when the row exists, `external_id` when a `mid` exists. Sentry receives the existing handler-error path with those fields. Contact UUID is present once `contactForURN` has run; a failure before that (bad URN) has only `channel_uuid`.

The pre-existing wrapper line that logs `msg_urn` and `msg_text` from `LogMsgReceived` does not run for the handoff path, because the message is not returned as a `Msg` event. User-initiated DMs still take that wrapper path, unchanged.

HTTP InfoData strings are listed in the contract. They are the operator-visible record on 200 responses.

### Failure Handling

| Dependency | Timeout | On failure | Retry |
|------------|---------|------------|-------|
| `X-Hub-Signature` | in-process | HTTP 400, no write | Meta may redeliver; still rejected until the signature is valid |
| Postgres insert | `backendTimeout` 20s | transaction rolled back, HTTP 400 | Meta redelivery. Idempotent when a `mid` was already claimed by `CheckExternalIDSeen` after a prior commit; otherwise a new insert |
| S3 `downloadMediaToS3` | request 30s, write 20s, HTTP client 60s | error returned, no committed row, HTTP 400 | Meta redelivery. No in-process retry loop |
| Redis `queueMailroomTask` | the Redis pool's existing command timeout | transaction rolled back, HTTP 400 | Meta redelivery. One attempt per delivery |

Idempotency: `CheckExternalIDSeen` for items with a `mid`, the same fingerprint `WriteMsg` uses. A second delivery of the same `mid` on the same channel while the seen key exists writes no second row and pushes no second task (HTTP 200). Triggers without a `mid` (optin, referral, unknown) can duplicate on redelivery, which is today's `WriteChannelEvent` behaviour; Mailroom Phase 2 must tolerate that.

A crash after `RPUSH` and before `COMMIT` can leave a task whose row rolled back. The next Meta delivery writes the row and pushes a second task. The orphan task is Mailroom's missing-row error. This spec does not add a repair job for that window.

Suppress and legacy-ignore paths have no downstream call. They return 200.

### Security and Authorization

Trust boundary: Meta's webhook. Server-side checks before any side effect:

1. Channel resolved by type `IG` and address (`GetChannelByAddress`); unknown or inactive channels never enter the processor (Principle XX).
2. `validateSignature`: `X-Hub-Signature` SHA-1 of the body with `FacebookApplicationSecret`, compared with `hmac.Equal`. Missing or bad signature → HTTP 400, no write (Principle IX). Covered by the existing `Receive Invalid Signature` case.
3. Recipient `id` must equal `channel.Address()`.
4. URN validated by `urns.NewInstagramURN`.
5. Flags are server-owned channel config, not webhook fields. The payload cannot enable the handoff path.

`FacebookApplicationSecret` is injected via `COURIER_*` at runtime. Fixtures and logs do not contain it. Attachment URLs from the payload are passed through the existing media downloader, which already fetches provider CDN URLs; this spec does not add a new outbound URL builder.

Route methods: `GET receive` (verify) and `POST receive` only, unchanged.

## Test Strategy

| Success / acceptance criterion | How this repository proves it |
|--------------------------------|-------------------------------|
| AC-01 legacy when flag 1 absent/false, including flag 2 true | `RunChannelTestCases` of today's `testCasesIG` on `testChannelsIG` (no keys) **and** on a channel whose config is `{require_user_initiated_dm: false, route_secondary_dm_to_human: true}`. Fixtures: `testdata/ig/helloMsgIG.json`, `attachmentIG.json`, `like_heart.json`, `storyMentionIG.json` (still `ignoring story_mention`), `storyReplyIG.json`, `icebreakerGetStarted.json`, `unknownMessagingEntryIG.json`, `echoIG.json`, `unsentMsgIG.json`. Assert `WriteMsg` / `WriteChannelEvent` as today; `WriteIGDMHandoff` not called |
| AC-02 user-initiated DM with flag 1 true | Channel `{require_user_initiated_dm: true}`. Fixtures `helloMsgIG.json`, `attachmentIG.json`. Assert HTTP 200, `WriteMsg` recorded, text/URN/external id as today, `WriteIGDMHandoff` not called |
| AC-03 secondary suppressed | Channel `{require_user_initiated_dm: true}` (flag 2 absent) and the same with `{route_secondary_dm_to_human: false}`. One case per trigger, HTTP 200, documented InfoData, empty `queueMsgs`, empty channel events, empty handoff records. Fixtures: `storyMentionIG.json` → `ignoring story_mention`; `storyReplyIG.json` → `ignoring story_reply`; `like_heart.json` → `ignoring like_heart`; **new** `messageReactionIG.json` (clone of `testdata/fba/thumbsUp.json` with `"object":"instagram"`) → `ignoring message_reaction`; `icebreakerGetStarted.json` → `ignoring postback`; **new** `optInIG.json` → `ignoring optin`; **new** `referralIG.json` → `ignoring referral`; **new** `messagingFeedbackIG.json` → `ignoring messaging_feedback`; `unknownMessagingEntryIG.json` → `ignoring unknown entry type` |
| AC-04 secondary handoff | Channel `{require_user_initiated_dm: true, route_secondary_dm_to_human: true}`. Same nine fixtures as AC-03. HTTP 200, InfoData `ig dm handoff recorded: <trigger>`, `WriteMsg`/`WriteChannelEvent` empty, one `WriteIGDMHandoff` with metadata `ig_dm_handoff=true` and the matching `ig_dm_trigger`. `storyMentionIG.json` now persists (attachment URL), which is the change from AC-01. Backend test: Postgres row direction `I` status `P`, Redis `c:<org>:<contact>` type `ig_dm_handoff`, `msgs` send queue empty. Failure: `errorOnIGDMHandoffWrite` / queue error → HTTP 400, no committed row |
| AC-05 comments unchanged | `testCasesIGComments` plus the same cases on channels that have both new keys `true`. Fixtures `commentIG.json`, `commentCaptionIG.json`, `commentStoryIG.json`, `commentSelfIG.json`, `commentMissingIDIG.json`, `commentDuplicateIG.json` |
| AC-06 FBA unchanged | `testCasesFBA` on an FBA channel whose config includes both keys `true`. Fixtures `testdata/fba/helloMsgFBA.json`, `postback.json`, `optIn.json`, `referral.json`, `thumbsUp.json`, `dlr.json`. `WriteIGDMHandoff` not called |
| AC-07 delivery unchanged | **New** `testdata/ig/dlrIG.json` (clone of `testdata/fba/dlr.json` with `"object":"instagram"`). Run on default IG, flag 1 only, and both flags. Assert `MsgDelivered`, no handoff |
| AC-08 echo, deleted, signature, invalid URN | `echoIG.json`, `unsentMsgIG.json`, `helloMsgIG.json` with `addInvalidSignature`, `invalidURNIG.json`, on a both-flags-true channel. Status/body as today; no handoff |
| AC-09 non-boolean values do not enable | IG channel config `{require_user_initiated_dm: "true"}` and `{require_user_initiated_dm: 1}` with `like_heart.json`: legacy `WriteMsg` (empty text), not suppress and not handoff |

**Flow coverage**: `POST /c/ig/receive` through `receiveEvent` → signature → `processFacebookInstagramPayload` → classify → `WriteMsg` or `WriteIGDMHandoff` or InfoData, using `RunChannelTestCases` (Principle XIV). Backend test through `WriteIGDMHandoff` against Postgres and Redis. FBA through `POST /c/fba/receive`. Comments through the empty-messaging branch.

**Failure paths covered**: bad signature (no write); invalid URN (HTTP 400); `WriteIGDMHandoff` insert error (HTTP 400); task-push error (HTTP 400, transaction rolled back); duplicate `mid` on handoff (HTTP 200, no second row); delivery of unknown mid (`message not found, ignored`).

**Stubbed at the boundary**: Meta is not called. Signature is computed in-process (`addValidSignature`). Postgres, Redis, and RabbitMQ are the CI service containers (Principle XIX). S3/media download uses the existing httptest path when a handoff fixture carries an `http` URL.

## Rollout and Rollback

SDD lite: implement from this spec; no `plan.md` / `tasks.md`.

1. Ship Mailroom consumption of `ig_dm_handoff` (Phase 2, other repository) **or** keep both flags false. A Courier deploy with flags at default is safe: no new task type is pushed.
2. Ship Courier. Defaults are off; behaviour is AC-01.
3. Integrations (or ops) sets `require_user_initiated_dm: true` on a pilot IG channel. Secondary actions are suppressed (AC-03). Confirm AI only sees user DMs.
4. After Mailroom is in production, set `route_secondary_dm_to_human: true` on that channel. Secondary actions become human handoffs (AC-04). Cache delay up to 5 minutes.

**Rollback**: remove the keys or set them JSON `false` (takes effect within `localTTL`). Or deploy the previous Courier binary. Committed handoff rows stay as incoming messages and are not replayed as `msg_event`. Redis `ig_dm_handoff` tasks already pushed are Mailroom's to drain; if Mailroom is also rolled back, those contacts' queues can stall until the tasks are deleted — do not enable flag 2 until Mailroom is ready, and disable flag 2 before rolling Mailroom back.

**Release**: new entry in `WENI-CHANGELOG.md` (Principle VIII). MINOR; version matches the tag cut at release time.

**Done means in production**: an opted-in IG channel delivers only user-initiated DMs to AI/flows, and with both flags on, secondary actions appear for a human via Mailroom per the contract — not a merged PR.

## Constitution Alignment

| Principle | How this spec complies | Exception + justification |
|-----------|------------------------|---------------------------|
| I. Reviewed Changes on a Protected Main Branch | Enters `main` via PR with review and green CI. Handler + contract + tests are expected well under 2,000 non-generated lines; `testdata/ig/` fixtures are excluded | none |
| II. Secrets and Supply Chain | No new secrets. `FacebookApplicationSecret` stays a `COURIER_*` runtime value. Fixtures carry no tokens | none |
| III. Structured, Privacy-Safe Observability | New logs are logrus fields with `channel_uuid`, `ig_dm_trigger`, `msg_uuid`. No URN, text, or URL. Handoff is omitted from `LogMsgReceived` | none |
| IV. Versioned Contracts | `ig_dm_handoff` is a new minor task type. HTTP remains 200/400. Flags default off so existing consumers see no change until opt-in | none |
| V. Specification Traceability | Origin Without Product Spec, field for field. SDD lite | none |
| VI. No Silent Divergence | No Product Spec; this principle does not apply | none |
| VII. Conventional, Atomic Commits | `feat:` / `test:` / `docs:` commits during implement | none |
| VIII. Release Changelog | `WENI-CHANGELOG.md` entry at release | none |
| IX. Never Trust the Client | Signature, channel lookup, URN, recipient match before writes. Flags are not taken from the payload | none |
| X. Fail Gracefully and Predictably | Timeouts unchanged. Insert + task in one transaction. Handler errors become HTTP 400 via `WriteError`, no panic | none |
| XI. Bounded Retry Over REST | No new REST fan-out. Meta redelivery is the retry. Task push is one attempt per delivery, made idempotent by `mid` seen-keys | none |
| XII. Stateless, Peak-Sized Services | No new in-process state beyond the existing channel cache. Peak declared above (242.9 req/s, 1-minute window). No new local-disk state; this path does not use the spool | none. The spool exception is not extended |
| XIII. Diagnosable Errors | `ig_dm_handoff_write_failed` carries `channel_uuid`, `ig_dm_trigger`, and `msg_uuid` when present. No contact UUID before `contactForURN` | Departure: no contact UUID on failures before contact resolution (bad URN, early insert). Channel UUID + trigger + `external_id` are the filter. Same exception pattern as specs 011 and 015 |
| XIV. Tests Exercise Flows | Every AC maps to `RunChannelTestCases` on `POST /c/ig/receive` (and FBA/comments where claimed). Failure and refusal paths listed | none |
| XV. Explicit Over Clever | Named constants for both config keys, every trigger, every InfoData string, and the task type `"ig_dm_handoff"`. Classification is a named helper, not a boolean nest inside the FBA/IG if/else | none |
| XVI. Contained Changes | IG inbound + backend write + tests + changelog. No FBA behaviour change, no comment change, no WAC, no Mailroom code | none |
| XVII. Code Clarity and Language | Spec, contract, identifiers, and comments in English. Comments explain why `story_mention` is newly persisted only when both flags are on | none |
| XVIII. Proportional Design | One `Backend` method with a concrete caller. No process flag. No fresh-read gate. Key names have one constant each | none |
| XIX. Verification Integrity | Flow tests hit the real signature check and the real handler. Providers stubbed. `WriteIGDMHandoff` is the subject of the backend test, not mocked away in that suite. MockBackend is the handler-test seam, as today | none |
| XX. Explicit, Scoped Authorization | No new route. Existing signature + channel UUID/address check is the permission. Deny-by-default for unknown channels unchanged | none |
| XXI. Backward-Compatible Data Evolution | No schema change. Old Courier ignores the new keys. New Courier with keys off matches old behaviour. Expand-and-contract: task type is additive; flags stay off until Mailroom is deployed | none |

## Implementation Decisions

- **D1, two JSON-boolean channel keys, both default false**: opt-in, per channel, same `BoolConfigForKey` rule as `wa_conversation_routing_enabled` and `forward_comments`. Flag 2 is a no-op unless flag 1 is true, so a mis-set handoff key cannot change a legacy channel.
- **D2, classify only `IG` `entry.messaging`**: FBA shares `processFacebookInstagramPayload`; the `ChannelType() != "IG"` guard is what keeps FBA on today's if/else.
- **D3, unified incoming row + `ig_dm_handoff` for every secondary trigger**: Mailroom Phase 2 implements one task type. Postback/optin/referral are not `WriteChannelEvent` on the handoff path.
- **D4, `WriteIGDMHandoff` rather than `WriteMsg`**: `WriteMsg` cannot stop `msg_event`. Transaction rolls back if the task push fails, unlike `WriteMsg` which logs and keeps the row (the RapidPro catch-up does not know `ig_dm_handoff`).
- **D5, InfoData strings as in the contract**: suppress reuses `ignoring story_mention` and `ignoring unknown entry type`; the rest follow `ignoring <trigger>`. Handoff success is `ig dm handoff recorded: <trigger>` so tests can distinguish triggers without reading PII.
- **D6, no `events` slice entry for a handoff `Msg`**: avoids `LogMsgReceived` (URN/text) and inbound billing for a secondary action. User-initiated DMs still bill as today.
- **D7, `story_mention` is persisted only when both flags are on**: legacy keeps the ignore. Handoff stores the mention URL as an attachment.
- **D8, cached config only**: 5-minute `localTTL`. No `Refresh*` backend method.
- **D9, new testdata files cloned from FBA shapes** (`messageReactionIG.json`, `optInIG.json`, `referralIG.json`, `dlrIG.json`) plus `messagingFeedbackIG.json`, rather than posting FBA fixtures to `/c/ig/receive` (`object` would be `page` and `GetChannel` would look up FBA).
- **D10, SDD lite**: implement from this spec. Phase 2 is Mailroom only.

## Open Questions

None. Classification, task type, metadata marker, InfoData strings, defaults, and rollout order are recorded in Implementation Decisions and in the contract.
