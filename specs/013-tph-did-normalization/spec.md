# Engineering Specification: TPH DID national-format matching

**Repository**: courier — backend

**Feature Branch**: `013-tph-did-normalization`

**Created**: 2026-12-07

**Status**: Draft

**Cycle**: SDD Lite (spec → implement). No plan.md, tasks.md or analyze. Justified: one handler, no schema migration, no new public route, additive JSON field and a default-off flag. The gateway and dialplan slices are specified in their own repositories and deploy independently because the exact-match path is unchanged.

**Source document**: workspace `docs/plans/voice-mode-telefonia-normalizacao-did.md` (proposal of 2026-12-02). This spec implements PR-A / WS1 of that plan.

## Origin Without Product Spec

- Product Spec: none
- Problem: `GET /c/tph/resolve` and `POST /c/tph/receive` look up the TPH channel by exact `ch.address = $1`. Callers dial national numbers (`DDD` + number, with or without a leading `0`). The Asterisk dialplan prefixes `+`, so `11987654321` arrives as `+11987654321`, which does not match the E.164 address `+5511987654321`, and the call is rejected.
- Acceptance criteria:
  1. With `COURIER_TELEPHONY_DID_NORMALIZATION` unset or `false`, resolve and receive keep today's exact-match behaviour, including the existing 400 body for an unknown DID.
  2. With the flag `true`, a TPH channel whose `address` is `+5511987654321` and `country` is `BR` is resolved from `+5511987654321`, `5511987654321`, `11987654321`, `011987654321`, `005511987654321`, `(11) 98765-4321`, `+11987654321` (the `+` invented by the dialplan), and `1187654321` (mobile missing the ninth digit).
  3. A successful resolve response includes `"did"` equal to `channel.Address()` (canonical E.164). Clients that ignore unknown fields still work.
  4. When two TPH channels match the same dialed input, resolve and receive fail closed with an error containing `ambiguous did` and do not pick a channel.
  5. A channel with empty `country` matches only an already-complete E.164 input.
  6. Logs of the fallback path never contain the dialed number, the channel address, or any other URN path. They may contain `channel_uuid` and `match_count`.
  7. Existing handler tests (`go test ./handlers/telephony/...`) stay green with the flag at its default.

## Scope in This Repository

**This repository implements**:

- `COURIER_TELEPHONY_DID_NORMALIZATION` (bool, default `false`) on `courier.Config`.
- `Backend.GetChannelsByType`, implemented by RapidPro (`backends/rapidpro`) and `MockBackend`.
- National-format matching in `handlers/telephony` for both `resolve` and `receive`, used only after exact `GetChannelByAddress` fails and only when the flag is on.
- The additive `did` field on the resolve JSON response.
- Unit tests for matching and handler tests for resolve/receive with the flag on and off.

**Out of scope here**:

- **Gateway using the canonical DID** (`weni-webchat-socket`, spec 007 in that repo).
- **Dialplan** (`kubernetes-manifests-platform` `kubevoip/base/asteriskpool-voice-mode.yaml`). The fallback must succeed even when the dialplan still prefixes `+`. WhatsApp (`origin=whatsapp`) is unchanged: Meta delivers a complete number, exact match wins, fallback does not run.
- **Flows claim/provisioning**. `ClaimView` already stores E.164 `address` and `country`.
- **Changing the HTTP status of unknown DID** (stays 400). Mapping 400 → `404 did_not_configured` is the gateway's job.
- **Normalizing `caller_id`**. `buildContactURN` already uses `channel.Country()`.

**Depends on**: nothing to merge first. The flag stays off until operators set it in Rancher, the same place as `COURIER_TELEPHONY_RESOLVE_TOKEN`.

## Current State

Surveyed on `main` at `719ca333`.

- `handlers/telephony/telephony.go`:
  - `GetChannel` calls `GetChannelByAddress` with the raw `did` query param (resolve, line 99) or `payload.DID` (receive, line 112).
  - `resolveResponse` is `{channel_uuid, project_uuid}`.
  - `receive` rejects any origin other than `pstn`.
  - Resolve requires `Authorization: Bearer` equal to `TelephonyResolveToken`.
- `backends/rapidpro/channel.go`: `lookupChannelFromAddressSQL` is `ch.address = $1`. `DBChannel.Country()` reads `channels_channel.country`. Local cache TTL is 5 minutes, keyed by the lookup address, so a national DID miss is not cached as the canonical channel.
- `courier/backend.go`: `Backend` has `GetChannelByAddress` and `GetChannelByAddressWithRouterToken`. No list-by-type method. Implementors: RapidPro backend and `MockBackend` (`test.go`).
- `github.com/nyaruka/phonenumbers v1.0.71` is already an indirect dependency via `gocommon`.
- Tests: `handlers/telephony/telephony_test.go` covers exact E.164 resolve/receive, unknown DID (`channel not found`), missing token, and invalid origin. They must keep passing with the flag off.

## Technical Approach

### Components Affected

| Component | Change | Why |
|-----------|--------|-----|
| `config.go` | modified | default-off flag |
| `backend.go` | modified | `GetChannelsByType` |
| `backends/rapidpro/backend.go` | modified | timeout wrapper |
| `backends/rapidpro/channel.go` | modified | SQL + 60 s in-process cache |
| `test.go` | modified | `MockBackend.GetChannelsByType` |
| `handlers/telephony/did.go` | new | parse/compare candidates |
| `handlers/telephony/telephony.go` | modified | shared `lookupChannel`; `did` on resolve |
| `handlers/telephony/did_test.go` | new | matching table |
| `handlers/telephony/telephony_test.go` | modified | flag on/off, ambiguous, canonical `did` |
| `go.mod` / `go.sum` | modified | `phonenumbers` becomes a direct require |

### Flow

1. Request hits `GetChannel` (resolve or receive) with a raw DID.
2. `lookupChannel` trims the DID and calls `GetChannelByAddress` (unchanged cache and SQL).
3. On success, return that channel. On failure, if the flag is off, return the original error.
4. If the flag is on, `GetChannelsByType(ctx, TPH)` (cache, then `SELECT ... WHERE channel_type = $1 AND is_active AND org_id IS NOT NULL LIMIT 2000`).
5. For each channel, `matchDID(address, country, rawDID)`:
   - Interpret `raw`, `"+" + digits`, digits in the channel country, and (BR only) `0` + 2-digit carrier + national.
   - Canonicalize both sides: if country code is 55, NSN is 10 digits, and the first digit after the DDD is 6–9, insert the mobile 9.
6. Zero matches → original not-found error. One match → that channel. More than one → `ambiguous did for channel type TPH`.
7. Resolve encodes `did: channel.Address()`.

### Rejected Alternatives

- **Default country on Courier**: the country is on the channel; a global default would mis-parse Ireland/India. Rejected.
- **SQL `LIKE` / suffix match**: collisions across countries and the invented `+`. Rejected.
- **Normalizing in the dialplan only**: the dialplan cannot know the channel country; Meta vs PSTN share a pin context after spec 021. Rejected as the only mechanism; Courier remains the source of truth.
- **Writing the dialed DID into `channelByAddressCache`**: would pollute the cache with random numbers. Rejected.

## Contracts

| Interface | Change | Version impact | Backward compatible |
|-----------|--------|----------------|---------------------|
| `GET /c/tph/resolve` JSON | add `did` (E.164 address) | minor | yes — additive field |
| `COURIER_TELEPHONY_DID_NORMALIZATION` | new bool env, default false | minor | yes — unset equals today |
| `Backend.GetChannelsByType` | new method | internal | both implementors updated in this change |

**Consumers affected**: `weni-webchat-socket` `pkg/telephony/courier.Client` (spec 007 there) may start reading `did`. Older clients ignore it. Operators enable the flag in Rancher.

## Data Model and Migrations

No schema change. Matching reads existing `channels_channel.address` and `channels_channel.country`. The in-process type list is a TTL cache (60 s). Loss of the cache only adds a SELECT; it does not change which channel is returned.

**Migrations**: none. The previously deployed Courier still works: it ignores the new env and the extra JSON field.

## Non-Functional Requirements

### Peak Load

TPH `resolve` peaks at one request per new call (low tens per second in production voice-mode). `receive` peaks at one request per committed turn. Active TPH channels are expected in the tens, capped at 2000 rows. Exact match remains one indexed lookup. The fallback runs only on a miss and then scans the cached list in memory. This slice does not change Courier's overall webhook peak.

### Observability

Structured logs, no phone numbers (Principle III):

- Info `tph: channel resolved by DID normalization` with `channel_uuid`.
- Warn `tph: ambiguous DID for channel type` with `channel_type` and `match_count`.
- Warn `tph: GetChannelsByType failed` with the error, then the original not-found is returned.

Correlation id is `channel_uuid` after a match. Unknown DID keeps the existing 400 body so current log searches keep working.

### Failure Handling

- `GetChannelByAddress` and `GetChannelsByType` use the existing `backendTimeout`.
- List failure does not replace the not-found error with a 500: callers still see the same 400 unknown-DID they see today.
- Ambiguous DID is a 400 with a distinct message; it is not retried (4xx).
- Matching is in-process and has no extra HTTP.

### Security and Authorization

- Resolve still requires the bearer token (`authorizeResolve`, constant-time compare). Empty token keeps the endpoint disabled.
- Receive still requires `origin=pstn` and JSON validation before lookup.
- The fallback is not a new unauthenticated route. Random DIDs after a miss cost an in-memory scan of a TTL-cached list, not a new unindexed query per guess after the first miss in 60 s.

## Test Strategy

| Success / acceptance criterion | How this repository proves it |
|--------------------------------|-------------------------------|
| 1. Flag off = exact match only | Existing `TestHandler` / `TestResolveHandler`; new case: national DID with flag off returns 400 |
| 2. Flag on matches national / trunk / invented-plus / missing-9 | `did_test.go` table + resolve/receive handler tests against a BR mock channel |
| 3. Resolve returns canonical `did` | Resolve handler test asserts the E.164 address in the JSON body |
| 4. Ambiguous DID fails closed | Handler test with a BR and a US channel that both match `11987654321` |
| 5. Empty country only matches E.164 | `did_test.go` |
| 6. Logs contain no URN path | Asserted by code review of log fields (no DID/address keys); tests do not print numbers into log assertions |
| 7. Default-off regression | `go test ./handlers/telephony/...` with default config |

**Flow coverage**: HTTP `GET /c/tph/resolve` and `POST /c/tph/receive` through `newHandler().Initialize` and `TestHandlerRequest` / `RunChannelTestCases`, including the bearer check.

**Failure paths covered**: unknown DID, missing DID, missing/wrong token, invalid origin, ambiguous DID, `GetChannelsByType` error keeps not-found.

**Stubbed at the boundary**: `MockBackend` (no Postgres). `did.go` is pure and tested without a backend.

## Rollout and Rollback

1. Merge and deploy Courier with the flag **off**. Exact-match traffic unchanged.
2. Set `COURIER_TELEPHONY_DID_NORMALIZATION=true` in Rancher (staging, then production) and roll the pods.
3. Gateway/dialplan PRs can land in any order.

Rollback: unset the flag and roll the pods, or revert the image. The extra JSON field is ignored by old clients. No data migration to undo.

## Constitution Alignment

| Principle | How this spec complies | Exception + justification |
|-----------|------------------------|---------------------------|
| I. Reviewed Changes on a Protected Main Branch | Enters `main` via PR, CI `go test` | none |
| I. PR size cap | This change is a few hundred lines; generated `go.sum` excluded from the 2 000-line count | none |
| III. Structured, Privacy-Safe Observability | Fallback logs `channel_uuid` / `match_count` only; no DID | none |
| IV. Versioned Contracts | Additive JSON field and new env; default preserves old behaviour | none |
| V. Specification Traceability | Origin without Product Spec; SDD Lite | none. Lite is valid: no schema, no new route, flag-off default. Cross-repo rollout is additive and independently deployable |
| IX. Never Trust the Client | DID is untrusted input; matching cannot create a channel; resolve token unchanged | none |
| X. Fail Gracefully | Timeouts on backend calls; list errors do not change the not-found response; no panics | none |
| XII. Stateless, Peak-Sized Services | Type list is a 60 s non-authoritative cache; SQL filtered by `channel_type` with `LIMIT 2000`; peak declared above | none |
| XIII. Diagnosable Errors | Ambiguous/not-found stay 400 without phone numbers in Sentry fields | none |
| XIV. Tests Exercise Flows | Resolve and receive through the real HTTP handler | none |

## Implementation Decisions

- **Country comes from each candidate channel**, not from a global default.
- **Exact match always runs first**, so E.164 WhatsApp/PABX traffic never pays the fallback cost.
- **Brazilian ninth digit is applied on both sides** (`canon`) so a channel stored without the 9 still matches a dial with the 9, and the reverse.
- **Carrier-selection (`0` + 2 digits + DDD) is BR-only** and only when the digit string is 13 or 14 long, so Italian NSNs that start with 0 are not stripped.
- **`LIMIT 2000`**: if the cap is hit, log a warning and treat the fallback as a miss (keep the original error) rather than matching an incomplete set.
- **Canonical DID in the resolve body** is `channel.Address()`, not a freshly formatted number, so it matches what Flows stored.

## Open Questions

None. Carrier-selection format will be confirmed with a real call after the flag is on in staging; the candidate is already implemented and tested.
