package cache

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// TokenAuthKeyPrefix is the Redis key prefix for token auth cache.
	TokenAuthKeyPrefix = "token_auth"
	// DefaultTokenAuthTTL is the default TTL for token auth cache entries.
	DefaultTokenAuthTTL = 5 * time.Minute
	// InvalidTokenTTL is the TTL for caching invalid tokens (prevent brute force).
	InvalidTokenTTL = 1 * time.Minute
)

// TokenAuthInfo contains cached authentication information for a token.
type TokenAuthInfo struct {
	IsValid        bool   `json:"is_valid"`
	IsSuperUser    bool   `json:"is_super_user"`
	HasAdminAccess bool   `json:"has_admin_access"`
	HasWriteAccess bool   `json:"has_write_access"`
	CanSetIPTime   bool   `json:"can_set_ip_time"`
	UserLogin      string `json:"user_login,omitempty"`
	CachedAt       int64  `json:"cached_at"`
}

// TokenAuthCache manages token authentication caching in Redis.
type TokenAuthCache struct {
	redis      *redis.Client
	ttl        time.Duration
	invalidTTL time.Duration
}

// NewTokenAuthCache creates a new token auth cache.
func NewTokenAuthCache(redisClient *RedisClient, ttl time.Duration) *TokenAuthCache {
	if ttl == 0 {
		ttl = DefaultTokenAuthTTL
	}
	return &TokenAuthCache{
		redis:      redisClient.Client(),
		ttl:        ttl,
		invalidTTL: InvalidTokenTTL,
	}
}

// tokenAuthKey generates the Redis key for a token+site combination.
func tokenAuthKey(token string, siteID int64) string {
	// The full digest both hides the credential and preserves token identity.
	// A plaintext prefix is not unique and can reuse another token's permissions.
	digest := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%s:%x:%d", TokenAuthKeyPrefix, digest, siteID)
}

// GetTokenAuth retrieves cached auth info for a token.
// Returns nil if not found in cache (caller should validate against DB).
func (c *TokenAuthCache) GetTokenAuth(ctx context.Context, token string, siteID int64) (*TokenAuthInfo, error) {
	key := tokenAuthKey(token, siteID)

	data, err := c.redis.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, nil // Not in cache
	}
	if err != nil {
		return nil, fmt.Errorf("redis get failed: %w", err)
	}

	var info TokenAuthInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("json unmarshal failed: %w", err)
	}

	return &info, nil
}

// SetTokenAuth caches auth info for a token.
func (c *TokenAuthCache) SetTokenAuth(ctx context.Context, token string, siteID int64, info *TokenAuthInfo) error {
	key := tokenAuthKey(token, siteID)

	info.CachedAt = time.Now().Unix()

	data, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("json marshal failed: %w", err)
	}

	// Use shorter TTL for invalid tokens
	ttl := c.ttl
	if !info.IsValid {
		ttl = c.invalidTTL
	}

	if err := c.redis.Set(ctx, key, data, ttl).Err(); err != nil {
		return fmt.Errorf("redis set failed: %w", err)
	}

	return nil
}

// InvalidateToken removes a token from the cache.
func (c *TokenAuthCache) InvalidateToken(ctx context.Context, token string, siteID int64) error {
	key := tokenAuthKey(token, siteID)

	if err := c.redis.Del(ctx, key).Err(); err != nil {
		return fmt.Errorf("redis del failed: %w", err)
	}

	return nil
}

// InvalidateAllForSite removes all cached tokens for a site.
// This is useful when site permissions change.
func (c *TokenAuthCache) InvalidateAllForSite(ctx context.Context, siteID int64) error {
	pattern := fmt.Sprintf("%s:*:%d", TokenAuthKeyPrefix, siteID)

	var cursor uint64
	for {
		keys, nextCursor, err := c.redis.Scan(ctx, cursor, pattern, 100).Result()
		if err != nil {
			return fmt.Errorf("redis scan failed: %w", err)
		}

		if len(keys) > 0 {
			if err := c.redis.Del(ctx, keys...).Err(); err != nil {
				return fmt.Errorf("redis del failed: %w", err)
			}
		}

		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}

	return nil
}

// CacheValidToken is a convenience method to cache a valid token.
func (c *TokenAuthCache) CacheValidToken(ctx context.Context, token string, siteID int64, hasAdmin, hasWrite, canSetIPTime bool, userLogin string) error {
	return c.SetTokenAuth(ctx, token, siteID, &TokenAuthInfo{
		IsValid:        true,
		HasAdminAccess: hasAdmin,
		HasWriteAccess: hasWrite,
		CanSetIPTime:   canSetIPTime,
		UserLogin:      userLogin,
	})
}

// CacheInvalidToken is a convenience method to cache an invalid token.
func (c *TokenAuthCache) CacheInvalidToken(ctx context.Context, token string, siteID int64) error {
	return c.SetTokenAuth(ctx, token, siteID, &TokenAuthInfo{
		IsValid: false,
	})
}

// GetOrValidate retrieves cached auth info or calls the validator function.
// If the token is not in cache, validator is called and result is cached.
func (c *TokenAuthCache) GetOrValidate(ctx context.Context, token string, siteID int64, validator func() (*TokenAuthInfo, error)) (*TokenAuthInfo, error) {
	// Try cache first
	info, err := c.GetTokenAuth(ctx, token, siteID)
	if err != nil {
		return nil, err
	}
	if info != nil {
		return info, nil
	}

	// Not in cache, call validator
	info, err = validator()
	if err != nil {
		return nil, err
	}

	// Cache the result
	if info != nil {
		if cacheErr := c.SetTokenAuth(ctx, token, siteID, info); cacheErr != nil {
			// Log cache error but don't fail the request
			// obs.Log("failed to cache token auth", cacheErr)
		}
	}

	return info, nil
}
