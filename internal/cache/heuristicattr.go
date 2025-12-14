package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// HeuristicAttributionKeyPrefix is the Redis key prefix for heuristic attribution.
	HeuristicAttributionKeyPrefix = "heuristic_attr"
	// DefaultAttributionWindow is the default time window for attribution (30 minutes).
	DefaultAttributionWindow = 30 * time.Minute
)

// HeuristicAttributionData holds visitor attribution information.
type HeuristicAttributionData struct {
	VisitorID  string    `json:"visitor_id"`
	ConfigID   string    `json:"config_id"`
	IP         string    `json:"ip"`
	FirstSeen  time.Time `json:"first_seen"`
	LastSeen   time.Time `json:"last_seen"`
	VisitCount int       `json:"visit_count"`
}

// HeuristicAttributionStore manages heuristic visitor attribution in Redis.
// When a visitor's cookie is lost, we can match them to an existing visitor
// based on config_id + IP + time window.
// PHP: core/Tracker/Visit.php::recognizeTheVisitor() - heuristic attribution logic
type HeuristicAttributionStore struct {
	redis *redis.Client
	ttl   time.Duration
}

// NewHeuristicAttributionStore creates a new heuristic attribution store.
func NewHeuristicAttributionStore(redisClient *RedisClient, ttl time.Duration) *HeuristicAttributionStore {
	if ttl == 0 {
		ttl = DefaultAttributionWindow
	}
	return &HeuristicAttributionStore{
		redis: redisClient.Client(),
		ttl:   ttl,
	}
}

// heuristicAttributionKey generates the Redis key for heuristic attribution.
func heuristicAttributionKey(siteID int64, configID, ip string) string {
	return fmt.Sprintf("%s:%d:%s:%s", HeuristicAttributionKeyPrefix, siteID, configID, ip)
}

// heuristicAttributionIndexKey generates the index key for cleanup operations.
func heuristicAttributionIndexKey(siteID int64) string {
	return fmt.Sprintf("%s_index:%d", HeuristicAttributionKeyPrefix, siteID)
}

// FindMatchingVisitor finds a matching visitor based on config_id and IP.
// Returns the visitor ID if a match is found within the time window.
// PHP equivalent: core/Tracker/Visit.php - findRecentVisit() logic
func (s *HeuristicAttributionStore) FindMatchingVisitor(ctx context.Context, siteID int64, configID, ip string) (*HeuristicAttributionData, error) {
	key := heuristicAttributionKey(siteID, configID, ip)

	data, err := s.redis.Get(ctx, key).Result()
	if err == redis.Nil {
		return nil, nil // No matching visitor found
	}
	if err != nil {
		return nil, fmt.Errorf("redis get failed: %w", err)
	}

	var attr HeuristicAttributionData
	if err := json.Unmarshal([]byte(data), &attr); err != nil {
		return nil, fmt.Errorf("unmarshal failed: %w", err)
	}

	return &attr, nil
}

// RecordVisit records a visit for heuristic attribution.
// This is called when a new visit is created.
// PHP equivalent: core/Tracker/Visit.php - record the visit for future matching
func (s *HeuristicAttributionStore) RecordVisit(ctx context.Context, siteID int64, visitorID, configID, ip string) error {
	key := heuristicAttributionKey(siteID, configID, ip)

	// Check if this visitor already exists
	existing, err := s.FindMatchingVisitor(ctx, siteID, configID, ip)
	if err != nil {
		return err
	}

	var attr HeuristicAttributionData
	now := time.Now()

	if existing != nil {
		// Update existing record
		attr = HeuristicAttributionData{
			VisitorID:  existing.VisitorID,
			ConfigID:   configID,
			IP:         ip,
			FirstSeen:  existing.FirstSeen,
			LastSeen:   now,
			VisitCount: existing.VisitCount + 1,
		}
	} else {
		// Create new record
		attr = HeuristicAttributionData{
			VisitorID:  visitorID,
			ConfigID:   configID,
			IP:         ip,
			FirstSeen:  now,
			LastSeen:   now,
			VisitCount: 1,
		}
	}

	// Serialize data
	data, err := json.Marshal(attr)
	if err != nil {
		return fmt.Errorf("marshal failed: %w", err)
	}

	// Store with TTL (automatically expires after attribution window)
	pipe := s.redis.Pipeline()
	pipe.Set(ctx, key, data, s.ttl)

	// Also maintain an index for cleanup operations
	indexKey := heuristicAttributionIndexKey(siteID)
	pipe.SAdd(ctx, indexKey, key)
	pipe.Expire(ctx, indexKey, s.ttl)

	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("redis pipeline failed: %w", err)
	}

	return nil
}

// CleanupExpired removes expired attribution records.
// This should be called periodically to maintain the cache.
func (s *HeuristicAttributionStore) CleanupExpired(ctx context.Context, siteID int64) error {
	indexKey := heuristicAttributionIndexKey(siteID)

	// Get all keys in the index
	keys, err := s.redis.SMembers(ctx, indexKey).Result()
	if err != nil {
		return fmt.Errorf("redis smembers failed: %w", err)
	}

	if len(keys) == 0 {
		return nil
	}

	// Delete expired keys
	pipe := s.redis.Pipeline()
	for _, key := range keys {
		ttl, err := s.redis.TTL(ctx, key).Result()
		if err != nil {
			continue // Skip this key
		}
		if ttl < 0 {
			// Key is expired or doesn't have TTL
			pipe.Del(ctx, key)
		}
	}
	pipe.Del(ctx, indexKey) // Clear the index

	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("redis cleanup failed: %w", err)
	}

	return nil
}
