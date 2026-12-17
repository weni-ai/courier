# Research: Per-Channel Gate for WhatsApp Conversation Routing (WAC)

Phase 0 of [plan.md](./plan.md). The spec left no `NEEDS CLARIFICATION`. This file resolves the implementation unknowns the plan depends on, read from `main@719ca333`.

## R1 — Where the per-request gate lives and how it is shared

- **Decision**: `wacRoutingGate` (new `handlers/facebookapp/wa_routing_gate.go`) holds the channel, the handler and a memoized result. `processCloudWhatsAppPayload` creates one per webhook and passes it by pointer to the messages branch, the standby branch and `processMessagingHandover` (new parameter). For `field=messages` the gate is evaluated once per change, where the pending context is resolved (`facebookapp.go` L1227, before the per-message loop), and only when the change has messages; the owner update (L1280) and the context persist (L1465) use that result. `sendCloudAPIWhatsappMsg` creates its own at the start and passes the resulting bool to `blockWACSendIfNotOwner` and to the five `failWACSendOnGraph131070` call sites (L3319, L3442, L3550, L3646, L3671), all inside that function.
- **Rationale**: one place resolves the key, and the memo guarantees at most one fresh read per request. `receiveDemoEvent` (L1042) also calls `processCloudWhatsAppPayload`; the gate returns `false` for any non-`WAC` channel type, so the demo path is unaffected.
- **Alternatives considered**: a value stored in `ctx` (hidden control flow, Principle XV); resolving the key inside each spec 006 helper (several reads per request).

## R2 — Fresh-read query and the type of `config`

- **Decision**: `SELECT COALESCE((config::jsonb) -> $2 = 'true'::jsonb, false) FROM channels_channel WHERE uuid = $1 AND is_active = true`, with `$2` bound to `courier.ConfigWAConversationRoutingEnabled` (R15), run with `GetContext` under `context.WithTimeout(ctx, wacRoutingReadTimeout)` (2 s). `sql.ErrNoRows` → `false, nil`.
- **Rationale**: `channels_channel.config` is a text column in Flows and in `schema.sql` (L23). Existing queries cast with `config::jsonb` (`channel.go` L353, L733). Comparing with `'true'::jsonb` gives the same answer as `DBChannel.BoolConfigForKey` (L687), which accepts only a JSON boolean. `uuid` is unique, so the read is a single index lookup.
- **Alternatives considered**: `(config::jsonb->>'…')::boolean`, which accepts the strings `"true"`/`"t"`, disagrees with the cached value and errors on other strings; using `backendTimeout` (20 s), which is too long for a hot-path read whose failure only means "disabled".

## R3 — Evicting the channel from the local caches

- **Decision**: when `RefreshWACRoutingEnabled` returns `false`, it calls `clearLocalChannel(channel.UUID())`, `clearLocalChannelByAddress(channel.ChannelAddress())` and, when `channel.StringConfigForKey("router_token", "")` is non-empty, `clearLocalChannelByAddressWithRouterToken(token)`. All three helpers already exist in `backends/rapidpro/channel.go`.
- **Rationale**: the sender loads channels by UUID (`backend.go` L51/L717 → `getChannel`), WAC webhooks by address or router token (`GetChannel`, `facebookapp.go` L921–925). All three caches can hold the stale `*DBChannel`. The router-token query reads `config->>'router_token'` (L353), so that is the key name.
- **Alternatives considered**: mutating the shared `*DBChannel` config (data race across goroutines); evicting only the cache the current request used (the other two would keep serving `true`, costing an extra fresh read and a cleanup attempt each until `localTTL`).

## R4 — Redis client limits for the cleanup

- **Finding**: `github.com/gomodule/redigo v2.0.0+incompatible` (`go.mod` L17) supports bounded calls: `Pool.GetContext(ctx)` (`redis/pool17.go` L29) returns an error when the context ends before a connection is free, and `redis.DoWithTimeout(conn, timeout, cmd, args...)` (`redis/redis.go` L100) overrides the read timeout of one command. Pooled connections implement `ConnWithTimeout` (`activeConn.DoWithTimeout`, `redis/pool.go` L450). The production pool (`backends/rapidpro/backend.go` L788–813) is `MaxActive 8`, `Wait: true`, and its `Dial` sets no read/write timeouts, so `Get()` plus `Do` (what existing courier code uses) can wait with no limit. No courier code uses `SCAN` today.
- **Decision**: every Redis call of the cleanup is bounded by the cleanup context (`wacRoutingCleanupTimeout` = 10 s):
  - each connection comes from `pool.GetContext(cctx)`, so the wait for one of the 8 connections ends with the context;
  - each command (`SET … NX EX`, `SCAN`, `DEL`) runs through `redis.DoWithTimeout(conn, remaining, …)`, where `remaining` is the time left until the context deadline; when nothing is left, the step stops with an error before sending the command (a zero timeout would mean "no timeout");
  - the SCAN loop takes a connection per iteration and closes it right after that iteration's `SCAN` and `DEL`, so a long scan never holds one connection for the whole run. `SCAN cursor MATCH wac:thread_owner:{uuid}:* COUNT 1000`, then `DEL` of the returned keys when the batch is non-empty; the loop ends when the cursor returns to `0`.

  A timeout or error logs `wac_routing_cleanup_failed` with the failing `step`.
- **Rationale**: Principle X requires explicit timeouts on every call to Redis, and these two APIs give them without changing the shared pool, which would touch every Redis caller (Principle XVI). `DoWithTimeout` bounds the read; the write of a small command goes to the socket buffer and has no deadline, as with every other courier call. Leftover keys are harmless: they are never read while disabled, and they expire within 24 h.
- **Alternatives considered**: adding `DialReadTimeout`/`DialWriteTimeout` to the pool (a global change to every Redis caller; a separate change if wanted); checking the deadline only between iterations (a single blocked call would still wait with no limit); `UNLINK` instead of `DEL` (availability depends on the Valkey/Redis version in production, which this repo does not pin; batches of at most 1000 small hashes are cheap to `DEL`).

## R5 — Batched delete of pending rows

- **Decision**: `DeletePendingWAConversationHandovers(ctx, uuid)` calls an internal `deletePendingWAConversationHandovers(ctx, db, uuid, batchSize)` with `waHandoverPendingDeleteBatch` (1000). It loops `DELETE … WHERE id IN (SELECT h.id … LIMIT $2)` while `RowsAffected == batchSize` and the context is alive, and returns the total.
- **Rationale**: bounded statements (Principle XII); the subquery uses `uq_wa_conv_handover_pending (channel_id, contact_id) WHERE consumed_on IS NULL`. Because the internal function takes the batch size, the suite can test several batches with a few rows.
- **Alternatives considered**: one unbounded `DELETE` (a large campaign can leave tens of thousands of pending rows); `DELETE … USING channels_channel` without `LIMIT` (same issue).

## R6 — Lock semantics

- **Decision**: `SET wac:routing_cleanup:{uuid} 1 NX EX 60` in `acquireWACRoutingCleanupLock(ctx, pool, uuid) (bool, error)`, bounded as in R4. The lock is never released explicitly. A Redis error or timeout logs ERROR `wac_routing_cleanup_failed step=lock` and the cleanup proceeds.
- **Rationale**: the cleanup is idempotent, so the lock only prevents concurrent runs. A 60 s TTL exceeds the 10 s budget, so a slow run is never overlapped by a second one.
- **Alternatives considered**: releasing the lock at the end (every pod that detects the disable later would rerun the full scan); `TTL = localTTL` (a disable, re-enable and disable within 5 min would skip the second cleanup).

## R7 — Test seams

- **Decision**: package-level function vars in `wa_routing_gate.go`, `wacRoutingCleanupLock`, `wacRoutingDeleteOwnerKeys` and `wacRoutingDeleteOwnerKeyBatch` (one `DEL` batch, to prove the scan continues after a `DEL` failure, R16), defaulting to the real implementations and restored with `t.Cleanup`. This follows the `wacHandoverClaimSeen` precedent (`wa_handover_message.go` L42). They exist only to inject Redis failures at one step. Closing the pool cannot do that, because earlier steps such as `applyWACThreadOwner` would fail first.
- **Rationale**: Principle XIX allows stubbing only at the failure boundary; the success paths run against the real Redis of `NewMockBackend`.

## R8 — `MockBackend` changes

- **Decision** (`test.go`):
  - `RefreshWACRoutingEnabled(ctx, ch)` records `wac_routing_read` in `backendCalls` and increments `wacRoutingReadCalls`. It returns `wacRoutingReadErr` when set, then `wacRoutingFresh[uuid]` when overridden, else `ch.BoolConfigForKey(ConfigWAConversationRoutingEnabled, false)`. New helpers: `SetWACRoutingFresh(uuid, bool)`, `SetErrorOnWACRoutingRead(bool)`, `WACRoutingReadCalls()`.
  - `DeletePendingWAConversationHandovers(ctx, uuid)` records `wa_handover_delete` and returns `errorOnWAPendingDelete` when set. Otherwise it sets to `false` every entry of `pendingWAHandovers` whose key starts with `uuid|` and returns the count. New helpers: `SetErrorOnWAPendingDelete(bool)` and `PendingWAHandover(uuid, urn) bool`, which reads the map.
- **Rationale**: the mock already models pending rows as `pendingWAHandovers` keyed `channel|identity` (`test.go` ~L470) and orders writes in `backendCalls`. The handler tests can therefore assert "delete before msg" with `BackendCalls()`.

## R9 — Asserting DEBUG logs

- **Finding**: `handlers.CaptureLogs` registers a hook for all levels (`handlers/test.go` L249–261), but logrus v1.4.2 never fires entries below the logger level, which defaults to Info.
- **Decision**: tests that assert `wac_routing_not_enabled` at DEBUG call `prev := logrus.GetLevel(); logrus.SetLevel(logrus.DebugLevel); t.Cleanup(func() { logrus.SetLevel(prev) })`. The package tests do not use `t.Parallel`.

## R10 — Test fixtures for enabled and non-enabled channels

- **Finding**: 61 WAC fixtures use `"phone_number_id": "12345"`, the address of `testChannelsWAC[0]` (`facebookapp_test.go` L54), and the spec 005–009 tests expect spec 006 behavior on that channel.
- **Decision**: `testChannelsWAC[0]` gains `"wa_conversation_routing_enabled": true`, so the spec 005–009 tests keep passing unchanged. Two other WAC test channels exercise spec 006 and get the key too: `handoverMsgChannel` (`wa_handover_message_test.go` L34) and the second channel of the standby "dedup key is per channel" subtest (`facebookapp_test.go` L838). The other WAC test channels (`ChannelWAC` for `SendTestCasesWAC`, the forward and failed-status fixtures) assert no spec 006 behavior and stay without the key. A new `testChannelWACNotEnabled` (new UUID, address `"67890"`, no key) and a second enabled `testChannelWACEnabledOther` (address `"54321"`, for isolation tests) are added to the mock backend only by the new tests. The helper `wacFixtureFor(path, address string) string` rewrites `"phone_number_id": "12345"` in a fixture, so no fixture file is duplicated. Global flags stay as each existing test sets them; the new matrices set them explicitly.
- **Rationale**: least churn. The spec's Test Strategy is updated to match: the enabled channel is the existing one.
- **Alternatives considered**: enabling a new second channel and moving every spec 005–009 test to it (rewrites dozens of cases with no extra coverage); duplicating fixtures (adds files that must stay in sync).

## R11 — `failWACSendOnGraph131070` signature

- **Decision**: the signature becomes `failWACSendOnGraph131070(msg, status, resp, blockOn bool)`, and the internal `EnableWACSendOwnershipBlock` read (L138) is replaced by `if !blockOn`. The direct unit test (`wa_thread_owner_test.go` L236–250) passes `true`.
- **Rationale**: the effective gate (flag AND key) is resolved once per send and reused after the Graph call (spec D1).

## R12 — Pull request size (Principle I)

- **Estimate**: about 350 lines of production code (gate about 180, handler edits about 60, backend about 90, interface and mock about 80), 900–1,100 lines of tests, and about 900 lines of `specs/014-*` documents. That is close to the 2,000-line limit.
- **Decision**: two sequential PRs, each leaving `main` green.
  - **PR-A**: `specs/014-*`, the two `Backend` methods (interface, rapidpro, mock) and the backend suite. No behavior change, because nothing calls the methods yet.
  - **PR-B**: gate, handler gating, flow tests and changelog.
  - Measure each with the Principle I `git diff --shortstat` command before opening it.

## R13 — Release version

- **Decision**: `1.85.0` in `WENI-CHANGELOG.md` (latest is `1.84.0`). A minor bump: the behavior change on channels without the key is announced, with the enable-before-deploy path from the spec.

## R14 — Divergence status at planning time

- **Finding**: DIV-001 and DIV-002 (spec Divergences) have proposed amendment wording, but no amendment exists yet in `vtex-cx-experience-specs`. `022-wa-multipartner-connect/arch-v1` is untagged, and the architecture is still Draft.
- **Decision**: planning and implementation proceed. PR-A can merge, because it adds dormant backend methods and changes no behavior. PR-B carries the divergent behavior (fresh read and the non-enabled handover path). Principle VI requires the amendment to be raised and linked, not only proposed, so the amendment PR in `vtex-cx-experience-specs` must exist and be linked from the spec's Divergences before PR-B is opened; PR-B merges only after the amendment is approved and tagged and the spec is re-pinned. See the Divergence Gate in [plan.md](./plan.md).
- **Update (2026-12-10)**: the tech lead gave [vtex-cx-experience-specs#44](https://github.com/vtex/vtex-cx-experience-specs/pull/44) as the amendment, and it is linked from DIV-001 and DIV-002. Its content and its repository URL (`vtex/` here, `weni-ai/` in the pins) have not been verified; both are checked in T031, before PR-B is opened.

## R15 — One source for the config key name

- **Finding**: the key name would otherwise appear in the rapidpro query, in the handler and in `MockBackend`. Principle XVIII requires one source of truth for each encoded decision. Shared channel config keys already live in the root package (`channel.go`, for example `ConfigAuthToken = "auth_token"` at L18).
- **Decision**: add `ConfigWAConversationRoutingEnabled = "wa_conversation_routing_enabled"` to the config key constants in the root `channel.go`. The handler gate and `MockBackend` read it through `BoolConfigForKey(courier.ConfigWAConversationRoutingEnabled, false)`, and the rapidpro query binds it as a parameter (`(config::jsonb) -> $2`), so no other literal of the key exists in production code. Test fixtures may keep the literal in their config maps, as they do for other keys.
- **Alternatives considered**: a constant in each package (three sources); a literal in the SQL text (a fourth copy that a rename would miss).

## R16 — Cleanup continues after a failing step

- **Decision** (confirmed by the tech lead on 2026-12-10): the cleanup steps run in order (lock, DB delete, Redis SCAN/DEL), and a failing step does not stop a later step that does not depend on its success. A lock error proceeds without the lock (R6), and a DB delete error still runs the Redis step. Inside the Redis step, a `DEL` error lets the scan continue from the cursor already returned; a connection or `SCAN` error ends the step, because the next `SCAN` needs its cursor. Each failing step logs one ERROR `wac_routing_cleanup_failed` with its `step` and its first error. The summary INFO `wac_routing_cleanup` (counts and duration) is logged only when the DB and Redis steps both succeed.
- **Rationale**: the two stores are independent and each step is idempotent, so stopping early would only leave more stale state. Logging the summary only on full success keeps `wac_routing_cleanup` a reliable "channel is clean" signal for operators; a partial run is visible through the ERROR lines.
- **Alternatives considered**: stopping at the first failure (leaves owner keys that a re-enable would read, for no benefit); always logging the summary with partial counts (operators would have to correlate it with the ERROR lines to know whether the channel is clean).

## R17 — Sentry context on cleanup errors

- **Finding**: `cmd/courier/main.go` L104 sends ERROR entries to Sentry, so `wac_routing_cleanup_failed` falls under Principle XIII (project, channel, contact and correlation identifiers). `courier.Channel` exposes no org or project; `Backend.GetProjectUUIDFromChannelUUID` (`backend.go` L177, rapidpro `backend.go` L1115) returns it with one query, and `MockBackend` returns a fixed UUID (`test.go` L858). The channel-log UUID is not in the request context. At the gate, `field=messages` has the messages' `external_id`, sends have the message UUID, the standby body is still raw JSON (parsed later in `processWACStandby`), and handover events carry no message ID.
- **Decision** (tech lead, 2026-12-10): keep cleanup failures at ERROR. On the first failing step of a cleanup, look up the project once under `wacRoutingProjectLookupTimeout` (2 s, from the request context) and add `project_uuid` to every failure line of that cleanup; a lookup error adds `project_lookup_error`. The caller passes the correlation fields to `enabled(ctx, path, correlation)`: `msg_uuid` on sends, `external_id` of the change's first message on `field=messages`, nil elsewhere; the gate adds them to its own lines. The missing contact UUID (always) and correlation ID (standby, handovers) are covered by a constitution amendment proposed in the spec, raised through `/speckit-constitution`.
- **Alternatives considered**: logging failures at WARN so they skip Sentry (loses the alert for a failure that leaves stale state); resolving a contact or parsing the standby body early just to label the line (hot-path work for a once-per-disable error); looking up the project on every cleanup (an extra query when nothing failed).

