# Research: Persist WAC Seller Echoes

All Technical Context items were already decided in [spec.md](./spec.md). This file records those decisions in the plan format and the repository patterns they reuse. No `NEEDS CLARIFICATION` remains.

## Decision 1: Branch only for `WAC`, then `continue`

- **Decision**: In `processCloudWhatsAppPayload` (`handlers/facebookapp/facebookapp.go`), immediately after the `messaging_handovers` `continue` and before the contacts loop, when `channel.ChannelType() == "WAC"`:
  1. `field` is `history` or `smb_app_state_sync`: `courier.MarkChannelLogBodyOmitted(ctx)`, append the info string, `continue`.
  2. `field` is `smb_message_echoes`: `courier.MarkChannelLogBodyOmitted(ctx)`, call `processWACSellerEchoes`, append its info strings, `continue` on nil error, `return nil, nil, err` otherwise.
- Any other channel type, including `WCD` (`receiveDemoEvent` calls the same function), does not enter these branches.
- **Rationale**: `routeWhatsAppChanges` selects the channel by `phone_number_id` for every non-Integrations field, so a `history` value that also has `messages` is written today. `continue` before the messages loop is what makes that impossible. `WCD` must keep that fall-through (spec Scope).
- **Alternatives considered**: Ignoring `history` for every channel type (changes `WCD`); copying echo items into `value.messages` (that loop calls `WriteMsg` and `queueMsgHandling`).

## Decision 2: Decode `message_echoes` with a dedicated struct

- **Decision**: Add `MessageEchoes []wacSellerEcho \`json:"message_echoes"\`` on the anonymous `value` struct in `moPayload`. Define `wacSellerEcho` in `handlers/facebookapp/wa_seller_echo.go` (same package): `id`, `to`, `to_user_id`, `timestamp`, `type`, `text.body`, and `image` / `audio` / `video` / `document` as `*wacMedia`, `sticker` as `*wacSticker`. Process that slice only inside the `smb_message_echoes` branch.
- **Rationale**: The inbound message struct uses `from` / `from_user_id`. An echo addresses the shopper with `to` / `to_user_id`. `from` on an echo is the business number and must not become the contact URN. A field on `moPayload` is enough; `history` and `smb_app_state_sync` `continue` before anyone reads it.
- **Alternatives considered**: `json.RawMessage` plus a second unmarshal (extra copy, same result); reusing `change.Value.Messages` (wrong identifier names).

## Decision 3: One URN helper, messages-loop errors stay at the call site

- **Decision**: Extract `resolveWhatsAppContactURNs(ctx, channel, r, primary, secondary string) (urns.URN, urns.URN, error)` onto `*handler`. It is the block at `facebookapp.go` roughly lines 1237–1278:
  - both non-empty: phone URN is primary, BSUID is secondary, `AddURNtoContact` when `FindContact` hits the BSUID and misses the phone;
  - only primary, or only secondary: `urns.NewWhatsAppURN` of that one;
  - neither: `errors.New("no sender identifier in message")`;
  - `NewWhatsAppURN` error returned as-is.
  `AddURNtoContact` errors are `LogRequestError` and are not returned. The messages loop calls the helper with `msg.From`, `msg.FromUserID` and keeps today's `WriteAndLogRequestError` around a non-nil error. The echo path calls it with `to`, `to_user_id` and returns the error so `channelHandleWrapper` writes the single HTTP 400.
- **Rationale**: The spec requires one helper and forbids a behavior change on shopper messages. The messages loop already writes the HTTP error itself and returns it; moving that write into the helper would make the echo path write the body twice (the wrapper writes again).
- **Alternatives considered**: Duplicating the BSUID attach in `wa_seller_echo.go`; failing the webhook when `AddURNtoContact` fails (the messages loop does not).

## Decision 4: `WriteSellerEcho` on `Backend`, constants in package `courier`

- **Decision**: Add to `courier.Backend`:

  ```go
  WriteSellerEcho(ctx context.Context, channel Channel, urn urns.URN, text string, attachments []string, externalID string, sentOn time.Time) (Msg, bool, error)
  ```

  The bool is `new_contact`. Implement it on `*rapidpro.backend` and on `*MockBackend`.

  Package `courier` exports the contract literals, because `rapidpro` imports `courier` and `MockBackend` lives in `courier` (an import the other way would cycle):

  - `SellerEchoTaskType = "seller_msg_event"`
  - `SellerEchoMetadata()` returns `{"origin":"whatsapp_business_app"}`

  `writeSellerEcho` (`backends/rapidpro/msg.go`, called by `WriteSellerEcho` under `backendTimeout`, 20s):

  1. `newMsg(MsgOutgoing, channel, urn, text)`, then `Status_ = courier.MsgSent`, `SentOn_ = &sentOn`, `ExternalID_` set, `Metadata_` = `SellerEchoMetadata()`, attachments copied onto the message.
  2. Run the same `http` attachment loop as `writeMsg` (`downloadMediaToS3`). A download error returns. No spool.
  3. `contactForURN` with an empty name (existing `DescribeURN` for `WAC` returns an empty map). Remember `IsNew_`.
  4. `BEGIN`, `insertMsgSQL`, `queueMailroomTask(rc, courier.SellerEchoTaskType, ...)`, then `COMMIT`. Do not call `queueMsgHandling`. Do not call `queue.PushOntoQueue` on `msgs`.
  5. Queue or insert error: `ROLLBACK` and return the error. The handler deletes the Redis claim.

  Task object keys, same JSON shape `queueMsgHandling` already uses for the fields they share: `org_id`, `channel_id`, `contact_id`, `urn` (`URN.String()`), `urn_id`, `msg_id`, `msg_uuid`, `msg_external_id`, `text`, `attachments`, `metadata`, `new_contact`, `occurred_on` (the echo `sentOn`, not `created_on`). No `new_contact_fields`.
- **Rationale**: `WriteMsg` always calls `queueMsgHandling` (`msg_event`) and `newMsg` always starts at status `P`. Mailroom enqueues status `Q` onto the send queue. Status `S` plus no `msgs` push is what keeps BD-003. The handler package cannot assign `DBMsg.Status_`. `contactForURN` commits its own transaction before the message insert, which is how `writeMsgToDB` already works; a rolled-back echo can leave the contact, and the redelivery reports `new_contact` false.
- **Alternatives considered**: A context flag inside `writeMsgToDB` (hidden control flow); status `P` with a "do not send" bit (Mailroom's outgoing scanner looks at `Q`, and a pending row is the wrong final state); passing the task type in from the handler (the constant would no longer have one writer).

## Decision 5: Claim, then the write, and close Redis before Postgres

- **Decision**: Constants in `wa_seller_echo.go`: `wacSellerEchoSeenKeyPrefix = "wac:seller:echo:seen"`, `wacSellerEchoSeenTTL = 24 * time.Hour`. Key is `wac:seller:echo:seen:<channel UUID>:<echo id>`. `SET key 1 NX EX` via `redis.String`. `"OK"` means claimed. `redis.ErrNil` means duplicate: info `ignoring duplicate seller echo`, no write, HTTP 200. Any other Redis error returns. `Close` the connection before `WriteSellerEcho`. On a non-nil `WriteSellerEcho` error, `DEL` the key with a new connection and return the error.
  Order inside one echo: type allow-list, id and timestamp, URN helper, `resolveMediaURL` for media types, then the claim, then `WriteSellerEcho` (S3 is inside it). `resolveMediaURL` failure returns before `SET`. A persisted type with a nil media object or an empty media id is the same failure.
  Ignored types (`reaction`, `edit`, `revoke`, and every other type, including `voice`) do not `SET`. Their infos are `ignoring reaction seller echo`, `ignoring edit seller echo`, `ignoring revoke seller echo`, and `ignoring unknown seller echo type`. A persisted echo appends `seller echo recorded`. `edit` and `revoke` do not load or update an existing row.
  A webhook with several echoes returns on the first error. Echoes already committed in that request stay claimed, so Meta's redelivery of the batch skips them.
- **Rationale**: Same command shape as `claimWACStandbySeen`. A separate prefix so a standby claim and an echo claim do not block each other. `CheckExternalIDSeen` only matches the incoming fingerprint. Holding a pool connection (`MaxActive` 8 on the real pool) across the 20s DB timeout would block other Redis users at the declared peak. Spec 007 recorded the same rule.
- **Alternatives considered**: Sharing `wac:standby:seen`; claiming before `resolveMediaURL` (a Graph failure would require `DEL` for a download that never started); one SQL transaction around every echo in the webhook (a later failure would roll back an echo Meta can already treat as done).

## Decision 6: Do not return the echo as a `Msg` event

- **Decision**: `processWACSellerEchoes` returns info strings only. It does not append the written message to the `events` slice. After a successful write it calls `replaceWhatsAppBSUIDOnContact` for the secondary URN, as the messages loop does. It does not call `applyWACThreadOwner`, `WriteContactLastSeen`, `CheckExternalIDSeen`, or `WriteExternalIDSeen`.
- **Rationale**: `channelHandleWrapper` calls `LogMsgReceived` (phone and text) and `handleBilling` (direction hardcoded `"I"`) for every `Msg` in that slice. A seller echo is not an incoming shopper message. The channel log then follows the empty-events path and, because `MarkChannelLogBodyOmitted` ran, stores `[standby body omitted]`. That placeholder string is the existing hook (`server.go` `channelLogStandbyBodyOmitted`). This change does not rename it: standby tests assert that exact text.
- **Alternatives considered**: A new omission placeholder (changes the standby log contract); returning the `Msg` and skipping billing inside `handleBilling` (a send-path edit outside this feature).

## Decision 7: Media failure is a transport or `storage.Put` error

- **Decision**: `WriteSellerEcho` uses `downloadMediaToS3` unchanged. That function returns an error when `Do` or `storage.Put` fails. It does not read the HTTP status. A 200 and a 500 with a body both continue into the S3 put. The rapidpro failure test closes the `httptest` server so `Do` returns a transport error, then asserts no row. No status check is added to the shared downloader.
- **Rationale**: A status check inside `downloadMediaToS3` would change shopper media for every channel. The spec's seller path still fails the webhook when the download returns an error, which is the redelivery case. `resolveMediaURL` failure is separate and happens in the handler, before the claim, also as a returned error.
- **Alternatives considered**: Treating HTTP status >= 400 as failure inside `downloadMediaToS3` (out of scope); persisting the caption when Graph fails (Meta would not redeliver the file).

## Decision 8: Tests use the two seams that already exist

- **Decision**: Handler flows are `TestReceiveWACSellerEcho` in `handlers/facebookapp/wa_seller_echo_test.go`. Harness is `newWACStandbyHarness(t, false)` (Redis via `MockBackend`, `POST /c/wac/receive`, `addValidSignatureWAC`). The mock gains `WriteSellerEcho`, `SellerEchoes()`, `SetErrorOnSellerEchoWrite`, and `SetErrorOnSellerEchoQueue`. A write or queue error returns before the mock records the message, which is the rollback the handler sees. `LenQueuedMsgs()` stays 0. Seen keys use `redisDoInt` (`EXISTS`, `TTL`) from `wa_thread_owner_test.go`. Image cases point the package var `graphURL` at `httptest`, with `t.Cleanup` restoring it, as `facebookapp_test.go` already does. `WCD` uses `newWACDemoHandler` and `/c/wcd/<uuid>/receive`, as the standby `WCD` case does.
  Persistence is `TestWriteSellerEcho` on `BackendTestSuite` (`TestMsgSuite`). It uses the suite Postgres and Redis, asserts the row and `LPOP` of `seller_msg_event`, asserts no `msg_event`, and asserts the `msgs` send queue did not grow.
- **Rationale**: The handler suite has no Postgres. The standby flows already prove a webhook through `MockBackend` plus Redis. The row and the contact queue are what only the rapidpro suite can prove. Both are required by the spec's Test Strategy.
- **Alternatives considered**: Only the mock (cannot see status `S` or the real `RPUSH`); only the rapidpro suite (cannot see the WAC field branch or the signature).
