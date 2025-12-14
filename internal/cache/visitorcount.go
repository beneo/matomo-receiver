package cache

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// VisitorCountKeyPrefix is the Redis key prefix for visitor counts.
	VisitorCountKeyPrefix = "visitor_count"
	// DefaultVisitorCountTTL is the default TTL for visitor counts (1 year).
	DefaultVisitorCountTTL = 365 * 24 * time.Hour
)

// VisitorCountStore manages per-visitor visit counts in Redis.
// This is used for visitor_returning and visitor_count_visits fields.
// PHP: core/Tracker/Visit.php::recognizeTheVisitor()
type VisitorCountStore struct {
	redis *redis.Client
	ttl   time.Duration
}

// NewVisitorCountStore creates a new visitor count store.
func NewVisitorCountStore(redisClient *RedisClient, ttl time.Duration) *VisitorCountStore {
	if ttl == 0 {
		ttl = DefaultVisitorCountTTL
	}
	return &VisitorCountStore{
		redis: redisClient.Client(),
		ttl:   ttl,
	}
}

// visitorCountKey generates the Redis key for a visitor's count.
func visitorCountKey(siteID int64, visitorID string) string {
	return fmt.Sprintf("%s:%d:%s", VisitorCountKeyPrefix, siteID, visitorID)
}

// GetVisitorCount returns the visit count for a visitor.
// Returns 0 if visitor has never visited.
func (s *VisitorCountStore) GetVisitorCount(ctx context.Context, siteID int64, visitorID string) (int, error) {
	key := visitorCountKey(siteID, visitorID)

	count, err := s.redis.Get(ctx, key).Int()
	if err == redis.Nil {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("redis get failed: %w", err)
	}

	return count, nil
}

// SetVisitorCount sets the visit count for a visitor.
func (s *VisitorCountStore) SetVisitorCount(ctx context.Context, siteID int64, visitorID string, count int) error {
	key := visitorCountKey(siteID, visitorID)

	if err := s.redis.Set(ctx, key, count, s.ttl).Err(); err != nil {
		return fmt.Errorf("redis set failed: %w", err)
	}

	return nil
}

// IncrementVisitorCount increments the visit count for a visitor.
// Returns the new count.
func (s *VisitorCountStore) IncrementVisitorCount(ctx context.Context, siteID int64, visitorID string) error {
	key := visitorCountKey(siteID, visitorID)

	pipe := s.redis.Pipeline()
	pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, s.ttl)
	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("redis incr failed: %w", err)
	}

	return nil
}

// GetVisitorCountWithExpiry returns the visit count and remaining TTL.
func (s *VisitorCountStore) GetVisitorCountWithExpiry(ctx context.Context, siteID int64, visitorID string) (count int, ttl time.Duration, err error) {
	key := visitorCountKey(siteID, visitorID)

	pipe := s.redis.Pipeline()
	countCmd := pipe.Get(ctx, key)
	ttlCmd := pipe.TTL(ctx, key)
	_, err = pipe.Exec(ctx)
	if err != nil && err != redis.Nil {
		return 0, 0, fmt.Errorf("redis pipeline failed: %w", err)
	}

	count, _ = countCmd.Int()
	ttl = ttlCmd.Val()

	return count, ttl, nil
}

// DeleteVisitorCount removes the visitor count entry.
func (s *VisitorCountStore) DeleteVisitorCount(ctx context.Context, siteID int64, visitorID string) error {
	key := visitorCountKey(siteID, visitorID)

	if err := s.redis.Del(ctx, key).Err(); err != nil {
		return fmt.Errorf("redis del failed: %w", err)
	}

	return nil
}
