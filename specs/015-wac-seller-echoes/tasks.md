# Tasks: Persist WAC Seller Echoes

**Input**: Design documents from `/specs/015-wac-seller-echoes/`

**Prerequisites**: [plan.md](./plan.md), [spec.md](./spec.md), [research.md](./research.md), [data-model.md](./data-model.md), [contracts/seller-echo.md](./contracts/seller-echo.md), [quickstart.md](./quickstart.md)

**Tests**: Included. Spec Test Strategy maps inherited SC-001 and SC-002, the field branches, dedup, and the failure paths to tests. Write each story's new assertions first and confirm they fail before that story's implementation. SC-003 has no Courier test.

**Stories**: The engineering spec has no product user stories. Mapped to the delivery sequence in [plan.md](./plan.md):

| Story | Priority | Increment |
|-------|----------|-----------|
| US1 | P1 (MVP) | `WriteSellerEcho` inserts direction `O`, status `S`, metadata `{"origin":"whatsapp_business_app"}`, and pushes `seller_msg_event`. No `msg_event`. The `msgs` send queue does not grow. A transport failure leaves no row. |
| US2 | P2 | `resolveWhatsAppContactURNs` replaces the messages-loop URN block. Shopper `messages` behaviour stays. The echo path does not copy the attach rule. |
| US3 | P3 | `WAC` handles `smb_message_echoes`, and ignores `history` and `smb_app_state_sync` before the messages loop. `WCD` keeps today's fall-through. |

No new `COURIER_*` flag and no schema migration. Phase 1 and Phase 2 add no tasks. Do not edit `server.go`, `backends/rapidpro/schema.sql`, `downloadMediaToS3`, `wa_standby.go`, or upstream `CHANGELOG.md`. The channel-log placeholder stays `[standby body omitted]`.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: Can run in parallel (different files, no dependencies on incomplete tasks)
- **[Story]**: US1–US3 on story-phase tasks only
- Every task includes an exact file path

---

## Phase 1: Setup (Shared Infrastructure)

**Purpose**: No new module, no `COURIER_*` flag, and no migration. `msgs_msg` stays as in `backends/rapidpro/schema.sql`.

**Checkpoint**: No setup files to create. US1 can start.

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: Nothing to add under all stories. `queueMailroomTask`, `contactForURN`, `resolveMediaURL`, `downloadMediaToS3`, `claimWACStandbySeen`, `MarkChannelLogBodyOmitted`, and `newWACStandbyHarness` already exist.

**Checkpoint**: Foundation is the current tree. User stories start at Phase 3.

---

## Phase 3: User Story 1 - Persist the seller echo (Priority: P1) 🎯 MVP

**Goal**: One `WriteSellerEcho` call inserts an outgoing row at status `S` and pushes `seller_msg_event` on the contact queue. The row is not `msg_event` and is not pushed onto `msgs`. A closed attachment URL returns an error and leaves no row.

**Independent Test**: `go test -count=1 -p=1 ./backends/rapidpro/ -run 'TestMsgSuite/TestWriteSellerEcho'`. Needs the suite Postgres (`COURIER_DB` / `POSTGRES_HOST`) and Redis (`REDIS_HOST` or `localhost:6379`).

### Tests for User Story 1

> Write this test FIRST. It fails until T002. Add the compile stubs in the same task so the test builds: the rapidpro method returns an error, and the assertions below are what T002 must make pass.

- [ ] T001 [US1] Add `TestWriteSellerEcho` on `BackendTestSuite` in `backends/rapidpro/backend_test.go`. Use `ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")` and a URN not used elsewhere in that file (`urns.NewWhatsAppURN("15550001501")`). Call `ts.b.WriteSellerEcho` with text `Order is ready`, no attachments, external id `wamid.seller.echo.db`, and `sentOn` `time.Unix(1454119029, 0).UTC()`. Assert: error is nil; returned bool (new contact) is true; reloaded `msgs_msg` row has `direction` `O`, `status` `S`, `visibility` `V`, `text` `Order is ready` (`text` is `NOT NULL`; empty string is the only empty value), `external_id` `wamid.seller.echo.db`, `sent_on` equal to that timestamp, `metadata` JSON `{"origin":"whatsapp_business_app"}`, `high_priority` false, `msg_count` 1. Contact name is empty. `LPOP` on `c:<org id>:<contact id>` unmarshals to `type` `seller_msg_event`. The `task` object has `org_id`, `channel_id`, `contact_id`, `urn` (`URN.String()`, `whatsapp:15550001501`), `urn_id`, `msg_id`, `msg_uuid`, `msg_external_id` `wamid.seller.echo.db`, `text` `Order is ready`, `attachments` nil, `metadata` `{"origin":"whatsapp_business_app"}`, `new_contact` true, and `occurred_on` equal to `sentOn` formatted as `time.RFC3339Nano`. It has no `created_on` and no `new_contact_fields`. A second `LPOP` on that list finds no `msg_event`. `ZCARD` of `msgs:active` is unchanged by the call. Then call `WriteSellerEcho` again with external id `wamid.seller.echo.s3` and one attachment URL that is an `httptest` server closed before the call. Assert the error is non-nil and `SELECT count(*) FROM msgs_msg WHERE external_id = 'wamid.seller.echo.s3'` is 0. Do not assert on HTTP status. Do not edit `downloadMediaToS3`. So the test compiles, add `seller_echo.go` (`SellerEchoTaskType = "seller_msg_event"` and `SellerEchoMetadata()` returning `json.RawMessage` `{"origin":"whatsapp_business_app"}`), `WriteSellerEcho(ctx, channel, urn, text, attachments, externalID, sentOn) (Msg, bool, error)` on `Backend` in `backend.go`, a `*rapidpro.backend` method that returns an error, and a `*MockBackend` method in `test.go` that returns an error.

### Implementation for User Story 1

- [ ] T002 [P] [US1] Replace the rapidpro stub with `writeSellerEcho` in `backends/rapidpro/msg.go`, called from `WriteSellerEcho` in `backends/rapidpro/backend.go` under `backendTimeout` (20s). `newMsg(MsgOutgoing, channel, urn, text)`, then `Status_ = courier.MsgSent`, `SentOn_ = &sentOn`, external id set, `Metadata_ = courier.SellerEchoMetadata()`. Copy attachments onto the message, then run the same `http` attachment loop as `writeMsg` (`downloadMediaToS3`). A download error returns before the insert. No spool. No new status check inside `downloadMediaToS3`. Then `contactForURN` with an empty name and remember `IsNew_`. `BEGIN`, `insertMsgSQL`, `queueMailroomTask(rc, courier.SellerEchoTaskType, orgID, contactID, body)`, then `COMMIT`. Task keys: `org_id`, `channel_id`, `contact_id`, `urn` (`URN.String()`), `urn_id`, `msg_id`, `msg_uuid`, `msg_external_id`, `text`, `attachments`, `metadata`, `new_contact`, `occurred_on` (the echo `sentOn`, not `created_on`). No `new_contact_fields`. Do not call `queueMsgHandling`. Do not call `queue.PushOntoQueue` on `msgs`. Insert or queue error: `ROLLBACK` and return the error. Borrow Redis only for the queue push and close it before returning. Return the message and `IsNew_`.

- [ ] T003 [P] [US1] Replace the `MockBackend` stub in `test.go`. `WriteSellerEcho` returns before recording when `SetErrorOnSellerEchoWrite` or `SetErrorOnSellerEchoQueue` was set. Otherwise it stores one seller echo (URN, text, attachments, external id, `sentOn`, metadata from `SellerEchoMetadata()`, and `new_contact` true when the mock has no contact for that URN) and returns a `Msg` whose `Contact()` is that mock contact created with an empty name. `SellerEchoes()` returns the stored slice. `LenQueuedMsgs()` does not increase. `BackendCalls()` records `seller_echo`, not `msg`.

**Checkpoint**: `go test -count=1 -p=1 ./backends/rapidpro/ -run 'TestMsgSuite/TestWriteSellerEcho'` passes. No webhook behaviour has changed. This is the MVP of the Mailroom contract.

---

## Phase 4: User Story 2 - One URN helper (Priority: P2)

**Goal**: The messages loop and the later echo path share `resolveWhatsAppContactURNs`. A shopper message with phone and BSUID still attributes the message to the phone and attaches that phone to an existing BSUID-only contact.

**Independent Test**: `go test -count=1 ./handlers/facebookapp/ -run 'TestReceiveMessage'`. `Receive Message Phone and BSUID`, `Receive Message Phone and BSUID Existing BSUID Contact`, `Receive Message BSUID Only`, and `Receive Message WAC` (`helloWAC.json`) stay green. No new assertion file.

### Implementation for User Story 2

- [ ] T004 [P] [US2] In `handlers/facebookapp/facebookapp.go`, move the URN block at the messages loop (about lines 1237–1278) into `resolveWhatsAppContactURNs(ctx, channel, r, primary, secondary string) (urns.URN, urns.URN, error)` on `*handler`. Both non-empty: phone URN is primary, BSUID is secondary, `AddURNtoContact` when `FindContact` hits the BSUID and misses the phone. Only one set: `urns.NewWhatsAppURN` of that one. Neither: `errors.New("no sender identifier in message")`. `NewWhatsAppURN` errors return as-is. An `AddURNtoContact` error is `courier.LogRequestError` with `unable to add phone URN to existing BSUID contact` and is not returned. The messages loop calls the helper with `msg.From`, `msg.FromUserID` and keeps `handlers.WriteAndLogRequestError` at that call site. Do not move timestamp parsing into the helper. Do not add the WAC field branches in this task.

**Checkpoint**: The `TestReceiveMessage` run above passes. `field=messages` still calls `WriteMsg`.

---

## Phase 5: User Story 3 - WAC webhook branches (Priority: P3)

**Goal**: On channel type `WAC`, `smb_message_echoes` persists each allowed echo through `WriteSellerEcho` and claims `wac:seller:echo:seen:<channel UUID>:<echo id>` for 24 hours. `history` and `smb_app_state_sync` return 200 and do not read `messages` or `message_echoes`. `WCD` still falls through. A failed write returns HTTP 400 and deletes the claim.

**Independent Test**: `go test -count=1 ./handlers/facebookapp/ -run 'TestReceiveWACSellerEcho'`. Redis on `localhost:6379` (or `REDIS_HOST`). `LenQueuedMsgs()` is 0 on every seller-echo case.

### Tests for User Story 3

> Write these tests FIRST. They fail until T007. US1 and US2 tests must stay green. T005 has no dependency on T001.

- [ ] T005 [P] [US3] Add fixtures under `handlers/facebookapp/testdata/wac/`. Envelope matches `helloWAC.json` (`object` `whatsapp_business_account`, `entry[0].id` `8856996819413533`, `metadata.phone_number_id` `12345`). Echoes live in `value.message_echoes`, not `value.messages`. Every echo includes `from` `12345` (the business number) so a handler that uses `from` as the shopper fails the URN assertion. `sellerEchoTextWAC.json`: `field` `smb_message_echoes`, echo `id` `wamid.SELLER.TEXT`, `to` `5678`, `to_user_id` `US.13491208655302741918`, `timestamp` `1454119029`, `type` `text`, `text.body` `Order is ready`. `sellerEchoImageWAC.json`: `type` `image`, `id` `wamid.SELLER.IMAGE`, `to` `5678`, image `id` `media-seller-1`, `caption` `See the photo`. `sellerEchoReactionWAC.json`: `type` `reaction`, `id` `wamid.SELLER.REACTION`. `sellerEchoEditWAC.json`: `type` `edit`, `id` `wamid.SELLER.EDIT`, `to` `5678`. `sellerEchoRevokeWAC.json`: `type` `revoke`, `id` `wamid.SELLER.REVOKE`, `to` `5678`. `sellerEchoVoiceWAC.json`: `type` `voice`, `id` `wamid.SELLER.VOICE`, `to` `5678`. `sellerEchoBSUIDWAC.json`: `to` omitted, `to_user_id` `US.13491208655302741918`, `id` `wamid.SELLER.BSUID`, `type` `text`, `text.body` `Started by the shop`. `sellerEchoNoURNWAC.json`: `to` and `to_user_id` omitted, `id` `wamid.SELLER.NOURN`, `type` `text`. `sellerEchoBadTimestampWAC.json`: `timestamp` `not-a-number`, `id` `wamid.SELLER.BADTS`, `to` `5678`, `type` `text`. `sellerEchoNoIDWAC.json`: no `id`, `to` `5678`, `type` `text`, `timestamp` `1454119029`. `sellerEchoEmptyMediaWAC.json`: `type` `image`, `id` `wamid.SELLER.NOMEDIA`, `to` `5678`, image `id` `""`. `sellerEchoAudioWAC.json`: `type` `audio`, `id` `wamid.SELLER.AUDIO`, `to` `5678`, audio `id` `media-seller-audio`, `caption` `Hear this`. `sellerEchoVideoWAC.json`: `type` `video`, `id` `wamid.SELLER.VIDEO`, `to` `5678`, video `id` `media-seller-video`, `caption` `Watch this`. `sellerEchoDocumentWAC.json`: `type` `document`, `id` `wamid.SELLER.DOC`, `to` `5678`, document `id` `media-seller-doc`, `caption` `Read this`. `sellerEchoStickerWAC.json`: `type` `sticker`, `id` `wamid.SELLER.STICKER`, `to` `5678`, sticker `id` `media-seller-sticker`, no caption. `sellerEchoBatchWAC.json`: two echoes in one `smb_message_echoes` change. The first is text `id` `wamid.SELLER.BATCH1`, `to` `5678`, `timestamp` `1454119029`, body `Order is ready`. The second is text `id` `wamid.SELLER.BATCH2`, `to` `5678`, `timestamp` `not-a-number`. `historyWithMessagesWAC.json`: `field` `history`, `value.messages` one text `from` `5678` body `Old history`, and `value.message_echoes` one text echo `id` `wamid.SELLER.HIST`. `smbAppStateSyncWAC.json`: `field` `smb_app_state_sync`, no messages. Do not put a profile name on the echo fixtures.

- [ ] T006 [US3] Add `TestReceiveWACSellerEcho` in `handlers/facebookapp/wa_seller_echo_test.go`. Harness `newWACStandbyHarness(t, false)`, POST `/c/wac/receive` through `handlers.TestHandlerRequest` with `addValidSignatureWAC`. Cases: (1) `sellerEchoTextWAC.json` → HTTP 200, body contains `seller echo recorded` and `Events Handled` and does not contain `Order is ready` or `5678`; one `SellerEchoes()` item, URN `whatsapp:5678`, not `whatsapp:12345`, text `Order is ready`, external id `wamid.SELLER.TEXT`, `sentOn` `time.Unix(1454119029, 0).UTC()`, metadata origin `whatsapp_business_app`, `LenQueuedMsgs()` 0, `BackendCalls()` contains `seller_echo` and not `msg`; contact URNs are `whatsapp:5678` and `whatsapp:US.13491208655302741918` (same inspection as `Receive Message Phone and BSUID`); `GetLastChannelLog().Request` contains `[standby body omitted]` and does not contain `Order is ready` or `5678`; `EXISTS` `wac:seller:echo:seen:<channel UUID>:wamid.SELLER.TEXT` is 1 and `TTL` is in `(0, 86400]`; (2) image fixture with `graphURL` pointed at `httptest` returning `{"url":"https://example.test/seller.jpg"}` and `t.Cleanup` restoring `graphURL` → the recorded attachment is that URL and the text is `See the photo`; (3) reaction, edit, and revoke fixtures, edit and revoke posted after case (1) → HTTP 200, bodies contain `ignoring reaction seller echo`, `ignoring edit seller echo`, and `ignoring revoke seller echo`; `SellerEchoes()` stays the original text; no seen key for `wamid.SELLER.REACTION`, `wamid.SELLER.EDIT`, or `wamid.SELLER.REVOKE`; (4) `sellerEchoVoiceWAC.json` → HTTP 200, body contains `ignoring unknown seller echo type`, no seller echo, no seen key; (5) `sellerEchoBSUIDWAC.json` → URN `whatsapp:US.13491208655302741918` and `new_contact` true; (6) prep a BSUID-only contact the way `Receive Message Phone and BSUID Existing BSUID Contact` does, then post `sellerEchoTextWAC.json` → echo URN is `whatsapp:5678` and that contact's URNs include the phone and the BSUID; (7) `historyWithMessagesWAC.json` → HTTP 200, body contains `ignoring history webhook`, `LenQueuedMsgs()` 0, `SellerEchoes()` empty; (8) `smbAppStateSyncWAC.json` → HTTP 200, body contains `ignoring smb_app_state_sync webhook`, no seller echo; (9) post `sellerEchoTextWAC.json` twice → one seller echo, seen key still present; (10) same body with `phone_number_id` and a second `courier.NewMockChannel` of type `WAC` → a second seller echo and a different seen key; (11) `smb_message_echoes` posted to `WCD` via `newWACDemoHandler` and `/c/wcd/8eb23e93-5ecb-45ba-b726-3b064e0c56ab/receive` → no seller echo; `historyWithMessagesWAC.json` on that `WCD` route → `WriteMsg` runs (`LenQueuedMsgs()` 1); (12) `sellerEchoTextWAC.json` with no `X-Hub-Signature` → HTTP 400, no seller echo, seen key absent; (13) `sellerEchoNoURNWAC.json` and `sellerEchoBadTimestampWAC.json` and `sellerEchoNoIDWAC.json` → HTTP 400, no seen key; (14) `SetErrorOnSellerEchoWrite(true)` and `SetErrorOnSellerEchoQueue(true)`, each on its own echo id → HTTP 400, `SellerEchoes()` does not gain that echo, seen key absent; (15) image fixture with `graphURL` on an `httptest` server that returns 500 and `{}` → HTTP 400, no seller echo, seen key absent; (16) `sellerEchoEmptyMediaWAC.json` → HTTP 400, seen key absent; (17) audio, video, and document fixtures with `graphURL` pointed at the same `httptest` shape as case (2) → one seller echo each, texts `Hear this`, `Watch this`, and `Read this`, attachment the Graph URL; (18) sticker fixture with that same `graphURL` → one seller echo, text empty, attachment the Graph URL; (19) `sellerEchoBatchWAC.json` → HTTP 400, one seller echo for `wamid.SELLER.BATCH1`, `EXISTS` on that seen key is 1, `EXISTS` on `wamid.SELLER.BATCH2` is 0. On a logrus hook, `wac_seller_echo_persisted` carries `channel_uuid`, `org_id`, `external_id`, `msg_uuid`, `contact_uuid`, and `new_contact`; `wac_seller_echo_ignored` carries `reason` `reaction`, `edit`, `revoke`, `unknown_type`, or `duplicate`; `wac_seller_echo_write_failed` carries `channel_uuid` and `external_id` when the id was present. None of those entries contain `5678`, `Order is ready`, `US.13491208655302741918`, or `whatsapp:`.

### Implementation for User Story 3

- [ ] T007 [US3] In `handlers/facebookapp/facebookapp.go`, add `MessageEchoes []wacSellerEcho \`json:"message_echoes"\`` on the `moPayload` value struct. Immediately after the `messaging_handovers` `continue` and before the contacts loop, when `channel.ChannelType() == "WAC"`: `history` calls `courier.MarkChannelLogBodyOmitted` and appends `ignoring history webhook`, then `continue`; `smb_app_state_sync` does the same with `ignoring smb_app_state_sync webhook`; `smb_message_echoes` calls `courier.MarkChannelLogBodyOmitted`, then `processWACSellerEchoes`, appends its info strings, `continue` on nil error, and `return nil, nil, err` otherwise. Any other channel type does not enter these branches. Implement `processWACSellerEchoes` in `handlers/facebookapp/wa_seller_echo.go`. `wacSellerEcho` has `id`, `to`, `to_user_id`, `timestamp`, `type`, `text.body`, `image` / `audio` / `video` / `document` as `*wacMedia`, and `sticker` as `*wacSticker`. Constants: `wacSellerEchoSeenKeyPrefix = "wac:seller:echo:seen"`, `wacSellerEchoSeenTTL = 24 * time.Hour`. Per echo, in order: (1) type not in `text`, `image`, `audio`, `video`, `document`, `sticker` → info `ignoring reaction seller echo`, `ignoring edit seller echo`, `ignoring revoke seller echo`, or `ignoring unknown seller echo type`, log `wac_seller_echo_ignored` with `reason` `reaction`, `edit`, `revoke`, or `unknown_type`, no `SET`, and do not update an existing row; (2) missing `id` or timestamp that is not unix seconds → return the error, no `SET`; (3) `resolveWhatsAppContactURNs` with `to`, `to_user_id`, and return that error (do not call `WriteAndLogRequestError` here); (4) text is `text.body`, or the media `caption`, or `""` for a sticker (`text` is `NOT NULL`); (5) a media type calls `resolveMediaURL` with the admin system-user token; nil media, empty media id, or a `resolveMediaURL` error returns before `SET`; (6) `SET wac:seller:echo:seen:<channel UUID>:<echo id> 1 NX EX` via `redis.String`; `"OK"` claims; `redis.ErrNil` appends `ignoring duplicate seller echo`, logs `reason` `duplicate`, and continues; any other Redis error returns; `Close` the connection before the write; (7) `WriteSellerEcho`; on error `DEL` the key with a new connection, log `wac_seller_echo_write_failed`, and return; (8) on success call `replaceWhatsAppBSUIDOnContact` for the secondary URN, log `wac_seller_echo_persisted`, and append `seller echo recorded`. Do not append the `Msg` to the events slice. Do not call `applyWACThreadOwner`, `WriteContactLastSeen`, `CheckExternalIDSeen`, `WriteExternalIDSeen`, or `WriteMsg`. A later echo's error returns immediately; earlier echoes in that request stay claimed. Logs use `channel_uuid`, `org_id`, `external_id`, and, once known, `msg_uuid` and `contact_uuid`. Do not log the phone, the BSUID, the text, the caption, or the media URL.

**Checkpoint**: `go test -count=1 ./handlers/facebookapp/ -run 'TestReceiveWACSellerEcho|TestReceiveWAC|TestReceiveMessage'` passes. `helloWAC.json` still calls `WriteMsg`. `unsupportedMessageWAC.json` still returns 200 and does not write that message. `WCD` history that contains `messages` still calls `WriteMsg`.

---

## Phase 6: Polish & Cross-Cutting Concerns

**Purpose**: Release note and the quickstart suite. Mailroom must handle `seller_msg_event` in production before this binary ships. This phase does not deploy it.

- [ ] T008 [P] Add bullets to `WENI-CHANGELOG.md`: WAC seller echoes are stored as sent outgoing messages and queued as `seller_msg_event`; `history` and `smb_app_state_sync` on WAC are ignored. State that Mailroom already handles `seller_msg_event` in production before this release. Read every version heading. `1.84.0` is the newest heading today; if a newer heading exists, add the bullets there and do not create another version section. Create a new section above the newest heading only when the implementation release needs one. Do not edit upstream `CHANGELOG.md`.

- [ ] T009 [P] Run [quickstart.md](./quickstart.md) from the repository root: `go test -count=1 ./handlers/facebookapp/ -run 'TestReceiveWACSellerEcho'` and `go test -count=1 -p=1 ./backends/rapidpro/ -run 'TestMsgSuite/TestWriteSellerEcho'`. Also run `go test -count=1 ./handlers/facebookapp/ -run 'TestReceiveWAC|TestReceiveMessage'`. Confirm `backends/rapidpro/schema.sql` was not edited.

---

## Dependencies & Execution Order

### Phase Dependencies

- **Setup (Phase 1)**: No tasks
- **Foundational (Phase 2)**: No tasks
- **US1 (Phase 3)**: Starts immediately. T002 and T003 wait for T001
- **US2 (Phase 4)**: No dependency on US1. It edits the messages loop only
- **US3 (Phase 5)**: T005 can start immediately. T006 waits for T003 and T005. T007 waits for T002, T004, and T006
- **Polish (Phase 6)**: After T007. T008 and T009 wait for the behaviour, not for each other

### User Story Dependencies

- **US1 (P1)**: No other story. `backend.go`, `seller_echo.go`, `test.go`, `backends/rapidpro/msg.go`, `backends/rapidpro/backend.go`, `backends/rapidpro/backend_test.go`
- **US2 (P2)**: No other story. `handlers/facebookapp/facebookapp.go` messages loop only
- **US3 (P3)**: Calls `WriteSellerEcho` from US1 and `resolveWhatsAppContactURNs` from US2. Fixtures do not wait for either

### Within Each User Story

- Tests fail before the implementation task
- US1: failing `TestWriteSellerEcho` and compile stubs, then the rapidpro write and the mock recording in parallel
- US2: one extraction. Existing BSUID tests are the proof
- US3: fixtures, then the webhook test, then the branch and `wa_seller_echo.go`

### Parallel Opportunities

- T002 (`backends/rapidpro/msg.go`) and T003 (`test.go`) after T001
- T004 (`facebookapp.go` URN helper) beside T001–T003
- T005 (fixtures) beside T001–T004
- T008 (`WENI-CHANGELOG.md`) and T009 (test run) after T007
- Do not parallel T001 with T002 (same rapidpro method, test first)
- Do not parallel T004 with T007 (both edit `handlers/facebookapp/facebookapp.go`)
- Do not parallel T006 with T007 (test first)

### Parallel Example: User Story 1 and User Story 2

```text
T002: backends/rapidpro/msg.go writeSellerEcho
T003: test.go MockBackend.WriteSellerEcho
T004: handlers/facebookapp/facebookapp.go resolveWhatsAppContactURNs
T005: handlers/facebookapp/testdata/wac/sellerEchoTextWAC.json and the other fixtures
```

Then T006 → T007, then T008 and T009.

---

## Implementation Strategy

### MVP First (User Story 1 Only)

1. T001 failing `TestWriteSellerEcho`
2. T002 the row and `seller_msg_event`, with T003 the mock
3. **STOP**: the rapidpro test is green. Nothing is wired to `POST /c/wac/receive` yet. Safe to review the task body before any webhook change

### Incremental Delivery

1. US1 → the Mailroom contract (row at status `S`, `seller_msg_event`, no `msg_event`, no `msgs` push)
2. US2 → shopper URN resolution goes through one helper and stays green
3. US3 → WAC echoes, history, and `smb_app_state_sync`. This is the first change a Coexistence webhook can hit
4. Polish: changelog and the quickstart commands

Do not release the US3 binary until Mailroom handles `seller_msg_event` in production. Code can land before that deploy. Shipping Courier first makes Mailroom return `unknown contact event type` and stop that contact's queue.

### Parallel Team Strategy

1. One person: T001 then T002 (`backends/rapidpro`)
2. Another: T003 (`test.go`) after T001, and T005 (fixtures) at any time
3. Another: T004 (URN helper) while US1 is in review
4. T006 and T007 stay with one person (`facebookapp.go` plus `wa_seller_echo.go`)
5. T008 and T009 together at the end

---

## Notes

- [P] = different files, no incomplete dependency
- Tests first. `TestWriteSellerEcho` and `TestReceiveWACSellerEcho` must fail before T002 and T007
- Constraints implementers must not invent, from `data-model.md` and `contracts/seller-echo.md`: direction `O`; status `S`; visibility `V`; metadata `{"origin":"whatsapp_business_app"}`; `text` `NOT NULL`; attachments are `varchar(255)[]` of `mime:s3url` after `downloadMediaToS3`; seen key `wac:seller:echo:seen:<channel UUID>:<echo id>`, value `1`, TTL 86400 seconds, `SET NX`, `DEL` only when `WriteSellerEcho` returns an error; `occurred_on` is the echo timestamp; `seller_msg_event` is not `msg_event`; the `msgs` send queue is not written
- Ignored types (`reaction`, `edit`, `revoke`, `voice`, and every other type outside the six persisted types) write no row, push no task, and take no claim. `edit` and `revoke` do not change the first row
- Do not log the phone, the BSUID, the text, the caption, or the media URL
- Do not return the echo as a `Msg` event. `LogMsgReceived` and `handleBilling` must not run for it
- `contactForURN` commits before the message transaction. A rolled-back echo may leave the contact. The failure test asserts no `msgs_msg` row, not the absence of the contact
- Commit after each task or story checkpoint (Conventional Commits, Principle VII)
- Changelog (T008) comes after the behaviour is in
