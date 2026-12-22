# Data Model: Per-Channel Gate for WhatsApp Conversation Routing (WAC)

No schema change. This feature reads one config key and deletes existing state. The entities below are what the code touches and how each one changes.

## Entities

### Routing enablement key (read-only)

- **Where**: `channels_channel.config` (text column holding JSON), key `wa_conversation_routing_enabled`. Contract: `wac-channel-config.schema.json` v1.0.0 in the product repository.
- **Writer**: weni-integrations-engine only. Courier never writes it.
- **Name in code**: `courier.ConfigWAConversationRoutingEnabled` (root `channel.go`), the only literal of the key in production code.
- **Valid values**: JSON `true` enables. JSON `false`, absence, `null`, any non-boolean value, or `NULL`/invalid config means not enabled (invalid JSON is reported as a read error and treated as not enabled).
- **Copies in courier**: the cached `*DBChannel` in three in-process caches (UUID, address, router token), with TTL `localTTL` = 5 min.

### Per-request gate (`wacRoutingGate`, in memory, one request)

| Field | Meaning |
|-------|---------|
| `channel` | Channel resolved for the webhook or send |
| `resolved` | Whether `enabled()` already ran in this request |
| `value` | Memoized result |

States and transitions within one request:

```text
unresolved ──enabled()──► type != WAC ───────────────────────────────► false
                        ├► cached key not true ──────────────────────► false
                        └► cached key true ─► fresh read
                                               ├► error ─────────────► false (no cleanup)
                                               ├► true ──────────────► true
                                               └► false ─► cleanup ──► false
```

### Channel lifecycle as seen by one courier pod

```text
cached-not-enabled ──(cache expires, DB says true)──► cached-enabled
cached-enabled ──(fresh read true)──► cached-enabled
cached-enabled ──(fresh read false: disable detected)──► evicted ──(next lookup)──► cached-not-enabled
cached-enabled ──(fresh read error)──► cached-enabled (request runs as not enabled)
```

Enabling reaches a pod when its cache entry expires (up to 5 min) or on a cold load. Disabling reaches it on the first request that hits a spec 006 point.

### Thread owner state (existing, deleted on disable)

- **Redis key**: `wac:thread_owner:{channel_uuid}:{urn identity}`, hash `state` (`owner` | `not_owner`), `ts`, TTL 24 h. Format unchanged.
- **New operation**: on a detected disable, `SCAN MATCH wac:thread_owner:{channel_uuid}:* COUNT 1000` and `DEL`, bounded by the cleanup deadline.
- **Not written** for channels that are not enabled.

### Pending conversation context (existing, deleted on disable)

- **Table**: `wa_conversation_handover` (owned by Flows; written by courier, consumed by Mailroom). Rows with `consumed_on IS NULL` are pending.
- **New operation**: on a detected disable, batched `DELETE` (1000 per statement) of the channel's pending rows, scoped by channel UUID through `channels_channel`. Served by `uq_wa_conv_handover_pending`.
- **Still written for non-enabled WAC channels**: only the pre-006 summary row for a `control_passed` with `conversation_context` (spec D11). Standby and `field=messages` rows are written only for enabled channels.

### Cleanup lock (new)

- **Redis key**: `wac:routing_cleanup:{channel_uuid}`, value `1`, `SET NX EX 60`, never released explicitly.
- **Purpose**: at most one cleanup per channel at a time across pods. Reruns after it expires are idempotent.

### Dedup keys (existing, untouched)

- `wac:handover:seen:{channel_uuid}:{identity}:{ts}` and `wac:standby:seen:{channel_uuid}:{message_id}`, TTL 24 h. Not part of the cleanup.

## Validation rules

- The cleanup only runs after a successful fresh read returns `false`. It never runs after a read error.
- Every DB statement and the Redis key pattern are built from the server-resolved channel UUID, never from payload data.
- The SCAN pattern contains only the channel UUID, which has no glob metacharacters, so it cannot match another channel's keys.

## Compatibility

- The previous courier ignores the key and the lock key and still reads the same owner keys and rows. A rollback needs no data step.
- Mailroom and Flows see only fewer rows, plus deletions of pending rows on disable; neither depends on a pending row continuing to exist.
