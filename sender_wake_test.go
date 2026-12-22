package courier

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type wakingBackend struct {
	Backend
	waited []time.Duration
}

func (b *wakingBackend) WaitForOutgoing(ctx context.Context, timeout time.Duration) error {
	b.waited = append(b.waited, timeout)
	return nil
}

type plainBackend struct{ Backend }

func TestTheForemanWaitsOnTheBackendInsteadOfSleeping(t *testing.T) {
	backend := &wakingBackend{}
	started := time.Now()

	(&Foreman{}).waitForOutgoing(backend)

	assert.Less(t, time.Since(started), 50*time.Millisecond)
	assert.Equal(t, []time.Duration{emptyQueueWait}, backend.waited)
}

func TestABackendThatCannotWaitKeepsTheSleep(t *testing.T) {
	started := time.Now()

	(&Foreman{}).waitForOutgoing(plainBackend{})

	assert.GreaterOrEqual(t, time.Since(started), emptyQueueWait)
}
