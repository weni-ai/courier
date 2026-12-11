# Engineering Specification: Mercado Livre Outbound Messages (Post-Sale and Pre-Sale)

**Repository**: courier (weni-ai/courier) — backend

**Feature Branch**: `feat/send-msg-meli`

**Created**: 2026-12-10

**Status**: Draft (no open questions; clarifications of 2026-12-10 applied, see Clarifications)

**Cycle**: SDD Lite (implement directly from this spec)

**Engineering sources (treated as true, not a Product Spec)**: "Integração Mercado Livre — desenho técnico e tasks" (task CO-06, the outbound post-sale attachments of CO-07, and the outbound half of CO-10); `specs/012-mercadolivre-inbound` (inbound, already implemented in this handler); Mercado Livre docs [Mensagens pós-venda](https://developers.mercadolivre.com.br/pt-br/mensagens-post-venda) (page updated 2026-11-30) and [Perguntas e respostas](https://developers.mercadolivre.com.br/pt-br/gerenciamento-perguntas-respostas).

## Origin Without Product Spec

- Product Spec: none
- Problem: `SendMsg` in `handlers/mercadolivre/mercadolivre.go` marks every outgoing Mercado Livre (ML) message as failed (`F`, `errSendNotSupported`), so replies to post-sale messages and answers to pre-sale questions never reach the buyer.
- Acceptance criteria:
  - **AC-01**: A post-sale reply is published in the originating pack (`metadata.ml.pack_id`), on the route given by `conversation_status.path`, with the seller as sender and the site's messaging agent as recipient.
  - **AC-02**: A pre-sale reply is published on the originating question (`metadata.ml.question_id`), and only while the question is `UNANSWERED`.
  - **AC-03**: The status tells apart a definitive block (`F`, outcome `blocked`, substatus preserved), a temporary limitation (`E`, with backoff on 429) and pending moderation (`W`, outcome `pending_moderation` on a 202 `pending_review`).
  - **AC-04**: Text above the limit is neither truncated nor sent: `F`, outcome `text_too_long` with `max_length` (`seller_max_message_length` for post-sale, 2000 for pre-sale).
  - **AC-05**: Definitive text errors (400 unsupported character, 403 rejected sequence) become `F`, outcome `text_rejected`, with no retry.
  - **AC-06**: A message without a valid `metadata.ml`, or on a channel whose `oauth_status` is not `active`, or whose topic switch is off, makes no ML call and becomes `F`.
  - **AC-07**: No call made by the send marks the conversation as read (`mark_as_read=false` on the pack GET).
  - **AC-08**: A post-sale reply with attachments publishes them in the same ML message, in their original order: each file is uploaded to ML and its returned ID goes in the message's `attachments`. An attachment ML cannot take (type outside JPG, JPEG, PNG, PDF, HEIF, HEIC and GIF, larger than 25 MB, more than 25 in the message, unavailable in Courier's storage, or refused by the upload) fails the whole message as `F`, outcome `attachment_rejected`, and the message POST is not made. A pre-sale reply with attachments publishes its text only, and the omission is recorded in `metadata.ml.send`.

## Clarifications

### Session 2026-12-10

- Q: When a `POST /answers` fails ambiguously (5xx or timeout) but ML did create the answer, the Mailroom retry reads the question as `ANSWERED` and the source rule makes it `F` / `blocked`, although the buyer got the answer. Should the status reflect that? → A: Yes. A question that is `ANSWERED` with an answer text equal to the reply's text is the reply already published: `W`, outcome `sent`, reason `already_answered`, no POST. Any other `ANSWERED` stays `F` / `blocked` / `question_answered`.
- Q: Outbound attachments were out of scope (CO-07). Can post-sale replies send them? → A: Yes, in this spec, post-sale only (`POST /answers` takes no attachments). Each attachment is uploaded with `POST /messages/attachments?tag=post_sale&site_id={site}` and the returned IDs go in the message POST. Added as AC-08.

## Scope in This Repository

**This repository implements**:

- `handlers/mercadolivre/send.go` (new): `SendMsg` for channel type `ML` — context parsing and validation, channel checks, post-sale and pre-sale send flows, response classification, the bounded 429 retry, and the `metadata.ml.send` write through `status.SetMetadata`.
- `handlers/mercadolivre/outbound_media.go` (new): post-sale attachment handling — local validation (type, count), download from Courier's storage with a size cap and without the ML token, multipart upload to ML, and channel logs that never carry the file bytes.
- `handlers/mercadolivre/api.go` (modified): the existing GET helper is generalized into one authenticated call that also serves POST with a JSON body and attaches the message ID to the channel log; `fetch` keeps its signature for the inbound worker. Same `mlRequestTimeout`, same `Authorization` redaction.
- `handlers/mercadolivre/mercadolivre.go` (modified): the failing `SendMsg` and `errSendNotSupported` are removed.
- `handlers/mercadolivre/*_test.go`, `handlers/mercadolivre/testdata/` (new and modified): send flow tests, fixtures for the pack GET, the POST answers and the error bodies; `helpers_test.go` stub gains per-method routes and response sequences.
- `handlers/mercadolivre/doc.md`: sending section (context contract, outcomes and reasons, channel logs) replacing "Sending is not supported".
- `WENI-CHANGELOG.md`: entry `1.85.0` (MINOR; `1.84.0` is already tagged with the inbound handler).

**Out of scope here**:

- Pre-sale attachments: `POST /answers` has no attachment field, so a pre-sale reply sends its text only.
- Reusing an attachment uploaded by an earlier attempt: every attempt uploads again (Implementation Decisions).
- The `missed_feeds` job (CO-09) and token renewal (RP-04); Courier only reads the channel config.
- Moving a `pending_review` message to `available` or `rejected` later: the notification of the seller's own message is discarded as `seller_echo` by the inbound worker (spec 012), so Courier never learns the final moderation result.
- Copying `metadata.ml` from the inbound message to the reply (Mailroom).
- Showing "shorten" or "blocked" to the agent from `metadata.ml.send` (Flows, Mailroom or the agent UI).
- Serializing sends per pack ("1 message at a time to the agent"); see Depends on.
- Any change outside `handlers/mercadolivre/`, `doc.md` and `WENI-CHANGELOG.md`: no new metric, no `failed_reason` code, no shared-code change.

**Depends on**:

- **Mailroom**: copies `metadata.ml` (`kind`, `pack_id`, `question_id`, `site_id`) from the inbound message that the reply answers into the outgoing message's metadata, and puts it in the courier queue payload (`metadata`, read by `DBMsg.Metadata()`). Until it does, every ML send is `F` with outcome `missing_context`, which is today's behaviour (always `F`) with a better reason.
- **Mailroom retry of errored messages**: Courier writes `E` through `updateMsgID` (`backends/rapidpro/status.go:78`), which sets `next_attempt = now + 5 × (error_count + 1)` minutes and turns the third `E` into `F`; Mailroom re-queues errored messages whose `next_attempt` passed. So an `E` is retried after 5 and 10 minutes and the third error ends as `F`.
- **Consumers of `metadata.ml.send`** (Flows, Mailroom or the agent UI): read the outcome to show "shorten the reply" (`text_too_long` with `max_length`) or "conversation blocked" (`blocked`). Courier only writes it.
- **Flows (channel `tps`)**: the ML channel's send rate must be compatible with "integrators may send only 1 message at a time to the agent" and with the 500 rpm limit shared by all POST/PUT of the ML application. Courier does not serialize sends per pack.
- **Flows spec 025 config keys** (`access_token`, `expires_at`, `oauth_status`, `post_sale_enabled`, `pre_sale_enabled`), unchanged from spec 012.

## Current State

- `handlers/mercadolivre/mercadolivre.go:203` `SendMsg` returns a `MsgFailed` status with a channel log built from `errSendNotSupported` (line 88) and never calls ML.
- `handlers/mercadolivre/api.go:52` `fetch` makes one authenticated GET under `mlRequestTimeout = 10 s` (`mercadolivre.go:31`) with `utils.MakeHTTPRequest` (shared client), builds its channel log with `courier.NilMsgID` and `redactAuthorization` (line 96), and `classifyStatus` (line 76) maps responses to inbound worker actions (`fetchOK`, `fetchRetry`, `fetchNotFound`, `fetchRejected`). The query constants `tag=post_sale`, `mark_as_read=false`, `api_version=4` exist (lines 29-36).
- `handlers/mercadolivre/worker.go:291` `checkToken` returns the access token, or `token_expired` / `config_invalid`, using `tokenExpirySafetyMargin = 2 min`; `worker.go:227-235` holds the `oauth_status` and topic switch checks inline in the inbound pipeline, with `oauthStatusReason` (line 253).
- `handlers/mercadolivre/presale.go:40` `parseQuestion` reads `seller_id` and `status` from `GET /questions/{id}?api_version=4` but not `answer` (an object with `text` and `status`, null while unanswered); `questionStatusUnanswered`, `kindPreSale`, `questionsPath` exist. `postsale.go` holds `kindPostSale`, `messagesPath`, `packsPath`; `notification.go:18` `numericIDRegex` (`^[0-9]{1,20}$`) and `decimalString`; `media.go:19` `siteIDRegex` (`^[A-Z]{3}$`).
- `handlers/mercadolivre/worker.go:422` `mlMetadata` is the inbound `metadata.ml` (spec 012, `contracts/metadata-ml.schema.json`): `kind`, `pack_id`, `question_id`, `site_id` among others, every key present, null when not applicable.
- Spec 012 recorded the constraint this spec must keep: the outgoing answer MUST NOT use the `question_id` as its `external_id`, because the inbound pre-write check `LookupMsgByExternalID` (`backends/rapidpro/backend.go`, `WHERE channel_id = $1 AND external_id = $2`, no direction filter) would then take a buyer's question as a duplicate of our answer.
- `sender.go:276` calls `SendMsg` with a fresh 35 s context; a returned `error` with a nil status becomes `E`; the status is written by `WriteMsgStatus` with a 15 s budget. `sender.go:229` logs `msg_text` and `msg_urn` (inherited, outside this change).
- `status.go:62` `MsgStatus.SetMetadata` replaces the whole `msgs_msg.metadata` column on write (`updateMsgID`, `metadata = CASE WHEN :metadata ... THEN :metadata`); `handlers/email/email.go:542` (`mergeEmailMetadata`) is the precedent for merging into `msg.Metadata()` before `SetMetadata`.
- `handlers/test.go:290` `RunChannelSendTestCases` calls `SendMsg` with a 10 ms context, serves a `Responses` map keyed by method, path, raw query and body, requires every listed response to be hit exactly once, and checks `Status`, `ExternalID`, `Path` (of the last request) and `StatusMetadata` (`JSONEq` against `status.Metadata()`).
- `handlers/mercadolivre/helpers_test.go:111` `mlStub` serves routes by path only and fails any `/messages/...` request without `tag=post_sale` and `mark_as_read=false`, which a POST would trip.
- `sender.go:232` `signAttachments` replaces each outbound attachment `mime/type:url` with `mime/type:<presigned URL>` from `Backend().SignAttachmentURL` before `SendMsg`, so `msg.Attachments()` holds URLs fetchable without credentials; a URL that fails to sign is left as it was. `handlers.SplitAttachment` splits the type from the URL. `handlers/slack/slack.go:255` and `handlers/facebookapp/facebookapp.go:4951` are existing download-then-multipart-upload senders.
- `utils/http.go:63` `MakeHTTPRequestWithClient` dumps the full request body (`httputil.DumpRequestOut(req, true)`) and reads the full response body (`ioutil.ReadAll`, no cap) into memory; `channel_log.go:39` `sanitizeBody` replaces a non-text body with a placeholder only when the log is built, after both copies exist. Fine for JSON calls, not for files of up to 25 MB.
- `handlers/mercadolivre/media.go:75` `validAttachmentFilename` (`^[A-Za-z0-9._-]{1,255}$`, not `.` or `..`) checks ML attachment IDs; `BuildDownloadMediaRequest` adds the ML token only to ML attachment URLs (inbound).
- `utils/http.go:207` `MakeHTTPRequestWithRetry` retries 429, 502, 503, 504 and transient network errors and sets an `Idempotency-Key` header.

## Technical Approach

### Components Affected

| Component | Change | Why |
|-----------|--------|-----|
| `handlers/mercadolivre/send.go` | new | `SendMsg`, context parsing, post-sale and pre-sale flows, classification, 429 retry, `metadata.ml.send` merge. |
| `handlers/mercadolivre/outbound_media.go` | new | Attachment validation, capped download without the ML token, streamed multipart upload, upload classification, body-free channel logs. |
| `handlers/mercadolivre/api.go` | modified | One authenticated call for GET and POST (method, JSON body, message ID on the channel log); `fetch` delegates to it with GET and `NilMsgID`. |
| `handlers/mercadolivre/mercadolivre.go` | modified | Remove the failing `SendMsg`, `errSendNotSupported` and `sendErrorLogDescription` (their only use). |
| `handlers/mercadolivre/presale.go` | modified | `mlQuestion` gains `AnswerText` and `parseQuestion` reads `answer.text`, for the already-answered check. The inbound worker ignores the new field. |
| `handlers/mercadolivre/send_test.go` | new | Flow tests through `RunChannelSendTestCases` and the stub-driven sequence tests. |
| `handlers/mercadolivre/helpers_test.go` | modified | Stub routes keyed by method and path, response sequences, read-parameter checks applied to GET only and POST checks for `tag=post_sale`. |
| `handlers/mercadolivre/testdata/` | new files | `pack_messages_active.json`, `pack_messages_conversation.json` (MLM `resale-seller`), `pack_messages_blocked.json`, `pack_messages_no_site.json`, `message_sent.json`, `message_pending_review.json`, `answer_posted.json`, `question_answered.json`, `question_under_review.json`, `attachment_uploaded.json`, small sample files (`sample.jpg`, `sample.pdf`) served by the stub as Courier storage, error bodies from the documentation tables. |
| `handlers/mercadolivre/doc.md` | modified | Sending section. |
| `WENI-CHANGELOG.md` | modified | `1.85.0` entry. |

### Flow

**Common steps (both kinds)**, in this order, so nothing reaches ML before every local check passes:

1. **Context**: parse `msg.Metadata()` as a JSON object and read its `ml` object. Missing metadata, unparseable JSON, no `ml` object, or `ml.kind` not in {`post_sale`, `pre_sale`}: `F`, outcome `missing_context` (reasons `ml_metadata_missing`, `ml_kind_invalid`). Required ID: `post_sale` needs `ml.pack_id`, `pre_sale` needs `ml.question_id`, each a JSON string or number that `decimalString` turns into a value matching `numericIDRegex`; otherwise `missing_context` (`pack_id_invalid`, `question_id_invalid`). `ml.site_id` is optional and used only when it matches `siteIDRegex`.
2. **Channel state** (re-verified on every send, Principle XX): `oauth_status` not `active` → `F`, outcome `blocked`, reason `oauth_status_<value>` / `oauth_status_missing` (`oauthStatusReason`). Topic switch off (`post_sale_enabled` for `post_sale`, `pre_sale_enabled` for `pre_sale`) → `F`, outcome `blocked`, reason `post_sale_disabled` / `pre_sale_disabled`.
3. **Token**: `checkToken(channel, now)`. `token_expired` (expired or within `tokenExpirySafetyMargin`) or `config_invalid` (empty `access_token`, `expires_at` not RFC 3339) → `E`, outcome `temporary`. Courier never refreshes.
4. **Text and attachments**: `msg.Text()` is sent verbatim — never trimmed, normalized or truncated. Quick replies are not sent. Then, by kind:
   - **post-sale**: every attachment is validated before any call. Its type (the part before the first `:`) must be in the named allow-list `image/jpeg`, `image/jpg`, `image/png`, `image/gif`, `image/heif`, `image/heic`, `application/pdf`; its URL must parse with scheme `https` or `http`, a host and no user info; the message may carry at most `maxOutboundAttachments = 25`. Any failure → `F`, outcome `attachment_rejected`, reason `attachment_type_unsupported` / `attachment_url_invalid` / `too_many_attachments`, with `attachment_index` set (0-based position in `msg.Attachments()`; null for the count). Empty text with no attachment → `F`, `text_rejected`, `empty_text`. Empty text with attachments is allowed.
   - **pre-sale**: attachments are not sent. Empty text → `F`, `text_rejected`, `empty_text` (even with attachments). Text with attachments → the text is sent and `metadata.ml.send.reason` is `attachments_not_sent` (outcome unchanged), so the omission is visible.
   None of these checks calls ML.
5. **Kind flow** (below). Every ML JSON call (GETs, message POST, `POST /answers`) goes through the generalized `api.go` call — the attachment download and upload have their own path (post-sale step 6): `utils.MakeHTTPRequest` on a request built with `http.NewRequestWithContext` under `context.WithTimeout(ctx, mlRequestTimeout)` (the sender's 35 s context is the parent), `Authorization: Bearer <access_token>`, `Accept: application/json`, `Content-Type: application/json` on POST, and one channel log per call (with `msg.ID()`), built from `redactAuthorization(rr)`. GET logs keep `Fetch ML Resource` / `Fetch ML Resource Error`; POST logs use `Message Sent` / `Message Send Error`.
6. **Status**: the status is created with `NewMsgStatusForID(channel, msg.ID(), <value>)`, every channel log is added, `SetExternalID` is called only when a post-sale message ID was returned, and `metadata.ml.send` is merged into `msg.Metadata()` and set with `SetMetadata` (see Contracts). `SendMsg` always returns `(status, nil)`, so the sender never replaces the classified status with a generic `E`.

**Bounded 429 retry** (applies to every ML call of a send, GET or POST): a 429 means ML did not process the request, so repeating it cannot duplicate a message. Up to `sendRateLimitRetries = 2` extra attempts, waiting `sendRateLimitBaseDelay (1 s) × 2^(retry−1)` with full jitter on half of the delay (same shape as the inbound `retryDelay`). Before each wait the deadline of `ctx` is checked: if it comes before the end of the wait, the loop stops early instead of sleeping into a cancelled call. Exhausted (or stopped early): `E`, outcome `temporary`, reason `rate_limited`, `http_status = 429`. Every attempt gets its own channel log. Nothing else is retried inside `SendMsg`.

**Post-sale (`ml.kind = post_sale`)** — `seller_id` is `channel.Address()`:

1. `GET {apiBaseURL}/messages/packs/{pack_id}/sellers/{seller_id}?mark_as_read=false&tag=post_sale`. Read `conversation_status.path`, `conversation_status.status`, `conversation_status.substatus` (the object may be null), `seller_max_message_length` (optional positive integer), and the `site_id` of the first entry in `messages[]` that matches `siteIDRegex`.
   - 2xx with a body that does not parse → `E`, `temporary`, `provider_invalid_body`.
   - 401, 5xx, timeout or connection error → `E`, `temporary`, `provider_status_<code>` / `provider_unreachable`. 429 → bounded retry.
   - 404 → `F`, `missing_context`, `resource_not_found`. Other 4xx (for example 403 "User access token invalid for resource") → `F`, `missing_context`, `provider_rejected_<code>`.
2. **Blocked conversation**: `conversation_status` present and `status` other than `active` → `F`, outcome `blocked`, reason `conversation_<status>` (for example `conversation_blocked`), with `conversation_status` and `conversation_substatus` copied into `metadata.ml.send`. No POST. A null or absent `conversation_status` is treated as active and uses the default route.
3. **Length**: when `seller_max_message_length` is present and `utf8.RuneCountInString(text)` exceeds it → `F`, outcome `text_too_long`, reason `text_too_long`, `max_length = seller_max_message_length`. No POST. When the field is absent there is no local check; ML's 400 is the backstop (step 8).
4. **Site and agent**: site = `ml.site_id` when valid, else the GET's `site_id`. Agent user ID from the named per-site table: `MLB 3037675074`, `MLC 3020819166`, `MLA 3037674934`, `MLM 3037204279`, `MCO 3037204123`, `MLU 3037204685`. No site, or a site outside the table → `F`, `missing_context`, `site_unknown`. No POST.
5. **Route**: when `conversation_status.path` contains `/conversations/`, its type is the final segment matched by `/conversations/([A-Za-z0-9_-]{1,64})$`; the POST goes to `{apiBaseURL}/messages/packs/{pack_id}/sellers/{seller_id}/conversations/{type}?tag=post_sale`. A path that contains `/conversations/` but whose type does not match → `F`, `missing_context`, `invalid_conversation_path` (the type is never interpolated unchecked). Otherwise the default route `{apiBaseURL}/messages/packs/{pack_id}/sellers/{seller_id}?tag=post_sale`.
6. **Attachments** (only when the message has any), one at a time and in order, after every check above passed, so no file moves for a message that would be refused:
   1. **Download** from the presigned URL with a plain GET built by `http.NewRequestWithContext` under `attachmentTransferTimeout = 25 s` (bounded by the sender context), sent through `utils.GetHTTPClient().Do` — **never with the ML `Authorization` header**, since the host is Courier's storage. A `Content-Length` above `maxOutboundAttachmentBytes = 25 MiB` stops before reading; otherwise the body is read through `io.LimitReader(maxOutboundAttachmentBytes + 1)` and more than the cap → `F`, `attachment_rejected`, `attachment_too_large`. 4xx → `F`, `attachment_rejected`, `attachment_unavailable` (expired or deleted file). 5xx, timeout or connection error → `E`, `temporary`, `attachment_download_failed`. Empty body → `F`, `attachment_rejected`, `attachment_empty`.
   2. **Upload** with `POST {apiBaseURL}/messages/attachments?site_id={site}&tag=post_sale`, `multipart/form-data` with one part `file`, the ML `Authorization` header, under `attachmentTransferTimeout`. The multipart body is streamed from the downloaded bytes with `io.MultiReader` (part header, file, closing boundary) and an exact `Content-Length`, rebuilt for each attempt, so a send holds one file in memory and ML never receives a chunked upload. The part's filename is the URL's base name when it matches `^[A-Za-z0-9._-]{1,200}$` and ends with an extension of the attachment's type (ML refuses `/`, `\` and names over 200 characters, and checks the extension), else `attachment-{index}.{extension of the type}`; the part's `Content-Type` is the attachment's type.
   3. **Upload response**: 2xx with an `id` that passes `validAttachmentFilename` → keep the ID. 2xx without a valid `id` → `E`, `temporary`, `provider_invalid_body`. 429 → bounded retry (ML did not take the file). 400 (empty file, over 25 MB, bad name, too many attachments, unknown site) and any other 4xx except 401 → `F`, `attachment_rejected`, `provider_rejected_<code>`. 401, 5xx, timeout → `E`, `temporary`. An upload that failed ambiguously only leaves an orphan file, which ML deletes after 48 hours, so it is never a duplicate.
   Any attachment failure stops the send there: no further uploads and no message POST. Files already uploaded in this attempt stay orphaned and expire.
7. **Message POST** body: `{"from":{"user_id":"<seller_id>"},"to":{"user_id":"<agent_id>"},"text":"<text>"}`, plus `"attachments":["<id>", ...]` in the original order when the message has attachments (the key is omitted otherwise, as ML requires). Empty text with attachments is sent as `"text":""`.
8. **POST response**:

| ML answer | Status | Outcome | Reason |
|-----------|--------|---------|--------|
| 200 or 201 | `W` | `sent` | null; `external_id` = returned message ID |
| 202 with status `pending_review` | `W` | `pending_moderation` | `pending_review`; `external_id` = returned message ID when present |
| 202 without `pending_review` | `W` | `sent` | null |
| 403 whose body carries `blocked_conversation_send_message_forbidden` | `F` | `blocked` | `send_forbidden` |
| 403 "a mediation is in process" | `F` | `blocked` | `mediation_in_process` |
| 403 "Mercado Envíos Full and has not been yet delivered" | `F` | `blocked` | `fulfillment_not_delivered` |
| 400 "message content is too long" | `F` | `text_too_long` | `provider_text_too_long`; `max_length` = `seller_max_message_length` when known, else null |
| 400 "character/s that is/are not supported" | `F` | `text_rejected` | `unsupported_characters` |
| 422 "Attachment key is invalid or not found", when the message carried attachments | `E` | `temporary` | `attachment_key_invalid` (the next attempt uploads again and gets new keys) |
| Any other 400, 403, 404, 422 (including the rejected-sequence 403, whose body ML does not document) | `F` | `text_rejected` | `provider_rejected_<code>` |
| 409 "The conversation ID is invalid" | `E` | `temporary` | `conversation_id_invalid` (the next attempt repeats the GET and reads the new path) |
| 429 | bounded retry, then `E` | `temporary` | `rate_limited` |
| 401, 5xx, timeout, connection error | `E` | `temporary` | `provider_status_<code>` / `provider_unreachable` |

   The 403 markers are matched case-insensitively as substrings of the body's `message` and `error` fields, each a named constant. For every `blocked` row, `conversation_status` and `conversation_substatus` from the GET are copied into `metadata.ml.send`. The returned message ID is read from `id`, else `message_id`, else `messages[0].id`; a 2xx without any of them is still `W` with no external ID and a warning log, because the message was published.

**Pre-sale (`ml.kind = pre_sale`)**:

1. `GET {apiBaseURL}/questions/{question_id}?api_version=4` (`parseQuestion`). Response mapping as in post-sale step 1. `seller_id` different from `channel.Address()` → `F`, `missing_context`, `seller_mismatch`.
2. Only `UNANSWERED` continues, with one exception: `ANSWERED` whose `answer.text` equals the reply's text (both compared after `strings.TrimSpace`) is the reply already published by an earlier attempt whose POST failed ambiguously, so it is `W`, outcome `sent`, reason `already_answered`, with no POST and no external ID. Any other `ANSWERED`, and `CLOSED_UNANSWERED`, `BANNED`, `DELETED`, `DISABLED` and any unknown value → `F`, outcome `blocked`, reason `question_<status lowercased>`; empty status → `blocked`, `question_status_missing`. `UNDER_REVIEW` → `E`, `temporary`, `question_under_review`.
3. `utf8.RuneCountInString(text) > preSaleMaxAnswerLength (2000)` → `F`, `text_too_long`, `max_length = 2000`. No POST.
4. `POST {apiBaseURL}/answers` with `{"question_id": <question_id as a JSON number>, "text": "<text>"}`; the ID is encoded with `json.Number` so a 20-digit value keeps its precision.
   - 2xx → `W`, `sent`. **No external ID is set**: ML answers with the question (its `id` is the `question_id`) and the answer has no ID of its own, and the `question_id` is forbidden as external ID (spec 012).
   - 429 → bounded retry, then `E`. 401, 5xx, timeout → `E`, `temporary`.
   - Any other 4xx → `F`, `text_rejected`, `provider_rejected_<code>`.

### Rejected Alternatives

- **`utils.MakeHTTPRequestWithRetry` for the POST**: it also retries 502, 503 and 504, which are ambiguous for a non-idempotent POST (the message may have been created), and its `Idempotency-Key` header is ignored by ML.
- **Return `E` on the first 429**: a short quota blip would delay the reply by 5 minutes (Mailroom retry); two short in-send retries absorb it within the sender's 35 s.
- **POST without the GET, classifying the POST errors only**: spends write quota (500 rpm shared by all POST/PUT) on conversations already blocked, loses the substatus, and cannot pick the `/conversations/{type}` route the agents architecture requires.
- **Validate ISO-8859-1, CRLF and tags locally before the POST**: duplicates ML rules that ML changes without notice; the 400/403 classification is the single source of truth.
- **Normalize CRLF or truncate long text**: the source forbids truncation, and rewriting text changes what the agent wrote without telling them.
- **Deduplicate an ambiguous post-sale retry by reading the pack for an identical seller text**: a pack holds many seller messages, so false positives on repeated short texts ("Obrigado!") would mark unsent replies as sent; the source accepts the duplicate risk instead.
- **Send through the inbound Redis queue and workers**: the sender already owns retry scheduling and status; a second queue would duplicate state and delay replies.
- **New `failed_reason` code**: excluded by the source; it would need coordinated Flows and Mailroom changes for a value `metadata.ml.send` already carries.
- **Send the text and skip the attachments ML cannot take**: the buyer would get a reply that refers to a file they never see, and the agent would not know; failing the whole message with `attachment_rejected` and `attachment_index` lets the agent fix it.
- **Upload the attachments before the GET**: a blocked conversation, an over-long text or an unknown site would still cost the uploads (write quota) and leave orphans; uploading last means files only move for a message that is about to be posted.
- **`utils.MakeHTTPRequest` for the download and the upload**: it reads the response with no cap and keeps a full dump of the request body, so a 25 MB file would sit in memory three times per send; the transfers use the shared client directly with a capped read, a streamed body and a hand-built channel log.
- **Keep the uploaded IDs in `metadata.ml.send` and reuse them on the retry**: the retries come 5 and 10 minutes apart, well inside the 48-hour key lifetime, so reuse would work, but it adds state between attempts and a second path to test for a rare failure, while uploading again only costs write quota.
- **`BuildDownloadMediaRequest` for the download**: it exists to add the ML token to ML URLs; outbound files live in Courier's storage and must never receive the token.
- **New Prometheus counter for send outcomes**: outside the contained scope; the sender's existing send success/error series plus the per-send log entry and `metadata.ml.send` cover diagnosis.

## Contracts

| Interface | Change | Version impact | Backward compatible |
|-----------|--------|----------------|---------------------|
| `msgs_msg.metadata.ml` of consumed outbound messages (written by Mailroom): `kind`, `pack_id`, `question_id`, `site_id` | consumed (new) | minor | yes: absent or invalid → `F` `missing_context`, same final status as today |
| `msgs_msg.metadata.ml.send` on outbound `ML` messages | added | minor | yes: new key, merged inside the existing `ml` object; every other key of the column is preserved |
| `msgs_msg.status` for outbound `ML` | modified: `W` / `E` / `F` by outcome instead of always `F` | minor | yes: values already in use by every channel |
| `msgs_msg.external_id` for outbound `ML` | added: post-sale = ML message ID returned by the POST; pre-sale = none | minor | yes |
| `msgs_msg.failed_reason` | unchanged (no new code) | none | yes |
| Outbound `GET /messages/packs/{pack_id}/sellers/{seller_id}?mark_as_read=false&tag=post_sale` | added | minor | yes: only for `ML` channels |
| Outbound `POST /messages/packs/{pack_id}/sellers/{seller_id}[/conversations/{type}]?tag=post_sale` | added, with `attachments` when the message has any | minor | yes |
| Outbound `POST /messages/attachments?site_id={site}&tag=post_sale` (multipart, part `file`) | added | minor | yes: only for `ML` post-sale messages with attachments |
| Outbound GET of the message's presigned attachment URLs (Courier storage) | added for `ML` | minor | yes: same URLs other channels fetch |
| Outbound `POST /answers` (after the existing `GET /questions/{id}?api_version=4`) | added | minor | yes |
| Channel config keys (`access_token`, `expires_at`, `oauth_status`, `post_sale_enabled`, `pre_sale_enabled`) | consumed, unchanged | none | yes |

**`metadata.ml.send`** — every key always written, null when not applicable:

| Field | Type | Meaning |
|-------|------|---------|
| `outcome` | string | `sent` \| `pending_moderation` \| `blocked` \| `temporary` \| `text_too_long` \| `text_rejected` \| `attachment_rejected` \| `missing_context` |
| `reason` | string \| null | Detail from the reason vocabulary (see `doc.md`); null for a plain `sent` |
| `http_status` | integer \| null | Status of the ML call that decided the outcome; null when no call was made |
| `conversation_status` | string \| null | `conversation_status.status` from the pack GET (post-sale only) |
| `conversation_substatus` | string \| null | `conversation_status.substatus` from the pack GET (post-sale only) |
| `max_length` | integer \| null | Limit exceeded, for `text_too_long` |
| `attachment_index` | integer \| null | 0-based position in the message's attachments of the one that decided an `attachment_rejected` outcome, or an `E` on its download or upload; null otherwise |

Status by outcome: `sent` and `pending_moderation` → `W`; `temporary` → `E` (the third `E` becomes `F` in the database, while `outcome` stays `temporary`, which reads as "temporary failure, retries exhausted"); every other outcome → `F`.

Merge rule: the existing metadata is decoded as an object, the existing `ml` object (or an empty one when absent) gets its `send` key replaced, and the result is passed to `SetMetadata`. A resend replaces `send` from the previous attempt. When `msg.Metadata()` is present but is not a JSON object, `SetMetadata` is not called (the column is left untouched) and the outcome is only in the channel log and the application log.

**Consumers affected**: Mailroom (writes the consumed `metadata.ml`; re-queues `E`), and whoever surfaces `metadata.ml.send` to the agent. Both are notified through the CO-06/CO-10 tasks of the engineering source. Nothing is removed or renamed, so no deprecation path is needed.

## Data Model and Migrations

- **Postgres**: no schema change. Per send, Courier writes `msgs_msg.status`, `external_id` (post-sale `W` only) and `metadata` (merged, as above) through the existing `WriteMsgStatus` path.
- **Redis**: nothing new; the send keeps no state between attempts. The inbound reservation keys are not touched.

**Migrations**: none. The previous Courier version ignores `metadata.ml` on outbound messages and fails them; a `metadata.ml.send` written by this version is plain JSON that nothing in the previous version reads.

## Non-Functional Requirements

### Peak Load

**Declared peak: 500 sends/min (8.3 sends/s) for the whole ML application, during the seasonal sales peak (Black Friday week, November).** This is the ML write limit shared by all POST/PUT of the application (`Considerações`, Mensagens pós-venda), not a Courier measurement: no ML outbound traffic exists yet. Sends above it come back as 429 and are absorbed by the bounded retry and then by Mailroom's `E` rescheduling.

- **Cost per send**: 1 GET + 1 POST, plus one upload POST per post-sale attachment, plus at most 2 extra attempts of a call that answered 429. Uploads count against the same 500 rpm write limit, so a reply with N attachments costs N + 1 writes and the ceiling in sends drops to 500 / (N + 1) per minute.
- **Memory**: one file of at most 25 MiB per send in flight (download buffered once, upload streamed from it). The theoretical bound is `MaxWorkers` (32) × 25 MiB = 800 MiB per instance if every sender goroutine sent a maximum-size ML file at once; real outbound media are far smaller, and this bound is the residual risk to watch through instance memory. GETs share the separate 500 rpm read limit with the inbound worker (2 to 3 GETs per inbound post-sale message, 2 per question), so heavy inbound and outbound traffic together can push reads into 429.
- **Sender occupancy**: a send holds one sender goroutine (`MaxWorkers = 32` per instance by default) for two round trips, typically under 1 s; the worst case is about 26 s (the GET answers 429 twice, with waits of at most 1 s and 2 s, then succeeds just under its 10 s timeout; the POST does the same and then times out at 10 s), under the sender's 35 s context, and the context check before each wait cuts it short if a slower path would not fit. With attachments the sender context is the binding limit: transfers run under `attachmentTransferTimeout` each but can never outlive the 35 s, and a message whose files do not fit ends as `E` (`provider_unreachable` or `attachment_download_failed`) and, after the third attempt, `F`. At the declared peak about 9 goroutines are busy app-wide for text replies, more when files are large.
- **Database**: one status write per send, the same as every channel.

### Observability

- **Application log**: one logrus entry per send with `comp=mercadolivre`, `channel_uuid`, `msg_id`, `msg_uuid`, `ml_kind`, `ml_resource` (pack ID or question ID, opaque), `outcome`, `reason`, `http_status`, `attempts` (calls made, retries included), `attachments` (count), `attachment_index` when set, and `elapsed_ms`. Never the text, the URN or the token. Levels: `sent`, `pending_moderation`, `blocked`, `text_too_long`, `text_rejected`, `attachment_rejected` at info (expected business outcomes); `temporary` at warning, except `config_invalid` at error; `missing_context` at error (a broken Mailroom contract or a cross-seller context), reported to Sentry by the existing hook.
- **Channel logs**: one per ML call, attached to the status and written with the message ID: `Fetch ML Resource` / `Fetch ML Resource Error` for the GETs, `Message Sent` / `Message Send Error` for the POSTs (each 429 attempt included). The `Authorization` value is replaced by `[REDACTED]`. The request body (the text) and the response are kept in the channel log, as for every channel. Attachments add `Fetch Attachment` / `Fetch Attachment Error` (the download, URL logged without its query string so the storage signature is not kept, response headers only) and `Upload ML Attachment` / `Upload ML Attachment Error` (request line and headers with `Authorization` redacted, the body replaced by the part's filename, type and size, and ML's JSON response); these logs are built with `courier.NewChannelLog`, never from a dump holding the file bytes.
- **Status metadata**: `metadata.ml.send` is the per-message record of the outcome, readable by Mailroom and Flows.
- **Metrics**: the sender's existing `courier.msg_send_ML` / `courier.msg_send_error_ML` Librato gauges and the Prometheus send success/error series by type and UUID; no new series.
- **Correlation**: `msg_id` / `msg_uuid` → `channel_uuid` → channel logs; `ml_resource` ties back to the ML pack or question; the post-sale external ID ties to the ML message.

### Failure Handling

- **Timeouts**: each ML JSON call `mlRequestTimeout = 10 s`; each attachment download and upload `attachmentTransferTimeout = 25 s`; all under the sender's 35 s context. The 429 waits honour the context and stop early when its deadline comes before the end of the wait.
- **Retriable inside the send**: only 429 (`sendRateLimitRetries = 2`, `sendRateLimitBaseDelay = 1 s`, exponential with jitter), on the GET, the uploads and the message POST.
- **Retriable through Mailroom (`E`)**: 401, any 5xx, timeout, connection error, exhausted 429, token expired or close to expiry, invalid token config, 409 conversation ID invalid, 422 attachment key invalid, question `UNDER_REVIEW`, a 2xx body that does not parse (GET or upload), an attachment download that failed on 5xx, timeout or connection. Retried after 5 and 10 minutes; the third error is `F`. Each attempt starts over: GET, uploads, POST.
- **Never retried (`F`)**: `missing_context`, `blocked`, `text_too_long`, `text_rejected`, `attachment_rejected` — they reflect the request, the file or the conversation, and repeating them cannot succeed.
- **Idempotency**: GETs are idempotent. Uploads are not deduplicated by ML, but a repeated upload only creates another orphan file that ML deletes after 48 hours; nothing reaches the buyer until the message POST. A POST is retried in-send only after 429 (not processed by ML). A 5xx or timeout on a POST is ambiguous and becomes `E` anyway: ML accepts no idempotency key, so the Mailroom retry may publish the reply twice. For post-sale this risk is accepted (Implementation Decisions). Pre-sale cannot duplicate: a question takes one answer, so the retry's GET shows whether the first POST landed. `ANSWERED` with the same text → `W` `sent` `already_answered`; `ANSWERED` with another text (the merchant answered meanwhile, or ML altered the text) → `F` `blocked` `question_answered`.
- **Caller view**: `SendMsg` never returns an error and never panics on provider input; malformed provider bodies become explicit outcomes.

### Security and Authorization

- **Trust boundary**: `msg.Metadata()` comes from the courier queue written by Mailroom and is treated as untrusted (Principle IX): `kind` is checked against two constants, `pack_id` / `question_id` against `numericIDRegex`, `site_id` against `siteIDRegex` and the agent table. Provider values that reach a URL (the conversation type) are regex-checked first. The base URL is the package variable `apiBaseURL`. The text goes only into a JSON body built with `encoding/json`, never into a URL.
- **Attachments**: the attachment URLs come from the same queue payload (presigned by the sender) and are fetched the way other channels fetch them, after checking scheme (`https`/`http`), host and absence of user info. The download request never carries the ML token (a plain request, not `BuildDownloadMediaRequest`), its read is capped at `maxOutboundAttachmentBytes`, and the type sent to ML comes from the validated allow-list, never from the storage response. ML attachment IDs returned by the upload pass `validAttachmentFilename` before they go into the message body. The upload filename is either a regex-checked base name or a generated one.
- **Server-side checks on every send** (Principle XX): the channel comes from the message (resolved by the sender from the database), `oauth_status` and the topic switch are re-read from its config, the post-sale GET is scoped to `sellers/{channel address}` with that seller's token (ML enforces that the pack belongs to the seller), and the pre-sale GET checks `seller_id` against the channel address before the POST. A context copied from another seller's message therefore fails as `missing_context` (`seller_mismatch` or `provider_rejected_403`) without writing anything to ML.
- **Secrets**: the access token comes from the channel config (Flows) and is never logged; channel logs carry `Authorization: [REDACTED]`; test fixtures use fake tokens and IDs.
- **Personal data**: the text goes to ML and to the channel log (as for every channel), never to application logs or Sentry.

## Test Strategy

| Success / acceptance criterion | How this repository proves it |
|--------------------------------|-------------------------------|
| AC-01 post-sale reply in the right pack, route, sender and recipient | `TestSendPostSale` via `RunChannelSendTestCases` (real `SendMsg`, `Responses` keyed by method, path, raw query and exact body): default route (MLB, agent `3037675074`, `from.user_id` = channel address) → `W`, `ExternalID` = fixture message ID, `StatusMetadata` with `outcome: sent`; `/conversations/resale-seller` route from the MLM fixture → POST to the conversation path with agent `3037204279`; `ml.site_id` null → site taken from the GET's `messages[].site_id`; 201 → `W`. |
| AC-02 pre-sale reply on the right question, only when `UNANSWERED` | `TestSendPreSale`: `UNANSWERED` → `POST /answers` with body `{"question_id":13000000000,"text":"..."}` → `W`, and `TestSendPreSaleExternalID` asserts `status.ExternalID()` is empty (never the `question_id`); `ANSWERED` (with another answer text), `CLOSED_UNANSWERED`, `BANNED`, `DELETED`, `DISABLED`, unknown status → `F` `blocked` `question_<status>` with `Path` = the question GET (no POST). `TestSendPreSaleAlreadyAnswered`: `ANSWERED` whose `answer.text` equals the reply (also with surrounding whitespace on one side) → `W` `sent` `already_answered`, only the GET made; and the full ambiguous sequence through the stub: POST /answers 500 → `E`, the question fixture switched to `ANSWERED` with that text, second `SendMsg` → `W` with one POST in total. |
| AC-03 block vs temporary vs moderation | `TestSendPostSale`: pack GET with `status: blocked` and a substatus → `F`, `blocked`, both values in `StatusMetadata`, `Path` = GET (no POST); POST 403 `blocked_conversation_send_message_forbidden`, mediation and Full bodies → `F` `blocked` with the GET's substatus; POST 202 `pending_review` → `W` `pending_moderation`; POST 401, 500, 503 and 409 → `E` `temporary`; question `UNDER_REVIEW` → `E`. `TestSendRateLimit` (stub with response sequences): POST 429, 429, 201 → `W` after 3 POSTs; POST 429 × 3 → `E` `rate_limited` after exactly 3 POSTs; GET 429 then 200 → continues; a context shorter than the next wait stops early with `E`. |
| AC-04 no truncation, `text_too_long` with `max_length` | Post-sale: `seller_max_message_length: 350` and a 351-rune text containing multibyte characters → `F` `text_too_long` `max_length: 350`, `Path` = GET; a 350-rune text is sent unchanged (exact body). POST 400 "message content is too long" → `F` `text_too_long`. Pre-sale: 2001 runes → `F` `text_too_long` `max_length: 2000`, no POST; 2000 runes sent. |
| AC-05 definitive text errors, no retry | POST 400 unsupported character → `F` `text_rejected` `unsupported_characters`; POST 403 with an undocumented body (rejected sequence) → `F` `text_rejected` `provider_rejected_403`; pre-sale POST 400 → `F` `text_rejected`. Each `Responses` map holds exactly one POST, so a retry would fail the "every response hit once" check. |
| AC-06 no ML call without context, OAuth or switch | `TestSendRefusals` (stub records requests): no metadata; metadata without `ml`; `kind` invalid; `pack_id` missing, non-numeric or path-like (`"../1"`); `question_id` missing; `oauth_status` `needs_reconnect` and missing; `post_sale_enabled` false; `pre_sale_enabled` false; empty text without attachments. Each → `F` with the expected outcome and reason, and `stub.requestCount() == 0`. Token expired and empty token → `E` with zero requests. |
| AC-07 never marks as read | The pack GET in every `Responses` map has raw query `mark_as_read=false&tag=post_sale` (exact match, so a GET without it is not served and fails the case); the stub fails any GET on `/messages/` without `mark_as_read=false` and any POST on `/messages/` without `tag=post_sale`. |
| AC-08 post-sale attachments published in the same message; refused ones fail the message; pre-sale sends text only | `TestSendPostSaleAttachments` (direct `SendMsg` with the `mlStub`, which also serves the sample files under `/storage/` as Courier storage): a message with a JPEG and a PDF → two uploads in order, each a `multipart/form-data` POST to `/messages/attachments` with `site_id` and `tag=post_sale`, one `file` part with the expected filename, type and exact bytes; the storage GETs carry no `Authorization`; the message POST body holds `"attachments"` with both returned IDs in order → `W`. Empty text with one attachment → body with `"text":""`. A URL base name with a bad character or a wrong extension → generated `attachment-{index}.{ext}`. Refusals with zero ML calls: type `video/mp4`, `geo:` attachment, `ftp://` URL, 26 attachments → `F` `attachment_rejected` with the reason and `attachment_index`. Download 404 → `F` `attachment_unavailable`, download 500 → `E`, oversize (`maxOutboundAttachmentBytes` lowered by the test, both by `Content-Length` and by a body without it) → `F` `attachment_too_large`: no upload and no message POST in each. Upload 400 → `F` `attachment_rejected` `provider_rejected_400`, upload 500 → `E`, upload 429 then 201 → continues, upload 2xx with an invalid `id` → `E`: the second attachment is never uploaded and no message POST is made. Message POST 422 attachment key → `E` `attachment_key_invalid`. `TestSendPreSaleAttachments`: text plus an attachment → `POST /answers` with the text only, `reason: attachments_not_sent`, no storage GET; attachment only → `F` `empty_text`. `TestSendAttachmentLogs`: the upload channel log holds no file bytes and a redacted `Authorization`, the download log URL has no query string. |

**Flow coverage**: outgoing message with `metadata.ml` → `SendMsg` → local checks → ML GET → classification → (post-sale attachments: storage download → ML upload) → ML POST → status value, external ID, merged `metadata.ml.send` and channel logs, for both kinds, through `RunChannelSendTestCases`. Sequences that a static `Responses` map cannot express (429 then success, timeouts, zero-call refusals) call `h.SendMsg` directly with the `mlStub`, a test server from `handlers.NewTestServer` and a real context.

**Failure paths covered**: missing or invalid context, OAuth inactive, switch off, token expired, invalid token config, GET 401/403/404/429/5xx, GET timeout (stub delay beyond the context, no 10 s wait), unparseable GET body, blocked conversation, unknown site, invalid conversation path, text too long (local and ML), POST 400/403/409/422/429/401/5xx, POST timeout, POST 2xx without a message ID, attachment type/URL/count refusals, download 4xx/5xx/oversize/empty, upload 400/401/429/5xx and invalid `id`.

**Metadata merge**: `StatusMetadata` asserts the complete merged JSON — the original `ml` keys and an unrelated top-level key are preserved and `ml.send` is added; a message that already carries `ml.send` from a previous attempt gets it replaced; metadata that is not a JSON object leaves `status.Metadata()` nil.

**Unit tests**: conversation-type extraction (valid, absent, malformed, traversal attempt), agent table lookup, attachment type allow-list and extension mapping, upload filename choice, 403 marker matching, message ID extraction from the three response shapes, retry delay computation and context cut-off, `Authorization` redaction on POST logs.

**Stubbed at the boundary**: the ML API only (`httptest`; `apiBaseURL` is pointed at the case server by `SendPrep` in `RunChannelSendTestCases` and by `newMLStub` in the direct tests; each test restores the previous value with `t.Cleanup`), with fixtures copied from the documentation examples. `courier.MockBackend` stands in for persistence; `SendMsg`, the classification and the merge run for real. `sendRateLimitBaseDelay` and `maxOutboundAttachmentBytes` are package variables that tests lower (same pattern as `maxPendingItems`), so the retry path runs without real 1 s waits and the size cap without 25 MiB fixtures; the retry count and the allow-list are not changed by tests. Courier storage is stubbed by the same `httptest` server (the attachment URLs point at it), so the download path is exercised for real.

## Rollout and Rollback

1. Deploy Courier `1.85.0`. Order versus Mailroom does not matter: without the copied `metadata.ml`, sends stay `F` (now with `missing_context` instead of "not supported").
2. Mailroom starts copying `metadata.ml` into replies; the consumer of `metadata.ml.send` ships when ready (until then the outcome is only visible in the data and channel logs).
3. Confirm the ML channel `tps` in Flows before turning on the switches for a pilot seller; watch send success/error series for type `ML`, `missing_context`, `rate_limited` and `attachment_rejected` log entries and instance memory, then widen.
4. On the pilot, send a post-sale reply with an attachment and empty text: ML does not document whether it takes a message without text. If it answers 400, the reply ends `F` `text_rejected` (`provider_rejected_400`) as specified, and `doc.md` records that attachment-only replies need text.

- **Done means in production**: on a pilot seller, an agent reply to a post-sale message appears in the ML order chat (through the agent route when the GET returns one), including a reply with an image and a PDF that the buyer can open, and a reply to a question appears as its answer, each status is `W`, and a reply to a blocked conversation or an over-long text shows the matching `metadata.ml.send` outcome without any ML write.
- **Rollback**:
  - Per channel: turn `post_sale_enabled` / `pre_sale_enabled` off; sends become `F` `blocked` with no ML call.
  - Code: deploy `1.84.0`; every ML send is `F` again. No data to reverse: `metadata.ml.send` already written stays as inert JSON.

## Constitution Alignment

| Principle | How this spec complies | Exception + justification |
|-----------|------------------------|---------------------------|
| II. Secrets and Supply Chain | Token read from the channel config only; never logged; channel logs redact `Authorization`; fake fixtures; no new dependency. | none |
| III. Structured, Privacy-Safe Observability | One structured entry per send with opaque IDs; no text, URN or token in application logs; every outcome is explicit, no error discarded. | none. The sender's own `msg_text` / `msg_urn` log fields (`sender.go:229`) are inherited and outside this change (XVI). |
| IV. Versioned Contracts | `metadata.ml.send`, the consumed `metadata.ml`, new status values and external IDs are additive (MINOR, `1.85.0`). | none |
| VIII. Release Changelog | `1.85.0` entry in `WENI-CHANGELOG.md`; `CHANGELOG.md` untouched. | none |
| IX. Never Trust the Client | Queue metadata validated (kind constants, ID and site regexes, agent table); only validated values reach URLs; text only in a JSON body. Attachment URLs checked (scheme, host, no user info) before Courier fetches them, read capped, type from an allow-list, returned ML IDs regex-checked. | none |
| X. Fail Gracefully and Predictably | Explicit timeouts under the sender context (`mlRequestTimeout`, `attachmentTransferTimeout`); shared HTTP client (`utils.GetHTTPClient`, directly for the transfers); every failure becomes an explicit status and outcome, never a panic or a returned error. | none; the send writes only the status row, in one statement. |
| XI. Bounded Retry Over REST | In-send retry limited to 429 with named constants (2 extra attempts, 1 s exponential base, jitter, context-bounded); exhaustion is `E`, recoverable by Mailroom; 4xx request defects are never retried. | Departures, both required by the source: (1) the 429 retry repeats a non-idempotent POST — safe because a 429 means ML did not process it; (2) a 5xx or timeout on the post-sale POST becomes `E`, so Mailroom repeats a POST that may have succeeded, with no deduplication key, because ML offers none and a read-based dedup on the pack has false positives (Rejected Alternatives). The pre-sale retry is protected: the question GET before the POST detects an answer already published (`already_answered`). Also 401 (a 4xx) becomes `E`: it means a token RP-04 replaces, not a request defect. |
| XII. Stateless, Peak-Sized Services | No state between attempts (uploads are redone, nothing is cached); peak declared as the ML write ceiling with its window, including the writes uploads add; sender occupancy bounded under 35 s; one file in memory per send, capped at 25 MiB. | none |
| XIII. Diagnosable Errors | Error-level entries carry `channel_uuid`, `msg_id`, `msg_uuid`, `ml_resource`; no personal data. | Departure: no org or contact UUID. `courier.Channel` does not expose the org and `courier.Msg` exposes no contact UUID to handlers; `channel_uuid` locates the org and `msg_id` the contact (same justification as spec 012). |
| XIV. Tests Exercise Flows | `RunChannelSendTestCases` for the send flow (provider requests and resulting status), plus direct `SendMsg` tests for sequences and zero-call refusals; success, provider 4xx/5xx, timeout and refusal paths covered. | none |
| XV. Explicit Over Clever | Named constants for the agent table, `preSaleMaxAnswerLength`, `sendRateLimitRetries`, `sendRateLimitBaseDelay`, `maxOutboundAttachments`, `maxOutboundAttachmentBytes`, `attachmentTransferTimeout`, the attachment type allow-list and extensions, the upload filename pattern, outcomes, reasons, 403 markers, conversation-type pattern, paths and query values. Comments only for ML quirks (agent as recipient, 429 not processed, answer has no ID, `question_id` external ID ban, orphan uploads expire in 48 hours). | `sendRateLimitBaseDelay` and `maxOutboundAttachmentBytes` are named package variables instead of constants so tests can lower them, following the existing `maxPendingItems` precedent. |
| XVI. Contained Changes | Code changes confined to `handlers/mercadolivre/`; `doc.md` and `WENI-CHANGELOG.md` updated; the `api.go` generalization keeps `fetch` and the inbound behaviour unchanged. | none |
| XVII. Code Clarity and Language | Code, identifiers, comments, `doc.md` and this spec in English. | none |
| XVIII. Proportional Design | One file for the send, one for outbound media, one generalized call in `api.go`, existing checks reused (`checkToken`, `oauthStatusReason`, `parseQuestion`, regexes); no new `Backend` method, flag or abstraction. | none |
| XIX. Verification Integrity | Only the ML API is stubbed; `SendMsg`, classification and merge run for real; the stub fails on read-marking GETs; no gate silenced. | none |
| XX. Explicit, Scoped Authorization | The sender path re-verifies channel state (`oauth_status`, switch, token) on every send and checks seller ownership (pack GET scoped to the seller's token and address; question `seller_id` check) before any write to ML. | none |
| XXI. Backward-Compatible Data Evolution | No schema change; `metadata.ml.send` is additive JSON the previous version ignores; deploy order independent of Mailroom. | none |

## Implementation Decisions

- **429 retried inside `SendMsg`** (source recommendation): 2 extra attempts, base 1 s, exponential with jitter, within the 35 s sender context. Exhausted → `E`, and Mailroom reschedules (5 and 10 minutes, `F` on the third error).
- **5xx or timeout on the POST → `E`, accepting a possible post-sale duplicate** (source recommendation): the message may have been created, and ML accepts no idempotency key.
- **Pre-sale `ANSWERED` with the same text → `W` `sent` `already_answered`** (Clarifications, 2026-12-10): the retry of an ambiguous `POST /answers` reports the answer the buyer actually received instead of a false block. Texts are compared after `strings.TrimSpace` so whitespace ML may strip does not cause a false block; a merchant answer with an identical text is also reported as sent, which is what the buyer sees.
- **Blocked conversation checked on the GET before the POST** (source recommendation): saves the write quota and is the only source of the substatus.
- **No external ID for pre-sale**: the `POST /answers` response is the question (whose `id` is the `question_id`) and the answer has no own ID; the `question_id` is banned as external ID (spec 012). ML sends no delivery receipts for answers, so nothing needs to look the reply up by external ID.
- **Unknown post-sale 4xx → `text_rejected`**: ML does not document the body of the rejected-sequence 403, so after the known blocked markers every other 400/403/404/422 of the POST is a definitive rejection; the same rule the source sets for pre-sale. The status code and the channel log body tell an access error from a text error.
- **OAuth inactive and switch off → outcome `blocked`**: the channel cannot send, independent of the text; the reason (`oauth_status_<value>`, `post_sale_disabled`, `pre_sale_disabled`) tells it from a blocked conversation.
- **`seller_mismatch`, GET 404 and other GET 4xx → outcome `missing_context`**: the copied context does not point at a resource this seller can answer.
- **Unparseable 2xx GET body → `E`**: unlike the inbound worker (which drops), a reply is worth the two Mailroom retries before it fails.
- **`conversation_status` null → active, default route**; any status other than `active` → `blocked`.
- **`seller_max_message_length` absent → no local length check**: falling back to the documented 350 could reject texts a larger site limit accepts; ML's 400 classifies the excess as `text_too_long`.
- **Length counted in runes** (`utf8.RuneCountInString`), matching ML's "characters".
- **Text sent verbatim**: no trimming, CRLF normalization or truncation; empty text without attachments → `F` `text_rejected` `empty_text` with no call.
- **Post-sale attachments are all or nothing** (Clarifications, 2026-12-10): every attachment is validated locally before any call and transferred after every other check; the first one ML cannot take fails the message as `attachment_rejected` with `attachment_index`, and no message POST is made.
- **Type allow-list from the attachment's declared type** (`image/jpeg`, `image/jpg`, `image/png`, `image/gif`, `image/heif`, `image/heic`, `application/pdf`, mapped to `jpg`, `jpg`, `png`, `gif`, `heif`, `heic`, `pdf`): ML's documented formats. ML still checks the content; a mismatch comes back as a 400 on the upload (`attachment_rejected`).
- **Uploads redone on every attempt**: no upload ID survives an `E`; a repeated upload is a harmless orphan.
- **422 attachment key invalid → `E`**: the keys were just created, so a fresh attempt with new uploads is the only recovery.
- **Download without the ML token, capped and buffered once; upload streamed**: the file is read once into memory (at most 25 MiB) and each upload attempt streams a new multipart body from it through `io.MultiReader`, with an exact `Content-Length` (ML does not document chunked uploads).
- **Upload filename**: the URL's base name when it is safe and carries an extension of the declared type, so the buyer sees the agent's file name (for example an invoice PDF); otherwise `attachment-{index}.{ext}`.
- **Empty text with attachments sent as `"text":""`**: ML does not document whether text is required; a 400 is classified as `text_rejected`, and the pilot confirms the behaviour (Rollout).
- **Pre-sale attachments and quick replies are not sent**: `POST /answers` takes only text. A pre-sale reply with text and attachments sends the text with `reason: attachments_not_sent` (outcome unchanged); an attachment-only pre-sale reply is `empty_text`. Quick replies have no ML equivalent in either kind and are dropped.
- **Agent table as named constants per site** (`MLB 3037675074`, `MLC 3020819166`, `MLA 3037674934`, `MLM 3037204279`, `MCO 3037204123`, `MLU 3037204685`); the agent is the recipient for every site, as the documentation's examples do for MLM resale and the default route.
- **The 429 retry also covers the GETs and the uploads**: GETs are idempotent and share the 500 rpm read limit with the inbound worker; a 429 on an upload means ML did not take the file.
- **`SendMsg` always returns `(status, nil)`**, so the classified status is never replaced by the sender's generic `E`.
- **Metadata merge preserves every other key** and replaces only `ml.send`; metadata that is not a JSON object is left untouched rather than overwritten.
