# Contract: `POST /c/ml/receive`

**Consumer**: Mercado Livre notification service (one callback per DevCenter application, every seller).
**Version impact**: MINOR (new route). Only `POST` is registered; other verbs get the router's 405.

## Request

- Headers: none required. ML sends `Content-Type: application/json`, but the handler does not depend on it.
- Body: a JSON object of at most 16 KiB (`maxNotificationBodyBytes`). Field rules are in [data-model.md](../data-model.md#notification-webhook-body-untrusted).

Example, post-sale:

```json
{
  "_id": "f9f08571-1f65-4c46-9e0a-c0f43faac1ca",
  "resource": "0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b",
  "user_id": 123456789,
  "topic": "messages",
  "actions": ["created"],
  "application_id": 2069392825111111,
  "attempts": 1,
  "sent": "2026-12-04T13:44:33.006Z",
  "received": "2026-12-04T13:44:32.984Z"
}
```

Example, pre-sale:

```json
{
  "resource": "/questions/13000000000",
  "user_id": "123456789",
  "topic": "questions",
  "application_id": 2069392825111111,
  "attempts": 2,
  "sent": "2026-12-04T13:44:33.006Z",
  "received": "2026-12-04T13:44:32.984Z"
}
```

## Responses

Every body uses the Courier JSON envelope `{"message": "<label>", "data": [{"type": "info"|"error", ...}]}`.

| Order | Condition | Status | `message` | `data[0]` |
|-------|-----------|--------|-----------|-----------|
| 1 | Body over 16 KiB, not a JSON object, missing or wrongly typed `resource`/`user_id`/`topic`/`attempts`, `user_id` not 1 to 20 digits | 400 | `Error` | `error`: the validation message (field name only, never values) |
| 2 | `COURIER_MERCADOLIVRE_APP_ID` unset | 503 | `Error` | `error`: `service unavailable` |
| 3 | `application_id` missing or different | 200 | `Ignored` | `info`: `application mismatch` |
| 4 | `topic` not `messages` or `questions` | 200 | `Ignored` | `info`: `topic out of scope` |
| 5 | `messages` without `created` in `actions` | 200 | `Ignored` | `info`: `action not created` |
| 6 | `resource` does not match the topic format | 200 | `Ignored` | `info`: `invalid resource` |
| 7 | Queue at `maxPendingItems` | 503 | `Error` | `error`: `service unavailable` |
| 8 | Redis error or timeout (`enqueueRedisTimeout`) | 503 | `Error` | `error`: `service unavailable` |
| 9 | Enqueued | 200 | `Accepted` | `info`: `queued` |

- The 503 bodies are identical on purpose: the internal reason is logged (`app_id_unset`, `queue_full`, `enqueue_failed`), not returned (Principle X).
- No database query and no ML call happen during the request. The only I/O is one Redis script call (case 9, or the failed attempt in cases 7 and 8).
- The handler never returns an error to `channelHandleWrapper` and always writes its own response. `GetChannel` returns `(nil, nil)` once the body is valid (spec, Implementation Decisions).

## Authenticity and authorization

ML does not sign notifications. The route is guarded by the `application_id` match and denies every request when the app ID is unset. Everything written later is fetched from the ML API with the seller's own token and cross-checked against the channel address (spec, Security and Authorization).
