# Implementation Plan: Per-Channel Gate for WhatsApp Conversation Routing (WAC)

**Branch**: `014-wac-routing-per-channel` | **Date**: 2026-12-10 | **Spec**: [spec.md](./spec.md)

**Input**: Feature specification from `/specs/014-wac-routing-per-channel/spec.md`

## Summary

Courier applies every spec 006 behavior on WAC channels only when the channel's `config` has `wa_conversation_routing_enabled: true`. The key is written by weni-integrations-engine (022 AD-001).

- **Gate**: a per-request gate (`wacRoutingGate`) trusts a cached `false`, and confirms a cached `true` with one indexed read (`RefreshWACRoutingEnabled`), so a disable applies to the first event after it (006 NFR-006). Standby and the send block / `131070` handling also require their existing global flag.
- **Not enabled**: a channel without the key behaves as before spec 006. That includes keeping the pre-006 summary row for `control_passed` (spec D11).
- **Disable**: when the fresh read contradicts the cache, the pod takes a Redis lock, deletes the channel's pending `wa_conversation_handover` rows (`DeletePendingWAConversationHandovers`) and its `wac:thread_owner:*` keys, and evicts the channel from the local caches. On `field=messages` all of this happens before `WriteMsg`.
- **Delivery**: two sequential PRs, with the backend methods first.

Design artifacts: [research.md](./research.md), [data-model.md](./data-model.md), [contracts/wac-routing-gate.md](./contracts/wac-routing-gate.md), [quickstart.md](./quickstart.md).

## Technical Context

**Language/Version**: Go 1.24 (`go.mod`, toolchain `go1.24.x`); module path `github.com/nyaruka/courier`

**Primary Dependencies**:
- `github.com/jmoiron/sqlx` (`GetContext`, `ExecContext`)
- `github.com/gomodule/redigo v2.0.0+incompatible` (`SET NX EX`, `SCAN`, `DEL`, bounded with `Pool.GetContext` and `redis.DoWithTimeout`, research R4)
- `github.com/sirupsen/logrus v1.4.2`
- test helpers: `handlers.NewTestServer`, `RunChannelTestCases`, `CaptureLogs`, testify `suite`

**Storage**:
- Postgres (Flows-owned): read `channels_channel.config` (text JSON) by unique `uuid`; batched `DELETE` on `wa_conversation_handover` pending rows.
- Redis: new lock `wac:routing_cleanup:{uuid}` (60 s); `wac:thread_owner:{uuid}:*` deleted on disable.
- No schema change.

**Testing**: `go test -p=1 ./...`, as in CI: `handlers/facebookapp` with `MockBackend` and real Redis; `backends/rapidpro` suite against Postgres and Redis; Graph stubbed with `httptest`

**Target Platform**: Linux courier service, horizontally scaled; in-process channel caches per pod (`localTTL` 5 min)

**Project Type**: backend messaging gateway (WAC handler and rapidpro backend slice)

**Performance Goals**: zero added I/O for non-enabled channels; at most one PK read per request reaching a spec 006 point on enabled channels (worst case 242.9 reads/s at the declared inbound peak); cleanup at most once per disable per 60 s, bounded by 10 s

**Constraints**:
- no URN or text in new logs;
- read failure means not enabled, with no cleanup;
- non-WAC branches untouched;
- no new `COURIER_*` flag;
- every cleanup Redis call is bounded by the 10 s cleanup budget through `Pool.GetContext` and `redis.DoWithTimeout`, without changing the shared pool (R4);
- one constant for the key name, in the root package (R15);
- PRs below 2,000 changed lines (R12).

**Scale/Scope**:
- `handlers/facebookapp`: one new file, plus edits in `facebookapp.go`, `wa_handover.go` and `wa_thread_owner.go`;
- `backends/rapidpro`: `channel.go`, `wa_conversation_handover.go`;
- the `courier.Backend` interface and `MockBackend`;
- tests and changelog.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Gate | Notes |
|-----------|------|-------|
| I. Reviewed Changes on a Protected Main Branch | PASS | Two PRs to `weni-ai/courier` (R12), each measured with the Principle I `git diff --shortstat` command and kept below 2,000 lines |
| II. Secrets and Supply Chain | PASS | No secret, no new module |
| III. Structured, Privacy-Safe Observability | PASS | Six structured events with `channel_uuid`/`msg_uuid` only; errors logged, never discarded. The pre-existing URN in `wa conversation handover received` is not touched by this change (XVI), as in spec 009 |
| IV. Versioned Contracts | PASS | Interface additions are minor. The behavior change on channels without the key is required by 006 FR-001/FR-002 and ships with an announced path: the `1.85.0` entry and enabling the kept numbers before deploy |
| V. Specification Traceability | PASS | Spec 006 is tagged; inheritance pinned to the immutable commit `5f20e85f` because the 2026-11-29 amendment has no tag yet. The product team tags it and the spec is re-pinned before PR-B merges (tasks T032) |
| VI. No Silent Divergence | PASS | DIV-001 and DIV-002 are recorded and linked to the amendment PR [vtex-cx-experience-specs#44](https://github.com/vtex/vtex-cx-experience-specs/pull/44); PR-B is opened after its content and repository URL are verified, and merges after it is approved and tagged (Divergence Gate below) |
| VII. Conventional, Atomic Commits | PASS | `feat:`/`test:`/`docs:` per logical step of the Delivery Sequence; descriptions of at most 50 characters |
| VIII. Release Changelog | PASS | `1.85.0` in PR-B |
| IX. Never Trust the Client | PASS | Gate I/O runs after signature or router-token verification; the key comes only from the DB; the channel is resolved server-side |
| X. Fail Gracefully and Predictably | PASS | 2 s read timeout; 10 s cleanup budget bounding the DB delete and every Redis call (`Pool.GetContext`, `redis.DoWithTimeout`, R4); failures logged and the request continues as not enabled. Lock, delete and DEL need not succeed together: each step is idempotent and leftovers are never read while disabled |
| XI. Bounded Retry Over REST | PASS | No REST propagation added; webhook responses unchanged |
| XII. Stateless, Peak-Sized Services | PASS | Peak declared (service-wide series, since Istio has no path label); batched, index-served delete; SCAN bounded per iteration; lock key scoped and TTL'd; disable correctness no longer depends on the cache |
| XIII. Diagnosable Errors | PENDING (constitution amendment) | `wac_routing_cleanup_failed` carries `project_uuid` (looked up only on failure), `channel_uuid` and the request's `msg_uuid` or `external_id` when present (spec D16, research R17). The missing contact UUID, and the missing correlation ID on standby and handover cleanups, need the channel-wide operations exception proposed in the spec; PR-B merges only after it is in the constitution |
| XIV. Tests Exercise Flows | PASS | Signed webhook and handler `Send` flows for every gated path, the disable transition, the failure paths and the invalid-signature refusal with no read or cleanup ([quickstart.md](./quickstart.md)); `RunChannelSendTestCases` keeps covering the send flow |
| XV. Explicit Over Clever | PASS | Named constants for the key, timeouts, TTL, SCAN count and batch size; the eviction side effect is named in `Refresh…` |
| XVI. Contained Changes | PASS | Spec 006 points on WAC and the two backend methods only; no pool timeout change (R4) |
| XVII. Code Clarity and Language | PASS | English; comments only for constraints (for example why a read error must not trigger cleanup) |
| XVIII. Proportional Design | PASS | Two `Backend` methods, each with one concrete caller; no new flag or package; one constant for the key name, `courier.ConfigWAConversationRoutingEnabled` (R15) |
| XIX. Verification Integrity | PASS | Seams only at Redis failure points (R7); the real query and delete are tested in the rapidpro suite |
| XX. Explicit, Scoped Authorization | PASS | Read, delete and SCAN pattern scoped by the server-resolved channel UUID |
| XXI. Backward-Compatible Data Evolution | PASS | No schema or key format change; the previous courier runs on the same data |

**Post-Phase 1 re-check**: PASS. The design adds no store, route, flag or schema change beyond the spec. Analysis on 2026-12-10 corrected research R4 (redigo supports bounded calls), so no Principle X limitation remains.

## Project Structure

### Documentation (this feature)

```text
specs/014-wac-routing-per-channel/
├── spec.md
├── plan.md              # This file
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   └── wac-routing-gate.md
├── checklists/
│   └── requirements.md
└── tasks.md             # Phase 2 (/speckit-tasks), not created here
```

### Source Code (repository root)

```text
backend.go                                   # +RefreshWACRoutingEnabled, +DeletePendingWAConversationHandovers
channel.go                                   # +ConfigWAConversationRoutingEnabled (R15)
test.go                                      # MockBackend: implementations, overrides, counters, BackendCalls entries
WENI-CHANGELOG.md                            # 1.85.0
backends/rapidpro/
├── channel.go                               # fresh-read query, timeout constant, cache eviction
├── wa_conversation_handover.go              # batched delete of pending rows
├── backend_test.go                          # TestRefreshWACRoutingEnabled (suite)
└── wa_conversation_handover_test.go         # TestDeletePendingWAConversationHandovers (suite)
handlers/facebookapp/
├── wa_routing_gate.go                       # new: gate, cleanup, lock, SCAN/DEL, constants, log helpers, seams
├── wa_routing_gate_test.go                  # new: gate unit tests, cleanup, lock, failure seams
├── wa_routing_flow_test.go                  # new: TestWACRouting* flows through the signed webhook and Send
├── facebookapp.go                           # gate in processCloudWhatsAppPayload; standby/messages checks; send gate
├── wa_handover.go                           # processMessagingHandover takes the gate; WAC checks become WAC && enabled
├── wa_thread_owner.go                       # failWACSendOnGraph131070(..., blockOn bool)
├── wa_thread_owner_test.go                  # direct 131070 test passes blockOn; assertNoWACOwnershipPII covers the six routing events
├── wa_handover_message_test.go              # handoverMsgChannel gets the key
└── facebookapp_test.go                      # testChannelsWAC[0] and the standby per-channel dedup channel get the key; testChannelWACNotEnabled; testChannelWACEnabledOther; wacFixtureFor
```

**Structure Decision**: the gate and cleanup get their own file in `handlers/facebookapp`, which already owns WAC receive, send and the `wac:thread_owner` key format. The DB read, cache eviction and row delete live in `backends/rapidpro` behind `courier.Backend`, because the caches and SQL are private to that package. No new package.

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|-----------|------------|-------------------------------------|
| XIII: cleanup errors have no contact UUID, and no correlation ID on standby and handover cleanups | The cleanup applies to the whole channel and runs before any contact is resolved; standby and handover requests carry no message ID where the gate runs | Attaching an arbitrary contact would mislead; resolving a contact or parsing the standby body early only to label a log line adds work on the hot path. Resolved by the constitution amendment proposed in the spec (tech lead decision, 2026-12-10) |

The other points earlier listed here (IV behavior change, V commit pin, X non-atomic cleanup, XII service-wide peak) meet their principle as written and are recorded as compliance notes in the Constitution Check. The R4 row was removed when R4 was corrected.

## Inherited Context

- Product Spec: Respeitar o dono da conversa em números de WhatsApp compartilhados (Conversation Routing, papel passivo) — https://github.com/weni-ai/vtex-cx-experience-specs/blob/5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873/specs/006-wa-conversation-routing/spec.md
- Pinned version: commit `5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873`
- Architecture doc: https://github.com/weni-ai/vtex-cx-experience-specs/blob/5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873/specs/022-wa-multipartner-connect/architecture.md — commit `5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873` (arch-v1 Draft, untagged)
- Engineering Spec: `specs/014-wac-routing-per-channel/spec.md`

## Delivery Sequence

**PR-A — backend methods (no behavior change)**

1. **`ConfigWAConversationRoutingEnabled` constant, `courier.Backend` interface plus `MockBackend` implementations, overrides and counters** (research R8, R15). The interface change, the mock and the rapidpro implementations (steps 2–3) go in the same commit, or the build breaks.
2. **`RefreshWACRoutingEnabled` in `backends/rapidpro/channel.go`**: query, `wacRoutingReadTimeout`, eviction from the three caches (R2, R3), and suite tests for every value of the key, inactive and unknown channels, invalid JSON, and eviction on `false` only.
3. **`DeletePendingWAConversationHandovers` in `wa_conversation_handover.go`**: internal function with a batch-size parameter (R5), and suite tests covering scope, consumed rows, other channels and multiple batches.
4. **`specs/014-*` documents** go with PR-A. Measure PR size. PR-A can merge before the amendments: the methods are dormant (R14).

**PR-B — gate and handler gating**

5. **Test fixtures** (tasks T008): the key on `testChannelsWAC[0]`, `handoverMsgChannel` and the standby per-channel dedup channel; `testChannelWACNotEnabled`, `testChannelWACEnabledOther` and the fixture address helper (R10). Run the existing suite: every spec 005–009 test must still pass before any gating changes behavior.
6. **Gate and wiring, User Story 1** (T009–T020): `wa_routing_gate.go` with resolution, memo, constants and log helpers (R1); webhook wiring in `processCloudWhatsAppPayload`, with `field=messages` evaluated once per change at L1227, `field=standby` flag first then key, and `processMessagingHandover` taking the existing non-WAC branch when not enabled; send wiring at the start of `sendCloudAPIWhatsappMsg` with the flag first and `blockOn` passed to the block and to `failWACSendOnGraph131070` (R11). Tests first: gate unit tests, the not-enabled table, the flag × key matrix, two channels, and read counts.
7. **Cleanup on detected disable, User Story 2** (T021–T024): lock, DB delete, SCAN/DEL, each Redis call bounded (R4, R6, R16); seams (R7). Tests first: gate-level cleanup cases (lock skip, lock error, DB and Redis failure steps, read error with no cleanup) and webhook/send disable transitions, including the invalid-signature refusal and re-enable starting from "no information".
8. **Privacy and logs** (T025–T026): extend `assertNoWACOwnershipPII`; DEBUG assertions at `logrus.DebugLevel` (R9).
9. **`WENI-CHANGELOG.md` `1.85.0`** (T027, R13), including the narrowed meaning of both global flags.
10. **Validation and PR-B** (T028–T032): full suite, vet and format; staging validation ([quickstart.md](./quickstart.md) section 3) and the rollout prerequisites; measure PR size and open PR-B once the opening gates clear (#44 content and repository URL verified, constitution amendment raised); merge only after the Divergence Gate clears.

**Cross-repository coordination**:

- weni-integrations-engine ships first with the enable command.
- The product team enables the kept numbers (VTEX test channel, Americanas, Midea, FastShop) through it.
- The AD-008 backfill runs, then courier PR-B deploys.
- No code dependency on Mailroom or Flows.

## Peak Load Plan

- **Declared peak**: 242.9 inbound req/s (1-minute rate, 2026-10-28 14:06 UTC, from the spec). Outbound is bounded by `MaxWorkers` (32 per instance).
- **How this plan sustains it**:
  - non-enabled channels do no added I/O and fewer writes than today;
  - on enabled channels, the gate is lazy and memoized, so there is at most one sub-millisecond PK read per request reaching a spec 006 point, and none for statuses-only webhooks;
  - the read has a 2 s timeout, so a slow DB degrades to "not enabled" instead of stalling the 16-connection pool;
  - the cleanup holds one Redis connection per SCAN iteration, never for the whole run, waits for a pool connection and for each reply at most until its 10 s budget ends (R4), and deletes rows in batches of 1000.
- **How it is verified**:
  - tests assert the read counts (zero for not enabled, one per request for enabled);
  - after deploy, watch the courier p95 latency on `/c/wac/receive` and on sends against the previous week, Postgres connection usage, and the rate of `wac_routing_read_failed`;
  - the beta channels' standby campaigns are the highest expected rate on the read path.

## Observability Plan

- **Structured logs added**: in `wa_routing_gate.go` and its call sites: `wac_routing_not_enabled` (DEBUG for messages and send, INFO for standby and handovers), `wac_routing_read_failed` (WARN), `wac_routing_disable_detected`, `wac_routing_cleanup`, `wac_routing_cleanup_skipped` (INFO), `wac_routing_cleanup_failed` (ERROR, `step`). Fields: `event`, `channel_uuid`, `path`, plus `msg_uuid` on sends, the counts and `duration_ms` on cleanup, and `error`.
- **Correlation identifier**: `channel_uuid`, from the resolved channel, on every line; `msg_uuid` from the outgoing message on send lines.
- **Error reports**: `wac_routing_cleanup_failed` reaches Sentry through `logrus_sentry` with `project_uuid`, `channel_uuid`, `step` and the request's `msg_uuid` or `external_id` when present; no URN, text or contact data.
- **Signals watched after rollout**:
  - `wac_routing_cleanup_failed` (expected 0);
  - `wac_routing_read_failed` rate;
  - `wac_routing_cleanup` per disable done by the product team;
  - continued `wac_thread_owner_applied`/`wac_send_blocked` on enabled beta channels;
  - send failure rate of non-enabled WAC channels against the previous 2 weeks (006 SC-004).

## Rollout and Rollback Plan

- **Rollout**: direct deploy, with no new flag.
  1. Engine with the enable command.
  2. The kept numbers get the key.
  3. AD-008 backfill.
  4. Staging validation ([quickstart.md](./quickstart.md) section 3).
  5. Production `1.85.0`.
  6. Global flags stay ON.

  PR-A can be deployed earlier on its own, because it has no behavior.
- **Backward compatibility window**: the previous courier ignores the key and the lock key and reads the same Redis and DB data. The engine can write the key before courier PR-B ships with no effect.
- **Rollback**: redeploy `1.84.x`. The release owner chooses beforehand:
  - flags ON: spec 006 comes back on every WAC channel, as today;
  - flags OFF first, as the architecture says: standby and the send block go off everywhere, including the beta.

  State deleted by a cleanup is not restored, which is consistent with the disable that triggered it.
- **Migration reversibility**: no migration. Nothing to reverse.

## Divergence Gate

- **Divergences found while planning**: none new. The spec already records:
  - DIV-001: the fresh read vs. the 022 Binding NFR "zero I/O adicional";
  - DIV-002: the non-enabled `control_passed` summary row vs. AD-001 "descarta o evento".

  Both are linked to the 022 architecture amendment [vtex-cx-experience-specs#44](https://github.com/vtex/vtex-cx-experience-specs/pull/44) from the spec's Divergences. Its content and repository URL have not been verified.
- **Tasks blocked by an open amendment**: none block implementation. PR-A (dormant backend methods) has no external gate and can be implemented, opened and merged at any time. All PR-B development and tests proceed too. Every external item below gates PR-B only, because the fresh read and cleanup carry DIV-001, the non-enabled handover path carries DIV-002, and the cleanup errors carry the Principle XIII exception:
  - **opening PR-B** (tasks T031) waits until the content of #44 is verified to carry the DIV-001 and DIV-002 amendments, the repository URL is verified (#44 is under `vtex/vtex-cx-experience-specs`, while the spec's pins use `weni-ai/vtex-cx-experience-specs`), and the constitution amendment PR is raised (Principle VI: raised and linked, not only proposed);
  - **merging PR-B** (T032) waits until that amendment is approved and tagged, the 006 amendment is tagged, and the spec's `Pinned version` and architecture reference are re-pinned to those tags (Principles V and VI). It also waits for the constitution amendment that adds the channel-wide operations exception to Principle XIII (spec, "Constitution amendment required"), which goes through `/speckit-constitution` in its own PR.
