# Engineering Spec Quality Checklist: Mercado Livre Outbound Messages (Post-Sale and Pre-Sale)

**Purpose**: Validate the engineering spec before planning or implementation
**Created**: 2026-12-10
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

- Validation iteration 1 (2026-12-10): all items pass.
- Validation iteration 2 (2026-12-10, after the `already_answered` clarification): all items pass; AC-02 test row, failure handling, the XI departure and Implementation Decisions updated.
- Validation iteration 3 (2026-12-10, post-sale attachments brought into scope as AC-08): all items pass. Contracts gained the upload endpoint, the `attachments` body key, the `attachment_rejected` outcome and `attachment_index`; peak load gained the extra writes and the memory bound; failure handling, security, tests (AC-08 row), rollout (pilot check of attachment-only replies) and Constitution Alignment (IX, X, XII, XV, XVIII) updated.
- Peak load is the ML application write ceiling (500 POST/PUT per minute) during the November sales peak, not a measurement: no ML outbound traffic exists yet (Principle XII; spec 012 used a service-wide proxy for the same reason).
- Justified departures recorded in Constitution Alignment: XI (429 retry of a POST; ambiguous POST failures retried by Mailroom without a deduplication key; 401 as `E`), XIII (no org or contact UUID available to handlers), XV (`sendRateLimitBaseDelay` as a test-lowerable package variable).
