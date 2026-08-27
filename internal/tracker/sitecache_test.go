package tracker_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/tracker"
)

type oneShotSiteSource struct {
	site *tracker.Site
	used atomic.Bool
}

type oneShotGoalSource struct {
	goal *tracker.Goal
	used atomic.Bool
}

func (s *oneShotSiteSource) FindSites(_ context.Context, siteIDs []int64) (map[int64]*tracker.Site, error) {
	if !s.used.CompareAndSwap(false, true) {
		return nil, errors.New("site fact source unavailable")
	}
	return map[int64]*tracker.Site{siteIDs[0]: s.site}, nil
}

func (s *oneShotGoalSource) FindGoals(_ context.Context, siteIDs []int64) (map[int64][]*tracker.Goal, error) {
	if !s.used.CompareAndSwap(false, true) {
		return nil, errors.New("goal fact source unavailable")
	}
	return map[int64][]*tracker.Goal{siteIDs[0]: {s.goal}}, nil
}

func TestSiteCacheDoesNotInventSiteOnColdMiss(t *testing.T) {
	redisServer := miniredis.RunT(t)
	redisClient, err := cache.NewRedisClient(cache.RedisConfig{Addr: redisServer.Addr()})
	if err != nil {
		t.Fatalf("create Redis client: %v", err)
	}
	t.Cleanup(func() { _ = redisClient.Close() })

	sites := tracker.NewSiteCache(cache.NewSiteCacheStore(redisClient, time.Minute))
	site, err := sites.GetSite(t.Context(), 999)
	if err == nil {
		t.Fatalf("cold cache miss returned site %#v without a fact source", site)
	}
	if site != nil {
		t.Fatalf("site = %#v, want nil when existence is unknown", site)
	}
}

func TestSiteCacheResolvesColdMissAndRetainsConfirmedSite(t *testing.T) {
	redisServer := miniredis.RunT(t)
	redisClient, err := cache.NewRedisClient(cache.RedisConfig{Addr: redisServer.Addr()})
	if err != nil {
		t.Fatalf("create Redis client: %v", err)
	}
	t.Cleanup(func() { _ = redisClient.Close() })

	want := &tracker.Site{
		IDSite:            7,
		Name:              "confirmed site",
		MainURL:           "https://example.test",
		Timezone:          "Asia/Shanghai",
		ExcludedIPs:       []string{"192.0.2.*"},
		ExcludedUAs:       []string{"crawler"},
		ExcludedParams:    []string{"secret"},
		SiteSearchEnabled: true,
		SiteSearchKeyword: "q,query",
	}
	source := &oneShotSiteSource{site: want}
	sites := tracker.NewSiteCache(cache.NewSiteCacheStore(redisClient, time.Minute), source)

	first, err := sites.GetSite(t.Context(), want.IDSite)
	if err != nil {
		t.Fatalf("resolve cold miss: %v", err)
	}
	if first == nil || first.Name != want.Name || first.MainURL != want.MainURL || first.Timezone != want.Timezone {
		t.Fatalf("first site = %#v, want %#v", first, want)
	}

	second, err := sites.GetSite(t.Context(), want.IDSite)
	if err != nil {
		t.Fatalf("read retained site while fact source is unavailable: %v", err)
	}
	if second == nil || second.Name != want.Name || second.MainURL != want.MainURL || second.Timezone != want.Timezone {
		t.Fatalf("second site = %#v, want %#v", second, want)
	}
}

func TestSiteCacheRetainsEventValueAsRevenueAcrossRedisRoundTrip(t *testing.T) {
	redisServer := miniredis.RunT(t)
	redisClient, err := cache.NewRedisClient(cache.RedisConfig{Addr: redisServer.Addr()})
	if err != nil {
		t.Fatalf("create Redis client: %v", err)
	}
	t.Cleanup(func() { _ = redisClient.Close() })

	want := &tracker.Goal{
		IDSite:              7,
		IDGoal:              51,
		MatchType:           "event_action",
		PatternType:         "exact",
		Pattern:             "purchase",
		EventValueAsRevenue: true,
	}
	source := &oneShotGoalSource{goal: want}
	goals := tracker.NewSiteCacheWithFactSources(
		cache.NewSiteCacheStore(redisClient, time.Minute),
		nil,
		source,
	)

	first, err := goals.GetGoals(t.Context(), want.IDSite)
	if err != nil {
		t.Fatalf("resolve cold goal cache: %v", err)
	}
	if len(first) != 1 || !first[0].EventValueAsRevenue {
		t.Fatalf("cold goals = %#v, want event_value_as_revenue=true", first)
	}

	second, err := goals.GetGoals(t.Context(), want.IDSite)
	if err != nil {
		t.Fatalf("read cached goals while fact source is unavailable: %v", err)
	}
	if len(second) != 1 || !second[0].EventValueAsRevenue {
		t.Fatalf("cached goals = %#v, want event_value_as_revenue=true", second)
	}
}

func TestSiteCacheIgnoresPreEventValueGoalCacheSchema(t *testing.T) {
	redisServer := miniredis.RunT(t)
	redisClient, err := cache.NewRedisClient(cache.RedisConfig{Addr: redisServer.Addr()})
	if err != nil {
		t.Fatalf("create Redis client: %v", err)
	}
	t.Cleanup(func() { _ = redisClient.Close() })

	if err := redisClient.Client().Set(
		t.Context(),
		"site:7:goals",
		`[{"idgoal":51,"idsite":7,"match_type":"event_action","pattern_type":"exact","pattern":"purchase"}]`,
		time.Minute,
	).Err(); err != nil {
		t.Fatalf("seed old goal cache: %v", err)
	}

	want := &tracker.Goal{
		IDSite:              7,
		IDGoal:              51,
		MatchType:           "event_action",
		PatternType:         "exact",
		Pattern:             "purchase",
		EventValueAsRevenue: true,
	}
	source := &oneShotGoalSource{goal: want}
	goals := tracker.NewSiteCacheWithFactSources(
		cache.NewSiteCacheStore(redisClient, time.Minute),
		nil,
		source,
	)

	got, err := goals.GetGoals(t.Context(), want.IDSite)
	if err != nil {
		t.Fatalf("resolve versioned goal cache: %v", err)
	}
	if !source.used.Load() || len(got) != 1 || !got[0].EventValueAsRevenue {
		t.Fatalf("goals = %#v, source_used=%t; want refreshed event_value_as_revenue=true", got, source.used.Load())
	}
}
