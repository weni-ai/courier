# Engineering Specification: Publish Failed Status Reason

**Repository**: courier (weni-ai/courier) — backend

**Feature Branch**: `[012-publish-failed-reason]`

**Created**: 2026-12-02

**Status**: Draft

**Cycle**: SDD lite (this spec, then implement directly; no plan/tasks).

## Origin Without Product Spec

- Product Spec: none
- Problem: When a template message status is failed, the provider reason exists only in the channel log. The Data Lake reads Courier's template RabbitMQ body as the bronze `data` column (`template-send` and `template-status`), and those payloads have no failure reason.
- Acceptance criteria:
  - **AC-01**: A signed WAC receive webhook whose status is `failed` and whose first `errors` item has a code, title, or `error_data.details`, and whose stored message metadata has a template category, publishes one `template-status` with `status` `F` and `metadata.failure_reason` set to that short reason. No billing message is published for the failure. `create`, `status-update`, and `whatsapp-cloud-token` are not used.
  - **AC-02**: The same webhook for `sent` publishes no billing message and no template status unless the stored message is a template, in which case `template-status` has no `metadata` key. For `delivered` and `read`, billing `status-update` stays as it is today and `template-status`, when the message is a template, has no `metadata` key. A `failed` status that is not a template publishes no template event and no billing event.
  - **AC-03**: A failed template status with no usable error still publishes `template-status` with `status` `F` and no `metadata` key. The `MsgStatus` passed to `WriteMsgStatus` has empty metadata and an empty `FailedReason`. `msgs_msg.metadata` and `msgs_msg.failed_reason` are not written by this feature.
  - **AC-04**: The demo address and a request that fails the WAC signature check publish no template status. A bad signature does not write a status.
  - **AC-05**: An outgoing template send whose result is `MsgFailed` publishes `template-send` with `status` `F`. When the status has a channel-log error, `metadata.failure_reason` is that error string, capped. When it has none (`not_owner`, Graph 131070), the `metadata` key is absent. A non-template `MsgFailed` publishes nothing new. `create` and `whatsapp-cloud-token` are not published. `MsgErrored` publishes nothing new. A successful `template-send` has no `metadata` key and no `status` `F`.
  - **AC-06**: Application logs for these template publishes carry `channel_uuid`, the payload message id, the destination `templates`, the routing key, and whether a reason was attached. They do not carry the reason text, a URN, a contact name, or message text.

## Scope in This Repository

**This repository implements**:

- Optional `metadata.failure_reason` on `templates.TemplateMessage` only.
- That field on `template-send` and `template-status`, when the status on that payload is `F`.
- Parsing of `errors` on the WhatsApp status object, and a single capped string built from the first error or from `ChannelLog.Error`.

**Out of scope here**:

- Data Lake bronze/silver mapping. Flows copies the template JSON body into `data` (`data=body`). Courier's contract is the JSON below. The data team maps `metadata.failure_reason` inside that body.
- Flows channel-log API and the messages page (`temba/channels/usecases/message_error_logs.py`).
- `MsgErrored` (`E`), including the SQL promotion of `E` to `F` after two errors. No new event for `E`.
- Billing payloads. `billing.Message` is unchanged. A failed send does not publish `create`, `status-update`, or `whatsapp-cloud-token`.
- Inbound status callbacks of non-WAC channels. They do not publish template events today.
- A non-template `MsgFailed`. It has no template queue, and this feature does not open a billing event for it.
- Persisting the reason on `msgs_msg.metadata` or `msgs_msg.failed_reason`.

**Depends on**:

- The template consumers (`flows.message-template` and `flows.message-template-webhook`). They must ignore an absent `metadata` key and accept a new optional object. No Courier deploy flag. Old consumers that drop unknown JSON fields keep working.

## Current State

- `billing.Message` (`billing/billing.go`) has no `metadata` field. `RoutingKeyUpdate` is `status-update`. `RoutingKeyCreate` is `create`. `RoutingKeyWAC` is `whatsapp-cloud-token` and is delivered only to the RabbitMQ backend of `MultiBillingClient`. `create` and `status-update` go to every configured backend. The exchange is `msgs.topic`.
- `templates.TemplateMessage` (`templates/templates.go`) has no failure field. `RoutingKeySend` is `template-send`. `RoutingKeyStatus` is `template-status`. The exchange is `templates`. `NewTemplateMessage` does not set `Status`. `NewTemplateStatusMessage` sets `Status` to the status letter.
- `publishOutgoingMsgEvents` (`sender.go`) returns immediately when the send result is `MsgErrored` or `MsgFailed`. On success it publishes `create` and, for WAC, `whatsapp-cloud-token`. The `status` field of that payload is `msg.Status()` (the pre-send status), not the send result.
- On the sender's actual-send branch (not the duplicate-sent branch and not the loop branch), `template-send` is published whenever the message is a template, including when the result is `MsgFailed`. That payload has an empty `Status`. The loop branch sets `MsgFailed` with a channel log and does not publish `template-send`.
- In `handlers/facebookapp/facebookapp.go`, `waStatusMapping` maps Meta `failed` to `MsgFailed`. The status struct has no `errors` field, so a failure payload is stored only because `server.go` writes the raw webhook as a channel log (`Status Updated`). Billing `status-update` is published only for `MsgDelivered` and `MsgRead`, and only when `channel.Address()` is not `WhatsappCloudDemoAddress` and a recipient id is present. `message_id` on that payload is the WAMID (`status.ID`). `template-status` is published for every mapped status, including `F`, when `waTemplateTypeFromMetadata` finds a category. That payload has `status` set and no error text.
- `receiveEvent` verifies `X-Hub-Signature-256` before `processCloudWhatsAppPayload`. A channel whose address equals `WhatsappCloudDemoAddress` is proxied to the demo URL and does not reach that publish. `X-Router-Token` is an existing alternate entry that skips the signature check.
- `updateMsgID` and `bulkUpdateMsgStatusSQL` (`backends/rapidpro/status.go`) replace `msgs_msg.metadata` when the status metadata is non-empty. That column already holds templating, `chats_msg_uuid`, email, and `custom_data`. `updateMsgExternalID` does not write metadata. `failed_reason` is a separate one-letter column (`FailedReasonOtherOwner` = `H` for the ownership block). Provider failures leave it null.
- `blockWACSendIfNotOwner` and `failWACSendOnGraph131070` (`handlers/facebookapp/wa_thread_owner.go`) set `MsgFailed` and `failed_reason` `H` and do not attach a channel log. The sender loop path does attach a channel log with an error.
- On the webhook, `WriteMsgStatus` runs before the billing and template publishes. On the sender, `publishOutgoingMsgEvents` and `template-send` run before `WriteMsgStatus`. A sender write error is logged and the worker continues.
- Handler tests (`handler_test.go`) install a real RabbitMQ billing client. `sender_msg_events_test.go` already records `SendAsync` with `recordingMsgEventsClient`. `RunChannelTestCases` does not assert billing publishes.

## Technical Approach

### Components Affected

| Component | Change | Why |
|-----------|--------|-----|
| `templates/templates.go` | modified | Optional `metadata` on `TemplateMessage`, omitted when empty |
| `handlers/facebookapp/facebookapp.go` | modified | Read status `errors`; set the reason on `template-status` when that status is `F`. Billing `status-update` stays delivered/read only |
| `sender.go` | modified | `template-send` carries `status` `F` and the reason, including the loop branch. No new billing publish |
| `handlers/facebookapp/wac_failed_status_test.go` | added | Webhook flow against recording billing and template clients |
| `sender_msg_events_test.go` | modified | Local template `MsgFailed` / `MsgErrored` publish rules |
| `WENI-CHANGELOG.md` | modified | User-visible event change |

### Flow

One string builder in package `courier`, used by the sender and by the WAC handler. `templates` only stores the result. It does not parse Meta payloads. `billing` is not part of this publish.

`failure_reason` construction:

- Webhook: first error only. Join non-empty parts with `": "` in this order: decimal `code` when non-zero, `title`, `error_data.details`.
- Sender: `strings.TrimSpace` of the first non-empty `ChannelLog.Error`. Request and response bodies are not read.
- Cap both at `failureReasonMaxLen` of 512 runes, truncated on a rune boundary. Empty result means the `metadata` key is omitted, not sent as `""`.
- JSON shape when present: `{"failure_reason":"<string>"}`. No other keys. A pointer field `Metadata *FailureMetadata` with `json:"metadata,omitempty"` on `templates.TemplateMessage` only. `FailureMetadata.FailureReason` is `json:"failure_reason,omitempty"`. The pointer stays nil when the string is empty. Never `MsgStatus.SetMetadata`. Billing JSON is unchanged.

Webhook path:

1. `POST /c/wac/receive` hits `receiveEvent`. The signature check (or the existing router-token branch) runs before any status write or publish. The demo address is proxied and returns.
2. `processCloudWhatsAppPayload` maps `statuses[].status`. `failed` becomes `MsgFailed`. `WriteMsgStatus` runs as today, with no metadata and no `failed_reason` from this feature. A write error returns and does not publish. `ErrMsgNotFound` still skips the publish.
3. For `MsgDelivered` and `MsgRead`, the current billing `NewMessage` + `SendAsync(RoutingKeyUpdate)` stays. `MsgFailed` does not publish billing.
4. `template-status` stays on its current condition (template category in the stored message metadata, recipient present). When `msgStatus` is `F`, that payload gets `metadata` when the extracted reason is non-empty. Other statuses leave it nil. A missing recipient id skips the publish, as it does today.
5. The handler still returns 200 after a publish error. Status persistence does not depend on RabbitMQ.

Sender path:

1. `publishOutgoingMsgEvents` is unchanged: `!sentOk` still returns before `create` and `whatsapp-cloud-token`. A `MsgFailed` does not publish billing.
2. The reason is the first `ChannelLog.Error` on that status, capped. `not_owner` and 131070 have no log error, so a template payload is `F` with no `metadata` key. The existing `failed_reason=H` write is left untouched.
3. When the message is a template and the result is `MsgFailed`, `template-send` is published with `status` `F` and `metadata` when a reason exists. The actual-send branch already publishes `template-send` with an empty status; that payload gains `status` and `metadata`. The loop branch does not publish `template-send` today; it does for a template, so the lake still sees the reason. A template send that is not `MsgFailed` keeps an empty status and no `metadata`. A non-template failure publishes nothing new.
4. `template-send` keeps `status.ExternalID()` as `message_id`, which may be empty when Graph returned none.
5. The sender publish stays where the existing template publish is, before `WriteMsgStatus`. A later write error is only logged. The webhook path publishes `template-status` only after `WriteMsgStatus` succeeds.

### Rejected Alternatives

- Writing the reason into `msgs_msg.metadata`: `updateMsgID` replaces the whole column and would drop templating and `chats_msg_uuid`. The external-id update does not write metadata at all.
- Using `msgs_msg.failed_reason` as the lake reason: it is a one-letter code and is null for provider failures. `H` stays a Flows label, not this string.
- Putting the reason on billing `status-update` as well: the Data Lake path for this field is the template body. Billing stays on its current keys and does not gain failed-status traffic.
- Publishing `create` or `whatsapp-cloud-token` for a failed send: `create` is the billing create of a successful send, and `whatsapp-cloud-token` returns the WAMID to chats-engine. A failed send has neither a billable create nor a WAMID to return.
- Putting the channel log, request, or response on the payload: those bodies carry tokens and URNs.
- Publishing `MsgErrored`: the acceptance boundary is terminal `F`. The SQL that later promotes `E` to `F` does not emit an event, and this change does not add one there.
- A new `COURIER_*` flag: additive JSON on queues that already exist. A flag would be a hypothetical switch.

## Contracts

| Interface | Change | Version impact | Backward compatible |
|-----------|--------|----------------|---------------------|
| `templates.TemplateMessage` JSON on `template-send` and `template-status` | added optional `metadata.failure_reason` string, present only when that payload's `status` is `F` and a non-empty reason was extracted. `template-send` for a local `MsgFailed` also sets `status` to `F` (today that field is empty) | minor | yes; absent key on every other status. Flows stores the whole body in `data`, so the reason appears at `data.metadata.failure_reason` without a Flows DTO field |
| `billing.Message`, `create`, `status-update`, `whatsapp-cloud-token` | unchanged. A failure does not publish billing | none | yes |
| `template-status` traffic | no new routing key. Failed template statuses already publish; they gain `metadata` when a reason exists | minor | yes |
| `template-send` traffic | local `MsgFailed` on the send branch already publishes; the payload gains `status` `F` and `metadata`. A looped template publishes `template-send`, which that branch does not publish today | minor | yes |
| `POST /c/wac/receive` | no new field in the HTTP response; side effect is the template publish above | none | yes |
| `msgs_msg` | no new write | none | yes |

Example, the added object on the template payload:

```json
{
  "status": "F",
  "metadata": {
    "failure_reason": "131049: This message was not delivered to maintain healthy ecosystem engagement.: Message not delivered"
  }
}
```

**Consumers affected**: Flows template consumers (the body is bronze `data`). They gain an optional object. Courier does not version the queue payload with a header. Tell the data team the key name `metadata.failure_reason` on the template body. Billing consumers see no new event and no new field.

## Data Model and Migrations

This feature persists nothing.

- The reason lives only on the in-memory `templates.TemplateMessage` for that publish.
- `msgs_msg.metadata` and `msgs_msg.failed_reason` stay on their current write paths. Ownership block still writes `H`. This feature does not.
- No change to `backends/rapidpro/schema.sql`. No Redis key. No spool payload change (`DBMsgStatus` is unchanged).

The previously deployed Courier ignores the new JSON field because it never consumes the template queue. Rollback is a redeploy of the previous binary: it stops putting `metadata` on template payloads, and it never wrote a column that would need to be undone. Events already in the lake stay there.

## Non-Functional Requirements

### Peak Load

Service-wide inbound peak remains **242.9 req/s** (1-minute window, 2026-10-28 14:06 UTC, the series already cited by specs 005 and 008). This feature does not add a Postgres or Redis query and does not add a billing publish. `template-status` and `template-send` on the actual-send branch already publish; they only grow by one JSON object. A looped template adds one `template-send` that branch does not send today. That is the error path inside that peak, not an extra publish on delivered/read or on a successful send.

### Observability

| Event | Level | Fields |
|-------|-------|--------|
| `failed_status_published` | INFO | `event`, `channel_uuid`, `message_id`, `destination` (`templates`), `routing_key` (`template-send` or `template-status`), `reason_present` (bool) |
| existing template publish error | ERROR | unchanged (`routing_key`, error). Do not add the reason string |

Correlation identifier: `channel_uuid` plus `message_id` (WAMID on the webhook path, external id on `template-send`, which may be empty). The sender path also logs `msg_uuid` when it has one. No URN, contact name, message text, or `failure_reason` text. The reason can contain a phone number from Meta's `error_data.details`.

### Failure Handling

- **RabbitMQ / AmazonMQ**: the existing retry clients retry publishes (reconnect attempts and `PublishMaxAttempts` / linear delay already configured). `SendAsync` logs the final error and does not fail the webhook or the send. No new retry loop.
- **Idempotency**: a redelivered Meta webhook publishes another `template-status` for a template, with the same WAMID and `F`. That matches the current template-status publish. Courier does not add a dedup key. The status row update is the existing idempotent `UPDATE`. Billing for delivered/read is unchanged.
- **Nil client**: a nil template client skips the template publish. A nil billing client does not change this feature, because a failure does not publish billing.
- **Unmarshal / empty errors**: a template `F` is published without `metadata`. Do not fail the webhook.
- **Timeouts**: no new HTTP call. Webhook handling keeps its current deadline. The publish is asynchronous and does not extend it.
- **Postgres**: unchanged. On the webhook, a status write failure returns from `WriteMsgStatus` and does not publish. On the sender, `template-send` is published before `WriteMsgStatus`, and a write error does not unpublish it.

### Security and Authorization

- No new route and no new secret. `POST /c/wac/receive` keeps `validateSignature` (`X-Hub-Signature-256`) as its permission. Unknown or inactive channels still fail before payload processing. The demo address still proxies away. `X-Router-Token` remains the existing unsigned alternate and is not widened.
- Trust boundary for the reason string is the Meta status object, accepted only after that check, and `ChannelLog.Error` produced by Courier itself on the send path.
- The string is length-capped and JSON-encoded. It is not interpolated into SQL, logs, or URLs, and it is not written to `msgs_msg`.
- Server-owned columns (`status`, `metadata`, `failed_reason`) are not taken from the webhook for this feature. Status mapping stays the existing `waStatusMapping`.

## Test Strategy

| Success / acceptance criterion | How this repository proves it |
|--------------------------------|-------------------------------|
| AC-01 | `TestWACFailedStatusPublish` posts a signed `failed` fixture through `POST /c/wac/receive` with recording billing and template clients. With template metadata on the stored message, assert one `template-status` with `metadata.failure_reason` equal to `code: title: details`, and no billing call. Without template metadata, assert no template publish and no billing call. |
| AC-02 | Same test: `validStatusWAC.json` (`sent`) records no billing send; `validDeliveredStatusWAC.json` records one billing `status-update`. A `read` fixture does the same. A non-failed template status records `template-status` without `metadata`. |
| AC-03 | A failed template fixture with `errors: []` records `template-status` with `status` `F` and without `metadata`, and records no billing call. The status captured by `MockBackend` has empty `FailedReason()` and its metadata is the stored template row, not the failure reason. |
| AC-04 | Invalid `X-Hub-Signature-256` on the failed fixture returns 400, records no send, and writes no status. Demo address records no template send. The demo test stubs `WhatsappCloudDemoURL` so the proxy does not hit the network. |
| AC-05 | `sender_msg_events_test.go`: a template `MsgFailed`, including the loop shape, → `template-send` with `status` `F` and the capped reason; a template `MsgFailed` with no log → `template-send` with `F` and no `metadata`; a non-template `MsgFailed` → no billing call and no template call; a successful template send → `template-send` without `metadata` and without `status` `F`; `MsgErrored` → the existing template payload without `F`. Success-path billing tests stay green and still publish no failure reason. |
| AC-06 | Assert the log hook fields and that the recorded line does not contain the reason text or the fixture phone. |

**Flow coverage**: signed webhook → `WriteMsgStatus` on `MockBackend` → template `SendAsync` when the stored message is a template. The billing recorder stays empty on `failed`. Sender tests call `publishTemplateSend` and assert `publishOutgoingMsgEvents` still returns before `create` and `whatsapp-cloud-token` when the result is `F`.

**Failure paths covered**: empty `errors`; bad signature; demo address; missing recipient id (no publish, status still `F`); `MsgErrored`; template `MsgFailed` with no channel-log error; nil template client; non-template `MsgFailed`.

**Stubbed at the boundary**: recording `billing.Client` and `templates.Client` (no live RabbitMQ for the new assertions). Meta is the fixture body, not a network call. `MockBackend` is the persistence seam. Existing `handler_test.go` RabbitMQ client is not the assertion seam.

## Rollout and Rollback

No schema deploy and no flag. Ship Courier, and add a `WENI-CHANGELOG.md` entry naming the optional `metadata.failure_reason` on `template-send` and `template-status` when `status` is `F`.

The data team can map the key before or after this deploy. Before they map it, bronze `data` for template events gains the extra object only after their parser keeps unknown fields. After they map it, `failure_reason` is readable from the template body.

**Rollback**: redeploy the previous Courier tag. It stops adding `metadata` to template payloads. It does not read or write the new JSON field. In-flight publishes from the new binary are safe for the old binary to ignore. No column backfill.

## Constitution Alignment

| Principle | How this spec complies | Exception + justification |
|-----------|------------------------|---------------------------|
| III. Structured, Privacy-Safe Observability | `failed_status_published` is structured and omits the reason text, URN, name, and message text | none |
| IV. Versioned Contracts | Minor, additive optional JSON field on the template payload; other statuses keep the key absent. Billing JSON is unchanged | none |
| V. Specification Traceability | Opens with Origin Without Product Spec | none |
| VIII. Release Changelog | `WENI-CHANGELOG.md` entry for `metadata.failure_reason` on the template payloads | none |
| IX. Never Trust the Client | Reason text is taken only after the existing WAC signature check, or from Courier's own channel log, then capped and JSON-encoded. Not written to SQL | none |
| X. Fail Gracefully and Predictably | Publish failure does not fail the webhook or skip the status write. Nil client skips that destination | none |
| XI. Bounded Retry Over REST | No new REST hop. Queue publish keeps the existing bounded client retry. Redelivery is idempotent at the consumer the same way `D`/`V` and `template-status` already are | none |
| XII. Stateless, Peak-Sized Services | No new process or disk state. Peak declared above. No extra billing publish. A looped template adds one `template-send` | none |
| XIII. Diagnosable Errors | Publish errors keep `routing_key`. New log uses `channel_uuid`, `message_id`, and `destination` | Contact UUID is not on the status webhook today (same gap as the existing `D`/`V` publish). The sender path adds `msg_uuid` |
| XIV. Tests Exercise Flows | Webhook test enters through `POST /c/wac/receive` including the bad-signature refusal. Sender rules covered in `sender_msg_events_test.go` | none |
| XV. Explicit Over Clever | `failureReasonMaxLen` and the part separator are named constants. First error only, stated here | none |
| XVI. Contained Changes | Template field, WAC `template-status` for `F`, sender `template-send` for `F`, changelog. No billing change. No SQL. No new publish inside non-WAC status handlers | none |
| XVII. Code Clarity and Language | Spec, identifiers, and changelog entry in English | none |
| XVIII. Proportional Design | One JSON object, the existing clients, and one string builder. No new `Backend` method and no flag | none |
| XIX. Verification Integrity | Assertions use recording clients on the real handler entry. RabbitMQ is not the proof | none |
| XX. Explicit, Scoped Authorization | No new route. Existing signature is the permission. Demo proxy unchanged | none |
| XXI. Backward-Compatible Data Evolution | No schema change. Queue payloads only add an optional field | none |

## Implementation Decisions

- **The field is only on the template payload, and it is filled only for `F`.** `templates.TemplateMessage` grows `metadata`. `billing.Message` does not. Successful template events and non-failed statuses omit the key.
- **Template queues are the Data Lake path.** `template-send` and `template-status` carry the reason when that payload's status is `F`. Flows already copies the whole body into `data`. A message that is not a template does not get a new event.
- **`metadata` is only on the queue payload.** `MsgStatus.SetMetadata` is not called, so `updateMsgID` cannot replace `msgs_msg.metadata`.
- **`failure_reason` is present only when the extracted string is non-empty.** A failed template with no structured error still publishes `F`, without the key. That is the case for `not_owner` and Graph 131070, which have no channel log.
- **First error only.** Meta's array can hold several items. One string matches the single field the lake asked for.
- **512 runes.** Long enough for Meta's title plus `error_data.details`, short enough to bound a payload field that may contain a phone number. Truncation is not signaled in the JSON.
- **`template-send` keeps the external id it already sends.** It may be empty when Graph returned none.
- **`publishOutgoingMsgEvents` is not used for `F`.** Folding the failure into that function would have to punch a hole in the `!sentOk` return that protects `create` and `whatsapp-cloud-token`. The loop branch publishes `template-send` itself, because that branch never enters `publishOutgoingMsgEvents`.
- **Sender publishes before the status write; the webhook publishes after.** That matches the two call sites as they are today. A sender write failure can leave a template `F` event whose row did not update. This spec does not reorder the existing success publishes to fix that.
- **No feature flag.** The behavior is the default the moment the binary is deployed.

## Open Questions

None.
