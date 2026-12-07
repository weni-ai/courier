package mercadolivre

import (
	"fmt"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
)

const (
	reservationKeyFormat    = "ml:%s:%s:%s"
	reservationKindMessage  = "m"
	reservationKindQuestion = "q"
	reservationValueFormat  = "r:%s:%s"
	reservationItemFormat   = "r:%s:"
	reservationDone         = "done"

	reserveReplyOK   = "ok"
	reserveReplyDone = "done"
	reserveReplyBusy = "busy"
)

type reserveResult int

const (
	reserveOK reserveResult = iota
	reserveDone
	reserveBusy
)

// KEYS: reservation. ARGV: value, item_prefix, lease_ms
var reserveScript = newLuaScript(1, `
local current = redis.call('GET', KEYS[1])
if not current then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[3])
  return '`+reserveReplyOK+`'
end
if current == '`+reservationDone+`' then
  return '`+reserveReplyDone+`'
end
if string.sub(current, 1, string.len(ARGV[2])) == ARGV[2] then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[3])
  return '`+reserveReplyOK+`'
end
return '`+reserveReplyBusy+`'
`)

// KEYS: reservation. ARGV: value, done_ttl_ms
var confirmScript = newLuaScript(1, `
if redis.call('GET', KEYS[1]) ~= ARGV[1] then
  return 0
end
redis.call('SET', KEYS[1], '`+reservationDone+`', 'PX', ARGV[2])
return 1
`)

// KEYS: reservation. ARGV: value
var releaseScript = newLuaScript(1, `
if redis.call('GET', KEYS[1]) ~= ARGV[1] then
  return 0
end
redis.call('DEL', KEYS[1])
return 1
`)

// reservationKey is the idempotency key of one ML message or question on one channel
func reservationKey(channelUUID courier.ChannelUUID, topic, resourceID string) string {
	kind := reservationKindMessage
	if topic == topicQuestions {
		kind = reservationKindQuestion
	}
	return fmt.Sprintf(reservationKeyFormat, channelUUID, kind, resourceID)
}

func reservationValue(itemID, lease string) string {
	return fmt.Sprintf(reservationValueFormat, itemID, lease)
}

// reserve takes the key for this item and lease. The same item under an older lease takes it over, since
// itemProcessingTimeout < itemLeaseDuration guarantees its previous run has stopped.
func reserve(conn redis.Conn, key, itemID, lease string) (reserveResult, error) {
	reply, err := redis.String(runScript(conn, workerRedisTimeout, reserveScript, key,
		reservationValue(itemID, lease), fmt.Sprintf(reservationItemFormat, itemID), reservationLeaseDuration.Milliseconds()))
	if err != nil {
		return reserveBusy, err
	}
	switch reply {
	case reserveReplyOK:
		return reserveOK, nil
	case reserveReplyDone:
		return reserveDone, nil
	default:
		return reserveBusy, nil
	}
}

// confirm marks the key as written, as long as it is still held with this item and lease
func confirm(conn redis.Conn, key, itemID, lease string) (bool, error) {
	return redis.Bool(runScript(conn, workerRedisTimeout, confirmScript, key, reservationValue(itemID, lease), reservationDoneTTL.Milliseconds()))
}

// release frees the key, as long as it is still held with this item and lease
func release(conn redis.Conn, key, itemID, lease string) (bool, error) {
	return redis.Bool(runScript(conn, workerRedisTimeout, releaseScript, key, reservationValue(itemID, lease)))
}
