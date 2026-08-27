// Package errors 定义统一的错误类型和处理机制
//
// # 错误处理最佳实践
//
// 1. 错误分类：
//   - 可重试错误 (RetryableError): 网络超时、Redis 连接断开、数据库临时不可用
//   - 不可重试错误 (PermanentError): 参数验证失败、数据格式错误
//   - 业务错误 (BusinessError): 访问被排除、认证失败、站点不存在
//
// 2. 错误包装：
//   - 使用 Wrap() 添加上下文信息
//   - 保留原始错误链，支持 errors.Is/As
//
// 3. 错误处理策略：
//   - Batcher: 可重试错误触发重试队列，不可重试错误丢弃并记录
//   - HTTP Handler: 业务错误返回适当状态码，内部错误返回 500
//   - Stream Load: 网络错误重试，数据错误记录到死信队列
//
// 4. 监控集成：
//   - 所有错误自动记录到指标系统
//   - 支持错误率告警
package errors

import (
	"encoding/json"
	"errors"
	"fmt"
)

// 预定义错误码
const (
	CodeUnknown         = "UNKNOWN"
	CodeValidation      = "VALIDATION"
	CodeRedis           = "REDIS"
	CodeDatabase        = "DATABASE"
	CodeNetwork         = "NETWORK"
	CodeTimeout         = "TIMEOUT"
	CodeAuth            = "AUTH"
	CodeExcluded        = "EXCLUDED"
	CodeRateLimit       = "RATE_LIMIT"
	CodeVersionConflict = "VERSION_CONFLICT"
	CodeStreamLoad      = "STREAM_LOAD"
)

// Error 统一错误类型
type Error struct {
	Code      string         // 错误码
	Message   string         // 用户友好的错误消息
	Cause     error          // 原始错误
	Retryable bool           // 是否可重试
	Context   map[string]any // 附加上下文
}

// Error 实现 error 接口
func (e *Error) Error() string {
	message := fmt.Sprintf("[%s] %s", e.Code, e.Message)
	if e.Cause != nil {
		message = fmt.Sprintf("%s: %v", message, e.Cause)
	}
	if len(e.Context) == 0 {
		return message
	}
	encoded, err := json.Marshal(e.Context)
	if err != nil {
		return message + " context=<unserializable>"
	}
	return message + " context=" + string(encoded)
}

// Unwrap 支持 errors.Unwrap
func (e *Error) Unwrap() error {
	return e.Cause
}

// Is 支持 errors.Is
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	if !ok {
		return false
	}
	return e.Code == t.Code
}

// WithContext 添加上下文信息
func (e *Error) WithContext(key string, value any) *Error {
	if e.Context == nil {
		e.Context = make(map[string]any)
	}
	e.Context[key] = value
	return e
}

// New 创建新错误
func New(code, message string) *Error {
	return &Error{
		Code:    code,
		Message: message,
	}
}

// Wrap 包装已有错误
func Wrap(err error, code, message string) *Error {
	return &Error{
		Code:    code,
		Message: message,
		Cause:   err,
	}
}

// WrapRetryable 包装为可重试错误
func WrapRetryable(err error, code, message string) *Error {
	return &Error{
		Code:      code,
		Message:   message,
		Cause:     err,
		Retryable: true,
	}
}

// IsRetryable 检查错误是否可重试
func IsRetryable(err error) bool {
	var e *Error
	if errors.As(err, &e) {
		return e.Retryable
	}
	return false
}

// GetCode 获取错误码
func GetCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeUnknown
}

// GetContext 获取错误上下文
func GetContext(err error) map[string]any {
	var e *Error
	if errors.As(err, &e) {
		return e.Context
	}
	return nil
}

// =============================================================================
// 预定义错误
// =============================================================================

// 验证错误
var (
	ErrMissingSiteID    = New(CodeValidation, "idsite is required")
	ErrInvalidSiteID    = New(CodeValidation, "invalid idsite")
	ErrMissingVisitorID = New(CodeValidation, "visitor_id is required")
	ErrInvalidURL       = New(CodeValidation, "invalid URL format")
	ErrInvalidTimestamp = New(CodeValidation, "invalid timestamp")
)

// Redis 错误
var (
	ErrRedisConnection = &Error{Code: CodeRedis, Message: "redis connection failed", Retryable: true}
	ErrRedisTimeout    = &Error{Code: CodeRedis, Message: "redis operation timeout", Retryable: true}
	ErrVersionConflict = New(CodeVersionConflict, "visit state version conflict")
)

// 数据库错误
var (
	ErrDatabaseConnection = &Error{Code: CodeDatabase, Message: "database connection failed", Retryable: true}
	ErrDatabaseTimeout    = &Error{Code: CodeDatabase, Message: "database operation timeout", Retryable: true}
	ErrStreamLoadFailed   = &Error{Code: CodeStreamLoad, Message: "stream load failed", Retryable: true}
)

// 认证错误
var (
	ErrUnauthorized     = New(CodeAuth, "authentication required")
	ErrInvalidToken     = New(CodeAuth, "invalid or expired token")
	ErrPermissionDenied = New(CodeAuth, "permission denied")
)

// 业务错误
var (
	ErrVisitExcluded = New(CodeExcluded, "visit excluded by rules")
	ErrBotExcluded   = New(CodeExcluded, "bot traffic excluded")
	ErrIPExcluded    = New(CodeExcluded, "IP excluded")
)

// 限流错误
var (
	ErrQueueFull = &Error{Code: CodeRateLimit, Message: "queue is full", Retryable: true}
	ErrRateLimit = &Error{Code: CodeRateLimit, Message: "rate limit exceeded", Retryable: true}
)

// =============================================================================
// 错误处理辅助函数
// =============================================================================

// HandleBatchError 处理批处理错误
// 返回应该重试的事件和应该丢弃的事件
type BatchErrorHandler struct {
	RetryEvents   []any
	DiscardEvents []any
	Errors        []*Error
}

// NewBatchErrorHandler 创建批处理错误处理器
func NewBatchErrorHandler() *BatchErrorHandler {
	return &BatchErrorHandler{}
}

// Handle 处理单个事件的错误
func (h *BatchErrorHandler) Handle(event any, err error) {
	if err == nil {
		return
	}

	e := Wrap(err, CodeUnknown, "batch processing error")
	h.Errors = append(h.Errors, e)

	if IsRetryable(err) {
		h.RetryEvents = append(h.RetryEvents, event)
	} else {
		h.DiscardEvents = append(h.DiscardEvents, event)
	}
}

// HasErrors 检查是否有错误
func (h *BatchErrorHandler) HasErrors() bool {
	return len(h.Errors) > 0
}

// Summary 返回错误摘要
func (h *BatchErrorHandler) Summary() string {
	return fmt.Sprintf("total=%d retry=%d discard=%d",
		len(h.Errors), len(h.RetryEvents), len(h.DiscardEvents))
}

// =============================================================================
// 重试策略
// =============================================================================

// RetryConfig 重试配置
type RetryConfig struct {
	MaxRetries     int     // 最大重试次数
	InitialBackoff int     // 初始退避时间 (毫秒)
	MaxBackoff     int     // 最大退避时间 (毫秒)
	Multiplier     float64 // 退避倍数
}

// DefaultRetryConfig 默认重试配置
var DefaultRetryConfig = RetryConfig{
	MaxRetries:     3,
	InitialBackoff: 100,
	MaxBackoff:     5000,
	Multiplier:     2.0,
}

// CalculateBackoff 计算退避时间
func (c *RetryConfig) CalculateBackoff(attempt int) int {
	backoff := float64(c.InitialBackoff)
	for i := 0; i < attempt; i++ {
		backoff *= c.Multiplier
	}
	if int(backoff) > c.MaxBackoff {
		return c.MaxBackoff
	}
	return int(backoff)
}
