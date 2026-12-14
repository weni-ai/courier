# Data Model: Persist WAC Seller Echoes

No new table and no new column. `backends/rapidpro/schema.sql` is not edited. The shapes below are the rows and keys this feature writes. Field rules are in [spec.md](./spec.md) and [contracts/seller-echo.md](./contracts/seller-echo.md).

## msgs_msg (existing table)

One row per persisted echo (`text`, `image`, `audio`, `video`, `document`, `sticker`). Ignored types write nothing.

| Column | Value |
|--------|--------|
| `direction` | `O` |
| `status` | `S` |
| `visibility` | `V` |
| `text` | `text.body`, or the media `caption`. Empty string for a sticker or a caption-less media item. Not NULL (`text` is `NOT NULL`). |
| `attachments` | `varchar(255)[]` of `mime:s3url` values after `downloadMediaToS3`. Empty for text. The 255-character element limit is the existing column. |
| `external_id` | Echo `id` |
| `sent_on` | Echo timestamp (unix seconds, UTC). Nullable in the schema; this path always sets it. |
| `metadata` | `{"origin":"whatsapp_business_app"}` |
| `org_id`, `channel_id` | The resolved WAC channel |
| `contact_id`, `contact_urn_id` | Shopper contact for the primary URN |
| `created_on`, `modified_on`, `queued_on`, `next_attempt` | `newMsg` wall clock. `queued_on` does not mean the row is on the `msgs` send queue. |
| `high_priority` | false |
| `msg_count` | 1 |

There is no author column. The origin key is not a display name.

**State**: the row is inserted at `S`. This path does not move it to `Q`, `P`, or any later status. Nothing in this feature updates the row when a later echo has type `edit` or `revoke`.

**Identity**: dedup is not a unique index on `(channel_id, external_id)`. It is the Redis claim below. Two channels may store the same echo id.

## Contact (existing)

`contactForURN` with an empty name. For `WAC`, `DescribeURN` returns an empty map, so no Graph profile lookup and no name is written. `IsNew_` on that call becomes `new_contact` on the task. The contact transaction commits before the message transaction, which is the existing `writeMsgToDB` order. A rolled-back message can leave the contact in place.

URN rules, applied by `resolveWhatsAppContactURNs`:

- `to` and `to_user_id` both set: message URN is the phone; BSUID is secondary; the phone is attached to an existing BSUID-only contact.
- Only one of them set: that value is the message URN.
- `from` on the echo is not a contact URN.

`replaceWhatsAppBSUIDOnContact` runs after a successful write when a secondary URN exists. Its error is ignored by the existing helper and does not fail the webhook.

## Redis claim (new key, existing server)

| | |
|--|--|
| Key | `wac:seller:echo:seen:<channel UUID>:<echo id>` |
| Value | `1` |
| TTL | 24 hours |
| Created | `SET NX EX` after the echo is a persisted type with a valid id, a parsed timestamp, a resolved URN, and a resolved media URL when the type has media |
| Deleted | `WriteSellerEcho` returns an error |
| Kept | row and `seller_msg_event` both committed |

Not a cache of the row. No other writer updates it. A second delivery while the key exists does not insert and does not push a task.

## Redis queues (existing)

| Key | This feature |
|-----|----------------|
| `c:<org id>:<contact id>` | One `RPUSH` of the `seller_msg_event` task per committed echo. List order is the contact's existing Mailroom order. |
| `handler:<org id>` | One `ZADD` of `handle_contact_event` for that contact, from `queueMailroomTask`. |
| `handler:active` | `ZINCRBY` from `queueMailroomTask`. |
| `msgs` (send queue) | Not written. |

`msg_event` is not pushed for these rows.

## seller_msg_event task

Outer object is the existing `mrTask`: `type` = `seller_msg_event`, `org_id`, `task`, `queued_on`. The `task` object is specified in [contracts/seller-echo.md](./contracts/seller-echo.md). `occurred_on` is the echo timestamp. `metadata` is the same JSON stored on the row.

## What is not stored

- `field=history` and `field=smb_app_state_sync`: no row, no task, no claim.
- Reaction, edit, revoke, and any type outside the six persisted types: no row, no task, no claim.
- `wac:thread_owner:*` and `wa_conversation_handover`: not written by this path.
- Contact last seen: not updated.
