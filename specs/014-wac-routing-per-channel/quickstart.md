# Quickstart: Validating the WAC Routing Gate

How to prove the feature end to end. Behavior details live in [contracts/wac-routing-gate.md](./contracts/wac-routing-gate.md) and [data-model.md](./data-model.md). The criteria map is in the spec's Test Strategy.

## Prerequisites

- Go 1.24, with Postgres and Redis reachable as in CI (`.github/workflows/ci.yml`): database `courier_test`, user `courier`/`courier`, and `POSTGRES_HOST`/`REDIS_HOST` pointing at them (default `localhost`).
- The test schema is `backends/rapidpro/schema.sql` plus `testdata.sql`, both loaded by the backend suite.

## 1. Backend methods (PR-A)

```bash
go test -p=1 ./backends/rapidpro/ -run 'TestMsgSuite' -testify.m 'TestRefreshWACRoutingEnabled|TestDeletePendingWAConversationHandovers'
```

Expected:

- JSON `true` → `true`. Absent, `false`, the string `"true"`, `NULL` config, an inactive channel or an unknown UUID → `false` with no error. Invalid config JSON → error.
- After a `false` result, the channel is gone from `channelCache`, `channelByAddressCache` and the router-token cache. After `true`, the entries remain.
- The delete removes only that channel's pending rows. Consumed rows and other channels' rows remain, the count is correct, and several batches work when the internal batch size is smaller than the number of rows.

## 2. Gate on webhooks and sends (PR-B)

```bash
go test -p=1 ./handlers/facebookapp/ -run 'TestWACRouting'
go test -p=1 ./handlers/facebookapp/ ./backends/rapidpro/ ./...   # full suite, as in CI
```

Expected, by test group:

- **Not enabled** (`testChannelWACNotEnabled`, address `67890`, flags ON):
  - messages are written with no `wac:thread_owner:*` key;
  - standby returns `ignoring standby webhook` with nothing written and the channel log body omitted;
  - `control_passed` with a summary writes one summary row and no synthetic message;
  - `control_taken` returns `control_taken recorded` with no key;
  - a send with a seeded `not_owner` key reaches the Graph stub;
  - `131070` → `MsgErrored`;
  - `WACRoutingReadCalls() == 0`.
- **Enabled** (`testChannelsWAC[0]`): every spec 005–009 test passes unchanged; one fresh read per webhook and per send; zero for a statuses-only webhook.
- **Flag matrix**: standby and send run spec 006 only with flag on and key true. With flag off the key is never read.
- **Two channels, one enabled**: the same `control_taken`, standby and send affect only the enabled channel.
- **Disable transition**: with `SetWACRoutingFresh(uuid, false)`:
  - first `field=messages` → `BackendCalls()` is `wac_routing_read`, `wa_handover_delete`, `msg`;
  - the channel's owner keys and pending entries are gone, and the other channel is untouched;
  - a second detecting request logs `wac_routing_cleanup_skipped`;
  - after `SetWACRoutingFresh(uuid, true)`, a contact that was `not_owner` sends normally.
- **Failures**: a read error behaves as not enabled with no cleanup; a delete error logs `step=db`, the owner keys are still deleted and the message is still written; a SCAN error logs `step=redis` and the message is still written; a `DEL` error on one batch logs one `step=redis` and the other batches are still deleted; a lock error logs `step=lock` and still runs the cleanup; after any failing step there is no `wac_routing_cleanup` summary.
- **Refusal**: an invalidly signed webhook on a channel whose disable has not been detected returns 400 with no fresh read, no cleanup, and its keys and rows intact.
- **Privacy**: `assertNoWACOwnershipPII` passes with the new events, and DEBUG entries are visible at `logrus.DebugLevel`.

## 3. Staging (before production)

1. Pick two WAC channels on staging. Set `wa_conversation_routing_enabled: true` on one through the weni-integrations-engine command. Keep both global flags ON.
2. Send a Meta `control_taken`, a standby copy, and a service message to the same contact on both channels:
   - the enabled channel blocks the send (`wac_send_blocked`);
   - the other channel sends it and logs `wac_routing_not_enabled`.
3. Disable the enabled channel through the engine command. Send one inbound message to it:
   - logs `wac_routing_disable_detected`, then `wac_routing_cleanup` with non-zero `owner_keys_deleted`/`pending_rows_deleted`;
   - the message is processed with no owner update;
   - a following send goes out.
4. Re-enable it. Within 5 minutes, a `control_taken` creates a fresh owner key and the contact starts from "no information".

## 4. Production checks after deploy

- `wac_routing_cleanup_failed`: expected 0.
- `wac_routing_read_failed`: expected near 0; a burst points to Postgres pressure.
- Send failure rate of non-enabled WAC channels stays within 0.5 pp of the previous 2 weeks (006 SC-004).
- The enabled beta channels keep producing `wac_thread_owner_applied` and `wac_send_blocked`.
