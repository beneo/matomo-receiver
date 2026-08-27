package cache

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestTokenAuthCacheDoesNotAliasTokensWithSamePrefix(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cacheClient := &RedisClient{client: rdb}
	tokenCache := NewTokenAuthCache(cacheClient, time.Minute)
	const (
		tokenA = "abcdefgh-token-a"
		tokenB = "abcdefgh-token-b"
	)

	if err := tokenCache.SetTokenAuth(t.Context(), tokenA, 1, &TokenAuthInfo{IsValid: true, HasWriteAccess: true}); err != nil {
		t.Fatalf("cache token A: %v", err)
	}
	if err := tokenCache.SetTokenAuth(t.Context(), tokenB, 1, &TokenAuthInfo{IsValid: false}); err != nil {
		t.Fatalf("cache token B: %v", err)
	}

	infoA, err := tokenCache.GetTokenAuth(t.Context(), tokenA, 1)
	if err != nil {
		t.Fatalf("get token A: %v", err)
	}
	infoB, err := tokenCache.GetTokenAuth(t.Context(), tokenB, 1)
	if err != nil {
		t.Fatalf("get token B: %v", err)
	}
	if infoA == nil || !infoA.IsValid || !infoA.HasWriteAccess {
		t.Fatalf("token A permissions were aliased: %+v", infoA)
	}
	if infoB == nil || infoB.IsValid {
		t.Fatalf("token B permissions were aliased: %+v", infoB)
	}
}
