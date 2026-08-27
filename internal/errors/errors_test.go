package errors

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestError_Error(t *testing.T) {
	tests := []struct {
		name     string
		err      *Error
		expected string
	}{
		{
			name:     "without cause",
			err:      New(CodeValidation, "invalid input"),
			expected: "[VALIDATION] invalid input",
		},
		{
			name:     "with cause",
			err:      Wrap(errors.New("connection refused"), CodeRedis, "redis failed"),
			expected: "[REDIS] redis failed: connection refused",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.expected {
				t.Errorf("Error() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestError_Is(t *testing.T) {
	err1 := New(CodeValidation, "error 1")
	err2 := New(CodeValidation, "error 2")
	err3 := New(CodeRedis, "error 3")

	if !errors.Is(err1, err2) {
		t.Error("expected err1 Is err2 (same code)")
	}

	if errors.Is(err1, err3) {
		t.Error("expected err1 not Is err3 (different code)")
	}
}

func TestError_Unwrap(t *testing.T) {
	cause := errors.New("original error")
	wrapped := Wrap(cause, CodeDatabase, "db error")

	if errors.Unwrap(wrapped) != cause {
		t.Error("Unwrap should return original cause")
	}
}

func TestError_WithContext(t *testing.T) {
	err := New(CodeValidation, "error").
		WithContext("field", "email").
		WithContext("value", "invalid@")

	if err.Context["field"] != "email" {
		t.Error("expected field context")
	}
	if err.Context["value"] != "invalid@" {
		t.Error("expected value context")
	}
}

func TestError_ErrorIncludesDeterministicContext(t *testing.T) {
	err := Wrap(errors.New("schema rejected row"), CodeStreamLoad, "stream load failed").
		WithContext("table", "matomo_log_visit").
		WithContext("attempt", 2).
		WithContext("event_ids", []string{"event-b", "event-a"})

	want := `[STREAM_LOAD] stream load failed: schema rejected row context={"attempt":2,"event_ids":["event-b","event-a"],"table":"matomo_log_visit"}`
	if got := err.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestIsRetryable(t *testing.T) {
	retryable := WrapRetryable(errors.New("timeout"), CodeTimeout, "operation timeout")
	nonRetryable := New(CodeValidation, "invalid input")

	if !IsRetryable(retryable) {
		t.Error("expected retryable error to be retryable")
	}

	if IsRetryable(nonRetryable) {
		t.Error("expected non-retryable error to not be retryable")
	}

	if IsRetryable(errors.New("standard error")) {
		t.Error("expected standard error to not be retryable")
	}
}

func TestGetCode(t *testing.T) {
	err := New(CodeDatabase, "db error")
	if GetCode(err) != CodeDatabase {
		t.Errorf("GetCode() = %s, want %s", GetCode(err), CodeDatabase)
	}

	if GetCode(errors.New("standard")) != CodeUnknown {
		t.Error("expected CodeUnknown for standard error")
	}
}

func TestRetryConfig_CalculateBackoff(t *testing.T) {
	config := RetryConfig{
		InitialBackoff: 100,
		MaxBackoff:     5000,
		Multiplier:     2.0,
	}

	tests := []struct {
		attempt  int
		expected int
	}{
		{0, 100},
		{1, 200},
		{2, 400},
		{3, 800},
		{10, 5000}, // should be capped at max
	}

	for _, tt := range tests {
		got := config.CalculateBackoff(tt.attempt)
		if got != tt.expected {
			t.Errorf("CalculateBackoff(%d) = %d, want %d", tt.attempt, got, tt.expected)
		}
	}
}

func TestBatchErrorHandler(t *testing.T) {
	h := NewBatchErrorHandler()

	// Handle retryable error
	h.Handle("event1", WrapRetryable(errors.New("timeout"), CodeTimeout, "timeout"))

	// Handle non-retryable error
	h.Handle("event2", New(CodeValidation, "invalid"))

	// Handle nil (no error)
	h.Handle("event3", nil)

	if !h.HasErrors() {
		t.Error("expected to have errors")
	}

	if len(h.RetryEvents) != 1 {
		t.Errorf("expected 1 retry event, got %d", len(h.RetryEvents))
	}

	if len(h.DiscardEvents) != 1 {
		t.Errorf("expected 1 discard event, got %d", len(h.DiscardEvents))
	}
}

func TestRetry_Success(t *testing.T) {
	attempts := 0
	err := Retry(context.Background(), RetryConfig{MaxRetries: 3, InitialBackoff: 10, Multiplier: 1.0}, func(ctx context.Context) error {
		attempts++
		if attempts < 3 {
			return WrapRetryable(errors.New("temporary"), CodeTimeout, "timeout")
		}
		return nil
	})

	if err != nil {
		t.Errorf("expected success, got %v", err)
	}

	if attempts != 3 {
		t.Errorf("expected 3 attempts, got %d", attempts)
	}
}

func TestRetry_NonRetryable(t *testing.T) {
	attempts := 0
	err := Retry(context.Background(), RetryConfig{MaxRetries: 3, InitialBackoff: 10}, func(ctx context.Context) error {
		attempts++
		return New(CodeValidation, "invalid") // non-retryable
	})

	if err == nil {
		t.Error("expected error")
	}

	if attempts != 1 {
		t.Errorf("expected 1 attempt for non-retryable error, got %d", attempts)
	}
}

func TestRetry_MaxRetries(t *testing.T) {
	attempts := 0
	err := Retry(context.Background(), RetryConfig{MaxRetries: 2, InitialBackoff: 10, Multiplier: 1.0}, func(ctx context.Context) error {
		attempts++
		return WrapRetryable(errors.New("always fail"), CodeTimeout, "timeout")
	})

	if err == nil {
		t.Error("expected error after max retries")
	}

	if attempts != 3 { // initial + 2 retries
		t.Errorf("expected 3 attempts, got %d", attempts)
	}
}

func TestRetry_ContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	attempts := 0
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	err := Retry(ctx, RetryConfig{MaxRetries: 10, InitialBackoff: 100, Multiplier: 1.0}, func(ctx context.Context) error {
		attempts++
		return WrapRetryable(errors.New("fail"), CodeTimeout, "timeout")
	})

	if err == nil {
		t.Error("expected error on context cancel")
	}

	if GetCode(err) != CodeTimeout {
		t.Errorf("expected CodeTimeout, got %s", GetCode(err))
	}
}

func TestCircuitBreaker(t *testing.T) {
	cb := NewCircuitBreaker(3, 100*time.Millisecond)

	// Initially closed
	if cb.State() != CircuitClosed {
		t.Error("expected CircuitClosed initially")
	}

	// Record failures
	cb.RecordFailure()
	cb.RecordFailure()
	if cb.State() != CircuitClosed {
		t.Error("expected CircuitClosed before threshold")
	}

	cb.RecordFailure()
	if cb.State() != CircuitOpen {
		t.Error("expected CircuitOpen after threshold")
	}

	// Should not allow requests when open
	if cb.Allow() {
		t.Error("expected not allow when open")
	}

	// Wait for timeout
	time.Sleep(150 * time.Millisecond)

	// Should be half-open now
	if !cb.Allow() {
		t.Error("expected allow after timeout (half-open)")
	}

	if cb.State() != CircuitHalfOpen {
		t.Error("expected CircuitHalfOpen after timeout")
	}

	// Success should close it
	cb.RecordSuccess()
	if cb.State() != CircuitClosed {
		t.Error("expected CircuitClosed after success")
	}
}

func TestDeadLetterQueue(t *testing.T) {
	dlq := NewDeadLetterQueue(10, nil)

	// Add entries
	dlq.Add(context.Background(), "event1", New(CodeValidation, "invalid"), 3)
	dlq.Add(context.Background(), "event2", New(CodeDatabase, "db error"), 5)

	if dlq.Size() != 2 {
		t.Errorf("expected size 2, got %d", dlq.Size())
	}

	entries := dlq.List()
	if len(entries) != 2 {
		t.Errorf("expected 2 entries, got %d", len(entries))
	}

	// Test max size limit
	dlq2 := NewDeadLetterQueue(2, nil)
	dlq2.Add(context.Background(), "e1", New(CodeValidation, "err"), 1)
	dlq2.Add(context.Background(), "e2", New(CodeValidation, "err"), 1)
	dlq2.Add(context.Background(), "e3", New(CodeValidation, "err"), 1)

	if dlq2.Size() != 2 {
		t.Errorf("expected size 2 after overflow, got %d", dlq2.Size())
	}

	// Clear
	dlq.Clear()
	if dlq.Size() != 0 {
		t.Error("expected empty after clear")
	}
}
