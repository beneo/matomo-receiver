package cache

import (
	"context"
	"fmt"
	"hash/crc32"
	"strconv"
	"strings"
	"time"

	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/redis/go-redis/v9"
)

const (
	// ActionKeyPrefix is the Redis key prefix for action IDs.
	ActionKeyPrefix = "action"
	// ActionIDCounterKey is the Redis key for action ID generation.
	ActionIDCounterKey = "action:id_counter"
	// DefaultActionTTL is the default TTL for action cache entries.
	DefaultActionTTL = 24 * time.Hour
)

// URL Prefix constants matching PHP Matomo's PageUrl::$urlPrefixMap
// The order is important - longer prefixes must be checked first
const (
	URLPrefixHTTP     = 0 // http://
	URLPrefixHTTPWWW  = 1 // http://www.
	URLPrefixHTTPS    = 2 // https://
	URLPrefixHTTPSWWW = 3 // https://www.
)

// urlPrefixMap maps protocol prefixes to their IDs, ordered by length (longest first)
// This matches PHP's PageUrl::$urlPrefixMap
var urlPrefixMap = []struct {
	prefix string
	id     int
}{
	{"http://www.", URLPrefixHTTPWWW},
	{"https://www.", URLPrefixHTTPSWWW},
	{"http://", URLPrefixHTTP},
	{"https://", URLPrefixHTTPS},
}

// NormalizedURL represents a URL with its protocol prefix extracted
type NormalizedURL struct {
	URL      string // URL without protocol prefix
	PrefixID *int   // nil if no matching prefix, otherwise 0-3
}

// normalizeURL extracts the protocol prefix from a URL and returns the normalized URL
// This matches PHP Matomo's PageUrl::normalizeUrl()
func normalizeURL(url string) NormalizedURL {
	if url == "" {
		return NormalizedURL{URL: url, PrefixID: nil}
	}

	lowerURL := strings.ToLower(url)
	for _, p := range urlPrefixMap {
		if strings.HasPrefix(lowerURL, p.prefix) {
			prefixID := p.id
			return NormalizedURL{
				URL:      url[len(p.prefix):], // Use original case for the remaining part
				PrefixID: &prefixID,
			}
		}
	}
	return NormalizedURL{URL: url, PrefixID: nil}
}

// isURLActionType returns true if the action type should have URL normalization applied
func isURLActionType(actionType int) bool {
	return actionType == ActionTypeURL ||
		actionType == ActionTypeOutlink ||
		actionType == ActionTypeDownload
}

// ActionType constants matching Matomo.
const (
	ActionTypeURL                = 1
	ActionTypeOutlink            = 2
	ActionTypeDownload           = 3
	ActionTypePageTitle          = 4
	ActionTypeEcommerceSKU       = 5
	ActionTypeEcommerceName      = 6
	ActionTypeEcommerceCat       = 7
	ActionTypeSiteSearch         = 8
	ActionTypeEventCategory      = 10
	ActionTypeEventAction        = 11
	ActionTypeEventName          = 12
	ActionTypeContentName        = 13
	ActionTypeContentPiece       = 14
	ActionTypeContentTarget      = 15
	ActionTypeContentInteraction = 16
)

// ActionCache manages action ID lookups and generation in Redis.
type ActionCache struct {
	redis *redis.Client
	ttl   time.Duration
}

// NewActionCache creates a new action cache.
func NewActionCache(redisClient *RedisClient, ttl time.Duration) *ActionCache {
	if ttl == 0 {
		ttl = DefaultActionTTL
	}
	return &ActionCache{
		redis: redisClient.Client(),
		ttl:   ttl,
	}
}

// NewActionCacheWithClient creates a new action cache with a raw redis client (for testing).
func NewActionCacheWithClient(client *redis.Client, ttl time.Duration) *ActionCache {
	if ttl == 0 {
		ttl = DefaultActionTTL
	}
	return &ActionCache{
		redis: client,
		ttl:   ttl,
	}
}

// ActionEntry represents an action to be inserted into log_action.
type ActionEntry struct {
	ID        int64
	Name      string
	Hash      int64
	Type      int
	URLPrefix *int
	IsNew     bool // true if this is a new entry that needs to be inserted
}

// ActionRequest 表示一个待处理的 action 请求（用于批量 Pipeline 操作）
type ActionRequest struct {
	Name      string
	Type      int
	URLPrefix *int
}

// hashAction computes CRC32 hash of the action name, matching PHP's crc32().
// PHP crc32() returns a signed 32-bit integer, which can be negative.
// We replicate this behavior by converting uint32 to int32, then to int64.
func hashAction(name string) int64 {
	crc := crc32.ChecksumIEEE([]byte(name))  // uint32
	return int64(int32(crc))                 // convert to signed int32, then extend to int64
}

// actionKey generates the Redis key for an action.
func actionKey(hash int64, actionType int) string {
	return fmt.Sprintf("%s:%d:%d", ActionKeyPrefix, hash, actionType)
}

// GetOrCreate retrieves an existing action ID or creates a new one.
// Returns the action entry with ID populated and IsNew flag set if new.
// For URL-type actions, the URL is normalized (protocol prefix removed and stored separately).
func (c *ActionCache) GetOrCreate(ctx context.Context, name string, actionType int, urlPrefix *int) (*ActionEntry, error) {
	if name == "" {
		return nil, nil
	}

	// Normalize URL for URL-type actions to match PHP Matomo behavior
	storedName := name
	storedPrefix := urlPrefix
	if isURLActionType(actionType) {
		normalized := normalizeURL(name)
		storedName = normalized.URL
		storedPrefix = normalized.PrefixID
	}

	hash := hashAction(storedName)
	key := actionKey(hash, actionType)

	entry := &ActionEntry{
		Name:      storedName,
		Hash:      hash,
		Type:      actionType,
		URLPrefix: storedPrefix,
		IsNew:     false,
	}

	// Try to get existing ID
	idStr, err := c.redis.Get(ctx, key).Result()
	if err == nil {
		// Found in cache
		id, parseErr := strconv.ParseInt(idStr, 10, 64)
		if parseErr == nil {
			entry.ID = id
			return entry, nil
		}
	} else if err != redis.Nil {
		return nil, fmt.Errorf("redis get failed: %w", err)
	}

	// Not found, generate new ID using Snowflake
	newID, err := idgen.NextActionID()
	if err != nil {
		return nil, fmt.Errorf("生成 action ID 失败: %w", err)
	}

	entry.ID = newID
	entry.IsNew = true

	// Store in cache
	if err := c.redis.Set(ctx, key, strconv.FormatInt(newID, 10), c.ttl).Err(); err != nil {
		return nil, fmt.Errorf("redis set failed: %w", err)
	}

	return entry, nil
}

// GetOrCreateBatch retrieves or creates multiple action entries.
// Returns a map of name -> ActionEntry and a slice of new entries to insert.
func (c *ActionCache) GetOrCreateBatch(ctx context.Context, actions []struct {
	Name      string
	Type      int
	URLPrefix *int
}) (map[string]*ActionEntry, []*ActionEntry, error) {
	result := make(map[string]*ActionEntry)
	var newEntries []*ActionEntry

	for _, a := range actions {
		if a.Name == "" {
			continue
		}

		// Create a unique key for deduplication within batch
		mapKey := fmt.Sprintf("%s:%d", a.Name, a.Type)

		// Check if already processed in this batch
		if _, exists := result[mapKey]; exists {
			continue
		}

		entry, err := c.GetOrCreate(ctx, a.Name, a.Type, a.URLPrefix)
		if err != nil {
			return nil, nil, err
		}
		if entry == nil {
			continue
		}

		result[mapKey] = entry
		if entry.IsNew {
			newEntries = append(newEntries, entry)
		}
	}

	return result, newEntries, nil
}

// GetID is a convenience method to get just the ID for an action.
// Returns 0 if action name is empty or on error.
func (c *ActionCache) GetID(ctx context.Context, name string, actionType int) (int64, bool, error) {
	entry, err := c.GetOrCreate(ctx, name, actionType, nil)
	if err != nil {
		return 0, false, err
	}
	if entry == nil {
		return 0, false, nil
	}
	return entry.ID, entry.IsNew, nil
}

// normalizedAction holds normalized action data for batch processing
type normalizedAction struct {
	OriginalName string // Original name (with protocol for URLs)
	StoredName   string // Name to store (without protocol for URLs)
	URLPrefix    *int   // Extracted URL prefix (0-3) or nil
	Type         int
}

// GetOrCreateBatchPipelined 使用 Redis Pipeline 批量处理 actions
//
// 性能优化：将 N 个 action 的处理从 N*3 次 Redis 调用优化到最多 3 次：
// 1. Pipeline GET - 批量获取已存在的 ID
// 2. INCRBY - 一次性分配所有新 ID
// 3. Pipeline SET - 批量保存新映射
//
// For URL-type actions (URL, Outlink, Download), URLs are normalized:
// - Protocol prefix is extracted and stored separately in url_prefix
// - Hash is calculated on the normalized URL (without protocol)
//
// 返回：
// - map[string]*ActionEntry: key 格式为 "originalName:type" (使用原始名称作为 key)
// - []*ActionEntry: 需要插入 log_action 表的新条目
func (c *ActionCache) GetOrCreateBatchPipelined(ctx context.Context, actions []ActionRequest) (map[string]*ActionEntry, []*ActionEntry, error) {
	if len(actions) == 0 {
		return make(map[string]*ActionEntry), nil, nil
	}

	// 1. 规范化并去重：相同 storedName+type 只处理一次
	// 但保持原始名称到规范化名称的映射，因为调用者使用原始名称查找
	uniqueActions := make(map[string]normalizedAction) // storedKey -> normalizedAction
	originalToStoredKey := make(map[string]string)     // originalKey -> storedKey

	for _, a := range actions {
		if a.Name == "" {
			continue
		}

		originalKey := fmt.Sprintf("%s:%d", a.Name, a.Type)

		// Normalize URL for URL-type actions
		storedName := a.Name
		storedPrefix := a.URLPrefix
		if isURLActionType(a.Type) {
			normalized := normalizeURL(a.Name)
			storedName = normalized.URL
			storedPrefix = normalized.PrefixID
		}

		storedKey := fmt.Sprintf("%s:%d", storedName, a.Type)
		originalToStoredKey[originalKey] = storedKey

		if _, exists := uniqueActions[storedKey]; !exists {
			uniqueActions[storedKey] = normalizedAction{
				OriginalName: a.Name,
				StoredName:   storedName,
				URLPrefix:    storedPrefix,
				Type:         a.Type,
			}
		}
	}

	if len(uniqueActions) == 0 {
		return make(map[string]*ActionEntry), nil, nil
	}

	// 2. Pipeline GET - 一次网络往返获取所有已存在的 ID
	pipe := c.redis.Pipeline()
	getCommands := make(map[string]*redis.StringCmd)

	for storedKey, a := range uniqueActions {
		hash := hashAction(a.StoredName)
		redisKey := actionKey(hash, a.Type)
		getCommands[storedKey] = pipe.Get(ctx, redisKey)
	}

	_, err := pipe.Exec(ctx) // 第 1 次网络往返
	// 忽略 redis.Nil 错误，稍后单独处理
	if err != nil && err != redis.Nil {
		// Pipeline 可能返回部分错误，需要逐个检查
	}

	// 3. 分类：已存在 vs 需要创建
	storedResult := make(map[string]*ActionEntry) // storedKey -> entry
	var needCreate []string                       // 保持顺序

	for storedKey, cmd := range getCommands {
		a := uniqueActions[storedKey]
		idStr, err := cmd.Result()

		if err == redis.Nil {
			// 不存在，需要创建
			needCreate = append(needCreate, storedKey)
		} else if err != nil {
			// 其他错误，跳过这个 action
			continue
		} else {
			// 已存在，解析 ID
			id, parseErr := strconv.ParseInt(idStr, 10, 64)
			if parseErr != nil {
				continue
			}
			storedResult[storedKey] = &ActionEntry{
				ID:        id,
				Name:      a.StoredName,
				Hash:      hashAction(a.StoredName),
				Type:      a.Type,
				URLPrefix: a.URLPrefix,
				IsNew:     false,
			}
		}
	}

	// 4. 批量分配 ID - 使用 Snowflake
	var newEntries []*ActionEntry
	if len(needCreate) > 0 {
		// 一次性生成所有需要的 ID
		newIDs, err := idgen.NextActionIDBatch(len(needCreate))
		if err != nil {
			return nil, nil, fmt.Errorf("批量生成 action ID 失败: %w", err)
		}

		// 5. Pipeline SET - 一次网络往返保存所有新映射
		pipe = c.redis.Pipeline()
		for i, storedKey := range needCreate {
			a := uniqueActions[storedKey]
			id := newIDs[i] // 使用预生成的 ID
			hash := hashAction(a.StoredName)

			entry := &ActionEntry{
				ID:        id,
				Name:      a.StoredName,
				Hash:      hash,
				Type:      a.Type,
				URLPrefix: a.URLPrefix,
				IsNew:     true,
			}
			storedResult[storedKey] = entry
			newEntries = append(newEntries, entry)

			redisKey := actionKey(hash, a.Type)
			pipe.Set(ctx, redisKey, strconv.FormatInt(id, 10), c.ttl)
		}

		_, err = pipe.Exec(ctx) // 第 3 次网络往返
		if err != nil {
			return nil, nil, fmt.Errorf("redis pipeline set failed: %w", err)
		}
	}

	// 6. 构建以原始名称为 key 的结果 map
	// 调用者使用原始 URL 查找，需要映射回去
	result := make(map[string]*ActionEntry)
	for originalKey, storedKey := range originalToStoredKey {
		if entry, ok := storedResult[storedKey]; ok {
			result[originalKey] = entry
		}
	}

	return result, newEntries, nil
}
