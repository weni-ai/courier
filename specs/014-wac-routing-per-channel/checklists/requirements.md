# Engineering Spec Quality Checklist: Per-Channel Gate for WhatsApp Conversation Routing (WAC)

**Purpose**: Validate the engineering spec before planning or implementation
**Created**: 2026-12-10
**Feature**: [spec.md](../spec.md)

## Inheritance

- [x] Exactly one Product Spec is referenced
- [x] Pinned version is an immutable commit or tag, not a bare URL or ID
- [x] The inheritance section matches the format required by the constitution, field for field
- [x] Architecture doc is either `none` or pinned by commit/tag
- [x] Inherited binding decisions are listed
- [x] The spec does not redefine problem, scope rationale, user journeys or success criteria
- [ ] Divergences is `none`, or links to an amendment in the product repository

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

- Validation run 1 (2026-12-10): all items pass.
- Validation run 2 (2026-12-10, after `/speckit-analyze` and the amendment link): all items pass except the Divergences item, which stays open until #44 is verified (below).
- Pinned version is commit `5f20e85f57d96ccd36c6b9c9e3c0d750ea4af873`, not a tag: the 2026-11-29 amendment of spec 006 has no tag, and `022-wa-multipartner-connect/arch-v1` does not exist yet. Principle V accepts an immutable commit, so this complies; re-pin both when tagged, before PR-B merges (T032).
- Divergences: DIV-001 and DIV-002 are linked to [vtex-cx-experience-specs#44](https://github.com/vtex/vtex-cx-experience-specs/pull/44), given by the tech lead as the 022 architecture amendment. Not yet verified: that #44 carries both amendments, and its repository URL (`vtex/` vs. `weni-ai/` in the pins). Both are checked in T031 before PR-B is opened; PR-B merges only after #44 is approved and `arch-v1` is tagged. None of this gates PR-A.
- Departures from a MUST: the only one is Principle XIII on cleanup errors (no contact UUID, and no correlation identifier on standby and `messaging_handovers`). Governance allows exceptions only in the constitution, so the spec does not grant it: it proposes the text in "Constitution amendment required", and PR-B merges only after that amendment is merged.
- The `fetch` of the product repository failed for lack of credentials in the sandbox; the local clone's `origin/main` equals the pinned commit, which the developer named explicitly.
- Success criteria SC-001, SC-002, SC-003 and SC-005 of spec 006 are measured in production and in the Meta guide; in this repository they rest on the spec 005–009 tests re-run with key `true`.
