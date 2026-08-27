package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// SiteConfig represents cached site configuration from matomo_site table.
type SiteConfig struct {
	IDSite            int64    `json:"idsite"`
	Name              string   `json:"name"`
	MainURL           string   `json:"main_url"`
	Timezone          string   `json:"timezone"`
	ExcludedIPs       []string `json:"excluded_ips"`
	ExcludedUAs       []string `json:"excluded_uas"`
	ExcludedParams    []string `json:"excluded_params"`
	SiteSearchEnabled bool     `json:"sitesearch_enabled"`
	SiteSearchKeyword string   `json:"sitesearch_keyword"`
	KeepURLFragment   bool     `json:"keep_url_fragment"`
	CreatedAt         string   `json:"created_at"`
}

// GoalConfig represents a goal configuration from matomo_goal table.
type GoalConfig struct {
	IDGoal              int     `json:"idgoal"`
	IDSite              int64   `json:"idsite"`
	Name                string  `json:"name"`
	Description         string  `json:"description"`
	MatchType           string  `json:"match_type"` // url, title, event, external_website, file, manually
	PatternType         string  `json:"pattern_type"`
	Pattern             string  `json:"pattern"`
	CaseSensitive       bool    `json:"case_sensitive"`
	Revenue             float64 `json:"revenue"`
	AllowMultiple       bool    `json:"allow_multiple"`
	EventValueAsRevenue bool    `json:"event_value_as_revenue"`
	EventCategory       string  `json:"event_category"`
	EventAction         string  `json:"event_action"`
	EventName           string  `json:"event_name"`
	Deleted             bool    `json:"deleted"`
}

// SiteCacheStore manages site configuration caching in Redis.
type SiteCacheStore struct {
	redis     *RedisClient
	ttl       time.Duration
	keyPrefix string
}

// NewSiteCacheStore creates a new site cache store.
func NewSiteCacheStore(redis *RedisClient, ttl time.Duration) *SiteCacheStore {
	if ttl == 0 {
		ttl = 5 * time.Minute // Default 5 minute TTL
	}
	return &SiteCacheStore{
		redis:     redis,
		ttl:       ttl,
		keyPrefix: "site:",
	}
}

// siteKey returns the Redis key for a site config.
func (s *SiteCacheStore) siteKey(siteID int64) string {
	return fmt.Sprintf("%s%d", s.keyPrefix, siteID)
}

// goalsKey returns the Redis key for site goals.
func (s *SiteCacheStore) goalsKey(siteID int64) string {
	return fmt.Sprintf("%s%d:goals:v2", s.keyPrefix, siteID)
}

// GetSite retrieves site configuration from cache.
// Returns nil if not found in cache.
func (s *SiteCacheStore) GetSite(ctx context.Context, siteID int64) (*SiteConfig, error) {
	key := s.siteKey(siteID)
	data, err := s.redis.Client().Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, nil // Not in cache
	}
	if err != nil {
		return nil, fmt.Errorf("redis get site: %w", err)
	}

	var site SiteConfig
	if err := json.Unmarshal(data, &site); err != nil {
		return nil, fmt.Errorf("unmarshal site config: %w", err)
	}

	return &site, nil
}

// SetSite stores site configuration in cache.
func (s *SiteCacheStore) SetSite(ctx context.Context, site *SiteConfig) error {
	key := s.siteKey(site.IDSite)
	data, err := json.Marshal(site)
	if err != nil {
		return fmt.Errorf("marshal site config: %w", err)
	}

	if err := s.redis.Client().Set(ctx, key, data, s.ttl).Err(); err != nil {
		return fmt.Errorf("redis set site: %w", err)
	}

	return nil
}

// GetGoals retrieves goals for a site from cache.
// Returns nil if not found in cache.
func (s *SiteCacheStore) GetGoals(ctx context.Context, siteID int64) ([]*GoalConfig, error) {
	key := s.goalsKey(siteID)
	data, err := s.redis.Client().Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, nil // Not in cache
	}
	if err != nil {
		return nil, fmt.Errorf("redis get goals: %w", err)
	}

	var goals []*GoalConfig
	if err := json.Unmarshal(data, &goals); err != nil {
		return nil, fmt.Errorf("unmarshal goals: %w", err)
	}

	return goals, nil
}

// SetGoals stores goals for a site in cache.
func (s *SiteCacheStore) SetGoals(ctx context.Context, siteID int64, goals []*GoalConfig) error {
	key := s.goalsKey(siteID)
	data, err := json.Marshal(goals)
	if err != nil {
		return fmt.Errorf("marshal goals: %w", err)
	}

	if err := s.redis.Client().Set(ctx, key, data, s.ttl).Err(); err != nil {
		return fmt.Errorf("redis set goals: %w", err)
	}

	return nil
}

// Invalidate removes site configuration from cache.
func (s *SiteCacheStore) Invalidate(ctx context.Context, siteID int64) error {
	keys := []string{
		s.siteKey(siteID),
		s.goalsKey(siteID),
	}
	if err := s.redis.Client().Del(ctx, keys...).Err(); err != nil {
		return fmt.Errorf("redis del site cache: %w", err)
	}
	return nil
}

// MarkSiteExists marks that a site exists (for quick existence checks).
// This is used when we don't have full site config but know it exists.
func (s *SiteCacheStore) MarkSiteExists(ctx context.Context, siteID int64) error {
	key := s.siteKey(siteID) + ":exists"
	return s.redis.Client().Set(ctx, key, "1", s.ttl).Err()
}

// SiteExists checks if a site is marked as existing in cache.
func (s *SiteCacheStore) SiteExists(ctx context.Context, siteID int64) (bool, error) {
	key := s.siteKey(siteID) + ":exists"
	exists, err := s.redis.Client().Exists(ctx, key).Result()
	if err != nil {
		return false, fmt.Errorf("redis exists: %w", err)
	}
	return exists > 0, nil
}

// MarkSiteNotFound marks that a site was not found (negative caching).
// This prevents repeated DB queries for non-existent sites.
func (s *SiteCacheStore) MarkSiteNotFound(ctx context.Context, siteID int64) error {
	key := s.siteKey(siteID) + ":notfound"
	// Shorter TTL for negative cache to allow eventual consistency
	return s.redis.Client().Set(ctx, key, "1", time.Minute).Err()
}

// IsSiteNotFound checks if a site is marked as not found.
func (s *SiteCacheStore) IsSiteNotFound(ctx context.Context, siteID int64) (bool, error) {
	key := s.siteKey(siteID) + ":notfound"
	exists, err := s.redis.Client().Exists(ctx, key).Result()
	if err != nil {
		return false, fmt.Errorf("redis exists notfound: %w", err)
	}
	return exists > 0, nil
}
