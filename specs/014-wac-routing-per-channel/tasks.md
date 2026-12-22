---

description: "Task list for the per-channel gate for WhatsApp Conversation Routing (WAC)"
---

# Tasks: Per-Channel Gate for WhatsApp Conversation Routing (WAC)

**Input**: Design documents from `/specs/014-wac-routing-per-channel/`

**Prerequisites**: [plan.md](./plan.md), [spec.md](./spec.md), [research.md](./research.md), [data-model.md](./data-model.md), [contracts/wac-routing-gate.md](./contracts/wac-routing-gate.md), [quickstart.md](./quickstart.md)

**Tests**: required. The spec's Test Strategy lists every test below, and constitution Principle XIV requires flow tests. Within each phase, write the tests first and confirm they fail (or do not compile) before the implementation tasks.

**Organization**: the spec is an Engineering Spec without numbered user stories. The stories below are derived from its Test Strategy and map to the inherited 006 requirements:

- **US1 (P1, MVP)**: only WAC channels with `wa_conversation_routing_enabled: true` run spec 006; every other WAC channel behaves as before spec 006, and the global flags stay kill switches (006 FR-001, FR-002, Journey 1 scenarios 1, 2, 5; spec D1, D3, D5, D10, D11, D12).
- **US2 (P1)**: disabling a channel applies to the first event after it and discards the channel's owner state and pending context; a re-enable starts from "no information" (006 FR-003, NFR-006, Journey 1 scenarios 3, 8; spec D2, D7, D8, D9, D13).

**Pull requests** (plan Delivery Sequence, research R12): Phase 2 is **PR-A** (dormant backend methods plus the `specs/014-*` documents). Phases 3–5 are **PR-B**. External items gate only PR-B, never PR-A or any implementation work (plan Divergence Gate):
- opening PR-B (T031) waits for the content of [vtex-cx-experience-specs#44](https://github.com/vtex/vtex-cx-experience-specs/pull/44) and its repository URL to be verified (both still unverified), and for the constitution amendment PR to be raised;
- merging PR-B (T032) waits for #44 to be approved and tagged, the 006 amendment to be tagged, the spec to be re-pinned, and the constitution amendment to be merged.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (different files, no dependency on an incomplete task)
- **[Story]**: US1 or US2
- Paths are relative to the repository root (`courier/`)

---

## Phase 1: Setup

**Purpose**: confirm a green baseline before any change.

- [X] T001 On branch `014-wac-routing-per-channel`, with Postgres and Redis up as in `.github/workflows/ci.yml` (see [quickstart.md](./quickstart.md) Prerequisites), run `go test -p=1 ./...` from the repository root and confirm it passes. If anything fails before this feature's changes, record it in the Notes section at the end of `specs/014-wac-routing-per-channel/tasks.md` so later failures can be told apart

---

## Phase 2: Foundational — PR-A (backend methods, no behavior change)

**Purpose**: the two `courier.Backend` methods both stories call. Nothing calls them yet, so PR-A changes no behavior and can merge before the amendments (research R14).

**⚠️ CRITICAL**: US1 and US2 call these methods; finish this phase first.

### Tests for the backend methods (write first)

- [X] T002 [P] Add `func (ts *BackendTestSuite) TestRefreshWACRoutingEnabled()` to `backends/rapidpro/backend_test.go`. Insert test channels with `INSERT` statements (as other suite tests do) and assert, per the data-model rule "JSON `true` enables. JSON `false`, absence, `null`, any non-boolean value, or `NULL`/invalid config means not enabled (invalid JSON is reported as a read error and treated as not enabled)":
  - config `{"wa_conversation_routing_enabled": true}` → `true, nil`;
  - key absent, `false`, `null`, the string `"true"`, and `NULL` config → `false, nil`;
  - `is_active = false` and an unknown UUID → `false, nil`;
  - config text that is not valid JSON → non-nil error;
  - after a `false` result, the channel is gone from `channelCache` (by UUID), `channelByAddressCache` (by address) and `channelByAddressWithRouterTokenCache` (by its `router_token` config value); load the channel through `getChannel`, `GetChannelByAddress` and `GetChannelByAddressWithRouterToken` first so all three entries exist;
  - after a `true` result, all three entries are still present.
- [X] T003 [P] Add `func (ts *BackendTestSuite) TestDeletePendingWAConversationHandovers()` to `backends/rapidpro/wa_conversation_handover_test.go`, reusing the row helpers already in that file:
  - seed pending rows (`consumed_on IS NULL`) for three contacts on channel A, one consumed row on channel A, and one pending row on channel B;
  - `DeletePendingWAConversationHandovers(ctx, channelA)` returns `3`; the consumed row on A and the pending row on B remain;
  - calling it again returns `0` (idempotent);
  - call the internal `deletePendingWAConversationHandovers(ctx, ts.b.db, channelA, 2)` on five pending rows and assert it returns `5` (more than one batch, research R5).

### Implementation for the backend methods

- [X] T004 Add `ConfigWAConversationRoutingEnabled = "wa_conversation_routing_enabled"` to the channel config key constants in the root `channel.go` (next to `ConfigAuthToken`, L18) with a doc comment saying it is written by weni-integrations-engine and only a JSON boolean `true` enables (research R15); it is the only literal of the key in production code. Add to the `courier.Backend` interface in `backend.go`, right after `HasPendingWAConversationHandover` (L98–100), the two methods with the doc comments from [contracts/wac-routing-gate.md](./contracts/wac-routing-gate.md) §1: `RefreshWACRoutingEnabled(ctx context.Context, channel Channel) (bool, error)` and `DeletePendingWAConversationHandovers(ctx context.Context, channelUUID ChannelUUID) (int64, error)`. In the same commit, implement both in `MockBackend` in `test.go` (research R8):
  - new fields next to `pendingWAHandovers` (L46–49): `wacRoutingFresh map[ChannelUUID]bool`, `errorOnWACRoutingRead bool`, `wacRoutingReadCalls int`, `errorOnWAPendingDelete bool`;
  - `RefreshWACRoutingEnabled`: under the mutex, append `"wac_routing_read"` to `backendCalls`, increment `wacRoutingReadCalls`; return an error when `errorOnWACRoutingRead`; otherwise the override in `wacRoutingFresh[channel.UUID()]` when present; otherwise `channel.BoolConfigForKey(ConfigWAConversationRoutingEnabled, false)`;
  - `DeletePendingWAConversationHandovers`: append `"wa_handover_delete"` to `backendCalls`; return an error when `errorOnWAPendingDelete`; otherwise set to `false` every `pendingWAHandovers` entry whose key starts with `string(channelUUID) + "|"` and was `true`, and return how many changed (check the key format in `pendingWAHandoverKey`);
  - helpers with doc comments, following the existing `SetErrorOnWAPendingCheck`/`PendingCheckCalls` style: `SetWACRoutingFresh(uuid ChannelUUID, enabled bool)`, `SetErrorOnWACRoutingRead(shouldError bool)`, `WACRoutingReadCalls() int`, `SetErrorOnWAPendingDelete(shouldError bool)`, `PendingWAHandover(channelUUID ChannelUUID, urn urns.URN) bool`.
  The rapidpro backend must compile in the same commit, so do T005 and T006 before committing.
- [X] T005 Implement `func (b *backend) RefreshWACRoutingEnabled(ctx context.Context, channel courier.Channel) (bool, error)` in `backends/rapidpro/channel.go` (research R2, R3):
  - named constant `wacRoutingReadTimeout = 2 * time.Second`;
  - query `SELECT COALESCE((config::jsonb) -> $2 = 'true'::jsonb, false) FROM channels_channel WHERE uuid = $1 AND is_active = true`, binding `$2` to `courier.ConfigWAConversationRoutingEnabled` (no key literal in the SQL, research R15), with `b.db.GetContext` under `context.WithTimeout(ctx, wacRoutingReadTimeout)`; `sql.ErrNoRows` → `false, nil`; any other error → `false, err` with no eviction;
  - on a `false` result: `clearLocalChannel(channel.UUID())`, `clearLocalChannelByAddress(channel.ChannelAddress())`, and when `channel.StringConfigForKey("router_token", "")` is non-empty, `clearLocalChannelByAddressWithRouterToken(token)`;
  - comment only the constraint the code cannot show: the cached `*DBChannel` is shared across goroutines and caches, so it is evicted, never mutated.
  Run T002 until it passes.
- [X] T006 Implement `DeletePendingWAConversationHandovers` in `backends/rapidpro/wa_conversation_handover.go` (research R5): named constant `waHandoverPendingDeleteBatch = 1000`; the public method calls an internal `deletePendingWAConversationHandovers(ctx context.Context, db *sqlx.DB, channelUUID courier.ChannelUUID, batchSize int) (int64, error)` that repeats `DELETE FROM wa_conversation_handover WHERE id IN (SELECT h.id FROM wa_conversation_handover h JOIN channels_channel ch ON ch.id = h.channel_id WHERE ch.uuid = $1 AND h.consumed_on IS NULL LIMIT $2)` with `ExecContext`, adds `RowsAffected` to a total, and stops when a batch affects fewer than `batchSize` rows, on error (returning the total so far and the error), or when `ctx.Err() != nil`. The method uses the caller's context and adds no timeout of its own. Run T003 until it passes
- [ ] T007 Run `go test -p=1 ./backends/rapidpro/ -run 'TestMsgSuite' -testify.m 'TestRefreshWACRoutingEnabled|TestDeletePendingWAConversationHandovers'` and then `go test -p=1 ./...`; both must pass. Commit as `feat: add backend methods for the WAC routing gate` plus `docs: add spec 014 WAC routing per channel` for `specs/014-wac-routing-per-channel/`. Measure with the Principle I `git diff --shortstat` command (must stay below 2,000 lines) and open **PR-A** against `weni-ai/courier`, stating that the methods have no caller yet

**Checkpoint**: PR-A ready. The backend can read the key fresh and delete pending rows; no behavior has changed.

---

## Phase 3: User Story 1 — Only enabled WAC channels run spec 006 (Priority: P1) 🎯 MVP

**Goal**: on a WAC channel without `wa_conversation_routing_enabled: true`, messages, standby, `messaging_handovers` and sends behave as before spec 006; on an enabled channel spec 006 runs as today; standby and the send block / `131070` handling also need their global flag.

**Independent Test**: `go test -p=1 ./handlers/facebookapp/ -run 'TestWACRouting(Gate|NotEnabled|FlagMatrix|TwoChannels|ReadCounts)'` passes, and every existing spec 005–009 test passes unchanged on the enabled `testChannelsWAC[0]`.

### Fixtures (first PR-B step)

- [X] T008 [US1] Update the test fixtures (research R10):
  - in `handlers/facebookapp/facebookapp_test.go`, add `"wa_conversation_routing_enabled": true` to the config of `testChannelsWAC[0]` (L55) and to the `other` channel in the "dedup key is per channel" subtest (L838);
  - in `handlers/facebookapp/wa_handover_message_test.go`, add the same key to `handoverMsgChannel` (L34);
  - in `handlers/facebookapp/facebookapp_test.go`, next to `testChannelsWAC`, add `testChannelWACNotEnabled = courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c5700", "WAC", "67890", "", map[string]interface{}{courier.ConfigAuthToken: "a123", "webhook": ...same as testChannelsWAC[0]...})` with no routing key, and `testChannelWACEnabledOther` (UUID `8eb23e93-5ecb-45ba-b726-3b064e0c5701`, address `"54321"`, same config plus the key `true`) for the isolation tests;
  - add `func wacFixtureFor(path, address string) string` that reads the fixture with `courier.ReadFile` and replaces every `"phone_number_id": "12345"` with the given address (`strings.ReplaceAll`).
  Run `go test -p=1 ./handlers/facebookapp/`: it must pass, because nothing reads the key yet.

### Tests for User Story 1 (write first)

- [X] T009 [P] [US1] Create `handlers/facebookapp/wa_routing_gate_test.go` with `TestWACRoutingGate`, calling `newWACRoutingGate(h, channel).enabled(ctx, wacRoutingPathMessages, nil)` directly against a `MockBackend`:
  - non-`WAC` channel (an `FBA` mock channel) → `false`, `WACRoutingReadCalls() == 0`;
  - `testChannelWACNotEnabled` → `false`, 0 reads;
  - `testChannelsWAC[0]` → `true`, exactly 1 read; a second `enabled` call on the same gate → still `true`, still 1 read (memoized);
  - `SetErrorOnWACRoutingRead(true)` → `false`, 1 read, a WARN entry with `event = wac_routing_read_failed`, `channel_uuid`, `path`, `error`, and no `wa_handover_delete` in `BackendCalls()`; called with `logrus.Fields{"msg_uuid": ...}`, the WARN entry also carries `msg_uuid`;
  - `SetWACRoutingFresh(uuid, false)` on `testChannelsWAC[0]` → `false` and an INFO `wac_routing_disable_detected` entry (cleanup is asserted in US2).
- [X] T010 [US1] Create `handlers/facebookapp/wa_routing_flow_test.go` with `TestWACRoutingNotEnabled`: signed webhooks (`addValidSignatureWAC`) to `/c/wac/receive` using `wacFixtureFor(..., "67890")`, on a server with `testChannelWACNotEnabled` and both flags ON. Assert each row of the spec's "006 FR-002" Test Strategy row:
  - `field=messages` with a summary in `conversation_context`: message written (`"msg"` in `BackendCalls()`), no `wac:thread_owner:*` key for the channel, no `WAHandoverEvents()`;
  - `field=standby`: response `ignoring standby webhook`, status 200, 0 queued messages, 0 handover events, no Redis owner key, and the channel log body omitted (same assertion the existing standby tests use);
  - `control_passed` with a renderable summary: response `wa conversation handover persisted`, exactly 1 handover event, no owner key, no `wac:handover:seen:*` key, 0 queued messages;
  - `control_passed` without a summary: response `control_passed without conversation context`, nothing written;
  - `control_taken`: response `control_taken recorded`, no owner key;
  - send (through `handler.Send`, as in `TestSendWACThreadOwner` L1144–1180) with a seeded `not_owner` key: Graph stub hit once, status not `MsgFailed`;
  - send with Graph `400 {"error":{"code":131070,...}}`: status `MsgErrored`, no `FailedReasonOtherOwner`, the seeded owner key unchanged;
  - `WACRoutingReadCalls() == 0` across all of the above.
- [X] T011 [US1] Add `TestWACRoutingFlagMatrix` to `handlers/facebookapp/wa_routing_flow_test.go`: for standby and for send/`131070`, the matrix flag {on, off} × channel {`testChannelsWAC[0]`, `testChannelWACNotEnabled`}. Only flag on + enabled channel runs spec 006 (standby writes its context line and Redis `not_owner`; send with seeded `not_owner` is blocked with `FailedReasonOtherOwner`; `131070` ends `MsgFailed`). With the flag off, `WACRoutingReadCalls() == 0` for both channels (spec D10)
- [X] T012 [US1] Add `TestWACRoutingTwoChannels` to `handlers/facebookapp/wa_routing_flow_test.go` (006 Journey 1 scenarios 1 and 5): one server with `testChannelsWAC[0]` and `testChannelWACNotEnabled`; send the same `control_taken`, standby copy and outgoing message (same contact URN) to both. Assert the owner key and the blocked send exist only for the enabled channel; the other channel behaves as in T010
- [X] T013 [US1] Add `TestWACRoutingReadCounts` to `handlers/facebookapp/wa_routing_flow_test.go` (spec D1, D5): on `testChannelsWAC[0]`, exactly 1 `WACRoutingReadCalls()` for a messages webhook, for a fixture with two messages in one webhook (build it by duplicating the message object of the text fixture), for a standby webhook, for a `control_passed`, for one send, and for one send that gets a `131070` response; 0 for a statuses-only webhook. On `testChannelWACNotEnabled`, 0 for each

### Implementation for User Story 1

- [X] T014 [US1] Create `handlers/facebookapp/wa_routing_gate.go` (research R1, spec Flow "Gate resolution"):
  - constants: path values `wacRoutingPathMessages = "messages"`, `wacRoutingPathStandby = "standby"`, `wacRoutingPathHandovers = "messaging_handovers"`, `wacRoutingPathSend = "send"`; event names `wac_routing_not_enabled`, `wac_routing_read_failed`, `wac_routing_disable_detected`, `wac_routing_cleanup`, `wac_routing_cleanup_skipped`, `wac_routing_cleanup_failed`;
  - `type wacRoutingGate struct { h *handler; channel courier.Channel; resolved bool; value bool }` and `newWACRoutingGate(h *handler, channel courier.Channel) *wacRoutingGate`;
  - `func (g *wacRoutingGate) enabled(ctx context.Context, path string, correlation logrus.Fields) bool`, where `correlation` is the request's correlation identifier when it has one (`msg_uuid` on sends, `external_id` on `field=messages`, nil elsewhere; spec D16) and is added to every line the gate logs: return the memo when resolved; non-`WAC` type → `false` with no I/O; `!g.channel.BoolConfigForKey(courier.ConfigWAConversationRoutingEnabled, false)` → `false` with no I/O (the key name comes only from the root constant added in T004); otherwise `g.h.Backend().RefreshWACRoutingEnabled(ctx, g.channel)`: error → WARN `wac_routing_read_failed` (`event`, `channel_uuid`, `path`, `error`) and `false`, with a comment stating the constraint that a read failure is not a disable and must never trigger the cleanup (spec D8); `true` → `true`; `false` → INFO `wac_routing_disable_detected` (`event`, `channel_uuid`, `path`) and `false`. Memoize the result in every branch;
  - `func logWACRoutingNotEnabled(channel courier.Channel, path string, extra logrus.Fields)`: `event`, `channel_uuid`, `path` plus `extra`; DEBUG for `messages` and `send`, INFO for `standby` and `messaging_handovers` (spec D4). Never log URN, phone, contact name or text.
  Run T009 until it passes.
- [X] T015 [US1] In `handlers/facebookapp/facebookapp.go` `processCloudWhatsAppPayload` (L1124), create `gate := newWACRoutingGate(h, channel)` once at the top and pass it to the three branches below (T016–T018). `receiveDemoEvent` (L1042) also reaches this function; the gate returns `false` for its non-`WAC` channel type, so no change is needed there
- [X] T016 [US1] Gate `field=messages` in `handlers/facebookapp/facebookapp.go`:
  - at L1227, before `pendingHandoverContext := resolveWACMessagesPendingContext(...)`, compute `wacRoutingEnabled := false`; when `channel.ChannelType() == "WAC" && change.Field == "messages" && len(change.Value.Messages) > 0`, set it to `gate.enabled(ctx, wacRoutingPathMessages, logrus.Fields{"external_id": change.Value.Messages[0].ID})` and, when false, call `logWACRoutingNotEnabled(channel, wacRoutingPathMessages, nil)` once for the change;
  - when `wacRoutingEnabled` is false, leave `pendingHandoverContext` as the zero `wacMessagesPendingContext{}` instead of calling `resolveWACMessagesPendingContext`, so the persist at L1465–1473 is skipped;
  - replace the condition at L1280 (`channel.ChannelType() == "WAC" && change.Field == "messages"`) with `wacRoutingEnabled`;
  - `WriteMsg` at L1475 is unchanged. Evaluating the gate before the per-message loop guarantees that a cleanup triggered by a detected disable finishes before `WriteMsg` (spec D2).
- [X] T017 [US1] Gate `field=standby` in `handlers/facebookapp/facebookapp.go` L1155–1187: keep `courier.MarkChannelLogBodyOmitted(ctx)` and the existing `EnableWACStandbyContext` check first (spec D10). Right after the flag check, add: `if channel.ChannelType() == "WAC" && !gate.enabled(ctx, wacRoutingPathStandby, nil) { logWACRoutingNotEnabled(channel, wacRoutingPathStandby, nil); data = append(data, courier.NewInfoData("ignoring standby webhook")); continue }`. The response string stays `ignoring standby webhook` (spec D12). The non-`WAC` branch at L1170 is untouched
- [X] T018 [US1] Gate `messaging_handovers` in `handlers/facebookapp/wa_handover.go` `processMessagingHandover` (L387) and its caller `facebookapp.go` L1192 (spec D11):
  - add a `gate *wacRoutingGate` parameter after `channel` and pass `gate` at L1192;
  - after the sender is resolved (L405–408, validation unchanged), compute `wacRouting := channel.ChannelType() == "WAC" && gate.enabled(ctx, wacRoutingPathHandovers, nil)`; when the channel is `WAC` and `wacRouting` is false, call `logWACRoutingNotEnabled(channel, wacRoutingPathHandovers, logrus.Fields{"handover_type": value.Type})`;
  - replace `channel.ChannelType() == "WAC"` with `wacRouting` at L410 (Redis owner) and at L428 (`processWACControlPassed`), so a non-enabled WAC channel takes the existing pre-006 branch (L432–447). No other change in that branch.
- [X] T019 [US1] Gate the send path (spec D1, D10; research R11):
  - in `handlers/facebookapp/wa_thread_owner.go`, change `failWACSendOnGraph131070(msg courier.Msg, status courier.MsgStatus, resp *wacMTResponse) bool` (L137) to take a trailing `blockOn bool`, and replace the condition at L138 (`msg.Channel().ChannelType() != "WAC" || !h.Server().Config().EnableWACSendOwnershipBlock`) with `!blockOn`;
  - in `handlers/facebookapp/facebookapp.go` `sendCloudAPIWhatsappMsg` (L2946), at the top compute `blockOn := msg.Channel().ChannelType() == "WAC" && h.Server().Config().EnableWACSendOwnershipBlock && newWACRoutingGate(h, msg.Channel()).enabled(ctx, wacRoutingPathSend, logrus.Fields{"msg_uuid": msg.UUID()})` (flag before key, so the key is never read with the flag off); when the channel is `WAC`, the flag is on and `blockOn` is false, call `logWACRoutingNotEnabled(msg.Channel(), wacRoutingPathSend, logrus.Fields{"msg_uuid": msg.UUID()})`;
  - replace the condition at L2953 with `if blockOn {` around `blockWACSendIfNotOwner`;
  - pass `blockOn` at the five call sites L3319, L3442, L3550, L3646, L3671;
  - in `handlers/facebookapp/wa_thread_owner_test.go` `TestFailWACSendOnGraph131070RedisWrite` (L250), pass `true`.
- [X] T020 [US1] Run `go test -p=1 ./handlers/facebookapp/` and fix until T009–T013 and every existing test pass, including `TestReceiveWACHandover`, `TestReceiveWACThreadOwnerMessages`, `TestReceiveWACStandbyTranscript`, `TestReceiveWACStandbyContext`, `TestReceiveWACMessagesContext`, `TestSendWACThreadOwner`, `TestWACThreadOwner` and `TestWACHandoverMessageFlow`. Commit as `feat: gate WAC conversation routing per channel` and `test: cover the WAC routing gate per channel`

**Checkpoint**: US1 complete. Enabled channels keep spec 006, every other WAC channel behaves as before spec 006, and a detected disable already behaves as not enabled (without the cleanup yet).

---

## Phase 4: User Story 2 — Disable applies immediately and discards state (Priority: P1)

**Goal**: the first event after a disable runs as not enabled and, before that event's behavior runs, the pod deletes the channel's pending `wa_conversation_handover` rows and `wac:thread_owner:{channel_uuid}:*` keys under a lock; a later re-enable starts every contact from "no information".

**Independent Test**: `go test -p=1 ./handlers/facebookapp/ -run 'TestWACRouting(Cleanup|Disable)'` passes.

**Depends on**: US1 (the gate and its wiring). The cleanup is added to the gate's "fresh read `false`" branch.

### Tests for User Story 2 (write first)

- [X] T021 [US2] Add `TestWACRoutingCleanup` to `handlers/facebookapp/wa_routing_gate_test.go`, calling the gate directly with `SetWACRoutingFresh(testChannelsWAC[0].UUID(), false)`:
  - seed 1,500 owner keys for `testChannelsWAC[0]` (more than one `SCAN COUNT 1000` page) with `seedThreadOwner`, plus 2 owner keys for `testChannelWACEnabledOther`; seed pending rows with `SeedPendingWAConversationHandover` for 3 contacts on each channel;
  - after `enabled` returns `false`: no `wac:thread_owner:{uuid}:*` key remains for the disabled channel; the other channel's keys and pending rows remain (`PendingWAHandover`); the disabled channel's pending rows are gone; `BackendCalls()` has `wac_routing_read` before `wa_handover_delete`; INFO `wac_routing_cleanup` has `owner_keys_deleted = 1500`, `pending_rows_deleted = 3` and a `duration_ms` field;
  - lock key `wac:routing_cleanup:{uuid}` exists with `0 < TTL <= 60`; no entry of this successful cleanup carries `project_uuid` (the lookup runs only on failure);
  - a second gate on the same channel (mock still returns `false`) → INFO `wac_routing_cleanup_skipped` with `reason = locked`, and `wa_handover_delete` appears once in total in `BackendCalls()`;
  - the `wacRoutingCleanupLock` seam returns an error → ERROR `wac_routing_cleanup_failed` with `step = lock`, and the cleanup still deletes rows and keys;
  - `SetErrorOnWAPendingDelete(true)` → ERROR `step = db`; owner keys are still deleted; `enabled` returns `false`; the ERROR entry carries `project_uuid = 9bab7353-561c-42f7-860e-e24c86cfb8e6` (the `MockBackend` value) and, when `enabled` was called with `logrus.Fields{"msg_uuid": ...}`, that `msg_uuid`; no `wac_routing_cleanup` summary;
  - the `wacRoutingDeleteOwnerKeys` seam returns an error → ERROR `step = redis`; `enabled` returns `false`;
  - the `wacRoutingDeleteOwnerKeyBatch` seam fails on its first call only and records that batch's keys (1,500 seeded keys, so there is more than one batch) → every seeded key outside the failed batch is gone (do not assert that the failed batch's keys remain: `SCAN` may return a key twice); exactly one ERROR `step = redis`; no `wac_routing_cleanup` summary (spec D14);
  - `SetErrorOnWACRoutingRead(true)` with seeded keys and rows → no `wa_handover_delete`, keys and rows untouched (spec D8).
  Restore seams with `t.Cleanup`.
  Implementation note: the owner keys are seeded with a pipelined helper (`seedWACRoutingState`) instead of 1,500 `seedThreadOwner` calls; the keys have the same shape.
- [X] T022 [US2] Add `TestWACRoutingDisable` to `handlers/facebookapp/wa_routing_flow_test.go` (006 FR-003, NFR-006, Journey 1 scenarios 3 and 8), each subtest on a fresh `MockBackend` with `testChannelsWAC[0]` and `testChannelWACEnabledOther`, seeded owner keys and pending rows on both, flags ON, then `SetWACRoutingFresh(testChannelsWAC[0].UUID(), false)`:
  - first `field=messages` webhook → `BackendCalls()` order is `wac_routing_read`, `wa_handover_delete`, `msg`; the channel's owner keys and pending rows are gone; the other channel is untouched; no owner key is recreated for the sender;
  - first standby webhook → `ignoring standby webhook`, cleanup done;
  - first `control_passed` with a summary → cleanup done, then the pre-006 summary row (`wa conversation handover persisted`), no owner key, no synthetic message;
  - first send for a contact seeded `not_owner` → cleanup done, Graph stub hit, status not failed;
  - `SetErrorOnWAPendingDelete(true)` on a messages webhook → status 200, message written, ERROR `step = db` with `project_uuid` and the fixture message's `external_id`;
  - the `wacRoutingDeleteOwnerKeys` seam returns an error on a messages webhook → status 200, message written, ERROR `step = redis`, no `wac_routing_cleanup` summary;
  - re-enable: after the messages subtest, `SetWACRoutingFresh(uuid, true)`; a send to the contact that was `not_owner` before the disable reaches Graph (no key), and a following `control_taken` creates a fresh `not_owner` key;
  - refusal before side effects (Principles IX, XIV): a `field=messages` webhook prepared with `addInvalidSignature` (`facebookapp_test.go` L373) → 400, `WACRoutingReadCalls() == 0`, no `wa_handover_delete` in `BackendCalls()`, the seeded owner keys and pending rows of `testChannelsWAC[0]` intact, no message written.

### Implementation for User Story 2

- [X] T023 [US2] Add the cleanup to `handlers/facebookapp/wa_routing_gate.go` (spec Flow "Cleanup on detected disable"; research R4, R6, R7, R16; spec D2, D9, D13, D14):
  - constants: `wacRoutingCleanupLockPrefix = "wac:routing_cleanup"`, `wacRoutingCleanupLockTTL = 60 * time.Second`, `wacRoutingCleanupTimeout = 10 * time.Second`, `wacRoutingCleanupScanCount = 1000`, `wacRoutingProjectLookupTimeout = 2 * time.Second`;
  - every Redis call of the cleanup is bounded by the cleanup context (research R4, Principle X): get the connection with `pool.GetContext(ctx)` (never `pool.Get()`, which waits with no limit on the 8-connection pool) and run each command with `redis.DoWithTimeout(conn, remaining, ...)`, where `remaining` is `time.Until(deadline)` of the context; when `remaining <= 0`, return `context.DeadlineExceeded` without sending the command, because a zero timeout means "no timeout" in redigo. Put this in one small helper (for example `wacRoutingRedisDo(ctx, conn, cmd, args...)`) used by both functions below;
  - `acquireWACRoutingCleanupLock(ctx context.Context, pool *redis.Pool, uuid courier.ChannelUUID) (bool, error)`: `SET wac:routing_cleanup:{uuid} 1 NX EX 60` per the data model ("value `1`, `SET NX EX 60`, never released explicitly"); a nil reply means not acquired;
  - `deleteWACThreadOwnerKeys(ctx context.Context, pool *redis.Pool, uuid courier.ChannelUUID) (int, error)`: loop from cursor `0`; in each iteration get a connection with `pool.GetContext(ctx)`, run `SCAN cursor MATCH {wacThreadOwnerKeyPrefix}:{uuid}:* COUNT 1000`, call `wacRoutingDeleteOwnerKeyBatch` on the returned keys when non-empty, close the connection; stop when the cursor returns to `0`. A `DEL` error is kept as the first error (if none yet) and the loop continues with the cursor already returned. A connection or `SCAN` error, or the end of the context, stops the loop, because the next `SCAN` needs that cursor (spec D14). Return the number of keys actually deleted and the first error. Build the pattern from `wacThreadOwnerKeyPrefix` (`wa_thread_owner.go` L17);
  - `deleteWACThreadOwnerKeyBatch(ctx context.Context, conn redis.Conn, keys []interface{}) (int, error)`: one bounded `DEL` of the batch, returning the number deleted;
  - seams following the `wacHandoverClaimSeen` precedent (`wa_handover_message.go` L42): `var wacRoutingCleanupLock = acquireWACRoutingCleanupLock`, `var wacRoutingDeleteOwnerKeys = deleteWACThreadOwnerKeys` and `var wacRoutingDeleteOwnerKeyBatch = deleteWACThreadOwnerKeyBatch`;
  - Sentry context (spec D16, research R17): on the first failing step of a cleanup, call `g.h.Backend().GetProjectUUIDFromChannelUUID` once under `context.WithTimeout(ctx, wacRoutingProjectLookupTimeout)` (the request context, not the cleanup context, which may be exhausted) and add `project_uuid` to that and every later `wac_routing_cleanup_failed` line of the same cleanup; a lookup error adds `project_lookup_error` with the error text instead. Never look up the project when every step succeeds;
  - `func (g *wacRoutingGate) cleanup(ctx context.Context, correlation logrus.Fields)`: start time; `cctx, cancel := context.WithTimeout(ctx, wacRoutingCleanupTimeout)`; `wacRoutingCleanupLock(cctx, pool, uuid)` → not acquired: INFO `wac_routing_cleanup_skipped` (`reason=locked`) and return; error: ERROR `wac_routing_cleanup_failed step=lock` and continue; then `g.h.Backend().DeletePendingWAConversationHandovers(cctx, uuid)` → error: ERROR `step=db` and continue to the Redis step; then `wacRoutingDeleteOwnerKeys(cctx, pool, uuid)` → error: ERROR `step=redis`; when both steps succeed, INFO `wac_routing_cleanup` with `owner_keys_deleted`, `pending_rows_deleted`, `duration_ms`. Every line has `event`, `channel_uuid` and the `correlation` fields; ERROR lines add `project_uuid`, `step` and `error`. A failing step never stops a later step that does not depend on its success (spec D14). Comment only the constraint that the DB step must run first because Mailroom consumes pending rows regardless of courier's gate;
  - call `g.cleanup(ctx, correlation)` in `enabled` right after the `wac_routing_disable_detected` log, before memoizing `false`.
  Run T021 and T022 until they pass.
  Implementation note: `cleanup` also takes the gate's `path`, so its lines carry the same `path` field as the other gate lines.
- [X] T024 [US2] Run `go test -p=1 ./handlers/facebookapp/` and confirm US1 tests still pass. Commit as `feat: discard WAC routing state on disable` and `test: cover the WAC routing disable transition`

**Checkpoint**: US1 and US2 complete. A disable applies to the first event after it and discards the channel's state.

---

## Phase 5: Polish & Cross-Cutting Concerns

**Purpose**: privacy assertions, changelog, documentation and PR-B readiness.

- [X] T025 [P] Extend `assertNoWACOwnershipPII` in `handlers/facebookapp/wa_thread_owner_test.go` (L50–63): add the six events `wac_routing_not_enabled`, `wac_routing_read_failed`, `wac_routing_disable_detected`, `wac_routing_cleanup`, `wac_routing_cleanup_skipped`, `wac_routing_cleanup_failed` to the `case` list. Call it with the captured entries in `TestWACRoutingNotEnabled`, `TestWACRoutingCleanup` and `TestWACRoutingDisable`
- [X] T026 In `handlers/facebookapp/wa_routing_flow_test.go`, assert the DEBUG lines (research R9): in `TestWACRoutingNotEnabled`, set `prev := logrus.GetLevel(); logrus.SetLevel(logrus.DebugLevel); t.Cleanup(func() { logrus.SetLevel(prev) })` before `handlers.CaptureLogs(t)`, and assert one DEBUG `wac_routing_not_enabled` with `path = messages`, one DEBUG with `path = send` and `msg_uuid`, and INFO entries with `path = standby` and with `path = messaging_handovers` plus `handover_type`
- [X] T027 [P] Add the `1.85.0` entry at the top of `WENI-CHANGELOG.md`, in the file's format (version line, `----------`, ` * ` bullets): `feat: gate WhatsApp Cloud conversation routing per channel (wa_conversation_routing_enabled); channels without the key behave as before spec 006 — enable kept numbers before deploying`, `feat: discard owner state and pending conversation context when a WAC channel is disabled`, and `feat: COURIER_ENABLE_WAC_STANDBY_CONTEXT and COURIER_ENABLE_WAC_SEND_OWNERSHIP_BLOCK now also require wa_conversation_routing_enabled on the channel; with the flag off the behavior stays off everywhere`
- [X] T028 [P] Check that the Project Structure in `specs/014-wac-routing-per-channel/plan.md` still matches the files the implementation touched (update it if anything moved), and check that the event names and constants in `specs/014-wac-routing-per-channel/spec.md` Observability and D9 match the code
- [X] T029 Run the [quickstart.md](./quickstart.md) section 2 commands (`go test -p=1 ./handlers/facebookapp/ -run 'TestWACRouting'` and `go test -p=1 ./...`), then `go vet ./...` and `gofmt -l .`; everything must pass, and neither may report a file this feature changed (both already report unrelated files on `main`, such as `cmd/courier/main.go`)
  Run on 2026-12-10: everything passes except the root, `billing` and `templates` packages, which need RabbitMQ on 5672 (the T001 baseline). `go vet` reports only `cmd/courier/main.go`; `gofmt -l` reports only files this feature does not change (including `handlers/facebookapp/wa_handover_test.go`, unformatted on `main`).
- [ ] T030 Validate on staging before production (spec Rollout and Rollback steps 1–4): confirm with the release owner that the weni-integrations-engine enable command is deployed, that the kept numbers (VTEX test channel, Americanas, Midea, FastShop) have `wa_conversation_routing_enabled: true`, and that the AD-008 backfill is scheduled before the courier deploy. Deploy the PR-B branch build to staging and run [quickstart.md](./quickstart.md) section 3 (enabled and not-enabled channel, disable, re-enable). Record the outcome, with the `wac_routing_cleanup` counts, in the PR-B description
- [ ] T031 Confirm that the constitution amendment adding the channel-wide operations exception to Principle XIII (text in the spec section "Constitution amendment required") has been raised with `/speckit-constitution` on its own branch and PR against `.specify/memory/constitution.md`. Verify the 022 architecture amendment PR [vtex-cx-experience-specs#44](https://github.com/vtex/vtex-cx-experience-specs/pull/44), linked from DIV-001 and DIV-002 in `specs/014-wac-routing-per-channel/spec.md` but not yet verified (Principle VI: raised and linked):
  - its content carries the proposed amendments of both DIV-001 and DIV-002; if it covers only one, record the missing one as still to be raised and do not open PR-B;
  - its repository URL: #44 is under `vtex/vtex-cx-experience-specs`, while the spec's pins use `weni-ai/vtex-cx-experience-specs`. Confirm which repository is canonical and fix the links (pins in T032) to match.

  Record both checks in the DIV-001 and DIV-002 status lines. Then measure PR-B with the Principle I `git diff --shortstat` command (below 2,000 lines) and open **PR-B** against `weni-ai/courier`. In the description, link spec 014 and the amendment PR, state the rollout prerequisites, and state that the merge waits for the architecture amendment to be approved and tagged and for the constitution amendment to be merged
- [ ] T032 When the 022 amendment is approved and tagged, the 006 amendment is tagged, and the constitution amendment is merged, update `specs/014-wac-routing-per-channel/spec.md`: set the status of DIV-001 and DIV-002 to resolved, re-pin `Pinned version` and the architecture reference to the new tags (Principle V), mark the "Constitution amendment required" section and the XIII row of Constitution Alignment as resolved with the constitution version, and update `specs/014-wac-routing-per-channel/plan.md` Inherited Context to match. Then merge PR-B
---

## Dependencies & Execution Order

### Phase dependencies

- **Setup (Phase 1)**: none.
- **Foundational / PR-A (Phase 2)**: after Setup. Blocks both stories, because the gate calls `RefreshWACRoutingEnabled` and the cleanup calls `DeletePendingWAConversationHandovers`.
- **US1 (Phase 3)**: after Phase 2. T008 (fixtures) comes first in PR-B.
- **US2 (Phase 4)**: after US1. The cleanup extends the gate's "fresh read `false`" branch and its flow tests use the US1 wiring.
- **Polish (Phase 5)**: after US2. T031 waits for the content and repository URL of #44 to be verified and for the constitution amendment PR to be raised; T032 waits for the amendments to be tagged and the constitution amendment to be merged.

### Within each phase

- T002 and T003 before T005 and T006; T004, T005 and T006 in one commit (the interface change breaks the build until both implementations exist).
- T008 → T009–T013 (tests) → T014 → T015 → T016, T017, T018 → T019 → T020.
- T021, T022 → T023 → T024.
- T010–T013, T022 and T026 share `wa_routing_flow_test.go`, and T009 and T021 share `wa_routing_gate_test.go`, so tasks in the same file run in sequence.
- T016, T017 and T018 all edit the same function in `facebookapp.go` (T018 also edits `wa_handover.go`); do them in sequence.
- T029 → T030 → T031 → T032.

### Parallel opportunities

- T002 and T003 (different test files).
- T009 (`wa_routing_gate_test.go`) alongside T010 (`wa_routing_flow_test.go`).
- T025, T027 and T028 (different files).

---

## Parallel Example: Phase 2

```bash
Task: "T002 TestRefreshWACRoutingEnabled in backends/rapidpro/backend_test.go"
Task: "T003 TestDeletePendingWAConversationHandovers in backends/rapidpro/wa_conversation_handover_test.go"
```

## Parallel Example: User Story 1

```bash
Task: "T009 TestWACRoutingGate in handlers/facebookapp/wa_routing_gate_test.go"
Task: "T010 TestWACRoutingNotEnabled in handlers/facebookapp/wa_routing_flow_test.go"
```

---

## Implementation Strategy

### MVP (User Story 1)

1. Phase 1, then Phase 2, and open PR-A.
2. Phase 3. Stop and validate: non-enabled channels behave as before spec 006, enabled channels keep it, and the flags still kill standby and the send block.
3. US1 alone is not deployable to production: without US2, a disable stops spec 006 on the first event but leaves owner keys and pending rows that Mailroom can consume, which breaks 006 FR-003. Ship PR-B only with US2.

### Incremental delivery

1. PR-A (Phase 2): mergeable and deployable at any time; no behavior.
2. PR-B (Phases 3–5): US1 plus US2 plus the changelog, merged after the Divergence Gate clears and deployed after the rollout prerequisites.

---

## Notes

- Baseline failures found in T001 (2026-12-10, `e4a52e59`, local Postgres 12 and Redis, no RabbitMQ): `github.com/nyaruka/courier`, `courier/billing` and `courier/templates` fail with `dial tcp 127.0.0.1:5672: connect: connection refused`, because RabbitMQ was not available locally (CI runs it as a service). Every other package passes, including `backends/rapidpro` and `handlers/facebookapp`.
- No task writes the routing key, touches non-WAC branches, adds a `COURIER_*` flag or changes the Redis pool (spec Out of scope; research R4).
- Cleanup failures (T023, spec D14, confirmed 2026-12-10): a failing step does not stop a later step that does not depend on its success. A lock error still runs both deletes; a DB error still runs the Redis step; a `DEL` error still lets the scan continue. A connection or `SCAN` error ends the Redis step, because the next `SCAN` needs its cursor.
- T020: three existing assertions on the exact `BackendCalls()` order now expect `wac_routing_read` first, because the enabled channel adds one fresh read per request (spec D1): `TestReceiveWACMessagesContext` ("summary persists before the inbound msg" and "two messages each persist before their write") and `TestWACHandoverMessageFlow` ("payload A upserts then writes the empty message"). No other spec 005–009 test changed, and the new expectation also proves the read runs before any write.
- T013 uses the existing `messagesContextSummaryTwoWAC.json` fixture for the two-message webhook instead of building one by duplication.
- PR-A carries no external gate. The open external items (verification of #44 content and repository URL, #44 approval and tag, the 006 amendment tag, the constitution amendment) gate only PR-B.
