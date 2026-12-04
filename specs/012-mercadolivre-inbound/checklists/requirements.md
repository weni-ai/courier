# Engineering Spec Quality Checklist: Mercado Livre Inbound Messages (Post-Sale and Pre-Sale)

**Purpose**: Validate the engineering spec before planning or implementation
**Created**: 2026-12-04
**Feature**: [spec.md](../spec.md)

## Origin

- [x] Product Spec is `none`, and the origin section matches the format required by the constitution, field for field
- [x] Problem and acceptance criteria are concrete and observable
- [x] Every acceptance criterion maps to a test in this repository

## Technical Completeness

- [x] Scope in this repository is bounded, and what other repos own is named
- [x] Current state references real paths in this codebase
- [x] Technical approach names the components affected and the flow between them
- [x] Every changed public interface appears in Contracts with its SemVer impact
- [x] Backward compatibility or a deprecation path is stated for each breaking change
- [x] Data model and migration reversibility are covered, or the feature persists nothing
- [x] Peak load is declared as a peak, with its window
- [x] Observability states what is logged, with which context, and which correlation identifier
- [x] Failure handling states timeouts, retriable failures, bounds and idempotency
- [x] The trust boundary and the server-side authorization check are identified

## Verifiability

- [x] Every success or acceptance criterion maps to a test in this repository
- [x] Flow coverage covers complete use cases, not only isolated methods
- [x] Failure paths are covered, not only the success path
- [x] Rollout and rollback are described, and rollback is safe

## Constitution

- [x] Every principle this feature touches has a row in Constitution Alignment
- [x] Every departure from a MUST is justified in the spec, not left to the code
- [x] No obligation of the constitution is left as an unfilled placeholder

## Notes

- Validation iteration 1 (2026-12-04): all items pass; Q1 open.
- Validation iteration 2 (2026-12-04): Q1 answered (store inbound attachments like other channels). AC-08 added and mapped to `TestPostSaleAttachments` and `TestBuildDownloadMediaRequest`; scope, current state, flow, contracts, peak load, timeouts, security and decisions updated. All items pass; no `[NEEDS CLARIFICATION]` left.
- Validation iteration 3 (2026-12-04, during `/speckit-plan`): spec corrected from research (`/orders` 206 retried, builder error not a retry cause, reservation takeover by the same item, unparseable 2xx dropped, explicit body-size rejection, `metrics/metrics.go` listed as a shared edit). All items still pass.
- Validation iteration 4 (2026-12-04, `/speckit-analyze` remediation): XIII records the missing org identifier (`courier.Channel` has no `OrgID`; `channel_uuid` locates the org); XII justifies the global, TTL-less `ml:inbound:*` work queue; confirm failure after write now tested (`TestWorkerConfirmFailure`); AC-01, AC-04 and AC-05 test names aligned across spec, quickstart and tasks; inactive channel stated as the unknown-seller case; Librato `courier.msg_receive_ML`, `pendingGaugeInterval` and `cmd/courier/main.go` added to the spec. In tasks: the concurrent redelivery tests run rounds past `reservationBusyRetryDelay`, the no-worker check observes Redis and lives only in T034, T048 checks for leftover `not_implemented`, Phase 7 runs `-run 'TestWorker|TestInitializeStartsWorkers'`. All items still pass.
- Peak load reuses the Courier service-wide proxy (242.9 req/s, window 2026-10-07 to 2026-11-06), as specs 003 to 011 do; no ML traffic exists yet to measure.
- Departures justified in the spec: IX (unsigned provider without channel UUID in the route), X (Postgres write and Redis confirm cannot share a transaction; pool acquisition timeout), XI (401 retried), XIII (no org identifier, no contact UUID), XIV (full flow needs the worker step after the request), XVI (minimal shared edits, plus the standard handler import), XVIII (`startWorkers` test seam), XX (route side effect before channel resolution).
- Deviation from the source request recorded in the spec: the worker log omits `msg_urn` and `msg_text` (Principle III).
