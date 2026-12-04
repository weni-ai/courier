# Contract: Redis keys owned by the `ML` handler

**Scope**: internal to Courier. No other service reads these keys. They are versioned because several Courier versions run side by side during a rolling deploy (Principles IV and XXI).
**Pool**: `Backend().RedisPool()`. A connection is taken for one script call and returned immediately. Calls go through `runScript` with `enqueueRedisTimeout` (webhook) or `workerRedisTimeout` (worker), see research R7.
**Time**: every script receives `now_ms` from the caller and never calls `TIME` (research R6).

## Keys

| Key | Type | Value | TTL / bound |
|-----|------|-------|-------------|
| `ml:inbound:pending` | ZSET | member `item_id`, score = due time (ms) | bounded by `maxPendingItems = 100000` |
| `ml:inbound:items` | HASH | `item_id` → envelope JSON (`v: 1`) | bounded with `pending` |
| `ml:inbound:dead` | LIST | envelope + `last_reason`, `dead_on` | `LTRIM 0 9999` (`deadLetterMaxLength`) |
| `ml:{channel_uuid}:m:{message_id}` | STRING | `r:{item_id}:{lease}` or `done` | `reservationLeaseDuration = 3 min` / `reservationDoneTTL = 72 h` |
| `ml:{channel_uuid}:q:{question_id}` | STRING | same | same |

## Scripts

Every script is one atomic `EVALSHA` (falling back to `EVAL` on `NOSCRIPT`).

| Script | KEYS | ARGV | Returns |
|--------|------|------|---------|
| `enqueue` | pending, items | item_id, envelope, now_ms, maxPendingItems | `1` queued, `0` full |
| `claim` | pending, items, dead | now_ms, lease, itemLeaseDuration_ms, maxItemAttempts, deadLetterMaxLength | `nil` nothing due; the envelope after the update; or `{dead, envelope}` when attempts were already exhausted |
| `complete` | pending, items | item_id, lease | `1` done, `0` lease lost |
| `reschedule` | pending, items | item_id, lease, due_ms | `1` / `0` |
| `dead_letter` | pending, items, dead | item_id, lease, last_reason, dead_on, deadLetterMaxLength | `1` / `0` |
| `reserve` | reservation | `r:{item_id}:{lease}`, item_id, reservationLeaseDuration_ms | `ok`, `done`, `busy` |
| `confirm` | reservation | `r:{item_id}:{lease}`, reservationDoneTTL_ms | `1` / `0` |
| `release` | reservation | `r:{item_id}:{lease}` | `1` / `0` |

Rules every script follows:

- `claim` takes at most one item: `ZRANGEBYSCORE pending -inf now_ms LIMIT 0 1`. Under Lua, two concurrent claims are serialized, so an item is never leased twice at once.
- `claim` meets an envelope with `v ≠ 1`: it re-scores the item to `now_ms + lease` without changing it and returns a marker; the worker logs at error level.
- `complete`, `reschedule` and `dead_letter` compare the envelope's `lease` with ARGV first and change nothing on a mismatch.
- `reserve` overwrites a value `r:{same item_id}:*` (the same item after a crash) and refuses `r:{other item}:*`.
- Only commands available in Redis 3.2 are used (`ZADD`, `ZRANGEBYSCORE`, `ZREM`, `ZCARD`, `HGET`, `HSET`, `HDEL`, `LPUSH`, `LTRIM`, `SET ... NX PX`, `GET`, `DEL`, `PEXPIRE`), plus `cjson`.

## Compatibility

- A previous Courier version (no `ML` handler) never touches these keys. Items stay until a version with the worker runs again.
- A future envelope change bumps `v`, and both versions must run the rule above during the rollout.
- Every key name is a named constant or a format function in `queue.go` and `reservation.go` (Principle XV).
