package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/obs"
)

var ErrLeaseLost = errors.New("single-writer lease lost")

var renewLeaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
    return redis.call("PEXPIRE", KEYS[1], ARGV[2])
end
return 0
`)

var releaseLeaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
    return redis.call("DEL", KEYS[1])
end
return 0
`)

// SingleWriterLease is an expiring Redis ownership token. It prevents two
// Receiver processes from translating shared Action, Visit, and order state at
// the same time; it is not a StarRocks fencing token.
type SingleWriterLease struct {
	redis      *redis.Client
	key        string
	instanceID string
	ownerToken string
	ttl        time.Duration
	held       atomic.Bool
}

func NewSingleWriterLease(
	client *redis.Client,
	key string,
	instanceID string,
	ttl time.Duration,
) (*SingleWriterLease, error) {
	if client == nil {
		return nil, fmt.Errorf("single-writer lease Redis client is required")
	}
	if strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("single-writer lease key is required")
	}
	if strings.TrimSpace(instanceID) == "" {
		return nil, fmt.Errorf("single-writer lease instance ID is required")
	}
	if ttl < time.Millisecond {
		return nil, fmt.Errorf("single-writer lease TTL must be at least one millisecond")
	}
	lease := &SingleWriterLease{
		redis:      client,
		key:        key,
		instanceID: instanceID,
		ownerToken: instanceID + ":" + uuid.NewString(),
		ttl:        ttl,
	}
	obs.SetLeaseHeld(false)
	return lease, nil
}

func (l *SingleWriterLease) Acquire(ctx context.Context) (bool, error) {
	if l == nil {
		return false, fmt.Errorf("single-writer lease is nil")
	}
	if l.held.Load() {
		return l.Renew(ctx)
	}
	acquired, err := l.redis.SetNX(ctx, l.key, l.ownerToken, l.ttl).Result()
	if err != nil {
		l.held.Store(false)
		obs.SetLeaseHeld(false)
		obs.ObserveLeaseEvent("acquire_error")
		return false, fmt.Errorf("acquire single-writer lease: %w", err)
	}
	l.held.Store(acquired)
	obs.SetLeaseHeld(acquired)
	if acquired {
		obs.ObserveLeaseEvent("acquired")
	}
	return acquired, nil
}

func (l *SingleWriterLease) Renew(ctx context.Context) (bool, error) {
	if l == nil {
		return false, fmt.Errorf("single-writer lease is nil")
	}
	wasHeld := l.held.Load()
	result, err := renewLeaseScript.Run(
		ctx,
		l.redis,
		[]string{l.key},
		l.ownerToken,
		l.ttl.Milliseconds(),
	).Int64()
	if err != nil {
		l.held.Store(false)
		obs.SetLeaseHeld(false)
		if wasHeld {
			obs.ObserveLeaseEvent("lost")
		}
		return false, fmt.Errorf("renew single-writer lease: %w", err)
	}
	renewed := result == 1
	l.held.Store(renewed)
	obs.SetLeaseHeld(renewed)
	if wasHeld && renewed {
		obs.ObserveLeaseEvent("renewed")
	}
	if wasHeld && !renewed {
		obs.ObserveLeaseEvent("lost")
	}
	return renewed, nil
}

// Maintain renews the held lease every TTL/3. The returned channel emits one
// ErrLeaseLost-wrapping error on ownership change or any renewal uncertainty;
// normal context cancellation closes it without an error.
func (l *SingleWriterLease) Maintain(ctx context.Context) <-chan error {
	result := make(chan error, 1)
	go func() {
		defer close(result)
		if l == nil || !l.held.Load() {
			result <- ErrLeaseLost
			return
		}
		interval := l.ttl / 3
		if interval < time.Millisecond {
			interval = time.Millisecond
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				renewed, err := l.Renew(ctx)
				if err != nil {
					result <- fmt.Errorf("%w: %v", ErrLeaseLost, err)
					return
				}
				if !renewed {
					result <- ErrLeaseLost
					return
				}
			}
		}
	}()
	return result
}

func (l *SingleWriterLease) Release(ctx context.Context) error {
	if l == nil {
		return nil
	}
	wasHeld := l.held.Load()
	released, err := releaseLeaseScript.Run(ctx, l.redis, []string{l.key}, l.ownerToken).Int64()
	l.held.Store(false)
	obs.SetLeaseHeld(false)
	if err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("release single-writer lease: %w", err)
	}
	if released == 1 {
		obs.ObserveLeaseEvent("released")
	} else if wasHeld {
		obs.ObserveLeaseEvent("lost")
	}
	return nil
}

func (l *SingleWriterLease) Held() bool {
	return l != nil && l.held.Load()
}

func (l *SingleWriterLease) OwnerToken() string {
	if l == nil {
		return ""
	}
	return l.ownerToken
}

func (l *SingleWriterLease) InstanceID() string {
	if l == nil {
		return ""
	}
	return l.instanceID
}
