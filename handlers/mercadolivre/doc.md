# Mercado Livre Channel (`ML`)

## Overview

The `ML` handler receives Mercado Livre buyer messages and writes them as inbound messages:

- **post-sale**: messages a buyer sends in an order's conversation (topic `messages`), with their attachments;
- **pre-sale**: questions a buyer asks on a listing (topic `questions`), while they are `UNANSWERED`.

Mercado Livre notifications carry no content, only what to fetch. The webhook validates and queues each notification in Redis and answers at once; workers then resolve the channel, read the content from the ML API with the seller's token and write the message. The contact URN is `mercadolivre:{buyer_id}`, with the buyer's nickname as display and contact name, for both topics.

It also sends replies: a post-sale reply is published in the originating pack (with its attachments) and a pre-sale reply is published as the question's answer. See [Sending](#sending).

## Route and configuration

| Item | Value |
|------|-------|
| Route | `POST /c/ml/receive` (the callback URL of the ML application) |
| `COURIER_MERCADOLIVRE_APP_ID` | The ML application ID that notifications must carry. **Unset**: the route answers 503 and no worker starts, so environments without ML do not poll Redis |

The webhook answers:

| Answer | When |
|--------|------|
| 200 `Accepted` | queued |
| 200 `Ignored` | `application_id` differs from the configured one, topic other than `messages`/`questions`, a `messages` notification without the `created` action, or a resource that does not match its topic |
| 400 | invalid JSON, missing or malformed `resource`, `user_id`, `topic` or `attempts`, or a body over 16 KiB |
| 503 | app ID unset, queue full (`maxPendingItems = 100000`) or Redis unavailable; ML redelivers |

### Channel config keys

The keys belong to the Flows ML integration, which writes them. Courier only reads them.

| Key | Use |
|-----|-----|
| `access_token` | Bearer token for every ML read, attachment download, upload and send |
| `expires_at` | RFC 3339. A token expiring within 2 minutes is not used: the item is retried, or the send is `E`, until Flows refreshes it. Courier never refreshes tokens |
| `oauth_status` | Anything other than `active` discards the notification and fails the send |
| `post_sale_enabled` | Boolean switch for the `messages` topic and post-sale replies |
| `pre_sale_enabled` | Boolean switch for the `questions` topic and pre-sale replies |

The channel address is the seller's ML user ID, which notifications carry as `user_id`.

## Redis keys

| Key | Type | Value | Bound |
|-----|------|-------|-------|
| `ml:inbound:pending` | ZSET | member `item_id`, score = due time in ms since epoch | `maxPendingItems = 100000` |
| `ml:inbound:items` | HASH | `item_id` → envelope `{"v":1,"id","body","received_on","attempts","lease"}` | with `pending` |
| `ml:inbound:dead` | LIST | envelope plus `last_reason` and `dead_on`, newest first | `deadLetterMaxLength = 10000` |
| `ml:{channel_uuid}:m:{message_id}` | STRING | `r:{item_id}:{lease}` while processing, `done` once written | 3 minutes / 72 hours |
| `ml:{channel_uuid}:q:{question_id}` | STRING | same | same |

The queue keys have no TTL: they are a work queue, bounded by their caps. Every change goes through a Lua script, and items being processed carry a lease (120 s). An item whose worker crashed is claimed again when its lease expires.

### Inspecting the queue

```
# items waiting, leased ones included
ZCARD ml:inbound:pending

# the next items and their due times (ms since epoch)
ZRANGE ml:inbound:pending 0 9 WITHSCORES

# the envelope of one item
HGET ml:inbound:items <item_id>

# dead-letter size and the newest entries
LLEN ml:inbound:dead
LRANGE ml:inbound:dead 0 9
```

The `ml_inbound_pending` gauge samples `ZCARD ml:inbound:pending` every minute on each instance, and `ml_inbound_outcomes_total{outcome}` counts the outcomes below.

### Re-driving a dead-letter entry

An item lands in `ml:inbound:dead` after 12 failed attempts (about 2.2 hours of backoff). Once the cause is fixed (usually a token Flows could not refresh), copy the entry back as a new item:

1. take the entry from `LRANGE ml:inbound:dead 0 -1`;
2. remove `last_reason` and `dead_on`, set a new UUID as `id`, `attempts` to `0` and `lease` to `""`, and keep `v`, `body` and `received_on`;
3. `HSET ml:inbound:items <new id> '<envelope>'`;
4. `ZADD ml:inbound:pending <now in ms> <new id>`;
5. optionally `LREM ml:inbound:dead 1 '<original entry>'`.

A re-driven item is safe to process: the reservation and the external ID check keep a message from being written twice.

## Outcomes and reasons

Each item produces one log entry with `comp=mercadolivre`, `item_id`, `topic`, `ml_user_id` (seller), `ml_resource`, `attempts`, `outcome`, `reason`, `elapsed_ms` and, once known, `channel_uuid`. Buyer IDs, nicknames and message texts are never logged.

| Outcome | Queue | Level |
|---------|-------|-------|
| `written` | completed; reservation marked `done` | info (`msg received`) |
| `discarded` | completed; reservation released | info |
| `dropped` | completed; reservation released | error |
| `retry` | rescheduled with backoff (5 s doubling up to 30 min, with jitter); reservation released | warning (error for `config_invalid`) |
| `dead_letter` | moved to `ml:inbound:dead` | error |

| Reason | Outcome | Meaning |
|--------|---------|---------|
| `invalid_payload` | discarded | the stored notification no longer validates |
| `channel_not_found` | discarded | no active `ML` channel has the seller's ID as address |
| `channel_lookup_failed` | retry | database error while resolving the channel |
| `oauth_status_<value>`, `oauth_status_missing` | discarded | `oauth_status` is not `active` |
| `post_sale_disabled`, `pre_sale_disabled` | discarded | the topic's switch is off |
| `duplicate` | discarded | already written: the reservation is `done`, or the external ID already exists |
| `busy` | retry (15 s) | another item for the same resource is in flight |
| `reservation_failed` | retry | Redis error on the reservation |
| `token_expired` | retry | token expired or expiring within 2 minutes |
| `config_invalid` | retry | `access_token` empty or `expires_at` not RFC 3339 |
| `resource_not_found` | discarded | ML answered 404 |
| `provider_status_<code>`, `provider_unreachable` | retry | ML answered 401, 429 or 5xx, or did not answer in 10 s |
| `provider_rejected_<code>` | dropped | ML answered another 4xx |
| `provider_invalid_body` | dropped | ML answered 2xx with a body that does not parse |
| `seller_mismatch` | dropped | the order's or question's seller is not the channel's |
| `message_not_in_response` | discarded | the message answer does not contain the notified message |
| `seller_echo` | discarded | the message was sent by the seller |
| `moderation_rejected`, `moderation_pending` | discarded | ML moderation status |
| `status_<value>`, `status_missing` | discarded | message status other than `available` |
| `pack_not_resolved`, `pack_without_orders` | discarded | no pack or order to find the buyer |
| `order_partial` | retry | the order answered 206 without `buyer` or `seller` |
| `buyer_not_resolved` | discarded | no buyer ID in the order or question |
| `question_<status>`, `question_status_missing` | discarded | question status other than `UNANSWERED` (`question_answered` is the seller's own answer) |
| `question_hold`, `question_suspected_spam` | discarded | question held or flagged by ML |
| `empty_text` | discarded | no text and no attachment to keep |
| `lookup_failed` | retry | error on the external ID check |
| `write_failed` | retry | `WriteMsg` failed, including an attachment download that failed |
| `panic` | retry | the item's processing panicked |
| `attempts_exhausted` | dead_letter | the item was already out of attempts when claimed (repeated crashes) |

Other entries carry a `reason` without an outcome:

- `attachment_security_threat`, `attachment_invalid_id`, `attachment_site_unknown`: an attachment was skipped; the message is still written when text or another attachment remains;
- `confirm_failed` (warning): the message was written but the reservation could not be marked `done`; the external ID check covers a redelivery;
- `lease_lost` (warning): the item's lease expired before the worker finished it; another worker owns it;
- `unknown_version` (error): an envelope with another `v`, left untouched for the Courier version that wrote it;
- `item_missing`, `release_failed`, `finish_failed`: Redis inconsistencies or errors, logged for investigation.

Webhook logs use `app_id_unset`, `queue_full` and `enqueue_failed` (503), and `application_mismatch`, `topic_out_of_scope`, `action_not_created` and `invalid_resource` (ignored).

## Sending

`SendMsg` publishes a reply synchronously and never returns an error: every result is a classified status with `metadata.ml.send`.

### Context

The reply must carry the `metadata.ml` of the inbound message it answers (Mailroom copies it): `kind` (`post_sale` or `pre_sale`), `pack_id` for post-sale or `question_id` for pre-sale (1 to 20 digits, as a string or a number), and optionally `site_id` (three capital letters). Without it the send makes no ML call and is `F` / `missing_context`.

Before any call the send checks, in order: the context, `oauth_status`, the topic switch, the token, the text and, for post-sale, the attachments. Text is sent as written (never trimmed or truncated); quick replies are not sent.

### Post-sale

1. `GET /messages/packs/{pack_id}/sellers/{seller_id}?mark_as_read=false&tag=post_sale` reads `conversation_status`, `seller_max_message_length` and the site of the pack's messages. The send never marks the conversation as read.
2. A conversation whose status is not `active` is `F` / `blocked`; a text longer (in characters) than `seller_max_message_length` is `F` / `text_too_long` with `max_length`.
3. The recipient is the site's messaging agent (`MLB 3037675074`, `MLC 3020819166`, `MLA 3037674934`, `MLM 3037204279`, `MCO 3037204123`, `MLU 3037204685`); the site is `ml.site_id`, else the pack's.
4. When `conversation_status.path` ends in `/conversations/{type}`, the message goes to `/messages/packs/{pack_id}/sellers/{seller_id}/conversations/{type}?tag=post_sale`, else to `/messages/packs/{pack_id}/sellers/{seller_id}?tag=post_sale`.
5. Attachments, one at a time and in order: downloaded from Courier's storage (never with the ML token, at most 25 MiB, 25 s), then uploaded with `POST /messages/attachments?site_id={site}&tag=post_sale` (multipart part `file`). The returned IDs go in the message's `attachments`. Accepted types: `image/jpeg`, `image/jpg`, `image/png`, `image/gif`, `image/heif`, `image/heic`, `application/pdf`; at most 25 per message. The first attachment ML cannot take fails the whole message: nothing is posted, and uploads already made expire in ML after 48 hours.
6. The message POST body is `{"from":{"user_id":"<seller>"},"to":{"user_id":"<agent>"},"text":"...","attachments":[...]}`. A reply with attachments and no text is sent with `"text":""`.

The external ID is the ML message ID the POST returns.

### Pre-sale

1. `GET /questions/{question_id}?api_version=4`. A question of another seller is `F` / `missing_context`.
2. Only an `UNANSWERED` question is answered. An `ANSWERED` question whose answer has the reply's text (ignoring surrounding whitespace) is the reply published by an earlier attempt: `W` / `sent` / `already_answered`, with no POST. `UNDER_REVIEW` is `E`; any other status is `F` / `blocked`.
3. Answers longer than 2000 characters are `F` / `text_too_long`.
4. `POST /answers` with `{"question_id":<number>,"text":"..."}`. No external ID is set: the answer has no ID of its own, and the question ID must not be used (the inbound duplicate check would take the next question for our answer).

Attachments are not sent for pre-sale: a reply with text is answered with its text only and `reason: attachments_not_sent`; a reply without text is `F` / `empty_text`.

### Rate limits and retries

A 429 from any ML call of the send (GET, upload or POST) is retried in the send at most 2 times, waiting about 1 s and then 2 s (with jitter), and never past the sender's deadline; ML did not process a request it answered 429 to. Nothing else is retried inside the send. An `E` status is retried by Mailroom (after 5 and 10 minutes; the third error is final).

A 5xx or timeout on the post-sale message POST is `E` although ML may have published the message: ML takes no idempotency key, so the retry may publish the reply twice. Pre-sale cannot duplicate, thanks to the `already_answered` check.

### `metadata.ml.send`

Merged into the message's metadata (every other key is kept; a previous `send` is replaced). Every key is always written, `null` when not applicable:

| Field | Meaning |
|-------|---------|
| `outcome` | `sent`, `pending_moderation` (status `W`); `temporary` (`E`); `blocked`, `text_too_long`, `text_rejected`, `attachment_rejected`, `missing_context` (`F`) |
| `reason` | detail, below |
| `http_status` | status of the last call the send made |
| `conversation_status`, `conversation_substatus` | from the pack GET (post-sale) |
| `max_length` | limit exceeded, for `text_too_long` |
| `attachment_index` | 0-based position of the attachment that decided the outcome |

Metadata that is not a JSON object is left untouched; the outcome is then only in the logs.

| Outcome | Reasons |
|---------|---------|
| `sent` | null; `already_answered` (pre-sale answer already published); `attachments_not_sent` (pre-sale) |
| `pending_moderation` | `pending_review` (ML answered 202 and holds the message for moderation; Courier does not follow up) |
| `blocked` | `oauth_status_<value>`, `oauth_status_missing`, `post_sale_disabled`, `pre_sale_disabled`, `conversation_<status>`, `send_forbidden`, `mediation_in_process`, `fulfillment_not_delivered`, `question_<status>`, `question_status_missing` |
| `temporary` | `token_expired`, `config_invalid`, `rate_limited`, `provider_status_<code>` (401 or 5xx), `provider_unreachable`, `provider_invalid_body`, `conversation_id_invalid` (409), `attachment_key_invalid` (422 on a message with attachments), `attachment_download_failed`, `question_under_review` |
| `text_too_long` | `text_too_long` (local check), `provider_text_too_long` (ML's 400) |
| `text_rejected` | `empty_text` (empty or blank text without attachments), `unsupported_characters`, `provider_rejected_<code>` (any other 4xx of the POST, including ML's undocumented 403 for rejected sequences) |
| `attachment_rejected` | `attachment_type_unsupported`, `attachment_url_invalid`, `too_many_attachments`, `attachment_too_large`, `attachment_unavailable` (4xx from the storage), `attachment_empty`, `provider_rejected_<code>` (upload refused) |
| `missing_context` | `ml_metadata_missing`, `ml_kind_invalid`, `pack_id_invalid`, `question_id_invalid`, `resource_not_found` (404), `provider_rejected_<code>` (other 4xx of the read), `seller_mismatch`, `site_unknown`, `invalid_conversation_path` |

Each send logs one entry (`msg sent`) with `comp=mercadolivre`, `channel_uuid`, `msg_id`, `msg_uuid`, `ml_kind`, `ml_resource`, `outcome`, `reason`, `http_status`, `attempts`, `attachments`, `attachment_index` when set, and `elapsed_ms`; never the text, the URN or the token. `missing_context` and `config_invalid` log at error, other `temporary` outcomes at warning, the rest at info.

### Known limitation

ML does not document whether a post-sale message may have empty text. A reply with attachments only is sent with `"text":""`; if ML refuses it, it ends `F` / `text_rejected` / `provider_rejected_400`.

## Channel logs

Every ML read gets a channel log (`Fetch ML Resource`, or `Fetch ML Resource Error` on failure) with the `Authorization` header replaced by `[REDACTED]`. A written message also gets a `Message Received` log holding the stored notification. Attachment downloads happen inside `WriteMsg`, as for every channel, and have no log of their own.

Each send attaches its logs to the message, one per call (each 429 attempt included): `Fetch ML Resource` for the GETs, `Message Sent` / `Message Send Error` for the message POST and `POST /answers`, `Fetch Attachment` / `Fetch Attachment Error` for each storage download (URL without its query, so the storage signature is not kept, and response headers only) and `Upload ML Attachment` / `Upload ML Attachment Error` for each upload (the body is replaced by the part's filename, type and size). `Authorization` is always `[REDACTED]`.

## Known limitation

Attachments are stored through the shared `downloadMediaToS3` path, which does not check the HTTP status of the download. A non-2xx answer from the ML attachments endpoint (for example a token revoked between the token check and the download) would be stored as the file. Every channel has the same behaviour, and the token check right before the reads makes it unlikely.
