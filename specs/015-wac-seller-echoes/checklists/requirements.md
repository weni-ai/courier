# Engineering Spec Quality Checklist: Persist WAC Seller Echoes

**Purpose**: Validate the engineering spec before planning or implementation
**Created**: 2026-12-14
**Feature**: [spec.md](../spec.md)

## Inheritance

- [x] Exactly one Product Spec is referenced
- [x] Pinned version is an immutable commit or tag, not a bare URL or ID
- [x] The inheritance section matches the format required by the constitution, field for field
- [x] Architecture doc is either `none` or pinned by commit/tag
- [x] Inherited binding decisions are listed
- [x] The spec does not redefine problem, scope rationale, user journeys or success criteria
- [x] Divergences is `none`, or links to an amendment in the product repository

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

- Validation passed on 2026-12-14. One edit during validation: the echo steps now parse the id and the timestamp, and call `resolveMediaURL`, before the Redis claim. The S3 download stays inside `WriteSellerEcho`, after the claim, and a failure there deletes the claim.
- Inherited SC-001 and SC-002 map to Courier flow tests for the part this repository owns (no `msg_event`; row and `seller_msg_event` committed before HTTP 200). Inherited SC-003 is the Integrations connection funnel. This repository has no behavior for it, and the Test Strategy row says so. No Courier test is added that would claim to prove SC-003.
- Principle V: the product spec is pinned to commit `f43c28db9e910f8029f7528159283653c0cec5f9` because that commit has no exact tag. The departure from "tagged before the engineering spec is created" is justified in Constitution Alignment. The inheritance item still passes: the pin is an immutable commit, and the spec file in the product clone is unmodified.
- A live `git fetch` of the product repository failed authentication. The pin matches the local remote-tracking ref `origin/023-wa-coexistence-seller`.
