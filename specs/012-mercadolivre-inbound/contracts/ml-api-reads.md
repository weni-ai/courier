# Contract: Mercado Livre API calls made by Courier

**Direction**: Courier → `apiBaseURL` (`https://api.mercadolibre.com`, a package variable so tests can point it at an `httptest` server).
**Auth**: `Authorization: Bearer <channel access_token>` on every call, plus the Courier `User-Agent`. Every call is a GET, so retries are idempotent.
**Timeouts**: `mlRequestTimeout = 10 s` per call, inside `itemProcessingTimeout = 90 s`. The shared client from `utils/http.go` is used.

## Calls

| # | Call | Fixed query | When |
|---|------|-------------|------|
| 1 | `GET /messages/{message_id}` | `tag=post_sale&mark_as_read=false` | every post-sale item that passes the channel, switch, reservation and token checks |
| 2 | `GET /packs/{pack_id}` | none | post-sale, only when the message did not give the order list |
| 3 | `GET /orders/{order_id}` | none | post-sale, first order of the pack |
| 4 | `GET /messages/attachments/{filename}` | `tag=post_sale&site_id={site}` | made by `downloadMediaToS3` inside `WriteMsg`, once per kept attachment, with the request from `BuildDownloadMediaRequest` |
| 5 | `GET /questions/{question_id}` | `api_version=4` | every pre-sale item that passes the checks |
| 6 | `GET /users/{buyer_id}` | none | pre-sale, best effort, for the nickname |

Path segments are inserted only after their checks: `message_id` `^[A-Za-z0-9_-]{1,64}$`; pack, order, question and user IDs `^[0-9]{1,20}$`; `filename` `^[A-Za-z0-9._-]{1,255}$`; `site` `^[A-Z]{3}$`. Query strings are built with `url.Values`.

## Status mapping (calls 1, 2, 3, 5)

| Answer | Outcome |
|--------|---------|
| 2xx | continue |
| 206 on call 3 with `buyer` or `seller` in `X-Content-Missing` | retry `order_partial` |
| 401, 429, 5xx, timeout, connection error | retry with backoff |
| 404 | discard `resource_not_found` |
| any other 4xx | drop `provider_rejected_<status>` (error log) |
| 2xx with a body that does not parse | drop `provider_invalid_body` (error log) |

- Call 6: every failure leaves the nickname null and does not change the outcome. It is never retried.
- Call 4: the backend owns it. A connection error or timeout fails `WriteMsg`, so the item is retried. A non-2xx answer is stored as the file, an inherited limitation recorded in the spec.

## Channel logs

Calls 1, 2, 3, 5 and 6 each write one channel log (`Fetch ML Resource`), built from a copy of the `RequestResponse` in which the `Authorization` header value is replaced by `[REDACTED]`. The response body is kept, as with other handlers. Call 4 is logged only through the write outcome (spec, Observability).

## Rate budget

ML allows 500 requests/min per application for these reads. Expected cost: post-sale 2 to 3 calls plus one per attachment; pre-sale 2. When ML answers 429, the item is retried with backoff; Courier does no client-side throttling (spec, Peak Load).
