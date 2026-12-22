# Contract: Courier WWC human support

Binding source: architecture `arch-v1` (product spec pin `5dbf6b3`), AD-001, AD-003, AD-004, AD-005 and AD-006.

Courier does not decide when human support starts, ends, or is read. It translates the queue into `POST /send` and stores the shopper id.

## Actions

`human_support_event` and `message_status` are actions, like `typing_indicator`. Courier does not write them in `msgs_msg` and does not write a send status. Other channel handlers ignore them.

```json
{
  "type": "human_support_event",
  "to": "<urn path>",
  "from": "system",
  "channel_uuid": "<uuid>",
  "human_support_event": {
    "event_id": "6f1d2c3b-4a59-5e6f-8a7b-9c0d1e2f3a4b",
    "event": "started",
    "occurred_at": "2026-11-03T17:34:05.120Z"
  }
}
```

`event` is `started` or `ended`. `occurred_at` is RFC3339. `Idempotency-Key` is the `event_id`.

```json
{
  "type": "message_status",
  "to": "<urn path>",
  "from": "system",
  "channel_uuid": "<uuid>",
  "message_status": { "ids": ["msg_1"], "status": "read" }
}
```

`ids` has 1 to 200 unique values matching `^[A-Za-z0-9_-]{1,64}$`. `status` is `delivered` or `read`. There is no read without ids.

A bad action body is not posted. HTTP 500, 429, 502, 503 and 504 are retried up to 3 times inside the send. There is no bearer token.

## Messages and typing

A Live Desk reply carries `author` inside `message`:

```json
{ "type": "human_agent", "id": "ha_5f0c3a9e1b7d4c2a8e6f0b1d3c5a7e9f", "name": "Julia" }
```

`name` is optional, at most 80 characters, and only exists together with `id`. `{ "type": "human_agent" }` is a Live Desk system message. An invalid author is left out and the message is still sent. The name is redacted in the channel log.

`typing_indicator` with that author becomes `typing_start` with `from: human_agent` and the same `author`. Without a human-agent author it stays the AI typing indicator. `typing_stop` is not sent.

## Shopper id

`POST /c/wwc/{uuid}/receive` may include `message.id`. A value matching `^[A-Za-z0-9_-]{1,64}$` is stored as `msgs_msg.external_id`. Any other value is ignored and the message is still accepted.
