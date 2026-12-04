# Data Model: Mercado Livre Inbound Messages

**Feature**: [spec.md](./spec.md) | **Plan**: [plan.md](./plan.md)

No Postgres schema change. This file describes the in-memory and Redis structures the handler owns, the fields it reads from ML, and what it writes to the message. Wire formats are in [contracts/](./contracts/).

## Notification (webhook body, untrusted)

| Field | Type | Rule | Used for |
|-------|------|------|----------|
| `resource` | string | required. For `messages`: `^[A-Za-z0-9_-]{1,64}$`. For `questions`: `^/questions/([0-9]{1,20})$` | message ID or question ID |
| `user_id` | JSON number or string | required, digits only, 1 to 20 characters, kept as a decimal string | channel address (seller) |
| `topic` | string | required. In scope: `messages`, `questions` | routing |
| `attempts` | integer | required, ≥ 1 | logged only |
| `application_id` | JSON number or string | must equal `COURIER_MERCADOLIVRE_APP_ID`, compared as decimal strings (`json.Number`) | authenticity |
| `actions` | array of strings | for `messages`, must contain `created` | filter |
| `id`, `sent`, `received` | any | not read: `id` changes on every redelivery | nothing |

Whole body ≤ `maxNotificationBodyBytes` (16 KiB). It is validated once in `GetChannel` and again in the worker (Principle XX).

## Queue item

```text
ml:inbound:items[item_id] = {
  "v": 1,
  "id": "<uuid v4>",
  "body": "<raw notification JSON>",
  "received_on": "<RFC 3339, webhook clock>",
  "attempts": <int, incremented at claim>,
  "lease": "<uuid v4 | empty when not claimed>"
}
ml:inbound:pending: ZSET member item_id, score = due time in ms
```

**States and transitions** (each transition is one Lua script; `now_ms` and the lease come from the caller, see research R6):

```mermaid
stateDiagram-v2
    [*] --> Pending: enqueue (refused when ZCARD ≥ maxPendingItems)
    Pending --> Leased: claim (score ≤ now) / attempts+1, new lease, score = now + itemLeaseDuration
    Leased --> [*]: complete (lease matches) / ZREM + HDEL
    Leased --> Pending: reschedule (lease matches) / score = now + backoff, lease cleared
    Leased --> Dead: dead-letter (lease matches, attempts ≥ maxItemAttempts)
    Leased --> Leased: lease expired, claimed again / attempts+1, new lease
    Pending --> Dead: claim finds attempts > maxItemAttempts
    Dead --> [*]: LTRIM past deadLetterMaxLength
```

- A worker whose lease no longer matches gets `lease_lost` from complete, reschedule or dead-letter, and the script changes nothing. The worker logs a warning and moves on.
- An unknown `v` at claim time: the script re-scores the item to `now + itemLeaseDuration` without touching it, and the worker logs at error level. Mixed versions during a deploy therefore never drop an item.

## Dead-letter entry

```text
ml:inbound:dead (LIST, newest first, capped at deadLetterMaxLength = 10000)
  = envelope + { "last_reason": "<reason>", "dead_on": "<RFC 3339>" }
```

`doc.md` describes the re-drive: copy an entry back with a new `id`, `attempts = 0`, an empty `lease`, and `ZADD` at now.

## Reservation

```text
ml:{channel_uuid}:m:{message_id}    (post-sale)
ml:{channel_uuid}:q:{question_id}   (pre-sale)
```

```mermaid
stateDiagram-v2
    [*] --> Reserved: reserve / SET NX PX reservationLeaseDuration, value r:{item_id}:{lease}
    Reserved --> Done: confirm (value matches) / SET done PX reservationDoneTTL
    Reserved --> [*]: release (value matches) / DEL
    Reserved --> [*]: TTL expires (holder crashed)
    Done --> [*]: TTL expires (72 h)
```

Results of a reserve attempt:

| Result | Meaning | Worker outcome |
|--------|---------|----------------|
| `ok` | key created by this item | continue |
| `ok` (same `item_id`, older lease) | this item held the key under a lease that expired (crash). `itemProcessingTimeout` (90 s) < `itemLeaseDuration` (120 s), so the old run has already stopped; the value is overwritten with the new lease | continue |
| `done` | already written | discard `duplicate` |
| `busy` | another item holds the key | retry after `reservationBusyRetryDelay` |

## Worker outcome

`write`, `discard(reason)`, `retry(reason[, delay])`, `drop(reason)`, plus `dead_letter` when a retry runs out of attempts.

| Outcome | Queue action | Reservation action | Log level |
|---------|--------------|--------------------|-----------|
| write | complete | confirm | info (`msg received`) |
| discard | complete | release, if held | info |
| drop | complete | release, if held | error |
| retry | reschedule | release, if held | warning |
| dead_letter | dead-letter | release, if held | error |

The reasons are a closed set of named constants in `worker.go`. The spec's Flow and Failure Handling sections list them. `ml_inbound_outcomes_total{outcome}` uses the outcome as its label; reasons stay in the logs, so label cardinality stays bounded.

## ML resources read (fields actually used)

| Resource | Fields read | Notes |
|----------|-------------|-------|
| Message, current shape | `id`, `from.user_id`, `status`, `text`, `message_date.received`, `message_moderation.status`, `message_attachments[].filename`, `message_attachments[].potential_security_threat`, `message_resources[]` (`name`, `id`), `site_id` | research R2 and R3 |
| Message, legacy shape | `message_id`, `from.user_id`, `status`, `text.plain`, `date_received`, `moderation.status`, `attachments[]` (same entry fields), `resource`, `resource_id`, `site_id` | research R2 |
| Pack | `orders[].id` | |
| Order | `buyer.id`, `buyer.nickname`, `seller.id`, `context.site`; status 206 and `X-Content-Missing` | research R5 |
| Question | `id`, `seller_id`, `status`, `text`, `item_id`, `from.id`, `buyer_id`, `hold`, `suspected_spam`, `date_created` | `from.phone`, `from.email`, `first_name`, `last_name` never read |
| User | `nickname` | best effort |

IDs are decoded with `json.Number` and turned into decimal strings, so 64-bit IDs keep their precision.

## Message written

| Field | Post-sale | Pre-sale |
|-------|-----------|----------|
| URN | `mercadolivre:{order.buyer.id}` | `mercadolivre:{from.id or buyer_id}` |
| Text | message text, trimmed (may be empty when an attachment remains) | question text |
| External ID | ML message ID (`resource`) | `question_id` |
| Received on | `message_date.received` / `date_received`, else now | `date_created`, else now |
| Contact name / URN display | `buyer.nickname` | `/users` nickname when known |
| Attachments | `{apiBaseURL}/messages/attachments/{filename}?tag=post_sale&site_id={site}`, replaced by `mime:storage-url` inside `WriteMsg` | none |
| Metadata | `{"ml": {...}}`, see [contracts/metadata-ml.schema.json](./contracts/metadata-ml.schema.json) | same schema |

## Configuration

| Source | Key | Type | Owner |
|--------|-----|------|-------|
| env | `COURIER_MERCADOLIVRE_APP_ID` (`Config.MercadolivreAppID`) | string, no default | Courier deploy |
| channel config | `access_token` | string | Flows 025 / RP-04 |
| channel config | `expires_at` | RFC 3339 string | Flows 025 / RP-04 |
| channel config | `oauth_status` | `active` \| `needs_reconnect` \| other | Flows 025 / RP-04 |
| channel config | `post_sale_enabled`, `pre_sale_enabled` | bool, default false | Flows 025 / RP-05 |
