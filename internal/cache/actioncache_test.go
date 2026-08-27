package cache

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/redis/go-redis/v9"
)

func init() {
	// Initialize Snowflake for tests
	if err := idgen.Initialize(1); err != nil {
		panic("failed to initialize snowflake: " + err.Error())
	}
}

// setupTestRedis 创建测试用的 miniredis 实例
func setupTestRedis(t *testing.T) (*redis.Client, func()) {
	s, err := miniredis.Run()
	if err != nil {
		t.Fatalf("failed to create miniredis: %v", err)
	}

	client := redis.NewClient(&redis.Options{
		Addr: s.Addr(),
	})

	return client, func() {
		client.Close()
		s.Close()
	}
}

func TestGetOrCreateBatchPipelined_Empty(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	result, newEntries, err := cache.GetOrCreateBatchPipelined(ctx, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected empty result, got %d entries", len(result))
	}
	if len(newEntries) != 0 {
		t.Errorf("expected no new entries, got %d", len(newEntries))
	}
}

func TestGetOrCreateBatchPipelined_AllNew(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	actions := []ActionRequest{
		{Name: "https://example.com/page1", Type: ActionTypeURL},
		{Name: "https://example.com/page2", Type: ActionTypeURL},
		{Name: "Page Title 1", Type: ActionTypePageTitle},
	}

	result, newEntries, err := cache.GetOrCreateBatchPipelined(ctx, actions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// 应该有 3 个结果
	if len(result) != 3 {
		t.Errorf("expected 3 results, got %d", len(result))
	}

	// 所有都是新的
	if len(newEntries) != 3 {
		t.Errorf("expected 3 new entries, got %d", len(newEntries))
	}

	// 验证 ID 是连续的
	for _, entry := range newEntries {
		if entry.ID <= 0 {
			t.Errorf("expected positive ID, got %d", entry.ID)
		}
		if !entry.IsNew {
			t.Error("expected IsNew=true")
		}
	}
}

func TestGetOrCreateBatchPipelined_AllExisting(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	actions := []ActionRequest{
		{Name: "https://example.com/page1", Type: ActionTypeURL},
		{Name: "Page Title", Type: ActionTypePageTitle},
	}

	// 第一次调用，创建新条目
	_, newEntries1, err := cache.GetOrCreateBatchPipelined(ctx, actions)
	if err != nil {
		t.Fatalf("first call failed: %v", err)
	}
	if len(newEntries1) != 2 {
		t.Fatalf("expected 2 new entries on first call, got %d", len(newEntries1))
	}

	// 第二次调用，应该都从缓存获取
	result, newEntries2, err := cache.GetOrCreateBatchPipelined(ctx, actions)
	if err != nil {
		t.Fatalf("second call failed: %v", err)
	}

	// 应该有 2 个结果
	if len(result) != 2 {
		t.Errorf("expected 2 results, got %d", len(result))
	}

	// 不应该有新条目
	if len(newEntries2) != 0 {
		t.Errorf("expected 0 new entries on second call, got %d", len(newEntries2))
	}

	// 验证 ID 一致
	for key, entry := range result {
		if entry.IsNew {
			t.Errorf("key %s: expected IsNew=false", key)
		}
	}
}

func TestGetOrCreateBatchPipelined_MixedExistingAndNew(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	// 先创建一些
	existing := []ActionRequest{
		{Name: "https://example.com/existing", Type: ActionTypeURL},
	}
	_, _, err := cache.GetOrCreateBatchPipelined(ctx, existing)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 混合请求
	mixed := []ActionRequest{
		{Name: "https://example.com/existing", Type: ActionTypeURL}, // 已存在
		{Name: "https://example.com/new", Type: ActionTypeURL},      // 新的
		{Name: "New Title", Type: ActionTypePageTitle},              // 新的
	}

	result, newEntries, err := cache.GetOrCreateBatchPipelined(ctx, mixed)
	if err != nil {
		t.Fatalf("mixed call failed: %v", err)
	}

	// 应该有 3 个结果
	if len(result) != 3 {
		t.Errorf("expected 3 results, got %d", len(result))
	}

	// 应该有 2 个新条目
	if len(newEntries) != 2 {
		t.Errorf("expected 2 new entries, got %d", len(newEntries))
	}

	// 验证已存在的条目
	existingKey := "https://example.com/existing:1"
	if entry, ok := result[existingKey]; !ok {
		t.Error("missing existing entry")
	} else if entry.IsNew {
		t.Error("existing entry should have IsNew=false")
	}
}

func TestGetOrCreateBatchPipelined_Deduplication(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	// 重复的 actions
	actions := []ActionRequest{
		{Name: "https://example.com/page", Type: ActionTypeURL},
		{Name: "https://example.com/page", Type: ActionTypeURL}, // 重复
		{Name: "https://example.com/page", Type: ActionTypeURL}, // 重复
	}

	result, newEntries, err := cache.GetOrCreateBatchPipelined(ctx, actions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// 应该只有 1 个结果（去重）
	if len(result) != 1 {
		t.Errorf("expected 1 result after dedup, got %d", len(result))
	}

	// 应该只有 1 个新条目
	if len(newEntries) != 1 {
		t.Errorf("expected 1 new entry after dedup, got %d", len(newEntries))
	}
}

func TestGetOrCreateBatchPipelined_EmptyNames(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	actions := []ActionRequest{
		{Name: "", Type: ActionTypeURL}, // 空名称，应该被忽略
		{Name: "https://example.com", Type: ActionTypeURL},
		{Name: "", Type: ActionTypePageTitle}, // 空名称，应该被忽略
	}

	result, newEntries, err := cache.GetOrCreateBatchPipelined(ctx, actions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// 应该只有 1 个结果（空名称被忽略）
	if len(result) != 1 {
		t.Errorf("expected 1 result, got %d", len(result))
	}

	if len(newEntries) != 1 {
		t.Errorf("expected 1 new entry, got %d", len(newEntries))
	}
}

func TestGetOrCreateBatchPipelined_SameNameDifferentType(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	// 相同名称，不同类型
	actions := []ActionRequest{
		{Name: "test_value", Type: ActionTypeURL},
		{Name: "test_value", Type: ActionTypePageTitle},
		{Name: "test_value", Type: ActionTypeEventCategory},
	}

	result, newEntries, err := cache.GetOrCreateBatchPipelined(ctx, actions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// 应该有 3 个结果（不同类型不去重）
	if len(result) != 3 {
		t.Errorf("expected 3 results, got %d", len(result))
	}

	// 应该有 3 个新条目
	if len(newEntries) != 3 {
		t.Errorf("expected 3 new entries, got %d", len(newEntries))
	}

	// 验证每个都有不同的 ID
	ids := make(map[int64]bool)
	for _, entry := range newEntries {
		if ids[entry.ID] {
			t.Errorf("duplicate ID found: %d", entry.ID)
		}
		ids[entry.ID] = true
	}
}

func TestResolveBatchPipelinedDoesNotReadLegacyHashTypeKey(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	const name = "legacy-key-must-not-be-trusted"
	legacyKey := actionKey(hashAction(name), ActionTypePageTitle)
	if err := client.Set(t.Context(), legacyKey, "42", DefaultActionTTL).Err(); err != nil {
		t.Fatalf("seed legacy key: %v", err)
	}

	result, newEntries, err := cache.ResolveBatchPipelined(t.Context(), []ActionRequest{{
		Name: name,
		Type: ActionTypePageTitle,
	}})
	if err != nil {
		t.Fatalf("ResolveBatchPipelined: %v", err)
	}
	entry := result[name+":4"]
	if entry == nil {
		t.Fatal("resolved action is missing")
	}
	if entry.ID == 42 {
		t.Fatal("legacy hash+type cache key was trusted as complete Action identity")
	}
	if len(newEntries) != 1 {
		t.Fatalf("new entries = %d, want 1 after ignoring legacy key", len(newEntries))
	}
}

func TestResolveBatchPipelinedSeparatesCRC32Collisions(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	const firstName = "7Weg4rTyFHpb0I"
	const secondName = "P5rP2Uln84hker"
	if hashAction(firstName) != hashAction(secondName) {
		t.Fatal("test fixture no longer forms a CRC32 collision")
	}

	first, firstNew, err := cache.ResolveBatchPipelined(t.Context(), []ActionRequest{{
		Name: firstName,
		Type: ActionTypePageTitle,
	}})
	if err != nil || len(firstNew) != 1 {
		t.Fatalf("resolve first collision entry: new=%d err=%v", len(firstNew), err)
	}
	if err := cache.PublishBatch(t.Context(), firstNew); err != nil {
		t.Fatalf("publish first collision entry: %v", err)
	}
	second, secondNew, err := cache.ResolveBatchPipelined(t.Context(), []ActionRequest{{
		Name: secondName,
		Type: ActionTypePageTitle,
	}})
	if err != nil {
		t.Fatalf("resolve second collision entry: %v", err)
	}
	firstEntry := first[firstName+":4"]
	secondEntry := second[secondName+":4"]
	if firstEntry == nil || secondEntry == nil {
		t.Fatalf("collision entries missing: first=%+v second=%+v", firstEntry, secondEntry)
	}
	if firstEntry.ID == secondEntry.ID {
		t.Fatalf("CRC32 collision reused Action ID %d for two complete identities", firstEntry.ID)
	}
	if len(secondNew) != 1 {
		t.Fatalf("second collision new entries = %d, want 1", len(secondNew))
	}
}

func TestGetOrCreateBatchPipelined_IDSequence(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	// 第一批
	batch1 := []ActionRequest{
		{Name: "action1", Type: ActionTypeURL},
		{Name: "action2", Type: ActionTypeURL},
	}

	_, newEntries1, err := cache.GetOrCreateBatchPipelined(ctx, batch1)
	if err != nil {
		t.Fatalf("batch1 failed: %v", err)
	}

	// 第二批
	batch2 := []ActionRequest{
		{Name: "action3", Type: ActionTypeURL},
		{Name: "action4", Type: ActionTypeURL},
	}

	_, newEntries2, err := cache.GetOrCreateBatchPipelined(ctx, batch2)
	if err != nil {
		t.Fatalf("batch2 failed: %v", err)
	}

	// Snowflake IDs 应该是唯一且单调递增的（基于时间戳）
	allEntries := append(newEntries1, newEntries2...)
	seen := make(map[int64]bool)
	var lastID int64
	for i, entry := range allEntries {
		// 检查唯一性
		if seen[entry.ID] {
			t.Errorf("entry %d: duplicate ID %d", i, entry.ID)
		}
		seen[entry.ID] = true

		// 检查单调递增
		if i > 0 && entry.ID <= lastID {
			t.Errorf("entry %d: ID %d is not greater than previous ID %d", i, entry.ID, lastID)
		}
		lastID = entry.ID
	}
}

// ==================== URL Normalization Tests ====================

func TestNormalizeURL(t *testing.T) {
	tests := []struct {
		name           string
		input          string
		wantURL        string
		wantPrefixID   *int
		wantPrefixDesc string
	}{
		{
			name:           "http:// prefix",
			input:          "http://example.com/page",
			wantURL:        "example.com/page",
			wantPrefixID:   intPtr(URLPrefixHTTP),
			wantPrefixDesc: "http://",
		},
		{
			name:           "http://www. prefix",
			input:          "http://www.example.com/page",
			wantURL:        "example.com/page",
			wantPrefixID:   intPtr(URLPrefixHTTPWWW),
			wantPrefixDesc: "http://www.",
		},
		{
			name:           "https:// prefix",
			input:          "https://example.com/secure",
			wantURL:        "example.com/secure",
			wantPrefixID:   intPtr(URLPrefixHTTPS),
			wantPrefixDesc: "https://",
		},
		{
			name:           "https://www. prefix",
			input:          "https://www.example.com/secure",
			wantURL:        "example.com/secure",
			wantPrefixID:   intPtr(URLPrefixHTTPSWWW),
			wantPrefixDesc: "https://www.",
		},
		{
			name:           "no matching prefix (ftp)",
			input:          "ftp://files.example.com/file.zip",
			wantURL:        "ftp://files.example.com/file.zip",
			wantPrefixID:   nil,
			wantPrefixDesc: "nil",
		},
		{
			name:           "no protocol",
			input:          "example.com/page",
			wantURL:        "example.com/page",
			wantPrefixID:   nil,
			wantPrefixDesc: "nil",
		},
		{
			name:           "empty string",
			input:          "",
			wantURL:        "",
			wantPrefixID:   nil,
			wantPrefixDesc: "nil",
		},
		{
			name:           "case insensitive - HTTP",
			input:          "HTTP://EXAMPLE.COM/PAGE",
			wantURL:        "EXAMPLE.COM/PAGE",
			wantPrefixID:   intPtr(URLPrefixHTTP),
			wantPrefixDesc: "http://",
		},
		{
			name:           "case insensitive - HTTPS://WWW.",
			input:          "HTTPS://WWW.Example.Com/Path",
			wantURL:        "Example.Com/Path",
			wantPrefixID:   intPtr(URLPrefixHTTPSWWW),
			wantPrefixDesc: "https://www.",
		},
		{
			name:           "PHP Matomo test case",
			input:          "http://smart-campus.yunzhiyuan100.com.cn/",
			wantURL:        "smart-campus.yunzhiyuan100.com.cn/",
			wantPrefixID:   intPtr(URLPrefixHTTP),
			wantPrefixDesc: "http://",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeURL(tt.input)

			if got.URL != tt.wantURL {
				t.Errorf("normalizeURL(%q).URL = %q, want %q", tt.input, got.URL, tt.wantURL)
			}

			if tt.wantPrefixID == nil {
				if got.PrefixID != nil {
					t.Errorf("normalizeURL(%q).PrefixID = %d, want nil", tt.input, *got.PrefixID)
				}
			} else {
				if got.PrefixID == nil {
					t.Errorf("normalizeURL(%q).PrefixID = nil, want %d", tt.input, *tt.wantPrefixID)
				} else if *got.PrefixID != *tt.wantPrefixID {
					t.Errorf("normalizeURL(%q).PrefixID = %d, want %d", tt.input, *got.PrefixID, *tt.wantPrefixID)
				}
			}
		})
	}
}

func TestNormalizeURL_HashMatchesPHP(t *testing.T) {
	// Test cases verified against PHP Matomo's CRC32 hash values
	tests := []struct {
		inputURL     string
		expectedHash int64
		description  string
	}{
		{
			inputURL:     "http://smart-campus.yunzhiyuan100.com.cn/",
			expectedHash: 1551074814,
			description:  "PHP Matomo production URL",
		},
	}

	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			normalized := normalizeURL(tt.inputURL)
			hash := hashAction(normalized.URL)

			if hash != tt.expectedHash {
				t.Errorf("hashAction(normalizeURL(%q)) = %d, want %d (PHP Matomo value)",
					tt.inputURL, hash, tt.expectedHash)
			}
		})
	}
}

func TestIsURLActionType(t *testing.T) {
	tests := []struct {
		actionType int
		typeName   string
		wantIsURL  bool
	}{
		{ActionTypeURL, "URL", true},
		{ActionTypeOutlink, "Outlink", true},
		{ActionTypeDownload, "Download", true},
		{ActionTypePageTitle, "PageTitle", false},
		{ActionTypeEcommerceSKU, "EcommerceSKU", false},
		{ActionTypeEcommerceName, "EcommerceName", false},
		{ActionTypeEcommerceCat, "EcommerceCat", false},
		{ActionTypeSiteSearch, "SiteSearch", false},
		{ActionTypeEventCategory, "EventCategory", false},
		{ActionTypeEventAction, "EventAction", false},
		{ActionTypeEventName, "EventName", false},
		{ActionTypeContentName, "ContentName", false},
		{ActionTypeContentPiece, "ContentPiece", false},
		{ActionTypeContentTarget, "ContentTarget", false},
		{ActionTypeContentInteraction, "ContentInteraction", false},
	}

	for _, tt := range tests {
		t.Run(tt.typeName, func(t *testing.T) {
			got := isURLActionType(tt.actionType)
			if got != tt.wantIsURL {
				t.Errorf("isURLActionType(%d/%s) = %v, want %v",
					tt.actionType, tt.typeName, got, tt.wantIsURL)
			}
		})
	}
}

func TestGetOrCreateBatchPipelined_URLNormalization(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	actions := []ActionRequest{
		{Name: "http://example.com/page1", Type: ActionTypeURL},
		{Name: "https://www.example.com/page2", Type: ActionTypeURL},
		{Name: "http://outlink.com/external", Type: ActionTypeOutlink},
		{Name: "https://download.com/file.zip", Type: ActionTypeDownload},
		{Name: "Page Title (not normalized)", Type: ActionTypePageTitle},
		{Name: "Event Category", Type: ActionTypeEventCategory},
	}

	result, newEntries, err := cache.GetOrCreateBatchPipelined(ctx, actions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result) != 6 {
		t.Fatalf("expected 6 results, got %d", len(result))
	}
	if len(newEntries) != 6 {
		t.Fatalf("expected 6 new entries, got %d", len(newEntries))
	}

	// Verify URL normalization for URL type actions
	testCases := []struct {
		originalKey    string
		expectedName   string
		expectedPrefix *int
		description    string
	}{
		{
			originalKey:    "http://example.com/page1:1",
			expectedName:   "example.com/page1",
			expectedPrefix: intPtr(URLPrefixHTTP),
			description:    "URL with http://",
		},
		{
			originalKey:    "https://www.example.com/page2:1",
			expectedName:   "example.com/page2",
			expectedPrefix: intPtr(URLPrefixHTTPSWWW),
			description:    "URL with https://www.",
		},
		{
			originalKey:    "http://outlink.com/external:2",
			expectedName:   "outlink.com/external",
			expectedPrefix: intPtr(URLPrefixHTTP),
			description:    "Outlink with http://",
		},
		{
			originalKey:    "https://download.com/file.zip:3",
			expectedName:   "download.com/file.zip",
			expectedPrefix: intPtr(URLPrefixHTTPS),
			description:    "Download with https://",
		},
		{
			originalKey:    "Page Title (not normalized):4",
			expectedName:   "Page Title (not normalized)",
			expectedPrefix: nil,
			description:    "PageTitle should not be normalized",
		},
		{
			originalKey:    "Event Category:10",
			expectedName:   "Event Category",
			expectedPrefix: nil,
			description:    "EventCategory should not be normalized",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			entry, ok := result[tc.originalKey]
			if !ok {
				t.Fatalf("missing entry for key %q", tc.originalKey)
			}

			if entry.Name != tc.expectedName {
				t.Errorf("Name = %q, want %q", entry.Name, tc.expectedName)
			}

			if tc.expectedPrefix == nil {
				if entry.URLPrefix != nil {
					t.Errorf("URLPrefix = %d, want nil", *entry.URLPrefix)
				}
			} else {
				if entry.URLPrefix == nil {
					t.Errorf("URLPrefix = nil, want %d", *tc.expectedPrefix)
				} else if *entry.URLPrefix != *tc.expectedPrefix {
					t.Errorf("URLPrefix = %d, want %d", *entry.URLPrefix, *tc.expectedPrefix)
				}
			}

			// Verify hash is calculated on normalized name
			expectedHash := hashAction(tc.expectedName)
			if entry.Hash != expectedHash {
				t.Errorf("Hash = %d, want %d (calculated from %q)",
					entry.Hash, expectedHash, tc.expectedName)
			}
		})
	}
}

func TestGetOrCreateBatchPipelined_URLNormalizationDedup(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	// Same normalized URL with different protocols should NOT be deduplicated
	// because they result in different normalized URLs (just without protocol)
	// But http://example.com/ and http://example.com/ ARE the same
	actions := []ActionRequest{
		{Name: "http://example.com/page", Type: ActionTypeURL},
		{Name: "http://example.com/page", Type: ActionTypeURL}, // Exact duplicate
	}

	result, newEntries, err := cache.GetOrCreateBatchPipelined(ctx, actions)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have 1 result (deduplicated)
	if len(result) != 1 {
		t.Errorf("expected 1 result after dedup, got %d", len(result))
	}
	if len(newEntries) != 1 {
		t.Errorf("expected 1 new entry after dedup, got %d", len(newEntries))
	}

	// The entry should be accessible via original key
	entry, ok := result["http://example.com/page:1"]
	if !ok {
		t.Fatal("missing entry for original key")
	}
	if entry.Name != "example.com/page" {
		t.Errorf("Name = %q, want %q", entry.Name, "example.com/page")
	}
}

func TestGetOrCreateBatchPipelined_URLNormalizationCacheHit(t *testing.T) {
	client, cleanup := setupTestRedis(t)
	defer cleanup()

	cache := &ActionCache{redis: client, ttl: DefaultActionTTL}
	ctx := context.Background()

	// First request
	actions1 := []ActionRequest{
		{Name: "http://example.com/page", Type: ActionTypeURL},
	}
	result1, newEntries1, err := cache.GetOrCreateBatchPipelined(ctx, actions1)
	if err != nil {
		t.Fatalf("first request failed: %v", err)
	}
	if len(newEntries1) != 1 {
		t.Fatalf("expected 1 new entry on first request, got %d", len(newEntries1))
	}
	firstID := result1["http://example.com/page:1"].ID

	// Second request with same URL - should hit cache
	actions2 := []ActionRequest{
		{Name: "http://example.com/page", Type: ActionTypeURL},
	}
	result2, newEntries2, err := cache.GetOrCreateBatchPipelined(ctx, actions2)
	if err != nil {
		t.Fatalf("second request failed: %v", err)
	}

	// Should not create new entries
	if len(newEntries2) != 0 {
		t.Errorf("expected 0 new entries on second request, got %d", len(newEntries2))
	}

	// Should return same ID
	entry2 := result2["http://example.com/page:1"]
	if entry2.ID != firstID {
		t.Errorf("ID mismatch: first=%d, second=%d", firstID, entry2.ID)
	}
	if entry2.IsNew {
		t.Error("expected IsNew=false on cache hit")
	}
}

func TestHashAction_MatchesPHPCRC32(t *testing.T) {
	tests := []struct {
		input        string
		expectedHash int64
		description  string
	}{
		{
			input:        "smart-campus.yunzhiyuan100.com.cn/",
			expectedHash: 1551074814,
			description:  "PHP Matomo production case",
		},
		{
			input:        "example.com/page",
			expectedHash: 3693976743,
			description:  "Generic URL path",
		},
		{
			input:        "test",
			expectedHash: 3632233996,
			description:  "Unsigned MySQL and StarRocks CRC32 range",
		},
		{
			input:        "",
			expectedHash: 0,
			description:  "Empty string",
		},
	}

	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			got := hashAction(tt.input)
			if got != tt.expectedHash {
				t.Errorf("hashAction(%q) = %d, want %d", tt.input, got, tt.expectedHash)
			}
		})
	}
}

// intPtr is a helper to create *int from int
func intPtr(i int) *int {
	return &i
}
