# Engineering Specification: Fix Double-Escaped Metadata Strings in WWC Catalog Messages

**Repository**: courier (weni-ai/courier) — backend

**Feature Branch**: `[010-fix-wwc-catalog-newlines]`

**Created**: 2026-12-03

**Status**: Draft

**Cycle**: SDD lite (implement directly from `spec.md`, or run `/speckit-plan` if preferred).

## Origin Without Product Spec

- Product Spec: none
- Problem: Outbound Weni WebChat (`WWC`) catalog messages (`interactive` / `product_list` and `product_carousel`) double-escape JSON string escape sequences (such as `\n`, `\"`, and `\\`) when reading `metadata.body` (and sibling string metadata fields `header_text`, `header`, `footer`, `action`) because `DBMsg` and `mockMsg` extract those keys via `jsonparser.Get` and cast raw JSON bytes directly to `string` instead of decoding JSON escapes. As a result, `json.Marshal` escapes the backslash a second time (`"\\n"`), causing the webchat client to display literal `\n` characters instead of line breaks.
- Acceptance criteria:
  - **AC-01**: When a WWC catalog message has empty `msg.Text()` and `metadata.body` containing newlines (`"line 1\n\nline 2"`), escaped quotes (`"he said \"hi\""`), literal backslashes (`"C:\\folder"`), and non-ASCII UTF-8 characters (`"ç • ã"`), the `POST {base_url}/send` JSON body sent by `handlers/weniwebchat` decodes back to the exact original strings — in particular, `message.text` contains real newline characters (`\n` in JSON, never `\\n`).
  - **AC-02**: Sibling catalog/interactive metadata string fields read through `Msg` accessors (`HeaderText()`, `Header()`, `Footer()`, `Action()`) decode JSON escape sequences (`\n`, `\"`, `\\`, `\t`, `\uXXXX`) identically in both `rapidpro.DBMsg` and `courier.mockMsg`, and WWC `product_list` and `product_carousel` outbound payloads emit single-escaped JSON for `header.text`, `footer.text`, `action.name`, and `product_items[].name`/`description`.
  - **AC-03**: Absent, `null`, non-string (number, boolean, array, object), or malformed JSON values for `body`, `header`, `header_text`, `footer`, and `action` return `""` without panicking, never emit literal `"null"`, and do not fail the send.
  - **AC-04**: Non-catalog WWC messages (`text`, attachments, `quick_replies`, `list_message`, `cta_message`, `custom_data`) produce byte-identical `/send` payloads compared to existing fixtures.
  - **AC-05**: Existing send test suites for other handlers that call `msg.Body()`, `msg.Header()`, `msg.HeaderText()`, `msg.Footer()`, or `msg.Action()` (`handlers/facebookapp`, `handlers/whatsapp`, `handlers/externalv2`) continue to pass without modifying those handlers.
  - **AC-06**: Production `rapidpro.DBMsg` (unmarshaled from queue JSON and scanned from Postgres `msgs_msg.metadata`) is directly verified by unit tests for AC-01, AC-02, and AC-03, matching `mockMsg` behavior.

## Scope in This Repository

**This repository implements**:

- Add a single shared helper `courier.MetadataString(raw json.RawMessage, key string) string` in `msg.go` backed by `jsonparser.GetString` so JSON string escapes are decoded once at the `Msg` accessor boundary.
- Update the five catalog/interactive text accessors — `Header()`, `Body()`, `Footer()`, `Action()`, and `HeaderText()` — in both `backends/rapidpro/msg.go` (`DBMsg`) and `test.go` (`mockMsg`) to delegate to `courier.MetadataString`.
- Add unit tests for `courier.MetadataString` and `DBMsg` metadata decoding, plus WWC flow regression tests (`product_list` and `product_carousel`) covering newlines, quotes, literal backslashes, non-ASCII UTF-8, escaped `header_text`/`footer`/`action`/`product_items`, and non-string/`null` metadata values.
- Add a PATCH release entry in `WENI-CHANGELOG.md` when cutting the release.

**Out of scope here**:

- Removing or refactoring the `WEB_JOIN_LINES = True` workaround in the Electrolux agent (owned by the agent / CX team after this fix is deployed to production).
- Any frontend / webchat-socket workaround replacing literal `\n` with newlines (explicitly rejected; would corrupt intentional literal `\n` text).
- Any Flows or Mailroom change (investigation confirmed `msgs_broadcast.metadata` and `msgs_msg.metadata` already store valid single-escaped `\n`).
- Refactoring `QuickReplies()` or `normalizeQuickReplies()` in `handlers/weniwebchat`, or `parseBacklashes()` in `handlers/facebookapp` / `handlers/whatsapp` (Principle XVI: Contained Changes; those paths have existing slash-normalization behavior and fixtures).
- Changing non-text / identifier metadata getters (`Topic()`, `TextLanguage()`, `IGCommentID()`, `IGResponseType()`, `IGTag()`, `HeaderType()`, `InteractionType()`, `DirectSendTemplateName()`, `ActionType()`, `ActionExternalID()`), which are identifiers/enums outside the catalog text bug context.
- Changing `handlers/weniwebchat/weniwebchat.go` to read `msg.Header()` instead of `msg.HeaderText()` (commit `335626bd` standardized WWC on `header_text`; both accessors are fixed at the `DBMsg`/`mockMsg` layer).

**Depends on**:

- Mailroom continuing to persist valid JSON in `msgs_msg.metadata` and enqueueing `DBMsg` with `metadata.body`, `header_text`, `footer`, `action`, and `products` (already live in production; no upstream change required).
- `weni-webchat-socket` continuing to accept standard JSON on `POST {base_url}/send` (already handles `\n` correctly for plain `text` messages).

## Current State

- `backends/rapidpro/msg.go` (`DBMsg`, lines 1029–1099): `Header()`, `Body()`, `Footer()`, `Action()`, and `HeaderText()` call `jsonparser.Get(*m.Metadata_, key)` and return `string(raw)`. Because `jsonparser.Get` returns raw un-unescaped JSON string bytes, `\n` stays as the two characters `\` + `n`, `\"` stays as `\` + `"`, `\\` stays as `\` + `\`, and a JSON `null` value returns the literal string `"null"`. By contrast, `DBMsg.Products()` (line 1012), `ListMessage()`, `CTAMessage()`, `FlowMessage()`, `OrderDetailsMessage()`, `Carousel()`, and `Buttons()` use `json.Unmarshal`, so nested product fields (`product`, `name`, `description`, etc.) are already properly decoded.
- `test.go` (`mockMsg`, lines 1103–1250): mirrors the exact same `jsonparser.Get` bug in `Header()`, `Body()`, `Footer()`, `Action()`, and `HeaderText()`.
- `msg.go` (lines 188–200): already holds shared metadata decoding helpers used by both `DBMsg` and `mockMsg` (precedent: `ButtonsFromMetadata(raw json.RawMessage) []ButtonComponent`).
- `handlers/weniwebchat/weniwebchat.go` (`sendProductMessage`, lines 468–584): when `len(msg.Products()) > 0 || msg.SendCatalog()`, builds `moPayload` with `message.type = "interactive"`. For `message.text`, it prefers `strings.TrimSpace(msg.Text())` and falls back to `strings.TrimSpace(msg.Body())` (lines 483–487). It also populates `interactive.header.text` from `msg.HeaderText()` (line 504), `interactive.footer.text` from `msg.Footer()` (line 516), and `interactive.action.name` from `msg.Action()` (line 568), then serializes via `json.Marshal(&payload)` in `sendPayload` (line 731). Plain `text` messages read `msg.Text()` (decoded via `json.Unmarshal` / SQL scan), which is why plain text messages are unaffected.
- `handlers/weniwebchat/weniwebchat_test.go` (`productSendTestCases`, lines 846–966): every existing product send test sets a non-empty `Text` and omits `metadata.body`, so the `msg.Body()` fallback path was never covered by tests.
- `handlers/facebookapp/facebookapp.go` (lines 2755–3644), `handlers/whatsapp/whatsapp.go` (lines 895–1531), and `handlers/externalv2/externalv2.go` (lines 353–359): also consume `msg.Body()`, `msg.Header()`, `msg.HeaderText()`, `msg.Footer()`, and `msg.Action()`. `facebookapp` and `whatsapp` wrap them in `parseBacklashes(...)`, which strips `\` when `\/` is present or collapses `\\` to `\`; existing fixtures (including `facebookapp_test.go:2240` `"Catalog Message Send 2 products - With slashes"`) remain compatible because `jsonparser.GetString` decodes `\\/` to `\/`, preserving the `\/` match.
- `backends/rapidpro/msg_test.go`: currently only tests `NewContactFields` on `DBMsg`; has no tests for `Header`, `Body`, `Footer`, `Action`, or `HeaderText`.

## Technical Approach

### Components Affected

| Component | Change | Why |
|-----------|--------|-----|
| `msg.go` | modified: add `MetadataString(raw json.RawMessage, key string) string` | Single source of truth for JSON-unescaped string extraction from message metadata using `jsonparser.GetString` (same pattern as `ButtonsFromMetadata`; Principle XVIII). |
| `backends/rapidpro/msg.go` | modified: update `DBMsg.Header`, `Body`, `Footer`, `Action`, `HeaderText` | Fix the production root cause by delegating to `courier.MetadataString` instead of casting raw `jsonparser.Get` bytes to `string`. |
| `test.go` | modified: update `mockMsg.Header`, `Body`, `Footer`, `Action`, `HeaderText` | Keep test double behavior identical to `DBMsg` via `MetadataString` so handler flow tests exercise the real decoding logic (Principle XIX). |
| `msg_metadata_test.go` (or `msg_buttons_test.go` sibling) | new: unit tests for `MetadataString` | Directly verify `\n`, `\r`, `\t`, `\"`, `\\`, `\/`, `\uXXXX`, UTF-8 (`ç • ã`), and error/edge cases (`nil`, missing key, `null`, number, boolean, array, object, invalid JSON). |
| `backends/rapidpro/msg_test.go` | modified: add `DBMsg` metadata string accessor tests | Prove `DBMsg` after `json.Unmarshal` of a queue payload decodes `body`, `header`, `header_text`, `footer`, and `action` properly (AC-06). |
| `handlers/weniwebchat/weniwebchat_test.go` | modified: add WWC catalog regression flow tests | Reproduce the reported Electrolux bug and verify AC-01, AC-02, AC-03, and AC-04 through `RunChannelSendTestCases` (`product_list`, `product_carousel`, `metadata.body` with empty `Text`, escaped `header_text`/`footer`/`action`/`product_items`, non-string metadata fields). |
| `WENI-CHANGELOG.md` | modified (at release) | Document the PATCH fix under the next release entry (`1.82.1`, Principle VIII). |

### Flow

1. Mailroom enqueues an outgoing `DBMsg` (or Courier loads `msgs_msg` on resend) with `text = ""` and `metadata` JSON containing `"body": "...\n\n• ..."`, `"header_text"`, `"footer"`, `"action"`, and `"products"`.
2. `sender.go` dispatches `msg` to `handlers/weniwebchat.(*handler).SendMsg`, which routes to `sendProductMessage` because `len(msg.Products()) > 0 || msg.SendCatalog()`.
3. `sendProductMessage` reads `msg.Text()` (empty) and falls back to `strings.TrimSpace(msg.Body())`; it also reads `msg.HeaderText()`, `msg.Footer()`, `msg.Action()`, and `msg.Products()`.
4. `DBMsg.Body()` (and `Header`, `HeaderText`, `Footer`, `Action`) checks `m.Metadata_ == nil` and calls `courier.MetadataString(*m.Metadata_, key)`.
5. `courier.MetadataString` calls `jsonparser.GetString(raw, key)`:
   - For valid JSON strings, `jsonparser.GetString` unescapes all JSON escape sequences (`\n` → `0x0A`, `\"` → `"`, `\\` → `\`, `\/` → `/`, `\t`, `\r`, `\uXXXX`) and returns the decoded Go `string` while preserving literal UTF-8 bytes (`ç`, `•`, `ã`).
   - For empty metadata, missing keys, `null`, non-string JSON types, or malformed JSON, `jsonparser.GetString` returns a non-nil error and `MetadataString` returns `""` (explicitly handled per the `Msg` accessor contract, documented with a why-comment).
6. `sendProductMessage` populates `basePayload.Message.Text`, `interactive.header.text`, `interactive.footer.text`, and `interactive.action.name` with the decoded Go strings, and `sendPayload` encodes the struct once with `json.Marshal(&payload)`.
7. `POST {base_url}/send` receives valid JSON with single-escaped `\n`, `\"`, and `\\` — matching plain `text` messages.

### Rejected Alternatives

- **Decode `metadata.body` directly inside `handlers/weniwebchat/weniwebchat.go` (bypassing `msg.Body()`)**: rejected. That leaves the root cause broken in `DBMsg` and `mockMsg`, duplicates metadata parsing, and leaves `Header()`, `HeaderText()`, `Footer()`, and `Action()` buggy across WWC and other channels (violates Principle XVIII: fix root causes rather than masking with workarounds).
- **Replace literal `\n` in the webchat frontend or `weni-webchat-socket`**: rejected. Masks a Courier encoding bug and would corrupt legitimate messages that intentionally contain a literal backslash followed by `n`.
- **Replace all `jsonparser.Get` calls across `DBMsg` (including `QuickReplies()`, `Topic()`, `IG*`, etc.)**: rejected. Out of scope (Principle XVI) and changing `QuickReplies()` would break existing `normalizeQuickReplies` / `parseBacklashes` fixtures and violate AC-04.
- **Unmarshaling the entire `metadata` JSON into a struct on every accessor call**: rejected. `metadata` can contain large `products` arrays and up to 16 KiB of `custom_data`; `jsonparser.GetString` extracts a single key with zero full-document allocation, matching the existing `DBMsg` design.

## Contracts

| Interface | Change | Version impact | Backward compatible |
|-----------|--------|----------------|---------------------|
| Outgoing WWC `POST {base_url}/send` payload (`interactive` / `product_list` and `product_carousel`) | modified (bug fix): `message.text` (from `metadata.body`), `interactive.header.text`, `interactive.footer.text`, and `interactive.action.name` now serialize decoded JSON strings instead of double-escaping backslashes | **PATCH** (`1.82.1`) | yes — fixes malformed double-escaped text to match the existing JSON contract already used by plain `text` messages |
| `courier.MetadataString(raw json.RawMessage, key string) string` | added (internal Go helper in module `github.com/nyaruka/courier`) | **PATCH** (additive internal helper; `courier.Msg` interface unchanged) | yes — no existing signature changed |
| Input `msgs_msg.metadata` / Redis send queue JSON | unchanged | none | yes |

**Consumers affected**: `weni-webchat-socket` and webchat clients automatically render real line breaks in WWC catalog messages once Courier is deployed. The Electrolux agent team can disable its temporary `WEB_JOIN_LINES = True` workaround after verifying production logs. Other handlers consuming `msg.Body()`/`Header()`/`HeaderText()`/`Footer()`/`Action()` (`facebookapp`, `whatsapp`, `externalv2`) transparently receive properly decoded strings.

## Data Model and Migrations

This change persists no new state and modifies no Postgres table, Redis key, or queue payload format. `msgs_msg.metadata` is only read at send time. No Flows migration or `backends/rapidpro/schema.sql` change is required, and rolling back to the previous Courier binary remains completely safe against the same tables and queued messages (Principle XXI).

## Non-Functional Requirements

### Peak Load

Same measured Courier service peak as specs 005–009, stated as a peak: **242.9 req/s** (1-minute rate, 2026-10-28 14:06 UTC; Mimir `istio_requests_total{destination_workload="courier", reporter="destination"}`, 2026-10-07 to 2026-11-06; per-route WWC outbound peak is not separately metered and this fix adds zero new outbound requests).

- **Added work per catalog send**: none in I/O (zero additional HTTP calls, SQL queries, or Redis operations). CPU impact is negligible: `jsonparser.GetString` scans the same key as `jsonparser.Get` and unescapes using a stack buffer, allocating only when escape sequences are present.
- **Statelessness**: no in-process or local-disk state added.

### Observability

- No new application log lines or Sentry events are added; message text and metadata bodies MUST NOT be written to structured logs or Sentry (Principles III and XIII).
- Existing WWC channel logs (`Message Sent` / `Message Send Error` in `handlers/weniwebchat/weniwebchat.go:745`) continue to record the outbound HTTP request/response dump correlated by `channel_uuid` and `msg_id`, allowing direct post-deploy verification via `channels_channellog.request` (same SQL query from the bug report).
- Error handling discipline (Principle III): `courier.MetadataString` explicitly inspects `err != nil` from `jsonparser.GetString` and returns `""` with a why-comment explaining that missing, `null`, or non-string metadata keys map to empty string under the `Msg` contract, rather than discarding errors with `_`.

### Failure Handling

- Outbound HTTP behavior in `handlers/weniwebchat/weniwebchat.go` is unchanged: `sendPayload` uses `utils.MakeHTTPRequestWithRetry` (backed by shared `utils.GetHTTPClient()` with explicit timeout — never `http.DefaultClient`) with 3 attempts, 500 ms exponential backoff with jitter, and an `Idempotency-Key` header (`{channel_uuid}-{unix_nano}`). Retries apply only to transient network errors, timeouts, 429, and 502–504; 4xx errors are not retried and mark `MsgFailed`.
- Malformed JSON or non-string metadata values (`null`, number, boolean, array, object) for `body`, `header`, `header_text`, `footer`, or `action` return `""` from `MetadataString` without panicking and without failing the send.
- `json.Marshal` failures in `sendPayload` continue to record a channel log error and set `MsgFailed`.

### Security and Authorization

- **Trust boundary**: `msg.Metadata()` arrives from Mailroom / Postgres `msgs_msg` and carries user/agent-authored text; per Principle IX it is validated at the decoding boundary (`jsonparser.GetString` enforces JSON string type and valid escape decoding, rejecting non-string JSON types instead of forwarding raw JSON tokens like `"null"` or `"{...}"`).
- **Injection / escaping**: decoded Go strings are serialized solely through `encoding/json.Marshal` (never interpolated into SQL, shell commands, file paths, or outbound URLs).
- **Authorization & secrets**: no routes added or modified, no authentication checks altered, and no secrets added. Outbound WWC `/send` continues to use the channel's configured `base_url` resolved by channel UUID.

## Test Strategy

| Acceptance criterion | How this repository proves it |
|----------------------|-------------------------------|
| AC-01 | New regression `ChannelSendTestCase` in `handlers/weniwebchat/weniwebchat_test.go` (`productSendTestCases`): `Text: ""` with `Metadata` containing `body` with `\n\n`, `\"`, `\\`, and UTF-8 `ç • ã` (matching the bug report's Electrolux payload). Runs through `RunChannelSendTestCases`, asserts `Status == sent`, exact `RequestBody`, AND explicitly decodes the sent JSON body in a dedicated test to verify `message.text == "linha 1\n\nlinha 2\n\"oi\" C:\\pasta ç • ã"`. |
| AC-02 | Regression tests in `handlers/weniwebchat/weniwebchat_test.go` for both `product_list` and `product_carousel` with escapes (`\n`, `\"`, `\\`, `\u2022`, UTF-8) in `body`, `header_text`, `footer`, `action`, and `product_items[].name`/`description`; plus unit tests in `msg_metadata_test.go` and `backends/rapidpro/msg_test.go` covering all five accessors (`Header`, `Body`, `Footer`, `Action`, `HeaderText`). |
| AC-03 | Table-driven unit tests in `msg_metadata_test.go` and `backends/rapidpro/msg_test.go` passing `nil`, empty JSON, missing key, `null`, integer, boolean, array, object, and malformed JSON → all return `""` without panic; plus a WWC `ChannelSendTestCase` where `metadata.header_text` and `metadata.footer` are `null` / non-string and send still succeeds without `"null"` in the payload. |
| AC-04 | All existing cases in `handlers/weniwebchat/weniwebchat_test.go` (`sendTestCases` including `Plain Send`, `Quick Replies Send`, `List Message Send`, `CTA Message Send`, `AC-C1`–`AC-C6`, and existing `productSendTestCases`) remain unchanged and pass. |
| AC-05 | Run existing suites `go test ./handlers/facebookapp/... ./handlers/whatsapp/... ./handlers/externalv2/... ./handlers/weniwebchat/...` (and full `go test -p=1 ./...`) with zero changes to those handlers; specifically confirms `facebookapp_test.go` `"Catalog Message Send 2 products - With slashes"` passes unchanged. |
| AC-06 | New tests in `backends/rapidpro/msg_test.go` unmarshaling a full `DBMsg` queue JSON payload (including `metadata` with escapes and non-string edge cases) and asserting `Body()`, `Header()`, `HeaderText()`, `Footer()`, and `Action()` return exact decoded values, matching `mockMsg` via shared `courier.MetadataString`. |

**Flow coverage**: outbound WWC catalog send from `courier.Msg` (with `Text == ""` and populated `Metadata`) → `handlers/weniwebchat.(*handler).SendMsg` → `sendProductMessage` → `sendPayload` → `httptest.Server` `POST /send` via `RunChannelSendTestCases` and `captureSendBodies`, covering both `product_list` and `product_carousel`.

**Failure paths covered**: non-string / `null` / malformed metadata values (return `""`, send succeeds without emitting `"null"`), missing `base_url`, and existing HTTP 500 provider failure in `handlers/weniwebchat/weniwebchat_test.go` (`Invalid Text Send` / `Invalid Media Send`).

**Stubbed at the boundary**: WWC socket `POST {base_url}/send` is stubbed with `httptest.Server` via `prepareSendMsg` (`ConfigBaseURL`). No live websocket, Postgres, Flows, or Mailroom required for the handler and unit tests; full CI suite runs against hermetic CI service containers (Principle XIX).

## Rollout and Rollback

1. Merge PR to `main` after approved review and green CI (`go test -p=1 ./...`, Principle I).
2. Add a `1.82.1` PATCH entry to `WENI-CHANGELOG.md` and cut tag `1.82.1` (Principle VIII).
3. Deploy to staging/QA (e.g., `weniqatest--electrolux`) and send a WWC catalog message containing paragraph breaks (`\n\n`). Verify via the bug report's SQL check on `channels_channellog.request` that `strpos(l.request, E'\\\\n') > 0` is `false` and the webchat renders separate lines.
4. Promote `1.82.1` to production. Once confirmed in production, the Electrolux agent can revert `WEB_JOIN_LINES = True` to restore multi-line catalog copy.
5. **Rollback**: redeploy `1.82.0`. No schema, Redis key, or config changes exist, so rollback is immediate and lossless (returns to prior double-escaping behavior only).

## Constitution Alignment

| Principle | How this spec complies | Exception + justification |
|-----------|------------------------|---------------------------|
| I. Reviewed Changes | Enters `main` via PR with review and green `.github/workflows/ci.yml` | none |
| II. Secrets and Supply Chain | No new secrets or external dependencies (`github.com/buger/jsonparser v1.1.1` is already in `go.mod`) | none |
| III. Structured, Privacy-Safe Observability | No message text or PII logged; `MetadataString` explicitly handles `jsonparser.GetString` errors with a why-comment rather than discarding with `_` | none |
| IV. Versioned Contracts | PATCH bug fix (`1.82.1`) restoring single-escaped JSON on WWC catalog `/send` payloads; backward compatible | none |
| V. Specification Traceability | Opens with `## Origin Without Product Spec` in exact constitution format | none |
| VI. No Silent Divergence | Does not apply (no Product Spec) | none |
| VII. Conventional, Atomic Commits | Atomic `fix:` and `test:` commits under 50 chars | none |
| VIII. Release Changelog | PATCH entry `1.82.1` in `WENI-CHANGELOG.md`; upstream `CHANGELOG.md` untouched | none |
| IX. Never Trust the Client | Validates metadata key JSON string type via `jsonparser.GetString`; rejects non-string types instead of passing raw bytes; output encoded via `json.Marshal` | none |
| X. Fail Gracefully and Predictably | No panic on malformed/non-string metadata; existing `utils.GetHTTPClient()` timeouts and `MsgFailed` handling unchanged | none |
| XI. Bounded Retry Over REST | Existing `MakeHTTPRequestWithRetry` (3 attempts, 500 ms exponential backoff + jitter, `Idempotency-Key`, 4xx non-retriable) unchanged | none |
| XII. Stateless, Peak-Sized Services | Stateless; peak declared (242.9 req/s service peak, zero added I/O) | Per-route WWC outbound peak is not isolated in Istio metrics; service-wide peak reused (same as specs 005–009) |
| XIII. Diagnosable Errors | No new Sentry reports; existing channel logs retain opaque `channel_uuid` and `msg_id` | none |
| XIV. Tests Exercise Flows | Flow tests via `RunChannelSendTestCases` + decoded JSON assertion + `DBMsg` unit tests + failure/non-string edge cases | none |
| XV. Explicit Over Clever | Small, explicit `MetadataString` helper; no hidden side effects or magic literals | none |
| XVI. Contained Changes | Scoped to `MetadataString` and the 5 catalog/interactive text accessors in `DBMsg`/`mockMsg` plus tests; no drive-by edits to `QuickReplies`, `facebookapp`, `whatsapp`, or unrelated getters | none |
| XVII. Code Clarity and Language | Spec, code, comments, and tests in English; why-comment only where explaining the empty-string fallback contract | none |
| XVIII. Proportional Design | Fixes the root cause in one shared helper (`MetadataString`, matching `ButtonsFromMetadata`) instead of adding a WWC-only workaround or new flags | none |
| XIX. Verification Integrity | Tests exercise real `MetadataString`, `DBMsg`, `mockMsg`, and `weniwebchat.SendMsg` against `httptest.Server`; no live external calls | none |
| XX. Explicit, Scoped Authorization | No routes or DB queries added or widened; existing channel resolution and scoping untouched | none |
| XXI. Backward-Compatible Data Evolution | Read-only change on existing `msgs_msg.metadata`; no schema changes; safe to roll back independently of Flows/Mailroom | none |

## Implementation Decisions

- **Fix at the `Msg` metadata accessor layer via `courier.MetadataString` in `msg.go`**: follows the existing `ButtonsFromMetadata` precedent so `rapidpro.DBMsg` and `courier.mockMsg` share a single source of truth for JSON string unescaping.
- **Fix all five catalog/interactive text getters (`Header`, `Body`, `Footer`, `Action`, `HeaderText`) together**: all five are free-text fields read with the identical `jsonparser.Get` bug and used in catalog/interactive outbound messages; fixing all five eliminates the same latent escaping bug in headers, footers, and action labels without widening scope to `QuickReplies()` or identifier getters.
- **Keep `handlers/facebookapp` and `handlers/whatsapp` (`parseBacklashes`) untouched**: `parseBacklashes` already runs on `json.Unmarshal`-decoded fields in those handlers, and existing slash-handling fixtures remain passing after `jsonparser.GetString` decoding. Cleaning up `parseBacklashes` is a separate refactoring concern (Principle XVI).
- **Treat non-string / `null` / malformed metadata values as `""`**: `jsonparser.GetString` returns an error for `null` and non-string JSON types, preventing literal `"null"` from leaking into outbound messages while keeping sends resilient.
- **Keep `handlers/weniwebchat/weniwebchat.go` unchanged**: `sendProductMessage` already delegates to `msg.Body()`, `msg.HeaderText()`, `msg.Footer()`, `msg.Action()`, and `msg.Products()`, and marshals once via `json.Marshal(&payload)`. Fixing the root cause in `DBMsg`/`mockMsg` resolves the bug cleanly with zero handler workarounds.

## Open Questions

None.
