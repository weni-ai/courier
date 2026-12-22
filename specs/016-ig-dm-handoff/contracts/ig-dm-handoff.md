# Contract: Instagram DM handoff

Courier's public surfaces for Instagram DM routing flags. Mailroom is the consumer of the Redis task and of `msgs_msg.metadata`. Mailroom consumption is **not** implemented in this repository; Phase 2 is a Mailroom engineering spec that implements this contract only.

The webhook HTTP status stays the existing `WriteError` mapping (400) on authenticity or write failure, and 200 on success, suppression, and ignored items (echo, deleted, delivery not-found).

## Webhook

`POST /c/ig/receive`. Channel type `IG` only. `object` must be `instagram`. Signature (`X-Hub-Signature` SHA-1 with `FacebookApplicationSecret`) and channel lookup by `entry[0].id` are unchanged.

FBA (`POST /c/fba/receive`, `object` `page`) and Instagram comments (`entry.changes` with `field=comments`, empty `entry.messaging`) never evaluate these flags and never emit this task.

### Channel config (opt-in, JSON boolean only)

Keys live on `channels_channel.config`. Courier reads them with `BoolConfigForKey`. Only a JSON boolean `true` enables a flag. Absent, `false`, `"true"`, `1`, and `yes` do not enable.

| Key | Default | Effect |
|-----|---------|--------|
| `require_user_initiated_dm` | `false` (absent = false) | `false`: legacy. `true`: only a user-initiated DM uses `WriteMsg` / `WriteChannelEvent` (the AI/flows path). |
| `route_secondary_dm_to_human` | `false` (absent = false) | No effect unless `require_user_initiated_dm` is `true`. When both are `true`, each secondary trigger is persisted and queued as `ig_dm_handoff` instead of `msg_event` / `new_conversation` / `referral`. |

Combinations:

| `require_user_initiated_dm` | `route_secondary_dm_to_human` | User-initiated DM | Secondary trigger |
|-----------------------------|-------------------------------|-------------------|-------------------|
| false / absent | any | legacy `WriteMsg` / `WriteChannelEvent` | legacy (including `story_mention` ignored) |
| true | false / absent | `WriteMsg` / `WriteChannelEvent` | suppressed: HTTP 200, InfoData, no row, no task |
| true | true | `WriteMsg` / `WriteChannelEvent` | handoff: incoming `msgs_msg` + `ig_dm_handoff` |

### Classification (one `entry.messaging[0]` item)

Evaluated only for `IG` after the recipient-address check and URN build, in this order. First match wins. The order matches today's if/else in `processFacebookInstagramPayload` so delivery, echo, and deleted stay on their current branches.

| Kind | Detector | Path when flags on |
|------|----------|--------------------|
| optin | `optin` present | secondary `optin` |
| postback | `postback` present | secondary `postback` |
| referral | `referral` present | secondary `referral` |
| echo | `message.is_echo` | unchanged: InfoData `ignoring echo`, no write |
| deleted | `message.is_deleted` | unchanged: `DeleteMsgWithExternalID`, InfoData `msg deleted` |
| story_mention | any `message.attachments[].type == "story_mention"` | secondary `story_mention` |
| story_reply | `message.reply_to.story` present | secondary `story_reply` |
| like_heart | any `message.attachments[].type == "like_heart"` | secondary `like_heart` |
| message_reaction | any `message.attachments[].payload.sticker_id != 0` | secondary `message_reaction` |
| user-initiated DM | remaining `message` | AI/flows: existing `WriteMsg` |
| delivery | `delivery` present | unchanged: `WriteMsgStatus` delivered |
| messaging_feedback | `messaging_feedback` present | secondary `messaging_feedback` |
| unknown | none of the above | secondary `unknown` |

A payload that carries more than one secondary marker is classified by the first match. `story_mention` still wins over other attachments on the same message, as today.

### HTTP InfoData strings

HTTP 200. Strings contain no URN, no message text, no attachment URL.

**Suppressed** (`require_user_initiated_dm` true, `route_secondary_dm_to_human` false):

| Trigger | InfoData |
|---------|----------|
| `story_mention` | `ignoring story_mention` |
| `story_reply` | `ignoring story_reply` |
| `like_heart` | `ignoring like_heart` |
| `message_reaction` | `ignoring message_reaction` |
| `postback` | `ignoring postback` |
| `optin` | `ignoring optin` |
| `referral` | `ignoring referral` |
| `messaging_feedback` | `ignoring messaging_feedback` |
| `unknown` | `ignoring unknown entry type` |

**Handoff write succeeded** (both flags true):

`ig dm handoff recorded: <trigger>`

where `<trigger>` is one of `story_mention`, `story_reply`, `like_heart`, `message_reaction`, `postback`, `optin`, `referral`, `messaging_feedback`, `unknown`.

Unchanged strings: `ignoring echo`, `msg deleted`, `message not found, ignored`.

The handoff row is not a `Msg` event in the `"Events Handled"` envelope (no `LogMsgReceived`, no inbound billing publish).

A handoff write or task-push error: HTTP 400, no committed row, no task. Meta may redeliver.

## msgs_msg row

Written only by `WriteIGDMHandoff`. No new column. Incoming, not outgoing.

| Field | Value |
|-------|--------|
| `direction` | `I` |
| `status` | `P` |
| `external_id` | message `mid` when present; empty when the trigger has none (optin, referral, unknown, some postbacks) |
| `text` | same body the legacy `WriteMsg` path would have stored for that payload; postback title; optin/referral/unknown empty when there is no text |
| `attachments` | S3 URLs after the existing `writeMsg` download loop when the payload has `http` URLs; `geo:` URLs unchanged; absent when there are none. `story_mention` stores the mention URL that legacy currently drops |
| `metadata` | object below |

`metadata` (single source of truth, also copied onto the task):

```json
{
  "ig_dm_handoff": true,
  "ig_dm_trigger": "story_reply"
}
```

`ig_dm_trigger` is required. Additional keys from the payload that Mailroom may display, when present:

| Trigger | Extra keys on `metadata` |
|---------|--------------------------|
| `story_reply` | `reply_to.story.url`, `reply_to.story.id` (same shape as today's story-reply metadata, without `overwrite_message`) |
| `postback` | `title`, `payload`; referral fields when the postback carries them (`referrer_id`, `source`, `type`, `ad_id`) |
| `optin` | `referrer_id` from `optin.ref` |
| `referral` | `source`, `type`, `referrer_id`, `ad_id` when present |
| `message_reaction` | `sticker_id` (the numeric id) |
| others | none beyond the two required keys |

`ig_dm_handoff: true` is the marker Mailroom uses to tell this row from an AI/flows inbound. Readers that ignore unknown metadata keys stay valid.

The row is not pushed onto the Redis send queue `msgs`. `msg_event` is not pushed. `new_conversation` and `referral` are not pushed.

## ig_dm_handoff task

Pushed by `queueMailroomTask` onto `c:<org_id>:<contact_id>`, with a `handle_contact_event` score on `handler:<org_id>`. Same ordered contact queue as `msg_event`.

Outer object (`mrTask`):

```json
{
  "type": "ig_dm_handoff",
  "org_id": 1,
  "task": {},
  "queued_on": "2026-12-22T12:00:00.123456789Z"
}
```

`task`:

| Field | JSON type | Source |
|-------|-----------|--------|
| `org_id` | number | channel org |
| `channel_id` | number | channel id |
| `contact_id` | number | contact created or found for the Instagram URN |
| `urn` | string | `instagram:<id>` (`URN.String()`) |
| `urn_id` | number | contact URN id |
| `msg_id` | number | `msgs_msg.id` |
| `msg_uuid` | string | message UUID |
| `msg_external_id` | string | `mid` or empty |
| `text` | string | stored text |
| `attachments` | array of strings, or null | stored attachment values |
| `metadata` | object | the `msgs_msg.metadata` object above |
| `ig_dm_trigger` | string | same value as `metadata.ig_dm_trigger` |
| `new_contact` | bool | true when this call created the contact |
| `created_on` | string, RFC3339 | row `created_on` |

Mailroom MUST treat `ig_dm_handoff` as a human-handoff event: persist/display the inbound artifact, open or route attendance to a human, and MUST NOT start a flow and MUST NOT send the text to the AI agent. A Mailroom that returns `unknown contact event type` for this type stops that contact's queue. Do not enable both channel flags in production until Mailroom consumes this type.

## Compatibility

- Flags default off: a Courier release that includes this code pushes no `ig_dm_handoff` until operators set JSON `true`.
- `msg_event`, `new_conversation`, and `referral` payloads are unchanged.
- Rolling Courier back while flags are on restores legacy writes; committed handoff rows remain incoming messages. Redis tasks already pushed are Mailroom's to drain.
- Enabling flags before Mailroom accepts `ig_dm_handoff` is unsafe (contact-queue stall). Enable only after Mailroom is in production.
