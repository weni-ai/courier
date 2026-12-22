<!--
Sync Impact Report:
- Version change: 2.1.0 → 2.2.0 (MINOR: Principle I materially expanded with the
  pull-request size limit added to the canonical root base after release 1.2.0; no
  principle removed, renumbered or redefined)
- Modified principles:
  I. Reviewed Changes on a Protected Main Branch — pull requests MUST stay below 2,000
     changed lines (additions plus deletions), excluding machine-generated artifacts;
     larger changes MUST be split into stacked or sequential PRs, each leaving `main`
     working. Project layer: the repository's machine-generated paths are listed
     (`go.sum`, `Code generated` Go files, `testdata/` fixtures, Spec Kit tooling under
     `.specify/` except `memory/`, `.cursor/skills/speckit-*/`,
     `.cursor/rules/specify-rules.mdc`) with a `git diff --shortstat` measurement
     command. Title kept because plans in `specs/` cite it.
- Added principles: none
- Added sections: none
- Removed sections: none
- Article-by-article check against `main`: the root base differs from release 1.2.0
  only in "Version Control and Review"; the backend base is unchanged. Every other
  article of both bases is already covered by Principles II–XXI.
- Numbering: principles I–XXI keep their numbers because specs in `specs/` cite them
  by number.
- Templates requiring updates:
  ✅ .specify/templates/plan-template.md — Constitution Check defers to this file; no edit required
  ✅ .specify/presets/vtex-cx-engineering/templates/spec-template.md — unchanged on canonical `main`; no edit required
  ✅ .specify/extensions/vtex-cx-review — reads the `Domains:` provenance line below; no edit required
  ✅ .specify/templates/tasks-template.md — no edit required
- Follow-up TODOs:
  TODO(PR_SIZE_CHECK): no CI job measures the PR size limit today; reviewers run the
    Principle I command by hand. Evaluate adding it to `.github/workflows/ci.yml` in a
    dedicated change.
  TODO(PRODUCT_SPEC_REPO): the product-spec repository that derived engineering specs inherit
    from is not referenced anywhere in this repo; record it here once known.
  TODO(PEAK_LOAD): no declared peak load exists for Courier (inbound webhooks/s, outbound sends/s);
    the next engineering spec touching throughput MUST declare it (Principle XII).
  TODO(BRANCH_PROTECTION): confirm that `main` on weni-ai/courier enforces required review and a
    green CI run at the platform level (Principle I).
  TODO(RETRY_5XX): `utils.shouldRetryTransient` retries 429/502/503/504 and transient network
    errors but not HTTP 500; evaluate against Principle XI in a dedicated change.
  TODO(SPOOL_EXCEPTION): the local-disk spool is accepted as a documented exception to Principle XII;
    revisit when a shared durable fallback is available.
  TODO(STATUS_AUTH): audit authentication of the operational/status endpoints against
    Principles IX and XX.
  TODO(METRICS_AUTH): decide and document the access policy for the metrics endpoint
    (Principle XX).
  TODO(WEBHOOK_REPLAY): audit replay/expiry protection of signed webhooks (Principle IX).

Provenance:
- Source: weni-ai/vtex-cx-engineering-constitutions (main @ ac3fddfb4bbe938ef3f989d9af3a3ac3ef1b3db7,
  2026-12-01: release 1.2.0 plus PR #12 "cap pull request size below 2,000 lines")
- Bases: base-constitution.md, backend/base-constitution.md
- Domains: backend
- Precedence: root > backend > project adaptation
-->

# Courier (Weni) Constitution

Courier is Weni's fork of `nyaruka/courier`: a Go messaging gateway that receives
channel webhooks, normalizes them into messages, statuses and events, and sends
outgoing messages to 70+ channel providers (WhatsApp Cloud/on-premises, Facebook,
Instagram, Telegram, Weni Webchat, SMS aggregators, and others). Every principle
below applies to all code in this repository.

## Core Principles

### I. Reviewed Changes on a Protected Main Branch

- All code MUST enter `main` through a pull request on `weni-ai/courier`.
- A merge MUST require at least one approved review and a green CI run
  (`.github/workflows/ci.yml`).
- Direct pushes to `main` MUST be blocked via GitHub branch protection, not by
  convention.
- Pull requests MUST stay below 2,000 changed lines (additions plus deletions),
  excluding machine-generated artifacts. Larger changes MUST be split into
  smaller, reviewable pull requests (stacked or sequential), each leaving `main`
  in a working state (it builds and CI is green).
- In this repository, only these paths count as machine-generated artifacts:
  - `go.sum`, written by the Go toolchain (`go.mod` counts);
  - Go files carrying the standard `// Code generated ... DO NOT EDIT.` header
    (none exist today; the exclusion applies once one is introduced);
  - fixture files under `testdata/` directories: today the provider webhook
    payloads in `handlers/facebookapp/testdata/` (JSON) and the media samples in
    `handlers/testdata/` (`.webp`). The `_test.go` files that use them count;
  - Spec Kit tooling written by the `specify` CLI: `.specify/` except
    `.specify/memory/`, `.cursor/skills/speckit-*/`, and
    `.cursor/rules/specify-rules.mdc`.
- Everything else counts, including `specs/`, `.specify/memory/constitution.md`,
  `backends/rapidpro/schema.sql`, and `WENI-CHANGELOG.md`. The size of a pull
  request is measured against its base with the command below; a file with a
  `Code generated` header is subtracted by hand:

```bash
git diff --shortstat origin/main...HEAD -- . \
  ':(exclude)go.sum' \
  ':(glob,exclude)**/testdata/**' \
  ':(glob,exclude).specify/*' \
  ':(glob,exclude).specify/[!m]*/**' \
  ':(glob,exclude).cursor/skills/speckit-*/**' \
  ':(exclude).cursor/rules/specify-rules.mdc'
```

**Rationale:** the policy is only real when enforced by the platform, not by
trust. Peer review and a protected main branch keep history auditable and prevent
unreviewed changes from reaching production. Keeping pull requests under 2,000
changed lines preserves both human and automated review quality, avoids silent
skips from diff-size limits, reduces merge conflicts, and makes regressions
easier to isolate and revert. Naming the excluded paths keeps the limit
mechanically checkable instead of leaving "generated" to each reviewer's reading.

### II. Secrets and Supply Chain

- Secrets (channel tokens, app secrets, `COURIER_DB`/`COURIER_REDIS` credentials,
  AWS keys, Sentry DSN) MUST never be committed to the repository, including
  local helper scripts, test fixtures, and git remote URLs shared in docs.
- Secrets MUST be provided by an external secrets manager and injected at
  runtime through `COURIER_*` environment variables.
- Access MUST follow least privilege by default.
- Dependencies MUST come only from trusted sources declared in `go.mod`/`go.sum`
  and MUST be checked for known vulnerabilities (e.g. `govulncheck`).

**Rationale:** leaked credentials and untrusted dependencies are among the most
common and most damaging breaches; prevention is far cheaper than remediation.

### III. Structured, Privacy-Safe Observability

- Logs MUST be structured (logrus fields, not interpolated strings) and MUST
  never contain secrets or sensitive personal data. URN paths (phone numbers,
  usernames, e-mails) and message text MUST NOT be written to application logs.
- Channel logs MUST redact provider credentials before persistence.
- Errors MUST be traceable across components through correlation identifiers
  (channel UUID, channel-log UUID, message UUID / external ID).
- Errors MUST NOT be silently swallowed: a returned `error` MUST either be
  handled explicitly as part of expected control flow or recorded with
  structured context (log fields, channel-log error, errored status). Discarding
  an error with `_` or an empty branch MUST be justified where it happens.

**Rationale:** structured, privacy-safe telemetry is what makes incidents
diagnosable without creating new data-exposure risks, while forbidding silent
error discards prevents failures from disappearing without a trace.

### IV. Versioned Contracts

- Any change to a public interface MUST be versioned following SemVer. Public
  interfaces include: inbound webhook routes (`/c/<type>/<uuid>/...`), outgoing
  provider payloads, the message/status/event payloads written to Postgres,
  Redis/Valkey queues and RabbitMQ consumed by Mailroom and other Weni services,
  and the `COURIER_*` configuration surface.
- Changes MUST be backward compatible or ship with an announced deprecation path.
- Silent breaking changes MUST NOT be introduced.

**Rationale:** consumers depend on stable contracts; explicit versioning and
deprecation give them a predictable path to adapt without outages.

### V. Specification Traceability

- An engineering spec in `specs/` either derives from a product spec or originates
  in engineering (hotfix, fix, technical debt, upstream sync). Both are regular
  paths; neither requires a justification, and either MAY follow the full or the
  lite cycle.
- **Derived from a product spec:**
  - The engineering spec MUST derive from exactly one approved product spec and
    MUST reference it through an immutable, pinned version (commit or tag). A
    mutable URL or ID alone MUST NOT be used.
  - The product spec MUST exist and be tagged before its engineering spec is
    created.
  - The engineering spec MUST NOT redefine the "what" it inherits: problem, scope,
    success criteria, and binding decisions belong to the product spec.
  - A technical architecture document SHOULD be produced for non-trivial features;
    when it exists it MUST be linked from the engineering spec, pinned by
    commit/tag. Its absence MUST NOT block the engineering spec.
  - The spec MUST open with an inheritance section in exactly this format:

```
## Inheritance from Product Spec
- Product Spec: <title> — <URL>
- Pinned version: <commit/tag>
- Architecture doc: <none | URL + commit/tag>
- Inherited binding decisions: <short list>
- Scope of this spec: <slice implemented by this repo>
- Divergences: <none | link to amendment>
```

- **Originated in engineering:** the spec states its own "what" and MUST open with
  an origin section in exactly this format:

```
## Origin Without Product Spec
- Product Spec: none
- Problem: <what is wrong or missing, in one or two sentences>
- Acceptance criteria: <observable outcomes that prove the change is done>
```

**Rationale:** traceability from intent to technical execution keeps decisions
auditable and lets any change be traced back to the need that justified it. When
the change is born in product, pinning the product spec's version guarantees every
team (Courier, Mailroom, Flows, etc.) implements the same version of a feature.
When the change is born in engineering — a provider API break, a memory leak, an
upstream merge — the engineering spec itself is the origin, and its problem and
acceptance criteria are what the change is verified against. An optional
architecture doc avoids blocking trivial designs; a fixed opening format for each
path keeps the origin machine-checkable across repositories.

### VI. No Silent Divergence

- When a technical need contradicts something inherited from the product spec —
  scope, success criteria, or a binding decision — the divergence MUST NOT be
  implemented silently in code.
- It MUST be raised as an amendment in the product repository and recorded in the
  `Divergences` field of the engineering spec, linking to that amendment.
- Once the amendment is approved and tagged, the engineering spec's
  `Pinned version` MUST be updated to it.
- A technical difference that contradicts nothing inherited is an implementation
  decision, not a divergence, and MUST be recorded in the engineering spec.
- This principle applies only to engineering specs derived from a product spec;
  a spec originated in engineering inherits nothing it could diverge from.

**Rationale:** with the product spec as single source of truth, a silent code
deviation makes intent and implementation drift apart with no audit trail.

### VII. Conventional, Atomic Commits

- Commits MUST follow Conventional Commits: `<type>: <description>`, with type in
  `feat`, `fix`, `docs`, `refactor`, `test`, `chore`.
- The description MUST be imperative, specific, and at most 50 characters.
- Commits MUST be atomic: one logical change per commit.

**Rationale:** conventional commits enable automated changelog generation and
semantic versioning; atomic commits simplify bisecting, reverting, and reviewing.

### VIII. Release Changelog

- Courier is a deployable service, not a public library; the root requirement of
  Keep a Changelog format therefore does not bind it. Release notes still MUST be
  maintained.
- Every Weni release MUST have an entry in `WENI-CHANGELOG.md` whose version
  matches the git tag (`X.Y.Z`, pre-releases `X.Y.Z-<suffix>`), and every
  user-facing change MUST be listed under that entry.
- Version bumps MUST follow SemVer. `CHANGELOG.md` is the upstream (nyaruka)
  history and MUST NOT be edited for Weni releases.

**Rationale:** a maintained changelog communicates impact to operators and
downstream services and serves as release documentation; SemVer alignment sets
predictable upgrade expectations.

### IX. Never Trust the Client

- Everything reaching Courier from outside — provider webhooks, Weni Webchat
  clients, internal API callers, queue messages — MUST be treated as potentially
  malicious, incomplete, or incorrect until validated.
- Every external input MUST be validated for type, format, range, and business
  rules at the handler boundary (`handlers/<channel>/`) before it is written as a
  message, status, or event.
- External input MUST NOT be interpolated directly into SQL (use `sqlx` bound
  parameters), shell commands, templates, file paths, or outbound URLs. Media and
  callback URLs taken from a payload MUST be validated before Courier fetches
  them.
- Inbound webhooks and tokens MUST be verified for authenticity before any side
  effect (DB write, queue push, outbound call). Where the provider supplies
  signatures, timestamps, or nonces (e.g. `X-Hub-Signature` for Meta channels),
  the handler MUST verify the signature with a server-fixed algorithm, compare
  secrets in constant time (`hmac.Equal` / `subtle.ConstantTimeCompare`), and
  reject expired or replayed requests.
- **Documented exception — providers without signing:** for providers that offer
  no signature or token mechanism, authenticity rests on the unguessable channel
  UUID in the route (`/c/<type>/<uuid>/...`) plus any shared secret the channel
  config allows. A spec adding or changing such a handler MUST record which
  mechanism replaces the signature.
- Authorization MUST be enforced server-side on every request, regardless of
  checks performed by the caller (Principle XX).

**Rationale:** clients and external producers run outside the server's control
and can be inspected, modified, replayed, or bypassed. Validating inputs,
parameterizing queries and outbound targets, and verifying authenticity before
side effects prevent injection, SSRF, replay, and privilege escalation that
client-side checks can never stop. The unsigned-provider exception exists because
Courier cannot impose signing on third-party providers; making it explicit per
handler keeps the weaker path visible.

### X. Fail Gracefully and Predictably

- Calls to external dependencies (channel providers, Postgres, Redis/Valkey,
  RabbitMQ, S3, Weni services) MUST have explicit timeouts and MUST NOT block
  indefinitely. Outbound HTTP MUST use the shared clients in `utils/http.go`
  (`GetHTTPClient`/`MakeHTTPRequest*`) or a client with an explicit timeout;
  `http.DefaultClient` MUST NOT be used.
- Multi-step writes that must succeed or fail together MUST run atomically (a
  single SQL transaction, or an atomic Redis script such as a Lua
  compare-and-set) so a partial failure cannot leave persisted state
  inconsistent or trigger external side effects before the write commits.
- Failures MUST be handled explicitly and surfaced as consistent responses
  (`handlers/responses.go`, channel-log errors, `MsgStatus` errored/failed) —
  never as unhandled panics or leaked internal details to webhook callers.

**Rationale:** failure is a certainty, not an edge case. Timeouts, atomic writes,
and explicit error boundaries keep partial outages contained and observable
instead of letting one failing provider corrupt state, take down the gateway, or
expose internals.

### XI. Bounded Retry Over REST

- When data is propagated between services over REST, a failure MUST be retried
  rather than dropped.
- A retry MUST be attempted only for failures that could plausibly succeed on
  another attempt — connection error, timeout, HTTP 5xx, HTTP 429 — and MUST NOT
  be attempted on a 4xx that reflects a defect in the request.
- A retry MUST only be applied to an idempotent operation or one protected by a
  deduplication key; otherwise the operation MUST be made idempotent.
  `utils.MakeHTTPRequestWithRetry` (attempt cap, exponential backoff with jitter,
  `Idempotency-Key` header) is the default mechanism.
- Every retry policy MUST declare a maximum number of attempts and a backoff
  strategy as named constants; unbounded retry MUST NOT be used.
- When attempts are exhausted, the failure MUST be logged and MUST remain
  recoverable (errored status for Mailroom retry, channel log, or spool) — it
  MUST NOT be silently discarded.

**Rationale:** propagation fails for transient reasons far more often than for
permanent ones, so retry keeps services converging. Retrying rejected or
non-idempotent requests multiplies load or duplicates effects; bounds stop the
mechanism from becoming the outage; recoverable exhaustion prevents data from
vanishing between two services that each believe they succeeded.

### XII. Stateless, Peak-Sized Services

- Courier MUST be stateless so it can scale horizontally: state that outlives a
  single request MUST live in a shared external store (Postgres, Redis/Valkey,
  S3), not in process memory or on local disk.
- In-process caches (e.g. `go-cache`) MAY be used only as non-authoritative,
  TTL-bounded caches whose loss changes latency, never correctness.
- **Documented exception — spool:** the local spool (`COURIER_SPOOL_DIR`,
  `spool.go`) MAY persist messages and statuses to local disk only as a
  write-ahead fallback while the database is unavailable, and MUST be flushed
  back to the database. New features MUST NOT add other local-disk state.
- The peak load a feature is expected to sustain MUST be declared in its
  engineering spec, stated as peak and not as average.
- Collection queries MUST be bounded (`LIMIT`, batch size, or explicit cap) and
  served by an index on their hot filter path; N+1 query loops and spawning OS
  processes inside request handlers MUST NOT be introduced.
- Long-running bulk or fan-out work SHOULD run asynchronously (queues, `batch`
  committers, background workers) and idempotently rather than blocking webhook
  handling.
- Shared cache keys in Redis/Valkey for scoped data MUST include the scope
  identifier (channel UUID or org ID, plus contact identifier when contact
  specific), MUST set an explicit TTL, and MUST be invalidated or versioned by
  every write path that mutates the underlying data.

**Rationale:** capacity is a design input, not an incident discovery; sizing for
average traffic fails exactly at seasonal peaks. Statelessness is what makes
adding instances a valid answer to load, and bounded queries, background
offloading, and scope-isolated caches are what let those instances sustain the
declared peak without exhausting connections or leaking data across channels and
orgs. The spool exception is accepted because it is the inherited mechanism that
prevents message loss during database outages; it holds no state shared across
requests and drains automatically.

### XIII. Diagnosable Errors

- Every error reported to Sentry MUST carry enough context to be located and
  filtered without reproducing it: at minimum the project/org identifier, the
  account identifier (channel UUID), the user identifier (contact UUID), and the
  correlation identifier (channel-log UUID or message UUID).
- Those identifiers MUST be opaque. Sensitive personal data — names, e-mail
  addresses, phone numbers or other URN paths, government identifiers, message
  bodies — MUST NOT be attached to an error report under any circumstance.

**Rationale:** an error without identifying context can be counted but not
investigated. Opaque identifiers give the filtering an investigation needs while
keeping reports free of personal data, as Principle III requires.

### XIV. Tests Exercise Flows

- Every flow MUST have at least one test covering the complete use case through
  its real entry point, authenticity/authorization check, and persistence layer:
  inbound webhook → written msg/status/event via `RunChannelTestCases`, and
  outgoing send → provider request and resulting status via
  `RunChannelSendTestCases`.
- Isolated unit tests SHOULD be used for edge cases and input variations, but
  MUST NOT be the only coverage a flow has.
- Every flow MUST cover its success path and its failure paths (invalid payload,
  provider 4xx/5xx, timeout). An error path no test exercises MUST NOT be
  considered covered.
- Every flow guarded by a signature, token, or credential MUST also cover refusal
  paths (missing or bad signature, wrong token, unknown or inactive channel)
  proving the request is rejected and leaves persisted state unchanged.

**Rationale:** isolated tests can be green while their composition is broken.
Flow tests through the real entry point prove routing, authenticity checks, and
persistence work together, and failure and refusal paths are the least exercised
in development and the most expensive in production.

### XV. Explicit Over Clever

- What code does MUST be evident where it happens; hidden side effects and
  implicit control flow MUST NOT be introduced to save lines.
- Any literal that carries meaning — threshold, limit, timeout, retry count,
  provider API version, payload size cap — MUST be a named constant. Literals
  with no meaning beyond their value (index 0, increment 1) are exempt.
- Comment rules live in Principle XVII.

**Rationale:** code is read far more often than written, usually without the
context that made the clever version feel obvious. An unexplained literal is a
decision nobody can review; explicit control flow and named constants make
operational limits auditable at the call site.

### XVI. Contained Changes

- A change MUST be limited to the context it was asked to address. Refactoring,
  renaming, reformatting, or behaviour adjustments outside that context —
  including in inherited upstream code and in unrelated channel handlers — MUST
  NOT ride along; each belongs to its own change.
- This governs the scope of a change as a whole; Principle VII governs how it is
  split into commits, and an in-scope change MAY span several commits.

**Rationale:** a change beyond its stated scope is a change nobody reviewed on
purpose. It hides the intended fix, makes the diff expensive to read, and turns
a revert into a choice between losing the fix and keeping an unrelated
regression. In a fork, out-of-scope edits to upstream code also make future
upstream merges harder.

### XVII. Code Clarity and Language

- All code, identifiers, comments, commit messages, and technical documentation
  (including `specs/`) MUST be written in English; provider- or domain-specific
  terms that only carry meaning in their original language MAY remain
  untranslated.
- Code MUST prioritize clarity over brevity or cleverness.
- Comments MUST explain why: the constraint, trade-off, or non-obvious provider
  behaviour. They MUST NOT restate what the code already expresses; code that
  needs a comment to explain what it does SHOULD be rewritten to say it directly.
- Dead branches and commented-out code MUST NOT be committed.

**Rationale:** a shared language and self-explanatory code let any engineer read,
review, and maintain Courier without hidden context. Why-comments preserve
provider quirks the code cannot express, whereas narrative comments and dead
code drift out of sync and mislead readers.

### XVIII. Proportional Design

- Every change MUST use the simplest design that satisfies the current spec
  within Courier's established architecture (one package per channel in
  `handlers/<channel>/`, persistence behind the `Backend` interface in
  `backends/rapidpro/`).
- Abstractions, indirection layers, extension points, `Backend` interface methods,
  or `COURIER_*` flags MUST NOT be introduced for hypothetical future needs when
  only a single concrete use case exists.
- Every encoded decision — a business rule, a shared default, a configuration
  value — MUST have a single source of truth in the repository (e.g. defaults in
  `config.go`); incidental duplication between channel handlers MAY remain local
  when extracting it would couple unrelated providers.
- Root causes MUST be fixed rather than masked with workarounds, and redundant
  checks SHOULD NOT repeat invariants already enforced by types, the schema, or
  an upstream boundary.

**Rationale:** speculative abstractions and pass-through wrappers add cognitive
and maintenance cost without solving a real problem, and in a fork they also
widen the surface that conflicts with upstream. A single source of truth for
each decision prevents behavioural and environment drift.

### XIX. Verification Integrity

- Tests and automated checks MUST verify real behaviour and MUST fail when the
  behaviour, contract, or guard they cover regresses. A test MUST NOT mock, stub,
  or bypass the subject, signature check, filter, or boundary it claims to prove.
- The per-change suite (`go test -p=1 ./...` in CI) MUST be deterministic and
  hermetic: channel providers and Weni services MUST be stubbed with `httptest`
  servers and `handlers/testdata` fixtures, never called live. The Postgres,
  Redis, and RabbitMQ service containers started by CI are part of the test
  harness and MAY be used; shared or production infrastructure MUST NOT be.
- Suites that intentionally exercise real external dependencies MAY exist only
  when labeled as such, run in a separate stage, and never target production
  resources.
- Failing checks, lint rules, vet findings, or coverage gates (`codecov.yml`) MUST
  NOT be silenced or skipped without an explicit justification.

**Rationale:** a green suite that mocks away the mechanism under test or
disables gates creates false confidence. Hermetic boundaries keep the suite fast,
reproducible, and independent of provider outages, while dedicated integration
stages can still prove real wiring.

### XX. Explicit, Scoped Authorization

- Every route MUST declare an explicit check proving the caller may perform that
  action on that resource; identity alone MUST NOT be treated as authorization.
  Access MUST be denied by default: a route with no check, or whose credential is
  unset in configuration, MUST reject requests rather than stay open.
- Channel routes MUST resolve the channel by type and UUID and MUST reject
  unknown or inactive channels before any side effect. Courier has no
  authenticated users on webhook routes, so each handler's authenticity check
  (Principle IX) is its dedicated permission, and a spec adding a route MUST
  record which check guards it.
- Internal routes (`/status`, `/debug/pprof/`, `/c/metrics`, and any
  Weni-specific API) MUST be protected by a dedicated credential compared in
  constant time, or by a recorded network-level restriction.
- Routes MUST expose only the HTTP methods their contract requires
  (`AddHandlerRoute` registers one method per action); unintended verbs MUST stay
  closed.
- Every read, write, and related-record lookup on scoped data MUST be filtered by
  the owning channel/org in the data access layer (`backends/rapidpro/`); an
  omitted filter MUST NOT widen a query across orgs. Server-owned fields (org,
  channel, contact ownership, status) MUST NOT be writable from webhook payloads.
- Background workers and queue consumers (sender, `batch` committers, RabbitMQ
  consumers) MUST re-verify channel state and scope rather than trusting message
  payloads blindly.
- The Django REST Framework prohibitions of the backend base (`IsAuthenticated`,
  `AllowAny`, implicit `DEFAULT_PERMISSION_CLASSES`) do not apply: Courier has no
  DRF. Their intent is enforced by the deny-by-default rule above.

**Rationale:** Courier writes into every org's message history, so a single open
route or an unscoped query exposes or corrupts data across tenants. Deny-by-default,
per-route checks, data-layer scope predicates, and worker re-verification keep
tenant isolation holding at every entry point, not only at the router.

### XXI. Backward-Compatible Data Evolution

- Courier does not own the Postgres schema: tables are migrated by Weni Flows
  (RapidPro). `backends/rapidpro/schema.sql` is a test fixture that MUST mirror
  the owning schema and MUST NOT be treated as a production migration.
- A schema change Courier depends on MUST be deployed by the owning repository
  before Courier code that requires it is released, and the engineering spec
  MUST state that ordering.
- Courier code MUST remain compatible with the schema of the currently deployed
  Flows version, so either service can be rolled back without data loss or
  downtime. The same applies to Redis key formats and queue payloads shared with
  Mailroom (Principle IV).
- Destructive changes — dropping, renaming, or tightening a column, key, or
  payload field still read or written by live instances — MUST follow an
  expand-and-contract sequence across separate deployments unless downtime is
  explicitly approved in the engineering spec.

**Rationale:** Courier, Mailroom, and Flows share storage but deploy
independently, so schema and code never switch atomically. Keeping every step
compatible with the running versions ensures a bad release can be reverted
immediately without breaking message traffic.

## Technology Stack & Constraints

- **Language/runtime:** Go 1.24 (`go.mod`, toolchain `go1.24.x`); module path
  `github.com/nyaruka/courier` is kept for upstream compatibility.
- **HTTP:** `go-chi/chi` router; channel handlers live in `handlers/<channel>/`
  and register through `handlers/base.go`.
- **Persistence/queues:** Postgres via `sqlx` (`backends/rapidpro/`, test schema
  in `backends/rapidpro/schema.sql`), Redis/Valkey via `redigo`, RabbitMQ, S3 for
  attachments.
- **Observability:** `logrus` structured logging, Sentry via `logrus_sentry`,
  channel logs persisted per request, Librato metrics, Prometheus at
  `/c/metrics`.
- **Configuration:** `COURIER_*` environment variables (via `ezconf`); no
  secrets in `courier.toml` or committed scripts.
- **Upstream:** `nyaruka/courier` is tracked as `upstream`; Weni-specific
  behaviour MUST be isolated so upstream merges remain feasible.

## Development Workflow & Quality Gates

- CI (`.github/workflows/ci.yml`) MUST pass: `go test -p=1 ./...` against
  Postgres 12 and 13, Redis, and RabbitMQ service containers (the hermetic
  harness of Principle XIX). Tests MUST NOT depend on network access to real
  providers; use `httptest` servers and `handlers/testdata`.
- Pull requests MUST state the engineering spec they implement, whether derived
  from a product spec or originated in engineering (Principle V), and MUST
  include flow tests, including refusal paths, for new or changed handlers
  (Principle XIV).
- Releases are cut by tagging `X.Y.Z` on `main` after updating
  `WENI-CHANGELOG.md` (Principle VIII); pre-release tags use a `-<suffix>`.
- Plans generated with `/speckit.plan` MUST include a Constitution Check against
  every principle above and justify any violation in Complexity Tracking.

## Governance

- This constitution supersedes conflicting practices, READMEs, and local
  conventions in this repository. In conflict, the VTEX CX root engineering
  constitution prevails over the backend constitution, which prevails over
  project adaptations in this file.
- Amendments MUST be made by pull request to `.specify/memory/constitution.md`,
  with an updated Sync Impact Report, and SHOULD be regenerated from the
  canonical bases (`weni-ai/vtex-cx-engineering-constitutions`) when those
  change.
- Versioning follows SemVer: MAJOR for removing or redefining a principle,
  MINOR for adding a principle or section or materially expanding guidance,
  PATCH for clarifications and wording.
- Compliance: every PR review MUST verify adherence; `/speckit.analyze` MUST
  treat any conflict with a `MUST` as CRITICAL. Exceptions MUST be documented in
  this file with rationale (as with the spool and unsigned-provider exceptions)
  — never granted ad hoc.

**Version**: 2.2.0 | **Ratified**: 2026-10-01 | **Last Amended**: 2026-12-07
