package cache

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// VisitorProfile stores cross-session visitor data for historical tracking.
// This enables calculation of fields like visitor_seconds_since_first, visitor_count_visits, etc.
type VisitorProfile struct {
	SiteID         int64      // Site ID (identity scope)
	VisitorID      string     // Visitor ID (primary key)
	FirstVisitTime time.Time  // First visit timestamp
	LastVisitTime  time.Time  // Last visit timestamp
	LastOrderTime  *time.Time // Last e-commerce order timestamp (nullable)
	TotalVisits    int        // Cumulative visit count
}

// Redis Hash field names
const (
	fieldFirstVisitTime = "fvt" // Unix timestamp
	fieldLastVisitTime  = "lvt" // Unix timestamp
	fieldLastOrderTime  = "lot" // Unix timestamp (optional)
	fieldTotalVisits    = "tv"  // int
)

// VisitorProfileStore manages visitor profile storage in Redis using Hash.
// Uses atomic operations (HINCRBY, HSETNX) to avoid race conditions.
type VisitorProfileStore struct {
	redis *RedisClient
	ttl   time.Duration // Profile TTL (default: 13 months, matching Matomo's visitor expiration)
}

// NewVisitorProfileStore creates a new visitor profile store.
func NewVisitorProfileStore(redis *RedisClient) *VisitorProfileStore {
	return &VisitorProfileStore{
		redis: redis,
		ttl:   393 * 24 * time.Hour, // 13 months (Matomo default)
	}
}

// NewVisitorProfileStoreWithClient creates a profile store from a raw client.
// It mirrors the testable constructors for visit and action state.
func NewVisitorProfileStoreWithClient(client *redis.Client) *VisitorProfileStore {
	return &VisitorProfileStore{
		redis: &RedisClient{client: client},
		ttl:   393 * 24 * time.Hour,
	}
}

// visitorProfileKey returns the Redis key for a visitor profile.
func (s *VisitorProfileStore) visitorProfileKey(siteID int64, visitorID string) string {
	return fmt.Sprintf("vp:%d:%s", siteID, visitorID)
}

// Get retrieves a visitor profile from Redis.
// Returns nil if the profile doesn't exist.
func (s *VisitorProfileStore) Get(ctx context.Context, siteID int64, visitorID string) (*VisitorProfile, error) {
	key := s.visitorProfileKey(siteID, visitorID)

	// HGETALL - single Redis call
	data, err := s.redis.Client().HGetAll(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil // Profile doesn't exist
	}

	return s.parseProfile(siteID, visitorID, data), nil
}

// UpdateOnVisitStart updates visitor profile when a new visit starts.
// Uses atomic operations to handle concurrent requests safely.
// Returns the profile with OLD LastVisitTime (previous visit time) for visitor_seconds_since_last calculation.
func (s *VisitorProfileStore) UpdateOnVisitStart(ctx context.Context, siteID int64, visitorID string, visitTime time.Time) (*VisitorProfile, error) {
	key := s.visitorProfileKey(siteID, visitorID)
	timestamp := visitTime.Unix()

	// CRITICAL: Read the OLD profile BEFORE updating to preserve previous visit time
	oldData, err := s.redis.Client().HGetAll(ctx, key).Result()
	if err != nil {
		return nil, err
	}

	// Parse old profile to capture previous visit time
	oldProfile := s.parseProfile(siteID, visitorID, oldData)

	// Pipeline for atomic operations - single round trip
	pipe := s.redis.Client().Pipeline()

	// HSETNX - Set first visit time only if not exists (atomic, handles race condition)
	pipe.HSetNX(ctx, key, fieldFirstVisitTime, timestamp)

	// HSET - Always update last visit time to NEW time
	pipe.HSet(ctx, key, fieldLastVisitTime, timestamp)

	// HINCRBY - Atomic increment of visit count (handles race condition)
	incrCmd := pipe.HIncrBy(ctx, key, fieldTotalVisits, 1)

	// Refresh TTL
	pipe.Expire(ctx, key, s.ttl)

	// Execute pipeline
	_, err = pipe.Exec(ctx)
	if err != nil {
		return nil, err
	}

	// Get the new total visits count from the HINCRBY result
	newTotalVisits := int(incrCmd.Val())

	// Return profile with OLD LastVisitTime (which represents previous visit time)
	// This is crucial for visitor_seconds_since_last calculation
	return &VisitorProfile{
		SiteID:         siteID,
		VisitorID:      visitorID,
		FirstVisitTime: oldProfile.FirstVisitTime,
		LastVisitTime:  oldProfile.LastVisitTime, // OLD time (previous visit)
		LastOrderTime:  oldProfile.LastOrderTime,
		TotalVisits:    newTotalVisits,
	}, nil
}

// UpdateOnEcommerceOrder updates visitor profile when an e-commerce order is placed.
func (s *VisitorProfileStore) UpdateOnEcommerceOrder(ctx context.Context, siteID int64, visitorID string, orderTime time.Time) error {
	key := s.visitorProfileKey(siteID, visitorID)
	timestamp := orderTime.Unix()

	// Pipeline - single round trip
	pipe := s.redis.Client().Pipeline()
	pipe.HSet(ctx, key, fieldLastOrderTime, timestamp)
	pipe.Expire(ctx, key, s.ttl)
	_, err := pipe.Exec(ctx)
	return err
}

// parseProfile converts Redis hash data to VisitorProfile struct.
func (s *VisitorProfileStore) parseProfile(siteID int64, visitorID string, data map[string]string) *VisitorProfile {
	profile := &VisitorProfile{
		SiteID:    siteID,
		VisitorID: visitorID,
	}

	if fvt, ok := data[fieldFirstVisitTime]; ok {
		if ts, err := strconv.ParseInt(fvt, 10, 64); err == nil {
			profile.FirstVisitTime = time.Unix(ts, 0)
		}
	}

	if lvt, ok := data[fieldLastVisitTime]; ok {
		if ts, err := strconv.ParseInt(lvt, 10, 64); err == nil {
			profile.LastVisitTime = time.Unix(ts, 0)
		}
	}

	if lot, ok := data[fieldLastOrderTime]; ok {
		if ts, err := strconv.ParseInt(lot, 10, 64); err == nil {
			t := time.Unix(ts, 0)
			profile.LastOrderTime = &t
		}
	}

	if tv, ok := data[fieldTotalVisits]; ok {
		if count, err := strconv.Atoi(tv); err == nil {
			profile.TotalVisits = count
		}
	}

	return profile
}

// Delete removes a visitor profile from Redis.
// Useful for GDPR compliance (right to be forgotten).
func (s *VisitorProfileStore) Delete(ctx context.Context, siteID int64, visitorID string) error {
	key := s.visitorProfileKey(siteID, visitorID)
	return s.redis.Client().Del(ctx, key).Err()
}
