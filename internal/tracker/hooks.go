/*
hooks.go 提供轻量级事件驱动扩展机制。

# 钩子点

处理流程中定义了 6 个钩子点：
  - HookBeforeParse：解析前，返回错误可中止处理
  - HookAfterParse：解析后，错误仅记录不中止
  - HookBeforeTrack：跟踪前，返回错误可中止处理
  - HookAfterTrack：跟踪后，错误仅记录不中止
  - HookOnExclusion：请求被排除时
  - HookOnError：处理出错时

# 执行语义

"Before" 钩子（BeforeParse、BeforeTrack）：
  - 错误导致立即中止处理
  - 后续钩子不再执行
  - 用于验证、过滤、拒绝逻辑

"After" 钩子（AfterParse、AfterTrack）：
  - 错误仅记录，不中止处理
  - 所有注册的钩子都会执行
  - 用于日志、指标、副作用

# 与 PHP Matomo 对比

PHP Matomo 有 13 个 Tracker 钩子点，Go 版本精简为 6 个关键点。
未覆盖的钩子功能通过接口注入或 StarRocks SQL 实现。

PHP 钩子点示例（本项目不实现）：
  - Tracker.Request.getIdSite → 通过 SiteCache 接口实现
  - Tracker.PageUrl.getQueryParametersToExclude → 通过 URLConfig 配置实现
  - Tracker.newConversionInformation → 通过 GoalManager 接口实现
*/
package tracker

import (
	"context"
	"sync"
)

// HookType identifies the type of hook point.
type HookType string

const (
	// HookBeforeParse is called before request parsing.
	HookBeforeParse HookType = "before_parse"
	// HookAfterParse is called after successful request parsing.
	HookAfterParse HookType = "after_parse"
	// HookBeforeTrack is called before tracking event is processed.
	HookBeforeTrack HookType = "before_track"
	// HookAfterTrack is called after tracking event is submitted.
	HookAfterTrack HookType = "after_track"
	// HookOnExclusion is called when a request is excluded.
	HookOnExclusion HookType = "on_exclusion"
	// HookOnError is called when an error occurs during processing.
	HookOnError HookType = "on_error"
)

// HookData contains context data passed to hooks.
type HookData struct {
	RequestMeta   *RequestMeta   // Original request metadata
	ParsedRequest *ParsedRequest // Parsed request (may be nil before parsing)
	Error         error          // Error (for error hooks)
	Reason        string         // Exclusion reason (for exclusion hooks)
	SiteID        int64          // Site ID (if available)
	VisitorID     string         // Visitor ID (if available)
}

// HookFunc is the signature for hook callbacks.
// Return an error to abort processing (only applicable for "before" hooks).
type HookFunc func(ctx context.Context, data *HookData) error

// HookManager manages hook registrations and executions.
type HookManager struct {
	mu    sync.RWMutex
	hooks map[HookType][]HookFunc
}

// NewHookManager creates a new hook manager.
func NewHookManager() *HookManager {
	return &HookManager{
		hooks: make(map[HookType][]HookFunc),
	}
}

// Register adds a hook callback for the specified hook type.
func (m *HookManager) Register(hookType HookType, fn HookFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.hooks == nil {
		m.hooks = make(map[HookType][]HookFunc)
	}
	m.hooks[hookType] = append(m.hooks[hookType], fn)
}

// Execute runs all hooks of the specified type.
// For "before" hooks, returns the first error encountered.
// For "after" hooks, continues even if errors occur.
func (m *HookManager) Execute(ctx context.Context, hookType HookType, data *HookData) error {
	m.mu.RLock()
	hooks := m.hooks[hookType]
	m.mu.RUnlock()

	if len(hooks) == 0 {
		return nil
	}

	isBefore := hookType == HookBeforeParse || hookType == HookBeforeTrack

	for _, fn := range hooks {
		if err := fn(ctx, data); err != nil {
			if isBefore {
				return err // Abort on error for "before" hooks
			}
			// Continue for "after" hooks (log but don't abort)
		}
	}

	return nil
}

// Count returns the number of registered hooks for a type.
func (m *HookManager) Count(hookType HookType) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.hooks[hookType])
}

// Clear removes all hooks of the specified type.
func (m *HookManager) Clear(hookType HookType) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.hooks, hookType)
}

// ClearAll removes all registered hooks.
func (m *HookManager) ClearAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hooks = make(map[HookType][]HookFunc)
}
