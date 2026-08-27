package tracker

import (
	"context"
	"testing"
	"time"
)

func TestIsValidTokenFormat(t *testing.T) {
	tests := []struct {
		name     string
		token    string
		expected bool
	}{
		{
			name:     "valid 32 hex lowercase",
			token:    "abcdef0123456789abcdef0123456789",
			expected: true,
		},
		{
			name:     "valid 32 hex uppercase",
			token:    "ABCDEF0123456789ABCDEF0123456789",
			expected: true,
		},
		{
			name:     "valid 32 hex mixed",
			token:    "AbCdEf0123456789aBcDeF0123456789",
			expected: true,
		},
		{
			name:     "too short",
			token:    "abcdef01234567890123456789",
			expected: false,
		},
		{
			name:     "too long",
			token:    "abcdef0123456789abcdef01234567890",
			expected: false,
		},
		{
			name:     "invalid chars",
			token:    "ghijkl0123456789abcdef0123456789",
			expected: false,
		},
		{
			name:     "empty",
			token:    "",
			expected: false,
		},
		{
			name:     "special chars",
			token:    "abcdef012345678!abcdef0123456789",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isValidTokenFormat(tt.token)
			if result != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestHashToken(t *testing.T) {
	token := "abcdef0123456789abcdef0123456789"
	hash1 := hashToken(token)
	hash2 := hashToken(token)

	// Same token should produce same hash
	if hash1 != hash2 {
		t.Error("same token should produce same hash")
	}

	// Hash should be 64 hex chars (SHA256 = 32 bytes = 64 hex chars)
	if len(hash1) != 64 {
		t.Errorf("expected 64 char hash, got %d", len(hash1))
	}

	// Different tokens should produce different hashes
	hash3 := hashToken("different123456789different1234")
	if hash1 == hash3 {
		t.Error("different tokens should produce different hashes")
	}
}

func TestMaskToken(t *testing.T) {
	tests := []struct {
		name     string
		token    string
		expected string
	}{
		{
			name:     "32 char token",
			token:    "abcdef0123456789abcdef0123456789",
			expected: "abcd************************6789",
		},
		{
			name:     "short token",
			token:    "abc",
			expected: "***",
		},
		{
			name:     "8 char token",
			token:    "12345678",
			expected: "********",
		},
		{
			name:     "empty",
			token:    "",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := MaskToken(tt.token)
			if result != tt.expected {
				t.Errorf("expected %s, got %s", tt.expected, result)
			}
		})
	}
}

func TestNoopAuthenticator(t *testing.T) {
	auth := NewNoopAuthenticator()
	ctx := context.Background()

	// Empty token should still be valid
	result, err := auth.Authenticate(ctx, "", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.IsValid {
		t.Error("noop should always return valid")
	}
	if !result.HasAdminAccess {
		t.Error("noop should grant admin access")
	}
	if !result.CanSetIPTime {
		t.Error("noop should allow IP/time override")
	}

	// Any token should be valid
	result, err = auth.Authenticate(ctx, "any_token_here", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.IsValid {
		t.Error("noop should always return valid")
	}
}

func TestAuthenticator_EmptyToken(t *testing.T) {
	// With AllowAnonymous = true
	auth := NewAuthenticator(AuthConfig{
		AllowAnonymous: true,
	})
	ctx := context.Background()

	result, err := auth.Authenticate(ctx, "", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.IsValid {
		t.Error("empty token with AllowAnonymous should be valid")
	}
	if result.CanSetIPTime {
		t.Error("anonymous should not have IP/time override permission")
	}

	// With AllowAnonymous = false
	auth = NewAuthenticator(AuthConfig{
		AllowAnonymous: false,
	})

	result, err = auth.Authenticate(ctx, "", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsValid {
		t.Error("empty token without AllowAnonymous should be invalid")
	}
}

func TestAuthenticator_InvalidFormat(t *testing.T) {
	auth := NewAuthenticator(AuthConfig{
		AllowAnonymous: true,
	})
	ctx := context.Background()

	// Invalid format should be rejected
	result, err := auth.Authenticate(ctx, "invalid", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsValid {
		t.Error("invalid format token should be invalid")
	}
}

func TestAuthenticator_SuperUserToken(t *testing.T) {
	superToken := "abcdef0123456789abcdef0123456789"
	auth := NewAuthenticator(AuthConfig{
		SuperUserTokens: []string{superToken},
	})
	ctx := context.Background()

	result, err := auth.Authenticate(ctx, superToken, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.IsValid {
		t.Error("super user token should be valid")
	}
	if !result.HasAdminAccess {
		t.Error("super user should have admin access")
	}
	if !result.CanSetIPTime {
		t.Error("super user should have IP/time override permission")
	}

	// Different token should not be super user
	result, err = auth.Authenticate(ctx, "different123456789different1234", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.HasAdminAccess {
		t.Error("non-super user should not have admin access")
	}
}

func TestAuthResult_PermissionLevel(t *testing.T) {
	tests := []struct {
		name     string
		result   AuthResult
		expected TokenPermission
	}{
		{
			name:     "invalid",
			result:   AuthResult{IsValid: false},
			expected: PermissionNone,
		},
		{
			name:     "view only",
			result:   AuthResult{IsValid: true, HasWriteAccess: false},
			expected: PermissionView,
		},
		{
			name:     "write access",
			result:   AuthResult{IsValid: true, HasWriteAccess: true},
			expected: PermissionWrite,
		},
		{
			name:     "admin access",
			result:   AuthResult{IsValid: true, HasAdminAccess: true},
			expected: PermissionAdmin,
		},
		{
			name:     "super user",
			result:   AuthResult{IsValid: true, IsSuperUser: true, HasAdminAccess: true, CanSetIPTime: true},
			expected: PermissionSuperUser,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.result.GetPermissionLevel()
			if result != tt.expected {
				t.Errorf("expected %s, got %s", tt.expected, result)
			}
		})
	}
}

func TestAuthResult_CanOverride(t *testing.T) {
	// Invalid auth
	result := &AuthResult{IsValid: false, CanSetIPTime: true}
	if result.CanOverrideIP() {
		t.Error("invalid auth should not allow IP override")
	}

	// Valid without permission
	result = &AuthResult{IsValid: true, CanSetIPTime: false}
	if result.CanOverrideIP() {
		t.Error("no permission should not allow IP override")
	}

	// Valid with permission
	result = &AuthResult{IsValid: true, CanSetIPTime: true}
	if !result.CanOverrideIP() {
		t.Error("valid with permission should allow IP override")
	}
	if !result.CanOverrideTime() {
		t.Error("valid with permission should allow time override")
	}
	if !result.CanOverrideVisitorID() {
		t.Error("valid with permission should allow visitor ID override")
	}
}

func TestAuthValidator_ValidateRequest(t *testing.T) {
	validator := NewAuthValidator(
		NewNoopAuthenticator(),
		true, // requireIP
		true, // requireTime
		true, // requireCID
		4*time.Hour,
	)
	ctx := context.Background()

	// Auth with full permissions should pass
	authResult := &AuthResult{IsValid: true, CanSetIPTime: true}
	req := &ParsedRequest{
		ClientIP:            "1.2.3.4",
		VisitorID:           "abc123def456789a",
		HasClientIPOverride: true, // Simulates cip parameter being provided
	}

	err := validator.ValidateRequest(ctx, req, authResult)
	if err != nil {
		t.Errorf("full permissions should pass: %v", err)
	}

	// Auth without permissions should fail for IP override
	authResult = &AuthResult{IsValid: true, CanSetIPTime: false}
	err = validator.ValidateRequest(ctx, req, authResult)
	if err == nil {
		t.Error("no permission should fail for IP override")
	}
}

func TestTokenPermission_String(t *testing.T) {
	tests := []struct {
		perm     TokenPermission
		expected string
	}{
		{PermissionNone, "none"},
		{PermissionView, "view"},
		{PermissionWrite, "write"},
		{PermissionAdmin, "admin"},
		{PermissionSuperUser, "superuser"},
		{TokenPermission(99), "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.expected, func(t *testing.T) {
			result := tt.perm.String()
			if result != tt.expected {
				t.Errorf("expected %s, got %s", tt.expected, result)
			}
		})
	}
}
