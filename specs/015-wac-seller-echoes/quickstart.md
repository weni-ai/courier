# Quickstart: Persist WAC Seller Echoes

Validation guide for the implementation. Expected rows, task fields, and HTTP outcomes are in [contracts/seller-echo.md](./contracts/seller-echo.md). Stored shapes are in [data-model.md](./data-model.md). This file does not contain the test bodies.

## Prerequisites

- Go 1.24, from `go.mod`.
- Redis on `localhost:6379` (or `REDIS_HOST`), database 0. Handler tests call `FLUSHDB` through `NewMockBackend`.
- Postgres for `TestMsgSuite`, the same `COURIER_DB` the rapidpro suite already uses. CI provides it (`.github/workflows/ci.yml`).

Do not point tests at Meta or at production Redis.

## Handler flows

From the repository root:

```bash
go test -count=1 ./handlers/facebookapp/ -run 'TestReceiveWACSellerEcho'
```

`TestReceiveWACSellerEcho` posts to `/c/wac/receive` with `addValidSignatureWAC`. It must show:

- A text echo with `to` and `to_user_id` records one seller echo, phone URN, secondary BSUID, metadata origin, status `S`, `sent_on` equal to the echo timestamp, external id equal to the echo id, and one `seller_msg_event` body. `LenQueuedMsgs()` is 0.
- An image echo, with `graphURL` pointed at `httptest`, passes the Graph URL into `WriteSellerEcho` and uses the caption as text. Audio, video, and document do the same with their captions. A sticker records an empty text and the Graph URL.
- Reaction, edit, revoke, and an unknown type return 200 with `ignoring reaction seller echo`, `ignoring edit seller echo`, `ignoring revoke seller echo`, or `ignoring unknown seller echo type`, and record nothing. Edit and revoke leave a previously stored echo's text unchanged. A persisted echo's response contains `seller echo recorded`.
- A change whose first echo is valid and whose second echo has a bad timestamp returns 400. The first seen key remains. The second echo has no row and no seen key.
- A BSUID-only echo (`to` omitted) uses the BSUID as the message URN.
- An echo for a shopper with no contact sets `new_contact` and an empty contact name.
- Phone plus BSUID, when the contact exists only for the BSUID, attaches the phone and uses the phone as the message URN.
- `field=history` carrying `messages` and `message_echoes` returns 200, writes neither a shopper message nor a seller echo.
- `field=smb_app_state_sync` returns 200 and writes nothing.
- The same echo id twice on one channel records one echo. The seen key exists and its TTL is in `(0, 86400]`.
- The same echo id on a second WAC channel records a second echo.
- `WCD` `POST /c/wcd/<uuid>/receive` with `smb_message_echoes` records no seller echo. `WCD` with `history` that contains `messages` still calls `WriteMsg`.
- A missing signature on `smb_message_echoes` returns 400 and leaves no seen key.
- Missing `to` and `to_user_id`, and a bad timestamp, return 400 and leave no seen key.
- Mock insert failure and mock task-push failure return 400, record no seller echo, and leave the seen key absent.
- `resolveMediaURL` failure returns 400 and leaves the seen key absent.
- The channel log request contains `[standby body omitted]` and does not contain the echo text or the shopper phone.

Regression, same package, no new fixtures:

```bash
go test -count=1 ./handlers/facebookapp/ -run 'TestReceiveWAC|TestReceiveMessage'
```

`helloWAC.json` still calls `WriteMsg`. `unsupportedMessageWAC.json` (`type=unsupported`) still returns 200 and does not write that message. Existing BSUID receive cases stay green after the helper extraction.

## Persistence

```bash
go test -count=1 ./backends/rapidpro/ -run 'TestMsgSuite/TestWriteSellerEcho'
```

Against the suite database and Redis, one call must:

- Insert direction `O`, status `S`, `sent_on` set, metadata `{"origin":"whatsapp_business_app"}`.
- `LPOP` a task whose `type` is `seller_msg_event` and whose `task` fields match [contracts/seller-echo.md](./contracts/seller-echo.md).
- Leave no `msg_event` on that contact list.
- Leave the `msgs` send queue unchanged.

A second call whose attachment URL is a closed `httptest` server returns an error and inserts no row.

## Not this repository

Inherited SC-003 (the connection finishes in under 5 minutes) is the Integrations funnel. No command here proves it. Mailroom's handling of `seller_msg_event` is not proven by these tests. Courier must not be released until that handler is in production ([plan.md](./plan.md) Rollout).
