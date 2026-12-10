# Contract: WAC Routing Gate

Internal and operational contracts this feature adds or changes in courier. The cross-repository contract, the channel config key, is owned by the product repository: `specs/022-wa-multipartner-connect/contracts/wac-channel-config.schema.json` v1.0.0 at commit `5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873`. Courier consumes it read-only.

## 1. `courier.Backend` additions (`backend.go`)

```go
// RefreshWACRoutingEnabled reads wa_conversation_routing_enabled for the channel directly from the
// database, bypassing the local channel caches. When the value is false it evicts the channel from
// those caches so later lookups reload it. An unknown or inactive channel returns false and no error.
RefreshWACRoutingEnabled(ctx context.Context, channel Channel) (bool, error)

// DeletePendingWAConversationHandovers deletes the channel's wa_conversation_handover rows that
// have not been consumed, in bounded batches, and returns how many were deleted.
DeletePendingWAConversationHandovers(ctx context.Context, channelUUID ChannelUUID) (int64, error)
```

| Implementation | Behavior |
|----------------|----------|
| `backends/rapidpro` | Fresh-read query with a 2 s timeout; `true` only for a JSON boolean `true`. Eviction from the UUID, address and router-token caches when the result is `false`. Batched `DELETE` with 1000 rows per statement until a batch comes back short or the context ends |
| `MockBackend` | Config value, or override via `SetWACRoutingFresh`; error injection; `WACRoutingReadCalls()`. Delete clears in-memory pending entries for the channel and returns the count. Calls recorded in `BackendCalls()` as `wac_routing_read` and `wa_handover_delete` |

SemVer: minor. The only implementers are in this repository.

## 2. Webhook behavior per path (`POST /c/wac/receive`, WAC channels)

Signature verification, channel resolution, payload validation and the HTTP status for valid payloads are unchanged. "Enabled" means the gate result for the resolved channel.

| Change | Flag | Enabled | Not enabled |
|--------|------|---------|-------------|
| `field=messages` | — | Owner update and summary persist as today, then `WriteMsg` | `WriteMsg` only |
| `field=standby` | `EnableWACStandbyContext` off | `ignoring standby webhook` (key not read) | `ignoring standby webhook` |
| `field=standby` | on | `processWACStandby` as today | `ignoring standby webhook`, 200, nothing written |
| `messaging_handovers` `control_passed` | — | Redis owner, dedup claim, context row, pending check, synthetic inbound (as today) | Summary row when `conversation_context` is renderable (`wa conversation handover persisted`), otherwise `control_passed without conversation context` |
| `messaging_handovers` `control_taken` | — | Redis `not_owner`, `control_taken recorded` | `control_taken recorded`, no Redis |

On the first request that detects a disable, the cleanup completes before the path's behavior runs. On `field=messages` that means before `WriteMsg`.

## 3. Send behavior (`sendCloudAPIWhatsappMsg`, WAC channels)

| Flag `EnableWACSendOwnershipBlock` | Enabled | Not enabled |
|------------------------------------|---------|-------------|
| off | Key not read; send as today; `131070` → `MsgErrored` | same |
| on | `not_owner` → `MsgFailed` with `FailedReasonOtherOwner`, no Graph call (templates and direct sends excepted, as today); `131070` → `MsgFailed`, Redis `not_owner` | No Redis read; send as today; `131070` → `MsgErrored` |

The key is read at most once per send, and the same value applies to the block and to the `131070` handling.

## 4. Redis keys

| Key | Change | TTL |
|-----|--------|-----|
| `wac:routing_cleanup:{channel_uuid}` | new lock, `SET NX` | 60 s |
| `wac:thread_owner:{channel_uuid}:*` | deleted on a detected disable; not written for non-enabled channels | 24 h (unchanged) |

## 5. Log events

Event names and fields are listed in the spec under Observability (`wac_routing_not_enabled`, `wac_routing_read_failed`, `wac_routing_disable_detected`, `wac_routing_cleanup`, `wac_routing_cleanup_skipped`, `wac_routing_cleanup_failed`). Operators may alert on `wac_routing_cleanup_failed` and on a sustained rate of `wac_routing_read_failed`.

## 6. Configuration

No new `COURIER_*` variable. `COURIER_ENABLE_WAC_STANDBY_CONTEXT` and `COURIER_ENABLE_WAC_SEND_OWNERSHIP_BLOCK` keep their names and defaults. Their effect is now ANDed with the per-channel key.
