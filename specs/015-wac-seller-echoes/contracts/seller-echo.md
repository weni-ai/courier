# Contract: WAC seller echo

Courier's public surfaces for this feature. Mailroom is the consumer of the task and of `msgs_msg.metadata`. The webhook HTTP status stays the existing `WriteError` mapping (400) on failure and 200 on success or an ignored item.

## Webhook

`POST /c/wac/receive`. Channel type `WAC` only. Signature and channel lookup are unchanged.

| `changes[].field` | Result |
|-------------------|--------|
| `smb_message_echoes` | Each persisted item in `value.message_echoes` becomes one outgoing row and one `seller_msg_event`. The change does not fall through to `value.messages`. |
| `history` | HTTP 200, info `ignoring history webhook`. `value.messages` and `value.message_echoes` on that change are not written. |
| `smb_app_state_sync` | HTTP 200, info `ignoring smb_app_state_sync webhook`. No write. |

`WCD` and every other channel type do not take these branches.

Persisted `message_echoes[].type`: `text`, `image`, `audio`, `video`, `document`, `sticker`.

Ignored types, HTTP 200, no row, no task, no claim: `reaction` (`ignoring reaction seller echo`), `edit` (`ignoring edit seller echo`), `revoke` (`ignoring revoke seller echo`), and any other type (`ignoring unknown seller echo type`). A persisted echo's info is `seller echo recorded`. A duplicate id's info is `ignoring duplicate seller echo`. Info strings do not include the message text or the phone.

The first error in one `message_echoes` array fails the webhook. Echoes already committed in that array stay claimed. Later echoes in that array are not processed.

Shopper URN: `to` (phone, omitted when absent), then `to_user_id` (BSUID). `from` is not the shopper.

A missing echo id, a timestamp that does not parse, a missing shopper identifier, an invalid URN, a `resolveMediaURL` error, or a `WriteSellerEcho` error: HTTP 400, no committed row for that item. If a claim was taken, it is deleted.

A second delivery of the same echo id on the same channel, while `wac:seller:echo:seen:<channel UUID>:<echo id>` exists: HTTP 200, no second row, no second task.

The response body for a handled echo is the existing `"Events Handled"` envelope with info strings. The written message is not a `Msg` event in that envelope.

## msgs_msg row

Written only by `WriteSellerEcho`. No new column.

| Field | Value |
|-------|--------|
| `direction` | `O` |
| `status` | `S` |
| `sent_on` | Echo timestamp |
| `external_id` | Echo id |
| `text` | Body or caption; empty string when there is none |
| `attachments` | S3 URLs from the existing downloader; absent for text |
| `metadata` | `{"origin":"whatsapp_business_app"}` |

The row is not pushed onto the Redis send queue `msgs`.

`metadata.origin` is the marker Mailroom and the context builder use to tell this row from an AI-agent message and a Live Desk message. It is not a display name.

## seller_msg_event

Pushed by `queueMailroomTask` onto `c:<org_id>:<contact_id>`, with a `handle_contact_event` score on `handler:<org_id>`. `msg_event` is not pushed for this row.

Outer object (`mrTask`):

```json
{
  "type": "seller_msg_event",
  "org_id": 1,
  "task": {},
  "queued_on": "2026-12-14T17:00:00.123456789Z"
}
```

`task`:

| Field | JSON type | Source |
|-------|-----------|--------|
| `org_id` | number | channel org |
| `channel_id` | number | channel id |
| `contact_id` | number | contact for the shopper URN |
| `urn` | string | `whatsapp:<phone or BSUID>` (`URN.String()`) |
| `urn_id` | number | contact URN id |
| `msg_id` | number | `msgs_msg.id` |
| `msg_uuid` | string | message UUID |
| `msg_external_id` | string | echo id |
| `text` | string | body or caption |
| `attachments` | array of strings, or null | stored attachment values |
| `metadata` | object | `{"origin":"whatsapp_business_app"}` |
| `new_contact` | bool | true when this call created the contact |
| `occurred_on` | string, RFC3339 | echo timestamp, same instant as `sent_on` |

Times follow `encoding/json`'s `time.Time` encoding, which is the format the existing `msg_event` test asserts (`RFC3339Nano`).

## Versioning

| Surface | Impact | Compatible |
|---------|--------|------------|
| `POST /c/wac/receive` | minor, behavior of three fields on `WAC` | yes for the HTTP status. `history` stops creating incoming rows. |
| `seller_msg_event` | minor, new type | no, until Mailroom handles the type. Deploy Mailroom first. `msg_event` is unchanged. |
| `msgs_msg.metadata.origin` | minor, new key on these rows | yes. Unknown keys stay ignorable. |
| `COURIER_*` | none | yes |

## Redis claim (internal)

Not consumed by Mailroom. `wac:seller:echo:seen:<channel UUID>:<echo id>` = `1`, TTL 24 hours. Deleted when the row and the task do not both commit.
