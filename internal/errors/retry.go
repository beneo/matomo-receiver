package errors

import (
	"context"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"
)

// RetryableFunc 可重试的函数类型
type RetryableFunc func(ctx context.Context) error

// Retry 执行带重试的操作
//
// 使用示例:
//
//	err := errors.Retry(ctx, errors.DefaultRetryConfig, func(ctx context.Context) error {
//	    return redisClient.Set(ctx, key, value, ttl).Err()
//	})
func Retry(ctx context.Context, config RetryConfig, fn RetryableFunc) error {
	var lastErr error

	for attempt := 0; attempt <= config.MaxRetries; attempt++ {
		err := fn(ctx)
		if err == nil {
			return nil
		}

		lastErr = err

		// 检查是否可重试
		if !IsRetryable(err) {
			return err
		}

		// 最后一次尝试不需要等待
		if attempt == config.MaxRetries {
			break
		}

		// 计算退避时间
		backoff := time.Duration(config.CalculateBackoff(attempt)) * time.Millisecond

		hlog.CtxWarnf(ctx, "operation failed (attempt %d/%d), retrying in %v: %v",
			attempt+1, config.MaxRetries+1, backoff, err)

		// 等待或取消
		select {
		case <-ctx.Done():
			return Wrap(ctx.Err(), CodeTimeout, "retry cancelled")
		case <-time.After(backoff):
		}
	}

	return Wrap(lastErr, GetCode(lastErr), "max retries exceeded")
}

// RetryWithResult 执行带返回值的重试操作
func RetryWithResult[T any](ctx context.Context, config RetryConfig, fn func(ctx context.Context) (T, error)) (T, error) {
	var lastErr error
	var zero T

	for attempt := 0; attempt <= config.MaxRetries; attempt++ {
		result, err := fn(ctx)
		if err == nil {
			return result, nil
		}

		lastErr = err

		if !IsRetryable(err) {
			return zero, err
		}

		if attempt == config.MaxRetries {
			break
		}

		backoff := time.Duration(config.CalculateBackoff(attempt)) * time.Millisecond

		hlog.CtxWarnf(ctx, "operation failed (attempt %d/%d), retrying in %v: %v",
			attempt+1, config.MaxRetries+1, backoff, err)

		select {
		case <-ctx.Done():
			return zero, Wrap(ctx.Err(), CodeTimeout, "retry cancelled")
		case <-time.After(backoff):
		}
	}

	return zero, Wrap(lastErr, GetCode(lastErr), "max retries exceeded")
}

// CircuitBreaker 熔断器状态
type CircuitBreaker struct {
	failures    int
	lastFailure time.Time
	state       CircuitState
	threshold   int           // 失败阈值
	timeout     time.Duration // 熔断超时
}

// CircuitState 熔断器状态
type CircuitState int

const (
	CircuitClosed   CircuitState = iota // 正常
	CircuitOpen                         // 熔断
	CircuitHalfOpen                     // 半开
)

// NewCircuitBreaker 创建熔断器
func NewCircuitBreaker(threshold int, timeout time.Duration) *CircuitBreaker {
	return &CircuitBreaker{
		threshold: threshold,
		timeout:   timeout,
		state:     CircuitClosed,
	}
}

// Allow 检查是否允许请求
func (cb *CircuitBreaker) Allow() bool {
	switch cb.state {
	case CircuitClosed:
		return true
	case CircuitOpen:
		if time.Since(cb.lastFailure) > cb.timeout {
			cb.state = CircuitHalfOpen
			return true
		}
		return false
	case CircuitHalfOpen:
		return true
	}
	return true
}

// RecordSuccess 记录成功
func (cb *CircuitBreaker) RecordSuccess() {
	cb.failures = 0
	cb.state = CircuitClosed
}

// RecordFailure 记录失败
func (cb *CircuitBreaker) RecordFailure() {
	cb.failures++
	cb.lastFailure = time.Now()
	if cb.failures >= cb.threshold {
		cb.state = CircuitOpen
	}
}

// State 获取当前状态
func (cb *CircuitBreaker) State() CircuitState {
	return cb.state
}

// ErrCircuitOpen 熔断器打开错误
var ErrCircuitOpen = New(CodeRateLimit, "circuit breaker is open")

// ExecuteWithCircuitBreaker 使用熔断器执行操作
func ExecuteWithCircuitBreaker(cb *CircuitBreaker, fn func() error) error {
	if !cb.Allow() {
		return ErrCircuitOpen
	}

	err := fn()
	if err != nil {
		cb.RecordFailure()
		return err
	}

	cb.RecordSuccess()
	return nil
}
