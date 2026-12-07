package mercadolivre

import (
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func reservationState(t *testing.T, conn redis.Conn, key string) (string, time.Duration) {
	value, err := redis.String(conn.Do("GET", key))
	if err == redis.ErrNil {
		return "", 0
	}
	require.NoError(t, err)
	pttl, err := redis.Int64(conn.Do("PTTL", key))
	require.NoError(t, err)
	return value, time.Duration(pttl) * time.Millisecond
}

func reservationTestUUID(t *testing.T) courier.ChannelUUID {
	uuid, err := courier.NewChannelUUID("8eb23e93-5ecb-45ba-b726-3b064e0c56ab")
	require.NoError(t, err)
	return uuid
}

func TestReservation(t *testing.T) {
	conn := courier.NewMockBackend().RedisPool().Get()
	defer conn.Close()

	key := reservationKey(reservationTestUUID(t), topicMessages, "0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b")

	result, err := reserve(conn, key, "item-1", "lease-1")
	require.NoError(t, err)
	assert.Equal(t, reserveOK, result)
	value, ttl := reservationState(t, conn, key)
	assert.Equal(t, "r:item-1:lease-1", value)
	assert.InDelta(t, float64(reservationLeaseDuration), float64(ttl), float64(5*time.Second))

	result, err = reserve(conn, key, "item-1", "lease-2")
	require.NoError(t, err)
	assert.Equal(t, reserveOK, result, "the same item takes over its reservation after a crash")
	value, _ = reservationState(t, conn, key)
	assert.Equal(t, "r:item-1:lease-2", value)

	result, err = reserve(conn, key, "item-2", "lease-3")
	require.NoError(t, err)
	assert.Equal(t, reserveBusy, result)

	confirmed, err := confirm(conn, key, "item-1", "lease-1")
	require.NoError(t, err)
	assert.False(t, confirmed, "an old lease cannot confirm")
	released, err := release(conn, key, "item-2", "lease-3")
	require.NoError(t, err)
	assert.False(t, released, "another item cannot release")
	value, _ = reservationState(t, conn, key)
	assert.Equal(t, "r:item-1:lease-2", value)

	confirmed, err = confirm(conn, key, "item-1", "lease-2")
	require.NoError(t, err)
	assert.True(t, confirmed)
	value, ttl = reservationState(t, conn, key)
	assert.Equal(t, reservationDone, value)
	assert.InDelta(t, float64(reservationDoneTTL), float64(ttl), float64(5*time.Second))

	for _, itemID := range []string{"item-1", "item-2"} {
		result, err = reserve(conn, key, itemID, "lease-4")
		require.NoError(t, err)
		assert.Equal(t, reserveDone, result)
	}

	released, err = release(conn, key, "item-1", "lease-2")
	require.NoError(t, err)
	assert.False(t, released, "a done reservation is never released")

	other := reservationKey(reservationTestUUID(t), topicQuestions, "13000000000")
	result, err = reserve(conn, other, "item-5", "lease-5")
	require.NoError(t, err)
	require.Equal(t, reserveOK, result)
	released, err = release(conn, other, "item-5", "lease-5")
	require.NoError(t, err)
	assert.True(t, released)
	value, _ = reservationState(t, conn, other)
	assert.Equal(t, "", value)
}

func TestReservationKey(t *testing.T) {
	uuid := reservationTestUUID(t)

	assert.Equal(t, "ml:8eb23e93-5ecb-45ba-b726-3b064e0c56ab:m:0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b", reservationKey(uuid, topicMessages, "0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b"))
	assert.Equal(t, "ml:8eb23e93-5ecb-45ba-b726-3b064e0c56ab:q:13000000000", reservationKey(uuid, topicQuestions, "13000000000"))
}
