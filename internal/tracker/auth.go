package tracker

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/beneo/matomo-receiver/internal/cache"
)

// AuthConfig holds configuration for the authenticator.
type AuthConfig struct {
	TokenCache         *cache.TokenAuthCache
	FactSource         AuthFactSource
	AllowAnonymous     bool          // Allow requests without token_auth
	RequireAuthForIP   bool          // Require auth for cip override (default true)
	RequireAuthForTime bool          // Require auth for cdt override (default true)
	RequireAuthForCID  bool          // Require auth for forced cid (default true)
	BacktrackWindow    time.Duration // Max backtrack without auth (default 4 hours)
	SuperUserTokens    []string      // Super user tokens (have all permissions)
}

// authenticator implements the Authenticator interface.
type authenticator struct {
	tokenCache         *cache.TokenAuthCache
	factSource         AuthFactSource
	allowAnonymous     bool
	requireAuthForIP   bool
	requireAuthForTime bool
	requireAuthForCID  bool
	backtrackWindow    time.Duration
	superUserTokens    map[string]bool // Hash -> true for O(1) lookup
}

// AuthFactQuery identifies one token permission decision without logging or
// persisting the raw token outside the authentication boundary.
type AuthFactQuery struct {
	Token  string
	SiteID int64
}

// AuthFactSource resolves token permissions from the system of record.
// Missing queries are omitted from the result map.
type AuthFactSource interface {
	FindAuthResults(ctx context.Context, queries []AuthFactQuery) (map[AuthFactQuery]AuthResult, error)
}

// AuthPrefetcher resolves the distinct token/site decisions for one HTTP
// request before the shared per-hit intake path runs.
type AuthPrefetcher interface {
	PrefetchAuth(ctx context.Context, queries []AuthFactQuery) error
}

// NewAuthenticator creates a new authenticator.
func NewAuthenticator(cfg AuthConfig) Authenticator {
	backtrack := cfg.BacktrackWindow
	if backtrack == 0 {
		backtrack = 4 * time.Hour
	}

	// Default to requiring auth for overrides
	requireIP := cfg.RequireAuthForIP
	requireTime := cfg.RequireAuthForTime
	requireCID := cfg.RequireAuthForCID
	if !requireIP && !requireTime && !requireCID {
		// If none specified, default to all true
		requireIP = true
		requireTime = true
		requireCID = true
	}

	// Hash super user tokens for secure comparison
	superTokens := make(map[string]bool)
	for _, token := range cfg.SuperUserTokens {
		if token != "" {
			hash := hashToken(token)
			superTokens[hash] = true
		}
	}

	return &authenticator{
		tokenCache:         cfg.TokenCache,
		factSource:         cfg.FactSource,
		allowAnonymous:     cfg.AllowAnonymous,
		requireAuthForIP:   requireIP,
		requireAuthForTime: requireTime,
		requireAuthForCID:  requireCID,
		backtrackWindow:    backtrack,
		superUserTokens:    superTokens,
	}
}

// Authenticate validates token and returns permission level.
// PHP: core/Tracker/Request.php::authenticateTrackingApi()
func (a *authenticator) Authenticate(ctx context.Context, token string, siteID int64) (*AuthResult, error) {
	// Empty token
	if token == "" {
		if a.allowAnonymous {
			return &AuthResult{
				IsValid:        true,
				HasAdminAccess: false,
				HasWriteAccess: true,
				CanSetIPTime:   false,
			}, nil
		}
		return &AuthResult{
			IsValid:        false,
			HasAdminAccess: false,
			HasWriteAccess: false,
			CanSetIPTime:   false,
		}, nil
	}

	// Validate token format (should be 32 hex chars)
	if !isValidTokenFormat(token) {
		return &AuthResult{
			IsValid:        false,
			HasAdminAccess: false,
			HasWriteAccess: false,
			CanSetIPTime:   false,
		}, nil
	}

	// Check if super user token
	tokenHash := hashToken(token)
	if a.superUserTokens[tokenHash] {
		return &AuthResult{
			IsValid:        true,
			IsSuperUser:    true,
			HasAdminAccess: true,
			HasWriteAccess: true,
			CanSetIPTime:   true,
		}, nil
	}

	// Check token cache if available
	if a.tokenCache != nil {
		authInfo, err := a.tokenCache.GetTokenAuth(ctx, token, siteID)
		if err != nil {
			return nil, fmt.Errorf("token validation failed: %w", err)
		}

		if authInfo != nil {
			return &AuthResult{
				IsValid:        authInfo.IsValid,
				IsSuperUser:    authInfo.IsSuperUser,
				HasAdminAccess: authInfo.HasAdminAccess,
				HasWriteAccess: authInfo.HasWriteAccess,
				CanSetIPTime:   authInfo.CanSetIPTime,
			}, nil
		}
	}

	if a.factSource != nil {
		query := AuthFactQuery{Token: token, SiteID: siteID}
		results, err := a.factSource.FindAuthResults(ctx, []AuthFactQuery{query})
		if err != nil {
			return nil, fmt.Errorf("token fact lookup failed: %w", err)
		}
		result := results[query]
		if a.tokenCache != nil {
			_ = a.tokenCache.SetTokenAuth(ctx, token, siteID, tokenAuthInfo(result))
		}
		return &result, nil
	}

	// A well-formed token is not evidence of identity. A cache miss (or no
	// configured fact source) grants no permissions; ordinary hits can still be
	// accepted through the anonymous policy at the intake layer.
	return &AuthResult{
		IsValid:        false,
		HasAdminAccess: false,
		HasWriteAccess: false,
		CanSetIPTime:   false,
	}, nil
}

// PrefetchAuth fills positive and negative token cache entries with one
// fact-source read. Configured static superuser tokens need no source lookup.
func (a *authenticator) PrefetchAuth(ctx context.Context, queries []AuthFactQuery) error {
	if a.tokenCache == nil || a.factSource == nil {
		return nil
	}

	unique := make(map[AuthFactQuery]struct{}, len(queries))
	for _, query := range queries {
		if !isValidTokenFormat(query.Token) || query.SiteID < 0 {
			continue
		}
		if a.superUserTokens[hashToken(query.Token)] {
			continue
		}
		unique[query] = struct{}{}
	}
	missing := make([]AuthFactQuery, 0, len(unique))
	for query := range unique {
		cached, err := a.tokenCache.GetTokenAuth(ctx, query.Token, query.SiteID)
		if err != nil {
			return fmt.Errorf("get token cache: %w", err)
		}
		if cached == nil {
			missing = append(missing, query)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.SortFunc(missing, func(left, right AuthFactQuery) int {
		if left.SiteID < right.SiteID {
			return -1
		}
		if left.SiteID > right.SiteID {
			return 1
		}
		return strings.Compare(left.Token, right.Token)
	})

	results, err := a.factSource.FindAuthResults(ctx, missing)
	if err != nil {
		return fmt.Errorf("find auth facts: %w", err)
	}
	for _, query := range missing {
		result := results[query]
		if err := a.tokenCache.SetTokenAuth(ctx, query.Token, query.SiteID, tokenAuthInfo(result)); err != nil {
			return fmt.Errorf("cache auth fact: %w", err)
		}
	}
	return nil
}

func tokenAuthInfo(result AuthResult) *cache.TokenAuthInfo {
	return &cache.TokenAuthInfo{
		IsValid:        result.IsValid,
		IsSuperUser:    result.IsSuperUser,
		HasAdminAccess: result.HasAdminAccess,
		HasWriteAccess: result.HasWriteAccess,
		CanSetIPTime:   result.CanSetIPTime,
	}
}

// ValidateOverridePermissions checks if the auth result allows override parameters.
// Override parameters (cip, cdt, cid with forced value) require special permission.
func (a *AuthResult) ValidateOverridePermissions() bool {
	return a.IsValid && a.CanSetIPTime
}

// CanOverrideIP returns true if IP override is allowed.
func (a *AuthResult) CanOverrideIP() bool {
	return a.IsValid && a.CanSetIPTime
}

// CanOverrideTime returns true if timestamp override is allowed.
func (a *AuthResult) CanOverrideTime() bool {
	return a.IsValid && a.CanSetIPTime
}

// CanOverrideVisitorID returns true if visitor ID override is allowed.
func (a *AuthResult) CanOverrideVisitorID() bool {
	return a.IsValid && a.CanSetIPTime
}

// isValidTokenFormat validates the token format.
// Matomo tokens are 32 hex characters.
func isValidTokenFormat(token string) bool {
	if len(token) != 32 {
		return false
	}
	for _, c := range token {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// hashToken creates a SHA256 hash of the token for secure storage/comparison.
func hashToken(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

// secureCompare performs constant-time string comparison.
func secureCompare(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// noopAuthenticator is an authenticator that allows everything.
// Used when authentication is disabled.
type noopAuthenticator struct{}

// NewNoopAuthenticator creates an authenticator that allows all requests.
func NewNoopAuthenticator() Authenticator {
	return &noopAuthenticator{}
}

// Authenticate always returns valid with full permissions.
func (n *noopAuthenticator) Authenticate(ctx context.Context, token string, siteID int64) (*AuthResult, error) {
	return &AuthResult{
		IsValid:        true,
		HasAdminAccess: true,
		HasWriteAccess: true,
		CanSetIPTime:   true,
	}, nil
}

// strictAuthenticator requires valid token for all requests.
type strictAuthenticator struct {
	tokenCache      *cache.TokenAuthCache
	superUserTokens map[string]bool
}

// NewStrictAuthenticator creates an authenticator that requires valid tokens.
func NewStrictAuthenticator(tokenCache *cache.TokenAuthCache, superUserTokens []string) Authenticator {
	superTokens := make(map[string]bool)
	for _, token := range superUserTokens {
		if token != "" {
			hash := hashToken(token)
			superTokens[hash] = true
		}
	}

	return &strictAuthenticator{
		tokenCache:      tokenCache,
		superUserTokens: superTokens,
	}
}

// Authenticate validates token strictly.
func (s *strictAuthenticator) Authenticate(ctx context.Context, token string, siteID int64) (*AuthResult, error) {
	if token == "" {
		return &AuthResult{IsValid: false}, nil
	}

	if !isValidTokenFormat(token) {
		return &AuthResult{IsValid: false}, nil
	}

	// Check super user
	tokenHash := hashToken(token)
	if s.superUserTokens[tokenHash] {
		return &AuthResult{
			IsValid:        true,
			IsSuperUser:    true,
			HasAdminAccess: true,
			HasWriteAccess: true,
			CanSetIPTime:   true,
		}, nil
	}

	// Check cache
	if s.tokenCache != nil {
		authInfo, err := s.tokenCache.GetTokenAuth(ctx, token, siteID)
		if err != nil {
			return nil, fmt.Errorf("token validation failed: %w", err)
		}
		if authInfo == nil {
			return &AuthResult{IsValid: false}, nil
		}
		return &AuthResult{
			IsValid:        authInfo.IsValid,
			HasAdminAccess: authInfo.HasAdminAccess,
			HasWriteAccess: authInfo.HasWriteAccess,
			CanSetIPTime:   authInfo.CanSetIPTime,
		}, nil
	}

	// No cache configured - reject
	return &AuthResult{IsValid: false}, nil
}

// AuthValidator provides helper methods for validating requests against auth.
type AuthValidator struct {
	auth               Authenticator
	requireAuthForIP   bool
	requireAuthForTime bool
	requireAuthForCID  bool
	backtrackWindow    time.Duration
}

// NewAuthValidator creates a new auth validator.
func NewAuthValidator(auth Authenticator, requireIP, requireTime, requireCID bool, backtrackWindow time.Duration) *AuthValidator {
	return &AuthValidator{
		auth:               auth,
		requireAuthForIP:   requireIP,
		requireAuthForTime: requireTime,
		requireAuthForCID:  requireCID,
		backtrackWindow:    backtrackWindow,
	}
}

// ValidateRequest validates a request against authentication rules.
// Returns error if request violates auth requirements.
// PHP: core/Tracker/Request.php::authenticateTrackingApi()
func (v *AuthValidator) ValidateRequest(ctx context.Context, req *ParsedRequest, authResult *AuthResult) error {
	// Check IP override - only if cip parameter was explicitly provided
	// Security Note: Even with WAF/MSE protection at gateway layer, we must restrict cip usage
	// per Matomo PHP standard. Legitimate business scenarios (intranet proxy, mobile network
	// proxy) require admin-level token_auth. This prevents IP spoofing in analytics data.
	if v.requireAuthForIP && req.HasClientIPOverride {
		if !authResult.CanOverrideIP() {
			return fmt.Errorf("IP override requires authentication with admin rights")
		}
	}

	// Check time override - PHP behavior from core/Tracker/Request.php
	// Comparison with PHP: core/Tracker/Request.php::authenticateTrackingApi()
	// PHP throws Exception: "Backdating requires authenticated tracking API"
	// We return 400 error (more RESTful than PHP's 500 exception)
	if req.HasCustomTime && req.CustomTime != nil {
		now := time.Now()
		customTime := *req.CustomTime

		// Check if time is too far in the past (beyond backtrack window)
		// PHP: Only allowed with valid token_auth
		backtrack := now.Sub(customTime)
		if backtrack > v.backtrackWindow {
			if !authResult.CanOverrideTime() {
				return fmt.Errorf("timestamp backtrack beyond %v requires authentication", v.backtrackWindow)
			}
		}

		// Check if time is in the future (PHP allows small drift, typically 5 minutes)
		// PHP: future timestamps are rejected unless authenticated
		futureTolerance := 5 * time.Minute
		if customTime.After(now.Add(futureTolerance)) {
			if !authResult.CanOverrideTime() {
				return fmt.Errorf("future timestamp (>%v) requires authentication", futureTolerance)
			}
		}
	}

	// Check visitor ID override
	if v.requireAuthForCID && req.VisitorID != "" {
		// If visitor ID was forced (not from cookie), check auth
		// For now, assume any provided visitor ID is forced
		if !authResult.CanOverrideVisitorID() {
			// Allow for backward compat - just log warning
			// return fmt.Errorf("visitor ID override requires authentication")
		}
	}

	return nil
}

// ValidateTimestamp validates event timestamp without requiring AuthValidator.
// Use this for basic validation before auth is checked.
// Returns (adjustedTime, error) where adjustedTime may be clamped to valid range.
//
// 现状：解析器不再采信 cdt（见 request.go 的时间戳一节），hasCustomTime 恒为 false，
// 本函数在生产路径上直接返回 eventTime。保留其实现与测试，是为了重新支持
// 带鉴权的 cdt 时能原样接回；此前请勿把它当作生效中的时间校验。
func ValidateTimestamp(eventTime time.Time, hasCustomTime bool, backtrackWindow time.Duration) (time.Time, error) {
	if !hasCustomTime {
		return eventTime, nil
	}

	now := time.Now()

	// Reject far future timestamps (more than 1 hour ahead)
	maxFuture := 1 * time.Hour
	if eventTime.After(now.Add(maxFuture)) {
		return time.Time{}, fmt.Errorf("timestamp too far in future (>%v)", maxFuture)
	}

	// For non-authenticated requests, clamp very old timestamps to backtrack window
	// This allows processing but not with arbitrarily old times
	maxBacktrack := 24 * time.Hour // Hard limit even for authenticated requests
	if now.Sub(eventTime) > maxBacktrack {
		return time.Time{}, fmt.Errorf("timestamp too old (>%v)", maxBacktrack)
	}

	return eventTime, nil
}

// TokenPermission represents the permission level of a token.
type TokenPermission int

const (
	PermissionNone TokenPermission = iota
	PermissionView
	PermissionWrite
	PermissionAdmin
	PermissionSuperUser
)

// String returns the string representation of the permission level.
func (p TokenPermission) String() string {
	switch p {
	case PermissionNone:
		return "none"
	case PermissionView:
		return "view"
	case PermissionWrite:
		return "write"
	case PermissionAdmin:
		return "admin"
	case PermissionSuperUser:
		return "superuser"
	default:
		return "unknown"
	}
}

// GetPermissionLevel returns the permission level from AuthResult.
func (a *AuthResult) GetPermissionLevel() TokenPermission {
	if !a.IsValid {
		return PermissionNone
	}
	if a.IsSuperUser {
		return PermissionSuperUser
	}
	if a.HasAdminAccess {
		return PermissionAdmin
	}
	if a.HasWriteAccess {
		return PermissionWrite
	}
	return PermissionView
}

// TokenInfo contains information about a validated token.
type TokenInfo struct {
	Token       string
	TokenHash   string
	SiteID      int64
	Permission  TokenPermission
	ExpiresAt   *time.Time
	ValidatedAt time.Time
}

// MaskToken returns a masked version of the token for logging.
func MaskToken(token string) string {
	if len(token) <= 8 {
		return strings.Repeat("*", len(token))
	}
	return token[:4] + strings.Repeat("*", len(token)-8) + token[len(token)-4:]
}
