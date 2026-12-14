# Implementation Plan: Persist WAC Seller Echoes

**Branch**: `015-wac-seller-echoes` | **Date**: 2026-12-14 | **Spec**: [spec.md](./spec.md)

**Input**: Feature specification from `/specs/015-wac-seller-echoes/spec.md`

## Summary

On channel type `WAC`, `field=smb_message_echoes` becomes an outgoing `msgs_msg` row at status `S` and one `seller_msg_event` on the contact queue. The row is not pushed onto the `msgs` send queue and does not become `msg_event`. `field=history` and `field=smb_app_state_sync` return 200 and skip the messages loop, including when those values also carry `messages` or `message_echoes`. `WCD` keeps falling through. No schema change and no `COURIER_*` flag.

Git branch and feature directory are both `015-wac-seller-echoes`.

Execution order and artifacts: [research.md](./research.md), [data-model.md](./data-model.md), [contracts/seller-echo.md](./contracts/seller-echo.md), [quickstart.md](./quickstart.md).

## Technical Context

**Language/Version**: Go 1.24 (`go.mod`, toolchain `go1.24.x`); module path `github.com/nyaruka/courier`

**Primary Dependencies**: `github.com/gomodule/redigo` (`SET NX EX`, `RPUSH` / `ZADD` via `queueMailroomTask`), `database/sql` transaction around `insertMsgSQL`, existing `resolveMediaURL`, `downloadMediaToS3`, `contactForURN`, `handlers.TestHandlerRequest`, `newWACStandbyHarness`

**Storage**: Existing `msgs_msg` and contact tables. No migration. New Redis string `wac:seller:echo:seen:<channel UUID>:<echo id>` (TTL 24h). New list payload `seller_msg_event` on the existing contact queue `c:<org>:<contact>`. The `msgs` send queue is not written.

**Testing**: `go test -count=1 ./handlers/facebookapp/ -run 'TestReceiveWACSellerEcho'` against `MockBackend` and local Redis. `go test -count=1 ./backends/rapidpro/ -run 'TestMsgSuite/TestWriteSellerEcho'` against the suite Postgres and Redis. Commands and expected outcomes are in [quickstart.md](./quickstart.md).

**Target Platform**: Linux Courier service. Dedup lives in Redis. The row and the contact live in Postgres. No process-local state that outlives the request.

**Project Type**: backend messaging gateway (WAC receive slice plus one `Backend` write)

**Performance Goals**: sustain the declared inbound peak of **242.9 req/s** (1-minute rate, 2026-10-28 14:06 UTC, window 2026-10-07 to 2026-11-06). If every request at that peak were one WAC seller echo with media: 242.9 Graph GETs/s, 242.9 S3 uploads/s, 242.9 `SET NX`/s, 242.9 inserts/s, and 242.9 contact-queue pushes/s. `history` and `smb_app_state_sync` add no write. The product clock on this path is inherited SC-002 (in the room within 10s). Courier's part is the synchronous webhook. Request timeout stays 30s. `backendTimeout` stays 20s.

**Constraints**: WAC only; no `msg_event`; no `msgs` push; status `S`; metadata `{"origin":"whatsapp_business_app"}`; claim deleted when the write returns an error; Redis connection not held across the DB write; no thread-owner write; no `WriteContactLastSeen`; echo not returned as a `Msg` event; `downloadMediaToS3` unchanged; Mailroom must handle `seller_msg_event` in production before this binary ships

**Scale/Scope**: `wa_seller_echo.go` and its test, a WAC branch in `facebookapp.go`, the URN helper extraction in the messages loop, `WriteSellerEcho` on `Backend` / rapidpro / `MockBackend`, fixtures under `testdata/wac/`, one rapidpro test, a changelog entry on the shipping release. No Mailroom code in this repository.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Gate | Notes |
|-----------|------|-------|
| I. Reviewed Changes on a Protected Main Branch | PASS | Lands via PR to `weni-ai/courier`. Not a direct `main` push |
| II. Secrets and Supply Chain | PASS | Graph uses the existing `WhatsappAdminSystemUserToken`. No new secret or module |
| III. Structured, Privacy-Safe Observability | PASS | New logs are `channel_uuid`, `org_id`, `external_id`, `msg_uuid`, `contact_uuid`, `reason`. Body omitted through the existing hook. Echo is not a `Msg` event, so `LogMsgReceived` does not run |
| IV. Versioned Contracts | PASS (justified exception) | Webhook and metadata key are backward compatible. `seller_msg_event` is not safe for today's Mailroom. Compatibility path is Mailroom in production first. See [contracts/seller-echo.md](./contracts/seller-echo.md) |
| V. Specification Traceability | PASS (justified exception) | Plan pins [spec.md](./spec.md), which pins product commit `f43c28db9e910f8029f7528159283653c0cec5f9`. That commit has no exact tag. The spec records the departure |
| VI. No Silent Divergence | PASS | Divergence Gate is `none`. The `downloadMediaToS3` status-code note is an implementation decision, not a product contradiction |
| VII. Conventional, Atomic Commits | PASS | Implement phase. Not this command |
| VIII. Release Changelog | PASS | `WENI-CHANGELOG.md` is the last delivery step. `CHANGELOG.md` is not edited |
| IX. Never Trust the Client | PASS | Signature and `GetChannel` stay in front of the new writes. Type allow-list, timestamp, URN, and media id are checked in the handler. Direction and status are set in the backend |
| X. Fail Gracefully and Predictably | PASS | Insert and task push share one SQL transaction. Failures return the existing HTTP 400. No spool |
| XI. Bounded Retry Over REST | PASS (justified exception) | No new retry loop. Graph failure and write failure return 400 so Meta redelivers. The claim makes that redelivery idempotent. `downloadMediaToS3` is not given a new retry |
| XII. Stateless, Peak-Sized Services | PASS (justified exception) | Claim is Redis with TTL and the channel UUID in the key. Row is Postgres. Peak declared. Per-route series does not exist; the service-wide peak is reused, as in specs 005–012 |
| XIII. Diagnosable Errors | PASS (justified exception) | Error log carries channel UUID, org id, and echo id. Contact UUID and message UUID are added once known. A failure before the contact exists has no contact UUID |
| XIV. Tests Exercise Flows | PASS | Webhook tests enter at `POST /c/wac/receive`, including signature refusal and both write failures. The rapidpro test proves the row and the queue. See [quickstart.md](./quickstart.md) |
| XV. Explicit Over Clever | PASS | Task type, metadata, Redis prefix, TTL, and info strings are named constants |
| XVI. Contained Changes | PASS | WAC branch, new file, helper extraction, one `Backend` method, fixtures, tests, changelog. No thread-owner, standby, handover, or `type=unsupported` change. `downloadMediaToS3` is not given a status check |
| XVII. Code Clarity and Language | PASS | New identifiers and this plan are English. The product title stays in the spec's inheritance block |
| XVIII. Proportional Design | PASS | No flag. One `Backend` method because `WriteMsg` cannot express status `S` and `seller_msg_event`. Constants live in package `courier` so rapidpro and the mock do not form an import cycle |
| XIX. Verification Integrity | PASS | Graph is `httptest`. The rapidpro test does not stub the insert or `queueMailroomTask` |
| XX. Explicit, Scoped Authorization | PASS | Existing signature and channel lookup. Org, channel, direction, and status are not taken from the payload |
| XXI. Backward-Compatible Data Evolution | PASS | No schema change. A Courier rollback leaves status `S` rows in place and does not require a migration rollback |

**Post-Phase 1 re-check**: PASS. Design artifacts add no column, no flag, and no product divergence. The new public contract is `seller_msg_event` plus `metadata.origin`, both in [contracts/seller-echo.md](./contracts/seller-echo.md). Justified exceptions are unchanged: the product pin is a commit, the task waits for Mailroom, the peak is the service-wide series, and errors before the contact exists have no contact UUID.

## Project Structure

### Documentation (this feature)

```text
specs/015-wac-seller-echoes/
├── plan.md
├── spec.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   └── seller-echo.md
├── checklists/
│   └── requirements.md
└── tasks.md
```

### Source Code (repository root)

```text
backend.go                                # Backend.WriteSellerEcho
seller_echo.go                            # SellerEchoTaskType, SellerEchoMetadata
test.go                                   # MockBackend.WriteSellerEcho and the two error switches
backends/rapidpro/msg.go                  # writeSellerEcho: status S, transaction, seller_msg_event
backends/rapidpro/backend.go              # WriteSellerEcho with backendTimeout
backends/rapidpro/backend_test.go         # TestWriteSellerEcho on BackendTestSuite
handlers/facebookapp/
├── facebookapp.go                        # WAC branches; messages loop calls the URN helper
├── wa_seller_echo.go                     # decode, allow-list, claim, WriteSellerEcho
├── wa_seller_echo_test.go                # TestReceiveWACSellerEcho
└── testdata/wac/                         # echo, history, and smb_app_state_sync fixtures
WENI-CHANGELOG.md                         # entry on the release that ships this change
```

**Structure Decision**: Echo parsing, the allow-list, and the claim live in `wa_seller_echo.go` so `facebookapp.go` only branches and so the messages loop only swaps its URN block for the helper. The row and the task live in rapidpro because `WriteMsg` always queues `msg_event` and the handler cannot set `DBMsg.Status_`. The mock implements the same method so the webhook tests can see a seller echo without calling `WriteMsg`. `server.go` is not edited: `MarkChannelLogBodyOmitted` already exists, and its placeholder stays `[standby body omitted]`.

## Complexity Tracking

Justified exceptions from spec.md Constitution Alignment (gate still PASS):

| Violation | Why Needed | Simpler Alternative Rejected Because |
|-----------|------------|-------------------------------------|
| IV: `seller_msg_event` breaks a Mailroom that rejects unknown types | The task must not be `msg_event`, or Mailroom treats the text as a shopper message | Shipping Courier first stalls that contact's queue (`unknown contact event type`) |
| V: product spec pinned to a commit | `git describe --tags --exact-match` fails on `f43c28db9e910f8029f7528159283653c0cec5f9` | Inventing a tag, or dropping the pin |
| XI: no new retry around `resolveMediaURL` | The shared fetch has no retry today. Meta redelivery is the retry, and the claim keeps it idempotent | A retry loop in `resolveMediaURL` would change shopper media |
| XII: WAC req/s is the service-wide 242.9 | Istio has no path label | Inventing a per-route peak |
| XIII: no contact UUID before the contact exists | `contactForURN` has not run yet on a bad URN or a missing id | Logging the phone (Principle III forbids it) |
| `downloadMediaToS3` ignores HTTP status | A 500 with a body is stored today for every channel | Teaching the shared downloader to fail on status would change shopper media. The seller failure test uses a transport error instead |

## Inherited Context

- Product Spec: WhatsApp Coexistence com atendimento pelo vendedor — https://github.com/weni-ai/vtex-cx-experience-specs/blob/f43c28db9e910f8029f7528159283653c0cec5f9/specs/023-wa-coexistence-seller/spec.md
- Pinned version: f43c28db9e910f8029f7528159283653c0cec5f9
- Architecture doc: none
- Engineering Spec: `specs/015-wac-seller-echoes/spec.md`

## Delivery Sequence

1. **`WriteSellerEcho` and `TestWriteSellerEcho`** — constants in package `courier`, the `Backend` method, the rapidpro transaction, the mock. Must land first: the handler only calls it. Proves direction `O`, status `S`, the metadata object, `seller_msg_event`, no `msg_event`, an empty `msgs` queue, and a transport failure that leaves no row.
2. **URN helper** — move the messages-loop block into `resolveWhatsAppContactURNs` and call it from that loop with the existing `WriteAndLogRequestError`. Existing BSUID receive cases stay green. Must land before the echo path calls the helper, so the attach rule is not copied.
3. **WAC branches and `TestReceiveWACSellerEcho`** — `wa_seller_echo.go`, the three field branches, fixtures, claim, info strings, `WCD` cases, signature refusal, and the two mock failures. Proves the webhook half of the spec's Test Strategy. `type=unsupported` and `helloWAC.json` stay on their current assertions.
4. **Changelog** — `WENI-CHANGELOG.md` on the release that ships this change: WAC seller echoes persisted as sent outgoing messages and queued as `seller_msg_event`; `history` and `smb_app_state_sync` ignored. The release note states that Mailroom already handles the task in production.

**Cross-repository coordination**: Mailroom handles `seller_msg_event` and reads `metadata.origin` = `whatsapp_business_app`, and that release is in production before this Courier binary ships. Code in this repository can be written before that deploy. Releasing Courier first makes Mailroom return `unknown contact event type` and stop the contact queue. Integrations and chats-engine have no change in this version.

## Peak Load Plan

- **Declared peak**: 242.9 inbound req/s (1-minute rate at 2026-10-28 14:06 UTC, window 2026-10-07 to 2026-11-06). Added cost if every request were one media echo: one Graph GET, one S3 put, one `SET NX`, one insert, and one contact-queue push, each at 242.9/s. Several echoes in one webhook repeat that per echo. Real Coexistence volume is a fraction of the service peak. `history` and `smb_app_state_sync` add no write.
- **How this plan sustains it**: the claim connection is closed before `WriteSellerEcho`; the write reuses `backendTimeout` (20s) and the shared HTTP client; no in-process cache and no spool; one insert and one `RPUSH` per echo; no fan-out. Courier stays stateless. The 10s room clock (inherited SC-002) includes Mailroom and Live Desk. Courier does not change the 30s request timeout or the 20s write timeout. The Graph GET plus the S3 put is the cost inside that budget.
- **How it is verified**: the tests in [quickstart.md](./quickstart.md) prove one echo does one write and does not touch `msgs`. They are not a load test. After Mailroom is in production and Courier ships, watch `wac_seller_echo_write_failed` and HTTP 400s on `/c/wac/receive` for these fields. No new SLO. Done means production satisfies the inherited criteria this repository owns, not a merged pull request.

## Observability Plan

- **Structured logs added** in `wa_seller_echo.go`, `logrus.WithFields`, never the phone, the BSUID, the text, the caption, or the media URL:
  - `wac_seller_echo_persisted` INFO — `event`, `channel_uuid`, `org_id`, `external_id`, `msg_uuid`, `contact_uuid`, `new_contact`.
  - `wac_seller_echo_ignored` INFO — `event`, `channel_uuid`, `external_id` when present, `reason` (`reaction`, `edit`, `revoke`, `unknown_type`, `duplicate`).
  - `wac_seller_echo_write_failed` ERROR — `event`, `channel_uuid`, `org_id`, `external_id`, plus `msg_uuid` and `contact_uuid` when the failure is after those exist.
- **Correlation identifier**: `channel_uuid` from the resolved channel, `external_id` from the echo id, `msg_uuid` from the inserted row. `org_id` is the project identifier. None of these is a phone.
- **Error reports**: the ERROR line goes out through the existing `logrus_sentry` hook. The wrapper still writes HTTP 400. The three fields call `MarkChannelLogBodyOmitted` first, so the wrapper's `request` field and the channel log store `[standby body omitted]` instead of the body.
- **Signals watched after rollout**: `wac_seller_echo_write_failed` near zero; contact queues are not stuck on `unknown contact event type`; a duplicate echo id does not insert a second row; `field=messages` logs still contain their body.

## Rollout and Rollback Plan

- **Rollout**: Mailroom's `seller_msg_event` handler is in production first. Then deploy this Courier binary. There is no `COURIER_*` flag. Echoes for Coexistence numbers start on deploy. Other numbers do not receive `smb_message_echoes`.
- **Backward compatibility window**: the previous Courier binary does not require a new column. It ignores `wac:seller:echo:seen:*`. It does not select status `S` rows onto `msgs`. `msg_event` is unchanged. The previous Mailroom binary must not be the one running when Courier starts pushing the new type.
- **Rollback**: redeploy the previous Courier tag. Committed echo rows stay status `S` and are not sent. Seen keys expire within 24 hours. Leave the Mailroom release that understands `seller_msg_event` in place until those tasks are gone from contact queues. Reverting Mailroom while this Courier binary is still up stalls those queues.
- **Migration reversibility**: no migration. Nothing to reverse in Postgres.

## Divergence Gate

- Divergences found while planning: none
- Tasks blocked by an open amendment: none

`downloadMediaToS3` stores a non-2xx body when the transport succeeds. The spec's rapidpro failure test uses a closed server so `Do` returns an error. That is the Decision 7 note in [research.md](./research.md). It does not contradict BD-003, BD-006, or the inherited success criteria.
