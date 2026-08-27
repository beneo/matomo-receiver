package tracker

import (
	"context"
	"fmt"
	"slices"

	"github.com/beneo/matomo-receiver/internal/cache"
)

// siteCache implements the SiteCache interface.
// It wraps the cache.SiteCacheStore and provides site configuration.
type siteCache struct {
	store      *cache.SiteCacheStore
	source     SiteFactSource
	goalSource GoalFactSource
}

// SiteFactSource resolves confirmed site rows in batches from the system of
// record. Missing IDs are omitted from the returned map.
type SiteFactSource interface {
	FindSites(ctx context.Context, siteIDs []int64) (map[int64]*Site, error)
}

// GoalFactSource resolves all goal definitions for distinct sites in one
// source read. Sites with no goals may be omitted.
type GoalFactSource interface {
	FindGoals(ctx context.Context, siteIDs []int64) (map[int64][]*Goal, error)
}

// SitePrefetcher resolves distinct site IDs for one HTTP request in one
// fact-source batch before the shared per-hit intake path runs.
type SitePrefetcher interface {
	PrefetchSites(ctx context.Context, siteIDs []int64) error
}

// GoalPrefetcher resolves all manual-goal site definitions for one HTTP
// request before the shared per-hit intake path runs.
type GoalPrefetcher interface {
	PrefetchGoals(ctx context.Context, siteIDs []int64) error
}

// NewSiteCache creates a new site cache.
func NewSiteCache(store *cache.SiteCacheStore, sources ...SiteFactSource) SiteCache {
	var source SiteFactSource
	if len(sources) > 0 {
		source = sources[0]
	}
	return &siteCache{store: store, source: source}
}

// NewSiteCacheWithFactSources creates a cache backed by both site and goal
// systems of record.
func NewSiteCacheWithFactSources(
	store *cache.SiteCacheStore,
	siteSource SiteFactSource,
	goalSource GoalFactSource,
) SiteCache {
	return &siteCache{store: store, source: siteSource, goalSource: goalSource}
}

// GetSite returns site configuration or error if not found.
func (s *siteCache) GetSite(ctx context.Context, siteID int64) (*Site, error) {
	// Check negative cache first (site not found)
	notFound, err := s.store.IsSiteNotFound(ctx, siteID)
	if err != nil {
		// Log but don't fail - continue to try fetching
	} else if notFound {
		return nil, nil
	}

	// Try to get from cache
	cached, err := s.store.GetSite(ctx, siteID)
	if err != nil {
		return nil, fmt.Errorf("cache get site: %w", err)
	}

	if cached != nil {
		return convertCachedSite(cached), nil
	}

	if s.source == nil {
		return nil, fmt.Errorf("site %d cache miss without a fact source", siteID)
	}

	sites, err := s.source.FindSites(ctx, []int64{siteID})
	if err != nil {
		return nil, fmt.Errorf("find site facts: %w", err)
	}
	site := sites[siteID]
	if site == nil {
		_ = s.store.MarkSiteNotFound(ctx, siteID)
		return nil, nil
	}
	if err := s.store.SetSite(ctx, convertSiteToCached(site)); err != nil {
		return nil, fmt.Errorf("cache confirmed site: %w", err)
	}
	return site, nil
}

// PrefetchSites fills positive and negative cache entries with one batched
// source read for all IDs that are not already known in Redis.
func (s *siteCache) PrefetchSites(ctx context.Context, siteIDs []int64) error {
	unique := make(map[int64]struct{}, len(siteIDs))
	for _, siteID := range siteIDs {
		if siteID > 0 {
			unique[siteID] = struct{}{}
		}
	}

	missing := make([]int64, 0, len(unique))
	for siteID := range unique {
		notFound, err := s.store.IsSiteNotFound(ctx, siteID)
		if err != nil {
			return fmt.Errorf("check negative site cache: %w", err)
		}
		if notFound {
			continue
		}
		cached, err := s.store.GetSite(ctx, siteID)
		if err != nil {
			return fmt.Errorf("get site cache: %w", err)
		}
		if cached == nil {
			missing = append(missing, siteID)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	if s.source == nil {
		return fmt.Errorf("site cache miss without a fact source")
	}

	found, err := s.source.FindSites(ctx, missing)
	if err != nil {
		return fmt.Errorf("find site facts: %w", err)
	}
	for _, siteID := range missing {
		site := found[siteID]
		if site == nil {
			if err := s.store.MarkSiteNotFound(ctx, siteID); err != nil {
				return fmt.Errorf("cache missing site: %w", err)
			}
			continue
		}
		if err := s.store.SetSite(ctx, convertSiteToCached(site)); err != nil {
			return fmt.Errorf("cache confirmed site: %w", err)
		}
	}
	return nil
}

// PrefetchGoals fills goal cache entries, including explicit empty lists, with
// one source read for all requested sites that are currently cold.
func (s *siteCache) PrefetchGoals(ctx context.Context, siteIDs []int64) error {
	unique := make(map[int64]struct{}, len(siteIDs))
	for _, siteID := range siteIDs {
		if siteID > 0 {
			unique[siteID] = struct{}{}
		}
	}
	missing := make([]int64, 0, len(unique))
	for siteID := range unique {
		cached, err := s.store.GetGoals(ctx, siteID)
		if err != nil {
			return fmt.Errorf("get goal cache: %w", err)
		}
		if cached == nil {
			missing = append(missing, siteID)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	if s.goalSource == nil {
		return fmt.Errorf("goal cache miss without a fact source")
	}

	found, err := s.goalSource.FindGoals(ctx, missing)
	if err != nil {
		return fmt.Errorf("find goal facts: %w", err)
	}
	for _, siteID := range missing {
		goals := found[siteID]
		cached := make([]*cache.GoalConfig, 0, len(goals))
		for _, goal := range goals {
			if goal != nil {
				cached = append(cached, convertGoalToCached(goal))
			}
		}
		if err := s.store.SetGoals(ctx, siteID, cached); err != nil {
			return fmt.Errorf("cache goal facts: %w", err)
		}
	}
	return nil
}

// GetGoals returns goals for a site.
func (s *siteCache) GetGoals(ctx context.Context, siteID int64) ([]*Goal, error) {
	cached, err := s.store.GetGoals(ctx, siteID)
	if err != nil {
		return nil, fmt.Errorf("cache get goals: %w", err)
	}

	if cached == nil {
		if s.goalSource == nil {
			return nil, fmt.Errorf("goals for site %d cache miss without a fact source", siteID)
		}
		resolved, err := s.goalSource.FindGoals(ctx, []int64{siteID})
		if err != nil {
			return nil, fmt.Errorf("find goal facts: %w", err)
		}
		goals := resolved[siteID]
		if goals == nil {
			goals = []*Goal{}
		}
		cached = make([]*cache.GoalConfig, 0, len(goals))
		for _, goal := range goals {
			if goal != nil {
				cached = append(cached, convertGoalToCached(goal))
			}
		}
		if err := s.store.SetGoals(ctx, siteID, cached); err != nil {
			return nil, fmt.Errorf("cache goal facts: %w", err)
		}
	}

	goals := make([]*Goal, 0, len(cached))
	for _, g := range cached {
		if !g.Deleted {
			goals = append(goals, convertCachedGoal(g))
		}
	}
	return goals, nil
}

// GetCustomDimensions returns custom dimension definitions.
func (s *siteCache) GetCustomDimensions(ctx context.Context, siteID int64) ([]*CustomDimension, error) {
	// Custom dimensions not implemented yet
	// Would need to query matomo_custom_dimensions table
	return []*CustomDimension{}, nil
}

// convertCachedSite converts cache.SiteConfig to tracker.Site.
func convertCachedSite(c *cache.SiteConfig) *Site {
	return &Site{
		IDSite:            c.IDSite,
		Name:              c.Name,
		MainURL:           c.MainURL,
		Timezone:          c.Timezone,
		ExcludedIPs:       c.ExcludedIPs,
		ExcludedUAs:       c.ExcludedUAs,
		ExcludedParams:    c.ExcludedParams,
		SiteSearchEnabled: c.SiteSearchEnabled,
		SiteSearchKeyword: c.SiteSearchKeyword,
	}
}

func convertSiteToCached(s *Site) *cache.SiteConfig {
	return &cache.SiteConfig{
		IDSite:            s.IDSite,
		Name:              s.Name,
		MainURL:           s.MainURL,
		Timezone:          s.Timezone,
		ExcludedIPs:       s.ExcludedIPs,
		ExcludedUAs:       s.ExcludedUAs,
		ExcludedParams:    s.ExcludedParams,
		SiteSearchEnabled: s.SiteSearchEnabled,
		SiteSearchKeyword: s.SiteSearchKeyword,
		KeepURLFragment:   false,
	}
}

// convertCachedGoal converts cache.GoalConfig to tracker.Goal.
func convertCachedGoal(c *cache.GoalConfig) *Goal {
	return &Goal{
		IDGoal:              c.IDGoal,
		IDSite:              c.IDSite,
		Name:                c.Name,
		Description:         c.Description,
		MatchType:           c.MatchType,
		PatternType:         c.PatternType,
		Pattern:             c.Pattern,
		CaseSensitive:       c.CaseSensitive,
		Revenue:             c.Revenue,
		AllowMultiple:       c.AllowMultiple,
		EventValueAsRevenue: c.EventValueAsRevenue,
		EventCategory:       c.EventCategory,
		EventAction:         c.EventAction,
		EventName:           c.EventName,
		Deleted:             c.Deleted,
	}
}

func convertGoalToCached(g *Goal) *cache.GoalConfig {
	return &cache.GoalConfig{
		IDGoal:              g.IDGoal,
		IDSite:              g.IDSite,
		Name:                g.Name,
		Description:         g.Description,
		MatchType:           g.MatchType,
		PatternType:         g.PatternType,
		Pattern:             g.Pattern,
		CaseSensitive:       g.CaseSensitive,
		Revenue:             g.Revenue,
		AllowMultiple:       g.AllowMultiple,
		EventValueAsRevenue: g.EventValueAsRevenue,
		EventCategory:       g.EventCategory,
		EventAction:         g.EventAction,
		EventName:           g.EventName,
		Deleted:             g.Deleted,
	}
}

// noopSiteCache is a site cache that allows all sites.
// Used when site validation is disabled.
type noopSiteCache struct{}

// NewNoopSiteCache creates a site cache that allows all sites.
func NewNoopSiteCache() SiteCache {
	return &noopSiteCache{}
}

// GetSite always returns a minimal site config.
func (n *noopSiteCache) GetSite(ctx context.Context, siteID int64) (*Site, error) {
	return &Site{
		IDSite:            siteID,
		Name:              "",
		MainURL:           "",
		Timezone:          "UTC",
		ExcludedIPs:       nil,
		ExcludedUAs:       nil,
		ExcludedParams:    nil,
		SiteSearchEnabled: false,
		SiteSearchKeyword: "",
	}, nil
}

// GetGoals returns empty list.
func (n *noopSiteCache) GetGoals(ctx context.Context, siteID int64) ([]*Goal, error) {
	return []*Goal{}, nil
}

// GetCustomDimensions returns empty list.
func (n *noopSiteCache) GetCustomDimensions(ctx context.Context, siteID int64) ([]*CustomDimension, error) {
	return []*CustomDimension{}, nil
}
