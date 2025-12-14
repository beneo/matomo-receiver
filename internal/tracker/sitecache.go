package tracker

import (
	"context"
	"fmt"

	"github.com/beneo/matomo-receiver/internal/cache"
)

// siteCache implements the SiteCache interface.
// It wraps the cache.SiteCacheStore and provides site configuration.
type siteCache struct {
	store *cache.SiteCacheStore
	// db can be added later for fetching from StarRocks if not in cache
}

// NewSiteCache creates a new site cache.
func NewSiteCache(store *cache.SiteCacheStore) SiteCache {
	return &siteCache{
		store: store,
	}
}

// GetSite returns site configuration or error if not found.
func (s *siteCache) GetSite(ctx context.Context, siteID int64) (*Site, error) {
	// Check negative cache first (site not found)
	notFound, err := s.store.IsSiteNotFound(ctx, siteID)
	if err != nil {
		// Log but don't fail - continue to try fetching
	} else if notFound {
		return nil, fmt.Errorf("site %d not found", siteID)
	}

	// Try to get from cache
	cached, err := s.store.GetSite(ctx, siteID)
	if err != nil {
		return nil, fmt.Errorf("cache get site: %w", err)
	}

	if cached != nil {
		return convertCachedSite(cached), nil
	}

	// Not in cache - for now, we'll create a minimal site config
	// In full implementation, this would query StarRocks
	// For Phase 4, we assume all sites exist (backward compat)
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

// GetGoals returns goals for a site.
func (s *siteCache) GetGoals(ctx context.Context, siteID int64) ([]*Goal, error) {
	cached, err := s.store.GetGoals(ctx, siteID)
	if err != nil {
		return nil, fmt.Errorf("cache get goals: %w", err)
	}

	if cached == nil {
		// Not in cache - return empty list for now
		// In full implementation, this would query StarRocks
		return []*Goal{}, nil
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

// convertCachedGoal converts cache.GoalConfig to tracker.Goal.
func convertCachedGoal(c *cache.GoalConfig) *Goal {
	return &Goal{
		IDGoal:        c.IDGoal,
		Name:          c.Name,
		MatchType:     c.MatchType,
		Pattern:       c.Pattern,
		CaseSensitive: c.CaseSensitive,
		Revenue:       c.Revenue,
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
