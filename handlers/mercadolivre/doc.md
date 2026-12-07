# Mercado Livre Channel (`ML`)

## Overview

The `ML` handler receives Mercado Livre buyer messages and writes them as inbound messages:

- **post-sale**: messages a buyer sends in an order's conversation (topic `messages`), with their attachments;
- **pre-sale**: questions a buyer asks on a listing (topic `questions`), while they are `UNANSWERED`.

Mercado Livre notifications carry no content, only what to fetch. The webhook validates and queues each notification in Redis and answers at once; workers then resolve the channel, read the content from the ML API with the seller's token and write the message. The contact URN is `mercadolivre:{buyer_id}`, with the buyer's nickname as display and contact name, for both topics.

Sending is not supported: `SendMsg` marks every outgoing message as failed with a channel log.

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
| `access_token` | Bearer token for every ML read and attachment download |
| `expires_at` | RFC 3339. A token expiring within 2 minutes is not used: the item is retried until Flows refreshes it. Courier never refreshes tokens |
| `oauth_status` | Anything other than `active` discards the notification |
| `post_sale_enabled` | Boolean switch for the `messages` topic |
| `pre_sale_enabled` | Boolean switch for the `questions` topic |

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

## Channel logs

Every ML read gets a channel log (`Fetch ML Resource`, or `Fetch ML Resource Error` on failure) with the `Authorization` header replaced by `[REDACTED]`. A written message also gets a `Message Received` log holding the stored notification. Attachment downloads happen inside `WriteMsg`, as for every channel, and have no log of their own.

## Known limitation

Attachments are stored through the shared `downloadMediaToS3` path, which does not check the HTTP status of the download. A non-2xx answer from the ML attachments endpoint (for example a token revoked between the token check and the download) would be stored as the file. Every channel has the same behaviour, and the token check right before the reads makes it unlikely.
