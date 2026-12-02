package runner

import (
	"context"
	"fmt"
	"time"

	citadelamqp "github.com/andersonten/simcitadel/internal/amqp"
	amqpdriver "github.com/rabbitmq/amqp091-go"
)

// Lock represents the environment lock acquired via an exclusive RabbitMQ queue.
type Lock struct {
	conn *citadelamqp.Conn
	ch   *amqpdriver.Channel
}

// acquireLock is the seam the runner calls to take the environment lock. A test
// in this package replaces it to exercise the lifecycle of SDD section 4.2
// without a broker. Production never reassigns it.
var acquireLock = AcquireLock

// AcquireLock attempts to declare the exclusive lock queue on the broker. The
// queue name carries namePrefix, so two environments that share a vhost hold
// two locks. AcquireLock returns a LockHeldError if another client holds the
// lock, and names the environment in the message as SDD section 4.8 requires.
func AcquireLock(ctx context.Context, amqpURL, namePrefix, environment string) (*Lock, error) {
	conn, err := citadelamqp.Dial(ctx, amqpURL)
	if err != nil {
		return nil, &EnvironmentError{Msg: fmt.Sprintf("connect to broker for lock: %v", err)}
	}

	// The broker deletes an exclusive queue some time after the connection that
	// owns it closes. Without the grace window, a run that starts at once after
	// another run ends sees a lock that nobody holds and exits 5.
	deadline := time.Now().Add(lockReleaseGrace)
	for {
		ch, err := declareLockQueue(conn, citadelamqp.LockQueueName(namePrefix))
		if err == nil {
			return &Lock{conn: conn, ch: ch}, nil
		}
		if !isResourceLocked(err) {
			_ = conn.Close()
			return nil, &EnvironmentError{Msg: fmt.Sprintf("declare lock queue: %v", err)}
		}
		if time.Now().After(deadline) {
			_ = conn.Close()
			return nil, &LockHeldError{Msg: fmt.Sprintf("another run holds the lock on environment %q", environment)}
		}
		select {
		case <-ctx.Done():
			_ = conn.Close()
			return nil, &EnvironmentError{Msg: fmt.Sprintf("acquire lock: %v", ctx.Err())}
		case <-time.After(lockRetryInterval):
		}
	}
}

// lockReleaseGrace bounds how long a held lock can take to free before the run
// reports it as held. A real run holds the lock for the length of a scenario,
// which is far longer.
const lockReleaseGrace = 3 * time.Second

// lockRetryInterval is the pause between two declares inside the grace window.
const lockRetryInterval = 100 * time.Millisecond

// declareLockQueue declares the lock queue on a new channel. A failed declare
// closes the channel on the broker side, so each attempt needs its own.
func declareLockQueue(conn *citadelamqp.Conn, name string) (*amqpdriver.Channel, error) {
	ch, err := conn.Channel()
	if err != nil {
		return nil, fmt.Errorf("open channel for lock: %w", err)
	}
	_, err = ch.QueueDeclare(
		name,
		false, // non-durable
		true,  // auto-delete
		true,  // exclusive
		false, // no-wait
		nil,
	)
	if err != nil {
		_ = ch.Close()
		return nil, err
	}
	return ch, nil
}

// Release closes the lock connection, which releases the exclusive queue.
func (l *Lock) Release() error {
	var firstErr error
	if l.ch != nil {
		if err := l.ch.Close(); err != nil {
			firstErr = fmt.Errorf("close lock channel: %w", err)
		}
	}
	if l.conn != nil {
		if err := l.conn.Close(); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("close lock connection: %w", err)
		}
	}
	return firstErr
}

// isResourceLocked returns true if the error is a RESOURCE_LOCKED (405) channel close.
func isResourceLocked(err error) bool {
	amqpErr, ok := err.(*amqpdriver.Error)
	if !ok {
		return false
	}
	return amqpErr.Code == 405
}
