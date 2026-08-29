package cache

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"hash/crc32"
	"slices"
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
	actionKeyVersion = "v2"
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
	redis      *redis.Client
	ttl        time.Duration
	factSource ActionFactSource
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
	ID           int64
	Name         string
	Hash         int64
	Type         int
	URLPrefix    *int
	IsNew        bool // true if this is a new entry that needs to be inserted
	NeedsPublish bool // true if the mapping is not yet visible in Redis
}

// ActionRequest 表示一个待处理的 action 请求（用于批量 Pipeline 操作）
type ActionRequest struct {
	Name      string
	Type      int
	URLPrefix *int
}

// ActionFactKey is the exact StarRocks action identity. Hashes may narrow a
// query but are never sufficient identity because CRC32 collisions exist.
type ActionFactKey struct {
	Name string
	Type int
}

// ActionFactSource resolves exact action identities from durable storage.
type ActionFactSource interface {
	FindActions(ctx context.Context, keys []ActionFactKey) (map[ActionFactKey]*ActionEntry, error)
}

// SetFactSource installs the durable action source used on Redis misses.
func (c *ActionCache) SetFactSource(source ActionFactSource) {
	c.factSource = source
}

// hashAction computes the unsigned 32-bit CRC32 value stored by Matomo's
// MySQL CRC32() expression. int64 preserves the complete 0..4294967295 range.
func hashAction(name string) int64 {
	return int64(crc32.ChecksumIEEE([]byte(name)))
}

// ActionHash returns Matomo's unsigned CRC32 narrowing hash. It must not be used
// as action identity without also comparing the complete name and type.
func ActionHash(name string) int64 {
	return hashAction(name)
}

// actionKey is the legacy CRC32+type key. It remains only so old callers and
// tests can identify stale keys; production resolution never reads it.
func actionKey(hash int64, actionType int) string {
	return fmt.Sprintf("%s:%d:%d", ActionKeyPrefix, hash, actionType)
}

type actionCacheValue struct {
	ID   int64
	Name string
	Type int
}

func actionIdentityKey(name string, actionType int) string {
	digest := sha256.Sum256([]byte(name))
	return fmt.Sprintf("%s:%s:%d:%x", ActionKeyPrefix, actionKeyVersion, actionType, digest)
}

func encodeActionCacheValue(entry actionCacheValue) string {
	encodedName := base64.RawStdEncoding.EncodeToString([]byte(entry.Name))
	return fmt.Sprintf("%d:%d:%s", entry.ID, entry.Type, encodedName)
}

func decodeActionCacheValue(raw, wantName string, wantType int) (int64, bool) {
	entry, valid := parseActionCacheValue(raw)
	if !valid || entry.Type != wantType || entry.Name != wantName {
		return 0, false
	}
	return entry.ID, true
}

func parseActionCacheValue(raw string) (actionCacheValue, bool) {
	parts := strings.SplitN(raw, ":", 3)
	if len(parts) != 3 {
		return actionCacheValue{}, false
	}
	id, idErr := strconv.ParseInt(parts[0], 10, 64)
	actionType, typeErr := strconv.Atoi(parts[1])
	nameBytes, nameErr := base64.RawStdEncoding.DecodeString(parts[2])
	if idErr != nil || id <= 0 || typeErr != nil || actionType <= 0 || nameErr != nil || len(nameBytes) == 0 {
		return actionCacheValue{}, false
	}
	return actionCacheValue{ID: id, Name: string(nameBytes), Type: actionType}, true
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
	key := actionIdentityKey(storedName, actionType)

	entry := &ActionEntry{
		Name:      storedName,
		Hash:      hash,
		Type:      actionType,
		URLPrefix: storedPrefix,
		IsNew:     false,
	}

	// Try to get existing ID
	cached, err := c.redis.Get(ctx, key).Result()
	if err == nil {
		if id, valid := decodeActionCacheValue(cached, storedName, actionType); valid {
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
	value := encodeActionCacheValue(actionCacheValue{ID: newID, Name: storedName, Type: actionType})
	if err := c.redis.Set(ctx, key, value, c.ttl).Err(); err != nil {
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

// ResolveBatchPipelined uses Redis only as a read-through cache and allocates
// IDs for misses without publishing those misses. Call PublishBatch only after
// the corresponding storage rows have reached a successful terminal state.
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
func (c *ActionCache) ResolveBatchPipelined(ctx context.Context, actions []ActionRequest) (map[string]*ActionEntry, []*ActionEntry, error) {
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
		redisKey := actionIdentityKey(a.StoredName, a.Type)
		getCommands[storedKey] = pipe.Get(ctx, redisKey)
	}

	_, err := pipe.Exec(ctx) // 第 1 次网络往返
	// 忽略 redis.Nil 错误，稍后单独处理
	if err != nil && err != redis.Nil {
		return nil, nil, fmt.Errorf("redis action pipeline get failed: %w", err)
	}

	// 3. 分类：已存在 vs 需要创建
	storedResult := make(map[string]*ActionEntry) // storedKey -> entry
	var needCreate []string                       // 保持顺序

	for storedKey, cmd := range getCommands {
		a := uniqueActions[storedKey]
		cached, err := cmd.Result()

		if err == redis.Nil {
			// 不存在，需要创建
			needCreate = append(needCreate, storedKey)
		} else if err != nil {
			return nil, nil, fmt.Errorf("redis action get failed: %w", err)
		} else {
			id, valid := decodeActionCacheValue(cached, a.StoredName, a.Type)
			if !valid {
				needCreate = append(needCreate, storedKey)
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
	slices.Sort(needCreate)

	if c.factSource != nil && len(needCreate) > 0 {
		factKeys := make([]ActionFactKey, 0, len(needCreate))
		for _, storedKey := range needCreate {
			action := uniqueActions[storedKey]
			factKeys = append(factKeys, ActionFactKey{Name: action.StoredName, Type: action.Type})
		}
		facts, err := c.factSource.FindActions(ctx, factKeys)
		if err != nil {
			return nil, nil, fmt.Errorf("action fact lookup failed: %w", err)
		}
		unresolved := make([]string, 0, len(needCreate))
		for _, storedKey := range needCreate {
			action := uniqueActions[storedKey]
			key := ActionFactKey{Name: action.StoredName, Type: action.Type}
			entry, ok := facts[key]
			if !ok {
				unresolved = append(unresolved, storedKey)
				continue
			}
			if entry == nil || entry.ID <= 0 || entry.Name != key.Name || entry.Type != key.Type {
				return nil, nil, fmt.Errorf("invalid durable action fact for name/type")
			}
			resolved := *entry
			resolved.Hash = hashAction(resolved.Name)
			resolved.IsNew = false
			resolved.NeedsPublish = true
			storedResult[storedKey] = &resolved
		}
		needCreate = unresolved
	}

	// 4. 批量分配 ID - 使用 Snowflake
	var newEntries []*ActionEntry
	if len(needCreate) > 0 {
		// 一次性生成所有需要的 ID
		newIDs, err := idgen.NextActionIDBatch(len(needCreate))
		if err != nil {
			return nil, nil, fmt.Errorf("批量生成 action ID 失败: %w", err)
		}

		for i, storedKey := range needCreate {
			a := uniqueActions[storedKey]
			id := newIDs[i] // 使用预生成的 ID
			hash := hashAction(a.StoredName)

			entry := &ActionEntry{
				ID:           id,
				Name:         a.StoredName,
				Hash:         hash,
				Type:         a.Type,
				URLPrefix:    a.URLPrefix,
				IsNew:        true,
				NeedsPublish: true,
			}
			storedResult[storedKey] = entry
			newEntries = append(newEntries, entry)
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

// PublishBatch makes newly stored actions visible in Redis after storage
// success. Replaying the same absolute ID mappings is idempotent.
func (c *ActionCache) PublishBatch(ctx context.Context, entries []*ActionEntry) error {
	if len(entries) == 0 {
		return nil
	}

	pipe := c.redis.Pipeline()
	for _, entry := range entries {
		if entry == nil || (!entry.IsNew && !entry.NeedsPublish) {
			continue
		}
		key := actionIdentityKey(entry.Name, entry.Type)
		value := encodeActionCacheValue(actionCacheValue{ID: entry.ID, Name: entry.Name, Type: entry.Type})
		pipe.Set(ctx, key, value, c.ttl)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("redis pipeline set failed: %w", err)
	}
	return nil
}

// GetOrCreateBatchPipelined preserves the legacy eager-publish behavior for
// callers that have not yet adopted staged publication.
func (c *ActionCache) GetOrCreateBatchPipelined(ctx context.Context, actions []ActionRequest) (map[string]*ActionEntry, []*ActionEntry, error) {
	result, newEntries, err := c.ResolveBatchPipelined(ctx, actions)
	if err != nil {
		return nil, nil, err
	}
	if err := c.PublishBatch(ctx, newEntries); err != nil {
		return nil, nil, err
	}
	return result, newEntries, nil
}
