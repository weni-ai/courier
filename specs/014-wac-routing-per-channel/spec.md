# Engineering Specification: Per-Channel Gate for WhatsApp Conversation Routing (WAC)

**Repository**: courier (weni-ai/courier) — backend

**Feature Branch**: `014-wac-routing-per-channel`

**Created**: 2026-12-10

**Status**: Draft

## Inheritance from Product Spec

- Product Spec: Respeitar o dono da conversa em números de WhatsApp compartilhados (Conversation Routing, papel passivo) — https://github.com/weni-ai/vtex-cx-experience-specs/blob/5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873/specs/006-wa-conversation-routing/spec.md
- Pinned version: commit `5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873` (`main` of weni-ai/vtex-cx-experience-specs; includes the 2026-11-29 amendment). Not pinned to a tag: the only tag on that commit, `015-back-in-stock-mcp-data/arch-v4`, belongs to another feature, and `006-wa-conversation-routing-v1.1` predates the amendment. Re-pin when the amendment is tagged.
- Architecture doc: Conectar no Integrations um número de WhatsApp que já está com outro parceiro (Multi-Partner), arch-v1 (Draft) — https://github.com/weni-ai/vtex-cx-experience-specs/blob/5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873/specs/022-wa-multipartner-connect/architecture.md — commit `5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873` (tag `022-wa-multipartner-connect/arch-v1` does not exist yet). Contract: [`contracts/wac-channel-config.schema.json`](https://github.com/weni-ai/vtex-cx-experience-specs/blob/5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873/specs/022-wa-multipartner-connect/contracts/wac-channel-config.schema.json) v1.0.0, same commit.
- Inherited binding decisions: 006 BD-001 (only enabled numbers change; product team disables and re-enables any number), BD-004 (no owner information or failure to read it → send as today), BD-008 (AI summary retention on any number), BD-010 (numbers connected through the 022 shared option are enabled automatically), BD-011 (pre-022 numbers are enabled manually only); 006 FR-001, FR-002, FR-003, FR-004, FR-039, FR-040, NFR-005, NFR-006; 022 architecture AD-001 (boolean key `wa_conversation_routing_enabled` in the WAC channel `config`, absent = false, single writer weni-integrations-engine, courier read-only, global flags kept as process-wide kill switches, effect = global flag AND key, disable discards owner state and pending context, read failure falls back to false), AD-008 (launch backfill reads `wa_conversation_handover` before the courier deploy).
- Scope of this spec: courier reads `wa_conversation_routing_enabled` and applies every spec 006 behavior on WAC channels only when it is true; it reads the key fresh for channels cached as enabled so a disable applies to the first event after it, and on a detected disable it discards the channel's Redis owner state and pending `wa_conversation_handover` rows.
- Divergences: DIV-001 (022 architecture Binding NFR "zero I/O adicional por mensagem" vs. the fresh read for enabled channels) and DIV-002 (022 AD-001 "descarta o evento" vs. 006 FR-002/FR-033 for `control_passed` with an AI summary on a non-enabled channel). Both linked to the 022 architecture amendment [vtex-cx-experience-specs#44](https://github.com/vtex/vtex-cx-experience-specs/pull/44), pending approval and the `arch-v1` tag. Not yet verified: that #44 covers both divergences, and its repository URL; see [Divergences](#divergences).

Spec `022-wa-multipartner-connect` (tag `022-wa-multipartner-connect-v1.2`) is the feature whose engine writes the key. It is context here, not the inherited Product Spec.

## Scope in This Repository

**This repository implements**:

- A per-request routing gate for WAC channels (`handlers/facebookapp/wa_routing_gate.go`, new) that resolves whether `wa_conversation_routing_enabled` is on for the channel of the current webhook or send, at most once per request.
- Gating of every spec 006 point on WAC behind that gate, combined with the existing global flags where they already apply:

  | Spec 006 point (WAC) | Location | Effective gate | When not enabled |
  |---|---|---|---|
  | `field=messages` owner update | `facebookapp.go` L1280–1291 (`applyWACThreadOwner`, source `messages`) | key | skipped |
  | `field=messages` `conversation_context` persist | `facebookapp.go` L1465–1473 (`persistRenderedWAHandover`) | key | skipped (an AI summary on a regular message is ignored, as before spec 006) |
  | `field=messages` inbound `WriteMsg` | `facebookapp.go` L1475 | none | written exactly as today |
  | `field=standby` (context lines, Redis `not_owner`) | `facebookapp.go` L1155–1187, `wa_standby.go` `processWACStandby` L407 | `EnableWACStandbyContext` AND key | `ignoring standby webhook`, HTTP 200, no write, no Redis; body still omitted from the channel log (spec 007 AC-12) |
  | `messaging_handovers` Redis owner (`control_passed` / `control_taken`) | `wa_handover.go` `processMessagingHandover` L410–421 | key | no Redis write |
  | `control_passed` dedup claim, context row and synthetic inbound | `wa_handover.go` L428–430 → `wa_handover_message.go` `processWACControlPassed` L98 | key | the pre-006 path (`wa_handover.go` L432–447, today used by non-WAC channels): a `control_passed` with renderable `conversation_context` stores the summary row; without it, `control_passed without conversation context`; `control_taken` is logged only. No dedup claim, no synthetic message |
  | Send block on `not_owner` | `facebookapp.go` L2953–2957 (`blockWACSendIfNotOwner`, `wa_thread_owner.go` L106) | `EnableWACSendOwnershipBlock` AND key | no Redis read, send goes out as today |
  | Graph `131070` terminal failure | `wa_thread_owner.go` `failWACSendOnGraph131070` L137, call sites `facebookapp.go` L3319, L3442, L3550, L3646, L3671 | `EnableWACSendOwnershipBlock` AND key | `MsgErrored` as today (retried by Mailroom) |

- A fresh read of the key for channels whose cached copy says enabled, so a disable applies to the first message, notice or send after it (006 NFR-006).
- Discard on a detected disable (006 FR-003): Redis `wac:thread_owner:{channel_uuid}:*` and the channel's pending `wa_conversation_handover` rows are deleted, and the channel is evicted from the local caches.
- Two new `courier.Backend` methods (`RefreshWACRoutingEnabled`, `DeletePendingWAConversationHandovers`) in the interface, the rapidpro backend and `MockBackend`.
- Tests and a `WENI-CHANGELOG.md` entry.

**Out of scope here**:

- Writing `wa_conversation_routing_enabled`, the shared mark (`wa_shared_with_partner`, `wa_shared_with_partner_since`), the internal enable/disable command and the one-off launch backfill: weni-integrations-engine (022 AD-001, AD-002, AD-008).
- Any UI. Courier has no screen; the enablement is visible to no Connect role (006 FR-004).
- Mailroom: no change. It only acts on rows courier writes, so it stops acting on channels without the key except for the pre-006 summary rows.
- AI-summary retention (006 FR-033): done by the existing Flows cleanup of `wa_conversation_handover`, unchanged.
- Who gets the key (006 Journey 1 scenarios 6, 7 and 9): weni-integrations-engine. Courier only proves that key `true` enables and key absent does not.
- The DV-001 answer in the product repository: text, not code. Inputs for it are under [Rollout and Rollback](#rollout-and-rollback).
- The demo channel (`WCD`) and every non-WAC branch (`facebookapp.go` L1170, `wa_handover.go` after L430 for non-WAC): unchanged. `WCD` does not run multi-partner because of an existing guard.
- Mailroom/Flows follow-ups listed in spec 009, and the no-owner refusal of 006 FR-015, which courier does not implement today: untouched.

**Depends on**:

- weni-integrations-engine: single writer of `wa_conversation_routing_enabled` per `contracts/wac-channel-config.schema.json` v1.0.0 (JSON boolean; absent = false), writing only the keys it changes. Ships first with the enable command.
- Flows: owner of `channels_channel.config` (text column holding JSON) and of `wa_conversation_handover`; no schema change is needed.
- Specs 005–009 in this tree: the behaviors being gated.

## Current State

- `config.go` L93–94: `EnableWACStandbyContext` and `EnableWACSendOwnershipBlock`, process-wide, default false (`config_test.go` L11–12). Both are ON in production today.
- `handlers/facebookapp/facebookapp.go`:
  - `GetChannel` L859–926 resolves WAC webhooks by address (`GetChannelByAddress`, or `GetChannelByAddressWithRouterToken` when `X-Router-Token` is present). `receiveEvent` L1058 verifies `X-Hub-Signature` (`validateSignature` L3987) unless the router token path is used, then calls `processCloudWhatsAppPayload` L1124.
  - `field=standby` L1155: marks the channel log body omitted, returns `ignoring standby webhook` when `EnableWACStandbyContext` is off, otherwise calls `processWACStandby` for WAC (non-WAC: `persistWAHandoverContext`, L1170).
  - `field=messaging_handovers` L1189 → `processMessagingHandover`.
  - `field=messages`: for WAC, `applyWACThreadOwner(..., owner, update_if_exists, "messages")` at L1280 for every inbound, `resolveWACMessagesPendingContext` (`wa_handover.go` L115, WAC + `messages` only) and `persistRenderedWAHandover` at L1466 when a summary comes with the message, then `WriteMsg` at L1475.
  - `sendCloudAPIWhatsappMsg` L2946–3680: send block at L2953 behind `EnableWACSendOwnershipBlock`; all five `failWACSendOnGraph131070` call sites are inside this function.
- `handlers/facebookapp/wa_handover.go` `processMessagingHandover` L387: for WAC, Redis owner via `applyWACThreadOwner` (L410–421, mode `set`) for both types; `control_taken` returns `control_taken recorded`; WAC `control_passed` goes to `processWACControlPassed` (`wa_handover_message.go` L98: dedup claim `wac:handover:seen:*`, context row, pending check, synthetic inbound). The non-WAC branch L432–447 is the pre-006 behavior: summary row only. Commit `13c9aa1b` (2026-09-03) introduced it for every channel, and specs 005–009 moved WAC off it.
- `handlers/facebookapp/wa_thread_owner.go`: key `wac:thread_owner:{channel_uuid}:{urn identity}` (`wacThreadOwnerKey` L57), hash `state`/`ts`, TTL 24 h; `blockWACSendIfNotOwner` L106 (one `HGET`); `failWACSendOnGraph131070` L137 reads the global flag itself (L138).
- `handlers/facebookapp/wa_standby.go` `processWACStandby` L407: context lines with Redis dedup `wac:standby:seen:*`, `not_owner` per message, echo, status and legacy sender.
- `backends/rapidpro/channel.go`: three in-process caches holding the same `*DBChannel`: by UUID (`channelCache`, used by the sender), by address (`channelByAddressCache` L428, WAC webhooks) and by router token (`channelByAddressWithRouterTokenCache` L463). `localTTL = 5 * time.Minute` (L164). `BoolConfigForKey` L687 accepts only a JSON boolean. Existing queries read config with `config::jsonb` (L353, L733).
- `backends/rapidpro/wa_conversation_handover.go`: upsert with `ON CONFLICT (channel_id, contact_id) WHERE consumed_on IS NULL`, spool on DB error (`flushWAConversationHandoverFile`, registered at `backend.go` L926); `HasPendingWAConversationHandover` L136. Partial unique index `uq_wa_conv_handover_pending (channel_id, contact_id) WHERE consumed_on IS NULL` (`schema.sql` L178). Flows deletes consumed rows and rows older than 24 h.
- `backends/rapidpro/backend.go`: `backendTimeout = 20 s` (L37); `SetMaxOpenConns(16)` (L769).
- `backend.go` L95–100: handover methods of `courier.Backend`. `test.go`: `MockBackend` with in-memory handover rows, pending-row seeding, error injection and `BackendCalls()`.
- Tests: `facebookapp_test.go` toggles `s.Config().EnableWACStandbyContext` (L770, L942, L992, L1012, L1040) and `EnableWACSendOwnershipBlock` (`TestSendWACThreadOwner` L1135); `testChannelsWAC` (L54) has one WAC channel without the key. Helpers `seedThreadOwner`, `threadOwnerHash`, `assertNoWACOwnershipPII` in `wa_thread_owner_test.go`.
- Engineering Spec `005-wac-thread-ownership` rejected per-channel flags; 022 AD-001 supersedes that decision.

## Technical Approach

### Components Affected

| Component | Change | Why |
|-----------|--------|-----|
| `handlers/facebookapp/wa_routing_gate.go` | new: `wacRoutingGate` (per request, memoized), cleanup on detected disable, named constants, log helpers | single place for the gate; keeps the large files from growing |
| `channel.go` (root) | modified: `ConfigWAConversationRoutingEnabled` constant next to the other channel config keys | one source for the key name (D15) |
| `handlers/facebookapp/facebookapp.go` | modified: gate created in `processCloudWhatsAppPayload`; check at L1155 (standby); for messages, gate evaluated once per change at L1227 and its result used at L1280 and L1465; gate evaluated once at the start of `sendCloudAPIWhatsappMsg` and passed to the block and the five `131070` call sites | gate every 006 point |
| `handlers/facebookapp/wa_handover.go` | modified: `processMessagingHandover` takes the gate result; `channel.ChannelType() == "WAC"` checks at L410 and L428 become "WAC and enabled" | non-enabled WAC uses the pre-006 branch |
| `handlers/facebookapp/wa_thread_owner.go` | modified: `failWACSendOnGraph131070` receives the effective gate instead of reading the global flag | one read per send, reused after the Graph call |
| `backend.go` | modified: `RefreshWACRoutingEnabled`, `DeletePendingWAConversationHandovers` | fresh read and discard (D1, D2) |
| `backends/rapidpro/channel.go` | modified: fresh-read query and cache eviction | D1 |
| `backends/rapidpro/wa_conversation_handover.go` | modified: batched delete of pending rows | D2 |
| `test.go` (`MockBackend`) | modified: implementations, fresh-value override, error injection, call counters | tests |
| `handlers/facebookapp/*_test.go`, `backends/rapidpro/*_test.go` | modified/new | Principle XIV |
| `WENI-CHANGELOG.md` | modified: `1.85.0` | Principle VIII |

### Flow

**Gate resolution** (`wacRoutingGate.enabled(ctx)`, computed on first call, then memoized for the request):

1. Channel type is not `WAC` → `false`, no I/O (non-WAC branches never consult the gate).
2. `channel.BoolConfigForKey(courier.ConfigWAConversationRoutingEnabled, false)` on the cached channel is `false` → `false`, no I/O.
3. Cached `true` → `Backend.RefreshWACRoutingEnabled(ctx, channel)`:
   - error → `false` for this request, WARN `wac_routing_read_failed`; no cleanup and no eviction (a read failure is not a disable);
   - `true` → `true`;
   - `false` → disable detected: INFO `wac_routing_disable_detected`, the backend has already evicted the channel from the three local caches, then **cleanup** runs synchronously (below) and the result is `false`.

The gate is evaluated lazily, only when the request reaches a spec 006 point. A webhook carrying only statuses or a business-username update never reads the key.

**Cleanup on detected disable** (handler package, bounded by `wacRoutingCleanupTimeout`). Every Redis call gets its connection with `Pool.GetContext` and runs with `redis.DoWithTimeout` for the time left in the cleanup budget, so no call waits past it:

1. `SET wac:routing_cleanup:{channel_uuid} 1 NX EX 60`. Not acquired → INFO `wac_routing_cleanup_skipped` (`reason=locked`) and stop. Redis error or timeout → ERROR `wac_routing_cleanup_failed` (`step=lock`) and continue without the lock (the cleanup is idempotent).
2. `Backend.DeletePendingWAConversationHandovers(ctx, channelUUID)`: deletes rows with `consumed_on IS NULL` for the channel, in batches. Error → ERROR `wac_routing_cleanup_failed` (`step=db`) and continue to step 3.
3. `SCAN 0 MATCH wac:thread_owner:{channel_uuid}:* COUNT 1000` until the cursor returns to 0, `DEL` each returned batch. A failed `DEL` is recorded and the scan continues from the cursor that `SCAN` already returned. A failed connection or `SCAN`, or an exhausted budget, ends the step, because the next `SCAN` needs the cursor that call did not return. Any failure → one ERROR `wac_routing_cleanup_failed` (`step=redis`) with the first error.
4. When steps 2 and 3 both succeed: INFO `wac_routing_cleanup` with `owner_keys_deleted`, `pending_rows_deleted`, `duration_ms`. In every case the request continues as disabled (D14).

The DB step runs first because Mailroom consumes pending rows regardless of courier's gate. Leftover owner keys are never read while the channel is disabled.

**Per path**:

- `field=messages` (WAC): once per change that carries messages, where the pending context is resolved (L1227, before the per-message loop), `enabled := gate.enabled(ctx)`. Enabled → pending context resolved, then owner update (L1280) and context persist (L1465) as today. Not enabled → the pending context is not resolved and both are skipped (DEBUG `wac_routing_not_enabled`, `path=messages`, once per change). `WriteMsg` follows in both cases. On a detected disable the cleanup has finished before the loop reaches `WriteMsg`, so Mailroom cannot consume stale context for this message.
- `field=standby`: `MarkChannelLogBodyOmitted` first, as today. Flag off → `ignoring standby webhook` (no read). Flag on and WAC not enabled → `ignoring standby webhook`, HTTP 200, INFO `wac_routing_not_enabled` (`path=standby`). Flag on and enabled → `processWACStandby` unchanged.
- `messaging_handovers`: timestamp and sender are validated as today, and `control_passed`/`control_taken` are filtered as today. Then `wacRouting := channel.ChannelType() == "WAC" && gate.enabled(ctx)`. If enabled, the Redis owner and `processWACControlPassed` run as today. If not enabled, the request takes the existing non-WAC branch (summary row for `control_passed` with context; `control_taken recorded` for `control_taken`) and logs INFO `wac_routing_not_enabled` (`path=messaging_handovers`, `handover_type`). On a detected disable the cleanup has already run, so a summary row stored afterwards is the pre-006 behavior, not stale state.
- Send (`sendCloudAPIWhatsappMsg`): at the start, `blockOn := ChannelType() == "WAC" && EnableWACSendOwnershipBlock && gate.enabled(ctx)`. The key is not read when the flag is off. `blockOn` gates `blockWACSendIfNotOwner` and is passed to every `failWACSendOnGraph131070(msg, status, resp, blockOn)`. Not enabled → no Redis read, Graph call as today, `131070` stays `MsgErrored` (DEBUG `wac_routing_not_enabled`, `path=send`).

**Backend queries** (`backends/rapidpro`):

```sql
-- RefreshWACRoutingEnabled (timeout wacRoutingReadTimeout); no row → false
-- $2 = courier.ConfigWAConversationRoutingEnabled
SELECT COALESCE((config::jsonb) -> $2 = 'true'::jsonb, false)
  FROM channels_channel
 WHERE uuid = $1 AND is_active = true
```

When the result is `false`, the method evicts the channel from `channelCache` (UUID), `channelByAddressCache` (`channel.ChannelAddress()`) and `channelByAddressWithRouterTokenCache` (its `router_token` config value, when set). The next lookup on any path reloads it with the key off.

```sql
-- DeletePendingWAConversationHandovers, repeated while a batch is full (timeout: caller's context)
DELETE FROM wa_conversation_handover
 WHERE id IN (
   SELECT h.id
     FROM wa_conversation_handover h
     JOIN channels_channel ch ON ch.id = h.channel_id
    WHERE ch.uuid = $1 AND h.consumed_on IS NULL
    LIMIT $2)
```

The subquery is served by the partial index `uq_wa_conv_handover_pending`.

### Rejected Alternatives

- **Trust the cached channel for the key** (AD-001 as written): a disable would take up to `localTTL` (5 min) per pod, which violates 006 NFR-006. This is what DIV-001 is about.
- **Fresh read for every WAC request**: adds I/O to non-enabled channels, which carry most WAC traffic. The cached `false` is safe because enabling is allowed to lag (NFR-006 covers disabling only).
- **Cross-pod cache invalidation (Redis pub/sub or version key)**: a new mechanism with a second source of truth for channel state, for one key. A PK read on enabled channels is simpler.
- **Mutating the cached `*DBChannel` config in place to `false`**: the object is shared across goroutines and three caches; eviction is race-free and the reload is one query.
- **Discard every `messaging_handovers` on a non-enabled channel** (AD-001 "descarta o evento"): removes the pre-006 summary storage that the Product Spec keeps on every number (006 FR-002, FR-033, Overview). Rejected by the tech lead on 2026-12-10; see DIV-002.
- **Asynchronous cleanup (goroutine)**: on `field=messages` the pending rows must be gone before `WriteMsg`. A synchronous bounded cleanup also keeps tests deterministic.
- **Per-channel index set of owner keys instead of SCAN**: an extra write on every owner update of enabled channels, to optimize a path that runs once per disable.
- **Removing the global flags**: they remain process-wide kill switches (AD-001, D3).

## Contracts

| Interface | Change | Version impact | Backward compatible |
|-----------|--------|----------------|---------------------|
| WAC webhook and send behavior per channel | modified: spec 006 behaviors only where `wa_conversation_routing_enabled` is true | minor (courier `1.85.0`) | No for a WAC channel without the key: it loses spec 006 at deploy. This is the behavior 006 FR-001/FR-002 require. Announced path: rollout step 2 enables the numbers that keep spec 006 before the deploy; announced in `WENI-CHANGELOG.md` |
| Channel config key `wa_conversation_routing_enabled` | consumed (read-only) per `wac-channel-config.schema.json` v1.0.0 | none (courier is a reader) | yes: absent = false; only a JSON boolean `true` enables |
| `courier.Backend.RefreshWACRoutingEnabled(ctx, Channel) (bool, error)` | added | minor | yes; implementers are in this repo only (rapidpro, `MockBackend`) |
| `courier.Backend.DeletePendingWAConversationHandovers(ctx, ChannelUUID) (int64, error)` | added | minor | yes; same |
| Redis `wac:routing_cleanup:{channel_uuid}` | added, internal, TTL 60 s | none | yes; older courier ignores it |
| Redis `wac:thread_owner:{channel_uuid}:*` | deleted on a detected disable; format unchanged | none | yes |
| `wa_conversation_handover` | new courier `DELETE` of the channel's pending rows on a detected disable; no longer written for non-enabled WAC channels except pre-006 summary rows | none (no schema change) | yes; Mailroom only consumes pending rows, Flows only cleans consumed and old rows |
| `COURIER_ENABLE_WAC_STANDBY_CONTEXT`, `COURIER_ENABLE_WAC_SEND_OWNERSHIP_BLOCK` | meaning narrowed: kill switch ANDed with the key | minor | yes; flag OFF still turns the behavior off everywhere |

**Consumers affected**: weni-integrations-engine (writer, aware through 022 AD-001); Mailroom (receives fewer pending rows, no code change); operators (deploy ordering in Rollout, changelog entry).

## Data Model and Migrations

- **Postgres**: no schema change. One new read on `channels_channel` (by unique `uuid`) and one new batched `DELETE` on `wa_conversation_handover` (only on a detected disable).
- **Redis**: new lock key `wac:routing_cleanup:{channel_uuid}` (value `1`, TTL 60 s). `wac:thread_owner:{channel_uuid}:*` keys may be deleted; their format and 24 h TTL are unchanged.
- **Local cache**: the channel entry is evicted on a detected disable; caches remain non-authoritative.
- **Migrations**: none. The previous courier version runs unchanged against the same schema and ignores the key and the lock key.

## Non-Functional Requirements

### Peak Load

The service-wide inbound peak declared in specs 005–009 still applies: **242.9 req/s** (1-minute rate, 2026-10-28 14:06 UTC, Mimir `istio_requests_total{destination_workload="courier", reporter="destination"}`). Istio has no path label, so WAC traffic cannot be isolated. The outbound side is bounded by `MaxWorkers` (default 32 concurrent sends per instance).

- **Non-enabled channels** (most WAC traffic): zero added I/O. Compared with today, they do less work: no owner update and no handover row except pre-006 summaries. On sends they skip the Redis `HGET`.
- **Enabled channels**: at most one indexed PK read per webhook or send that reaches a spec 006 point. The worst-case bound is **242.9 reads/s**, reached only if every request at the peak came from enabled channels. Sends add at most one read per send. The highest expected rate is standby copies of another partner's campaign on an enabled number, and each of those already writes one context row and runs one Redis Lua call. A sub-millisecond read at 242.9/s keeps well under one of the 16 pool connections busy. It is also small next to the two or more DB round trips every inbound already makes (`contactForURN` and the insert in `backends/rapidpro/msg.go` `writeMsgToDB`).
- **Cleanup**: runs once per disable cluster-wide, plus at most one idempotent rerun per pod that detects the disable after the 60 s lock expires. Bounded by `wacRoutingCleanupTimeout` (10 s). The DB delete runs in batches of 1000 rows; pending rows are bounded by the contacts with context in the last 24 h. SCAN uses `COUNT 1000` per round trip.
- No new process memory that outlives a request, and no new local-disk state.

### Observability

Structured `logrus` fields only: `event`, `channel_uuid`, plus the correlation identifier of the triggering request when it has one (`msg_uuid` on sends, the first message's `external_id` on `field=messages`), and `project_uuid` on ERROR lines. No URN, phone, contact name, message text or context text.

| Event | Level | Fields |
|-------|-------|--------|
| `wac_routing_not_enabled` | DEBUG for `path=messages` and `path=send`; INFO for `path=standby` and `path=messaging_handovers` | `event`, `channel_uuid`, `path`, `handover_type` (handovers), `msg_uuid` (send) |
| `wac_routing_read_failed` | WARN | `event`, `channel_uuid`, `path`, `error`, correlation (when present) |
| `wac_routing_disable_detected` | INFO | `event`, `channel_uuid`, `path`, correlation (when present) |
| `wac_routing_cleanup` | INFO | `event`, `channel_uuid`, `owner_keys_deleted`, `pending_rows_deleted`, `duration_ms`, correlation (when present) |
| `wac_routing_cleanup_skipped` | INFO | `event`, `channel_uuid`, `reason=locked`, correlation (when present) |
| `wac_routing_cleanup_failed` | ERROR | `event`, `channel_uuid`, `project_uuid`, `step` (`lock`, `db` or `redis`), `error`, correlation (when present) |

Correlation: `channel_uuid` on every line; `msg_uuid` when a send triggered the gate; the first message's `external_id` when a `field=messages` change did. Standby and `messaging_handovers` requests have no message identifier where the gate runs (the standby body is parsed later, and handover events carry none). ERROR lines reach Sentry (`cmd/courier/main.go` L104) with `project_uuid`, looked up through `Backend.GetProjectUUIDFromChannelUUID` only when a cleanup step fails (D16). The cleanup applies to the whole channel and runs before any contact is resolved, so it has no contact UUID; see Constitution Alignment, XIII. The pre-existing INFO `wa conversation handover received` keeps its fields; spec 009 recorded it as out of scope. `error` carries only Postgres/Redis errors, which contain no URN or text.

### Failure Handling

- **Fresh read**: own timeout `wacRoutingReadTimeout` (2 s, named constant). Any error (timeout, pool exhaustion, invalid JSON in `config`) → disabled for this request (AD-001, 006 NFR-005/BD-004). Consequences: sends go out as today; an inbound message's owner update or summary is skipped; a `control_passed` takes the pre-006 path. No cleanup, so a DB hiccup never wipes the state of an enabled channel. Unknown or inactive channel → `false` without error.
- **Redis timeouts**: every cleanup Redis call is bounded by the cleanup context: `Pool.GetContext` for the connection (the pool has 8 connections and `Wait: true`), `redis.DoWithTimeout` with the remaining budget for the command. The shared pool configuration is unchanged.
- **Lock**: one `SET NX EX` attempt. A Redis error or timeout logs `wac_routing_cleanup_failed step=lock` and the cleanup proceeds without the lock; duplicate cleanups are harmless.
- **DB delete**: batches of 1000 under the cleanup context. An error or timeout logs `wac_routing_cleanup_failed step=db`; the Redis step still runs, and the request continues as disabled. Remaining rows can be consumed by Mailroom on a later inbound (same residual case as below) or expire through the Flows 24 h cleanup.
- **Redis SCAN/DEL**: a failed `DEL` of one batch does not stop the scan; a failed connection or `SCAN`, or the end of the budget, stops it. Either way the step logs one `step=redis` with the first error. Remaining owner keys are never read while disabled and expire within 24 h.
- **Idempotency**: deleting already-deleted rows or keys is a no-op. The lock is not released, so it bounds reruns to one per 60 s; a pod that detects the disable later reruns the cleanup harmlessly.
- **Retries**: no REST propagation is added (Principle XI does not apply). Webhook responses do not change because of the gate, so Meta redelivery behavior is unchanged.
- **Accepted residual cases** (inputs for DV-001):
  - A disable followed by a re-enable with no event on that channel in between leaves old state. The same applies to a request in flight during the disable, or a concurrent request on another pod that loses the lock while the winner is still deleting. That state is never read while disabled and expires on its own within 24 h (Redis TTL, Flows row cleanup). After a re-enable it can make one contact start from stale owner or context information instead of "no information".
  - Enabling takes up to `localTTL` (5 min) to reach pods that cached the channel as disabled. NFR-006 covers disabling only. Channels created by spec 022 are new, so they load fresh with the key already true.
  - Handover and standby dedup keys (`wac:handover:seen:*`, `wac:standby:seen:*`) are not cleaned; they expire within 24 h and only suppress redeliveries.

### Security and Authorization

- Trust boundary: the WAC webhook body, authenticated by `validateSignature` (`X-Hub-Signature`) before any processing, or by the existing router-token lookup. Both are unchanged. The channel is resolved server-side from the payload's `phone_number_id`, so a payload cannot select another channel's gate.
- The key is read only from `channels_channel.config`, written by weni-integrations-engine through Flows internal endpoints. No webhook or send payload field can set it.
- Every new read and delete is scoped by the channel UUID in the data layer (Principle XX). The SCAN pattern is built from the server-resolved channel UUID, never from payload data.
- No new secret and no new configuration.

## Test Strategy

Fixtures: the existing `testChannelsWAC[0]` (address `12345`, used by 61 WAC fixtures) gains `"wa_conversation_routing_enabled": true`, so the spec 005–009 tests keep exercising spec 006 unchanged. The two other WAC test channels whose tests assert spec 006 behavior get the key too: `handoverMsgChannel` (`wa_handover_message_test.go`) and the second channel of the standby "dedup key is per channel" subtest. A new `testChannelWACNotEnabled` (address `67890`, no key) and a second enabled `testChannelWACEnabledOther` (address `54321`, for isolation) are added only by the new tests. A helper rewrites a fixture's `phone_number_id` to another address, so no fixture file is duplicated. The new matrices set the global flags explicitly (ON as in production, OFF for the kill-switch rows on standby, send block and `131070`).

`MockBackend`: `RefreshWACRoutingEnabled` returns the channel's config value unless overridden with `SetWACRoutingFresh(uuid, bool)`. It also supports `SetErrorOnWACRoutingRead`, `WACRoutingReadCalls()`, and records `wac_routing_read` in `BackendCalls()`. `DeletePendingWAConversationHandovers` removes the channel's pending in-memory rows, supports `SetErrorOnWAPendingDelete`, and records `wa_handover_delete`. Redis is the real Redis of `NewMockBackend`.

| Success / acceptance criterion | How this repository proves it |
|--------------------------------|-------------------------------|
| 006 FR-001, SC-006 (key `true` enables) | Every existing spec 005–009 flow test (`TestReceiveWACHandover*`, standby, messages context, `TestSendWACThreadOwner`) passes on the enabled `testChannelsWAC[0]`, with the flags as each test sets them |
| 006 FR-002, SC-004, Journey 1 scenario 2 (non-enabled number unchanged) | Table test on the channel without the key, flags ON: `field=messages` → message written, no `wac:thread_owner:*` key, no handover row from a summary on the message; `field=standby` → `ignoring standby webhook`, 200, 0 queued msgs, 0 handover rows, no Redis key, channel log body omitted; `control_passed` with summary → 1 summary row, no Redis key, no `wac:handover:seen:*`, 0 queued msgs; `control_passed` without summary → `control_passed without conversation context`, nothing written; `control_taken` → `control_taken recorded`, no Redis key; send with a seeded `not_owner` key → Graph hit, status not failed; Graph `131070` → `MsgErrored`, no `FailedReasonOtherOwner`, Redis untouched |
| 006 Journey 1 scenarios 1 and 5 (only the enabled number changes, including in the same project) | Two WAC channels in one server, only one enabled, receiving the same `control_taken`, standby and send: Redis owner keys and blocked sends exist only for the enabled channel; the other behaves as in the row above |
| Effective gate with global flags | standby and send/`131070`: matrix flag {on, off} × key {true, absent}; only on+true runs spec 006; with flag off, `WACRoutingReadCalls()` stays 0 |
| D1, fresh read | Cached key absent: `WACRoutingReadCalls()` = 0 for messages, standby, handovers and send. Cached key true: exactly 1 call per webhook, also for a webhook with two messages, and exactly 1 per send, including a `131070` response. Statuses-only webhook on the enabled channel: 0 calls. Read error injected: request behaves as non-enabled, no cleanup (`wa_handover_delete` absent), WARN `wac_routing_read_failed` |
| 006 FR-003, NFR-006, Journey 1 scenario 3 (disable applies immediately and discards state) | Enabled channel with seeded owner keys and pending rows for several contacts, plus another enabled channel with its own keys and rows; `SetWACRoutingFresh(uuid, false)`; first `field=messages` → `BackendCalls()` order is `wac_routing_read`, `wa_handover_delete`, `msg`; channel's `wac:thread_owner:*` keys and pending rows gone; other channel untouched; message written without owner update. Same first-event check for standby, `control_passed` and send (each behaves as non-enabled on that first event) |
| 006 Journey 1 scenario 8 (disable, then re-enable starts in "no information") | After the disable test, `SetWACRoutingFresh(uuid, true)`; a send for a contact that was `not_owner` before the disable goes out (no key), and the next `control_taken` creates a fresh key |
| D2 lock | Second request still detecting the disable (mock keeps returning `false`): `wa_handover_delete` called once in total, INFO `wac_routing_cleanup_skipped`. Lock key present with TTL ≤ 60 s. Lock Redis error (seam var): cleanup still runs |
| Cleanup failure paths | `SetErrorOnWAPendingDelete`: ERROR `wac_routing_cleanup_failed step=db`, owner keys still deleted, message still written, 200. Redis failure in SCAN (seam var), through the gate and through a signed `field=messages` webhook: `step=redis`, message written, 200. `DEL` failing on the first batch only (seam var): every owner key outside that batch is still deleted, one `step=redis`. No `wac_routing_cleanup` summary after a failing step (D14) |
| Refusal before side effects (Principles IX, XIV) | Invalid `X-Hub-Signature` on the enabled channel with `SetWACRoutingFresh(uuid, false)` and seeded keys and rows: 400, `WACRoutingReadCalls()` = 0, no `wa_handover_delete`, keys and rows intact |
| D4 / Principle III | `assertNoWACOwnershipPII` extended with the six new events; DEBUG lines asserted with the capture hook at debug level |
| D16 / Principle XIII | Every `wac_routing_cleanup_failed` line carries `project_uuid` (the `MockBackend` value), `channel_uuid`, `step`, `error`, and `msg_uuid` when a send triggered the cleanup or `external_id` when a `field=messages` change did; a successful cleanup makes no project lookup |
| Backend (rapidpro suite, real Postgres) | `RefreshWACRoutingEnabled`: JSON `true` → true; key absent, JSON `false`, string `"true"`, NULL config → false; inactive or unknown channel → false; invalid JSON config → error; `false` evicts the UUID, address and router-token cache entries, and `true` leaves them. `DeletePendingWAConversationHandovers`: deletes only pending rows of that channel (consumed rows and other channels untouched), returns the count, and loops over more rows than one batch (internal function takes the batch size) |
| 006 SC-001, SC-002, SC-003, SC-005 | Measured in production and in the Meta guide run on the VTEX test channel, which is enabled. In this repository they rest on the spec 005–009 tests above, re-run with key `true` |

**Flow coverage**: signed webhook → channel resolution → gate → spec 006 behavior or pre-006 behavior → persisted effect (`msgs_msg`, `wa_conversation_handover`, Redis), for messages, standby and handovers; send → gate → Redis block or Graph call → status, including `131070`. Disable detection runs end to end through each entry point.

The send flow keeps its `RunChannelSendTestCases` coverage (`SendTestCasesWAC` on `ChannelWAC`, which has no key and runs with both flags off, so it exercises the not-enabled path). The gated send cases call the handler's `Send` directly against the Graph stub, following `TestSendWACThreadOwner`, because they need seeded Redis state and per-test flags.

**Failure paths covered**: fresh-read error, cleanup lock error, DB delete error, Redis SCAN error, invalid config JSON, unknown or inactive channel, an invalid signature on a channel whose disable has not been detected yet (no read, no cleanup), plus the existing invalid-signature and invalid-payload cases (unchanged, still run against the enabled channel).

**Stubbed at the boundary**: Graph API via `httptest` (`graphURL`); `MockBackend` for handler tests (real Redis); rapidpro backend suite against the CI Postgres and Redis.

## Rollout and Rollback

Deploy prerequisites (release checklist, not spec blockers):

1. weni-integrations-engine ships first with the enable command, the single writer of the key. The current courier ignores the key, so nothing changes yet.
2. The product team provides the numbers that keep spec 006: the VTEX test channel and the beta clients Americanas, Midea and FastShop. Each gets `wa_conversation_routing_enabled = true` through the engine command **before** the courier deploy. Any WAC channel without the key loses spec 006 at deploy, which 006 FR-001/FR-002 intend.
3. The one-off backfill on `wa_conversation_handover` (022 AD-008) runs before the courier deploy, because after it non-enabled channels stop writing standby and messages rows (only pre-006 summary rows remain).
4. Staging: one enabled and one non-enabled WAC channel; run handover, standby and send payloads on both; then disable the enabled one and confirm the first event behaves as non-enabled and that `wac_routing_cleanup` reports deleted keys and rows.
5. Production deploy of the same tag (`1.85.0`). The global flags are already ON and stay ON (D3).

**Rollback**: the previous binary ignores the key and applies the global flags to every WAC channel. The ungated spec 006 behaviors (messages owner and context, handovers, handover message) come back on every WAC channel. The release owner chooses before the deploy:

- revert with the flags ON: spec 006 comes back on every WAC channel, as today;
- turn the flags OFF first, as the 022 architecture's rollback says: standby and the send block go off everywhere, including the beta, while the ungated behaviors still run everywhere.

Owner keys and rows deleted by a cleanup are not restored. That is consistent with the disable that triggered it. No schema or Redis format change blocks the rollback.

## Constitution Alignment

| Principle | How this spec complies | Exception + justification |
|-----------|------------------------|---------------------------|
| I. Reviewed Changes | Two sequential PRs, each below 2,000 changed lines measured with the Principle I command: PR-A (backend methods, suite and these documents), then PR-B (gate, handler gating, tests, changelog) | none |
| III. Structured, Privacy-Safe Observability | Six structured events with `channel_uuid` and `msg_uuid` only; read and cleanup errors are logged, never discarded. The pre-existing `wa conversation handover received` INFO line that logs the URN is not touched by this change (XVI), as recorded in spec 009 | none |
| IV. Versioned Contracts | Additive interface methods and key consumption. The behavior change for WAC channels without the key is required by 006 FR-001/FR-002 and ships with an announced path: `1.85.0` changelog entry and rollout step 2 (enable the kept numbers before deploy) | none |
| V. Specification Traceability | Inheritance section in the mandated format. Spec 006 is tagged (`v1`, `v1.1`); this spec pins it, and the architecture, to the immutable commit `5f20e85f` because the 2026-11-29 amendment has no tag yet. The product team tags the amendment and the spec is re-pinned before PR-B merges | none |
| VI. No Silent Divergence | DIV-001 and DIV-002 recorded with proposed amendment wording and linked to the amendment PR [vtex-cx-experience-specs#44](https://github.com/vtex/vtex-cx-experience-specs/pull/44). PR-B is opened only after the content and repository URL of #44 are verified, and merges only after #44 is approved and tagged | none |
| VII. Conventional Commits | `feat:`/`test:`/`docs:` atomic commits, descriptions of at most 50 characters | none |
| VIII. Release Changelog | `1.85.0` entry (`1.84.0` is the latest), including the narrowed meaning of both global flags | none |
| IX. Never Trust the Client | Signature or router token checked before any gate I/O; key read only from the DB; channel resolved server-side; a test proves an invalid signature causes no read and no cleanup | none |
| X. Fail Gracefully | Explicit timeouts on every new call: 2 s DB read; 10 s cleanup budget covering the DB delete and every Redis call (`Pool.GetContext`, `redis.DoWithTimeout`). Read failure falls back to disabled; cleanup failures do not fail the request. The lock, DB delete and Redis DEL do not need to succeed together: each step is idempotent, and leftovers are never read while disabled and expire within 24 h | none |
| XII. Stateless, Peak-Sized Services | Peak declared (service-wide series, since Istio has no path label, as in specs 005–009); delete batched and index-served; SCAN bounded per round trip; new Redis key scoped by channel UUID with a TTL; disable correctness no longer depends on the in-process cache | none |
| XIII. Diagnosable Errors | `wac_routing_cleanup_failed` carries `project_uuid`, `channel_uuid` and the request's message UUID or external ID when it has one. No other new line reaches Sentry | Pending constitution amendment. A cleanup applies to the whole channel and runs before any contact is resolved, so it never has a contact UUID, and cleanups triggered by standby or `messaging_handovers` have no correlation identifier. A spec cannot grant this exception; the proposed exception for channel-wide operations (wording under Divergences) must be merged into the constitution before PR-B merges |
| XIV. Tests Exercise Flows | Flow tests through the signed webhook and the handler's `Send` for every gated path, key true and false, flag on and off, disable transition, failure paths and the invalid-signature refusal; `RunChannelSendTestCases` keeps covering the send flow | none |
| XV. Explicit Over Clever | Named constants for the config key, timeouts, lock prefix and TTL, SCAN count, batch size, event names; the cache eviction is named in the method (`Refresh…`) | none |
| XVI. Contained Changes | Only the spec 006 points on WAC, the two backend methods and their tests; non-WAC branches untouched | none |
| XVIII. Proportional Design | Two `Backend` methods, each with a concrete caller; no new `COURIER_*` flag; the key name has one constant, `courier.ConfigWAConversationRoutingEnabled`, used by the handler, the mock and (as a bound parameter) the rapidpro query | none |
| XIX. Verification Integrity | The gate is tested through real entry points; the fresh read and the delete are tested against real Postgres; Redis is real | none |
| XX. Explicit, Scoped Authorization | Every new read and delete is filtered by channel UUID in `backends/rapidpro/` | none |
| XXI. Backward-Compatible Data Evolution | No schema change; Redis formats unchanged; the previous courier runs against the same data | none |

## Implementation Decisions

- **D1, immediate disable**: a cached `false`/absent key is trusted (no I/O). A cached `true` is confirmed by one fresh read per request (webhook or send), and that value is passed to every spec 006 point of the request. On send it is read once at the start of `sendCloudAPIWhatsappMsg` and reused for the `131070` handling. A read error means disabled. Enabling may take up to `localTTL` to reach every pod.
- **D2, discard on disable**: a fresh `false` under a cached `true` is a detected disable. The pod takes the `wac:routing_cleanup:{channel_uuid}` lock, deletes the channel's pending `wa_conversation_handover` rows, deletes `wac:thread_owner:{channel_uuid}:*`, and evicts the channel from the local caches. On `field=messages` this completes before `WriteMsg`. The residual cases under Failure Handling are accepted, and dedup keys are not part of the cleanup.
- **D3**: both global flags stay ON in production as kill switches; not removed.
- **D4, logging**: skips on non-enabled channels log DEBUG for messages and send; INFO for standby and handovers on non-enabled channels and for the cleanup; never URN or text.
- **D5, lazy gate**: the key is resolved on the first spec 006 point a request reaches, not on every request, so statuses-only webhooks on enabled channels add no read.
- **D6, JSON boolean only**: the fresh read compares with `'true'::jsonb`, matching `BoolConfigForKey`. The string `"true"` does not enable, so cached and fresh values cannot disagree on type. `config::jsonb` is needed because `channels_channel.config` is a text column.
- **D7, eviction instead of in-place update**: `RefreshWACRoutingEnabled` evicts the UUID, address and router-token cache entries when it returns `false`; the next lookup reloads the channel. Eviction lives in the backend because the caches are private to `backends/rapidpro`.
- **D8, read failure is not a disable**: no cleanup and no eviction on error; only that request runs as disabled.
- **D9, synchronous bounded cleanup**: DB first (it matters for Mailroom), then Redis; total budget `wacRoutingCleanupTimeout` = 10 s, which bounds the DB delete through its context and every Redis call through `Pool.GetContext` and `redis.DoWithTimeout` with the remaining time; lock TTL 60 s, which exceeds that budget, and the lock is not released; the lock is fail-open on a Redis error. Constants: `wacRoutingCleanupLockTTL`, `wacRoutingCleanupTimeout`, `wacRoutingCleanupScanCount` (1000), `waHandoverPendingDeleteBatch` (1000), `wacRoutingReadTimeout` (2 s), `wacRoutingProjectLookupTimeout` (2 s, D16).
- **D10, global flag before key**: on standby and send the flag is checked first, so the key is never read when the kill switch is off.
- **D11, non-enabled handovers take the existing non-WAC branch** (pre-006 behavior, chosen by the tech lead on 2026-12-10 over full discard). Response strings follow that branch. One known difference from the 2026-09 code: `control_taken` with an invalid sender returns 400 instead of 200. Meta always sends the sender.
- **D12, response strings unchanged**: standby on a non-enabled channel returns `ignoring standby webhook` whether the cause is the flag or the key; the log `reason`/`path` tells them apart.
- **D13, redis owner cleanup in the handler package**: `facebookapp` owns the `wac:thread_owner` key format, so SCAN/DEL stays there; the backend only gets the DB delete.
- **D14, cleanup continues after a failing step** (confirmed by the tech lead on 2026-12-10): when a step fails, every later step that does not depend on its success still runs, and the failure is logged as `wac_routing_cleanup_failed` with its `step` (Observability, D16). The dependencies are:
  - a lock error proceeds without the lock, because neither delete needs it. "Not acquired" is not a failure: another pod holds the lock, so this pod stops;
  - a DB delete error still runs the Redis step, because the two stores are independent;
  - inside the Redis step, a failed `DEL` still lets the scan continue, because the next `SCAN` only needs the cursor already returned. A failed connection or `SCAN` ends the step, because the next `SCAN` needs its cursor;
  - the summary `wac_routing_cleanup` depends on the DB and Redis steps both succeeding, so it means "this channel is clean".

  Each step is idempotent, so stopping early would only leave more stale state.
- **D15, one constant for the key name**: `courier.ConfigWAConversationRoutingEnabled` in the root `channel.go`, next to the other channel config keys. The handler and `MockBackend` read it with `BoolConfigForKey`; the rapidpro query binds it as a parameter instead of repeating the literal.
- **D16, project identifier on cleanup errors**: when a cleanup step fails, the gate looks up the project once with `Backend.GetProjectUUIDFromChannelUUID` under its own `wacRoutingProjectLookupTimeout` (2 s, derived from the request context, not the cleanup context, which may already be exhausted) and adds `project_uuid` to every `wac_routing_cleanup_failed` line of that cleanup. A lookup failure adds `project_lookup_error` instead. The lookup runs only on failure, so a successful cleanup costs no extra query. The correlation identifier is passed by the caller of the gate: `msg_uuid` on sends, the first message's `external_id` on `field=messages`, none on standby and `messaging_handovers`.

## Divergences

- **DIV-001 — fresh read for enabled channels vs. "zero I/O adicional por mensagem".** The 022 architecture's Binding NFR row "Gate por canal no courier: Zero I/O adicional por mensagem (a chave vem do canal já carregado)", and AD-001's consequence "Nenhum I/O novo por mensagem", conflict with D1. D1 adds one indexed read per request on enabled channels to meet 006 NFR-006. The architecture's own Risks section suggests "leitura sem cache para esta chave" as a way to meet NFR-006. Proposed amendment of the 022 architecture before `arch-v1` is tagged:
  - Binding NFR: "zero I/O adicional para canais não habilitados; uma leitura por uuid por requisição para canais habilitados";
  - add D2 (discard on detected disable, lock, eviction) to AD-001;
  - mark the cache risk as resolved.

  Status: linked to [vtex-cx-experience-specs#44](https://github.com/vtex/vtex-cx-experience-specs/pull/44), awaiting approval and the `arch-v1` tag. Not yet verified: that #44 carries this amendment, and the repository URL (#44 is under `vtex/`, while the pins above use `weni-ai/`). Blocks: opening PR-B until both are verified, and merging PR-B until #44 is approved and tagged. Does not block planning, PR-A or PR-B development.
- **DIV-002 — `control_passed` with an AI summary on a non-enabled channel.** AD-001 says "Num canal sem a chave, o courier responde ao webhook e descarta o evento", and its consequences say `wa_conversation_handover` "deixa de ser preenchida para canais sem a chave". The Product Spec keeps, on every number, the pre-006 storage of the AI summary that comes with `control_passed`: 006 FR-002 ("exatamente o comportamento de hoje"), FR-033/BD-008 (retention of summaries on non-enabled numbers), and the Overview ("existe desde setembro de 2026 e vale para qualquer número"). Courier follows the Product Spec (D11). Proposed amendment of the 022 architecture before `arch-v1` is tagged:
  - AD-001: "num canal sem a chave, o courier mantém o comportamento anterior à 006: o `control_passed` com `conversation_context` grava o resumo, sem dono no Redis, sem deduplicação e sem mensagem sintética; os demais eventos da 006 são descartados";
  - adjust the AD-001 consequence and the AD-008 context to "a tabela deixa de receber linhas de `standby` e `field=messages` para canais sem a chave";
  - the `wac-channel-config.schema.json` description ("messaging_handovers processing") stays valid, since pre-006 summary storage is not a spec 006 behavior.

  Status: linked to [vtex-cx-experience-specs#44](https://github.com/vtex/vtex-cx-experience-specs/pull/44), awaiting approval and the `arch-v1` tag. Not yet verified: that #44 carries this amendment, and the repository URL (#44 is under `vtex/`, while the pins above use `weni-ai/`). Blocks: opening PR-B until both are verified, and merging PR-B until #44 is approved and tagged. Does not block planning, PR-A or PR-B development.

### Constitution amendment required (not a product divergence)

Principle XIII requires the contact UUID and a correlation identifier on every error reported to Sentry, and Governance allows exceptions only in the constitution. The tech lead chose on 2026-12-10 to keep cleanup failures at ERROR and amend the constitution. Proposed text for Principle XIII, through `/speckit-constitution` in its own pull request:

> **Documented exception — channel-wide operations:** an error from an operation that applies to a whole channel and runs before any contact is resolved (for example, discarding a channel's routing state when it is disabled) MAY omit the contact UUID, and MAY omit the correlation identifier when the triggering request carries none. It MUST still carry the project identifier and the channel UUID, plus the message UUID or external ID whenever the request has one, and the engineering spec MUST name the operation.

Status: to be raised. Blocks: merge of PR-B, not development.
