# Quickstart: validating Mercado Livre inbound

**Feature**: [spec.md](./spec.md) | **Plan**: [plan.md](./plan.md)

How to prove the feature works, from the automated suite to a staging pilot. Wire formats are in [contracts/](./contracts/) and structures in [data-model.md](./data-model.md); they are not repeated here.

## Prerequisites

- Go 1.24 (`go.mod` toolchain).
- Postgres with database `courier_test` (user and password `courier`) and Redis on `localhost:6379`. `POSTGRES_HOST` and `REDIS_HOST` override the hosts, as in CI. To match CI's Redis version (the scripts must run on it, research R6):

  ```bash
  docker run --rm -d --name courier-redis32 -p 6379:6379 redis:3.2.4-alpine
  ```

- The gocommon tag with the `mercadolivre` scheme in the `replace` line of `go.mod` (research R1, released 2026-12-07).
- Tests run in UTC as in CI (`TZ=UTC`); `TestContactLastSeen` fails under another local time zone. `TestServer` and the `billing` and `templates` packages need RabbitMQ on `localhost:5672`; without it, run the root-package tests of this feature with `-run`.

Redis DB 0 is flushed by `courier.NewMockBackend`, so do not point the tests at a Redis that holds data you need.

## 1. Automated suite (the gate)

```bash
go test -p=1 ./handlers/mercadolivre/...
go test -p=1 ./backends/rapidpro/ -run 'TestBackendSuite|TestMsgSuite'
go test -p=1 -run 'TestServer' .
go test -p=1 ./...
go vet ./handlers/mercadolivre/... ./backends/rapidpro/... .
gofmt -l handlers/mercadolivre backends/rapidpro log.go server.go config.go handlers/test.go
```

Expected: everything passes and `gofmt -l` prints nothing.

Run the concurrency tests locally with the race detector too (CI does not use `-race`, research R9):

```bash
go test -p=1 -race -run 'ConcurrentRedelivery|LeaseExpiry' ./handlers/mercadolivre/...
```

### What each acceptance criterion maps to

| AC | Test(s) | What to look for if it fails |
|----|---------|------------------------------|
| AC-01 | `TestPostSaleConcurrentRedelivery` (and variants) | more than one queued message means the reservation is broken; a URN with `3037675074` means `from.user_id` leaked into the buyer |
| AC-02 | `TestPreSaleConcurrentRedelivery` | same as AC-01 for questions; nickname null on the `/users` 500 variant is expected |
| AC-03 | `TestSameBuyerAcrossTopics` | two contacts means the URN differs between topics |
| AC-04 | `TestWorkerRetries`, `TestWorkerTokenChecks`, `TestWorkerChannelChecks`, `TestWorkerReservationOutcomes`, `TestWorkerDeadLetter`, `TestWorkerLeaseExpiry`, `TestWorkerConfirmFailure`, `TestWebhookEnqueueFailure`, `TestWebhookQueueFull` | item missing from `ml:inbound:pending` after a retriable failure, or a reservation left behind |
| AC-05 | `TestWebhookIgnored`, `TestWorkerChannelChecks`, `TestPostSaleDiscards`, `TestPostSaleDrops`, `TestPreSaleDiscards`, `TestPreSaleSellerMismatch` | the ML stub recording calls for `needs_reconnect`, unknown seller or switch off |
| AC-06 | `TestWebhookAccepted`, `TestWebhookLatency`, `TestWebhookAppIDUnset` | any ML request during the HTTP phase |
| AC-07 | assertions inside the ML stub of every test | a `/messages/...` read without `mark_as_read=false` |
| AC-08 | `TestPostSaleAttachments`, `TestBuildDownloadMediaRequest` | a token sent to a non-ML URL, or a flagged attachment present |

Shared-code changes have their own tests, which must pass before the handler work builds on them:

- `getChannelByAddress`: concurrent unknown address and cancelled context;
- `LookupMsgByExternalID`: returns `ErrMsgNotFound`;
- `LogRequestIgnored`: accepts a nil channel;
- `TestServer`: billing still works.

## 2. Local smoke check (optional, manual)

This checks the webhook, the queue and the worker's first steps on a local Courier, with no ML account and no code edits. The ML reads themselves are only exercised by the suite (section 1) and the pilot (section 3).

1. Start a local Courier with `COURIER_MERCADOLIVRE_APP_ID=2069392825111111`.
2. Post a notification whose `user_id` matches no channel (body as in [contracts/webhook.md](./contracts/webhook.md)):

   ```bash
   curl -s -X POST localhost:8080/c/ml/receive -H 'Content-Type: application/json' -d @notification.json
   ```

   Expected: `{"message":"Accepted",...}` within 500 ms.
3. Within a couple of seconds, expect a `comp=mercadolivre` log entry with `outcome=discarded reason=channel_not_found`, and an empty queue:

   ```bash
   redis-cli ZCARD ml:inbound:pending
   redis-cli LLEN ml:inbound:dead
   ```

4. Post the same body with another `application_id`. Expected: `{"message":"Ignored",...}` and nothing queued. Restart without the app ID and post again. Expected: 503.

## 3. Staging pilot (done in production terms)

These steps follow the spec's Rollout section and depend on Flows 024/025, Mailroom MR-01/MR-02 and the DevCenter callback being in place.

1. Deploy with `COURIER_MERCADOLIVRE_APP_ID` unset and confirm `POST /c/ml/receive` answers 503 and no `comp=mercadolivre` worker log appears.
2. Set the app ID, restart, and point the DevCenter callback at `/c/ml/receive` (`messages` with `created`, and `questions`).
3. On one test seller, turn `post_sale_enabled` and `pre_sale_enabled` on.
4. From a test buyer:
   - send a post-sale message with text;
   - send one with only a photo;
   - ask a question on a listing.

   Expected: three inbox messages, each written once, on one contact; the photo is viewable; `metadata.ml.kind` is right on each.
5. Answer the question from the inbox or from ML. Expected: no new inbound message (`question_answered` in the logs).
6. Watch for 30 minutes:
   - `ml_inbound_pending` near 0;
   - `ml_inbound_outcomes_total{outcome="dead_letter"}` flat;
   - webhook p99 under 500 ms;
   - no topic deactivation e-mail from ML.
7. Rollback drill: turn the switches off. Expected: the webhook keeps answering 200 and the logs show `post_sale_disabled` / `pre_sale_disabled` within 5 minutes (channel cache TTL).
