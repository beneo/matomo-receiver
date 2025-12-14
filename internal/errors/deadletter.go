package errors

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"
)

// DeadLetterEntry 死信条目
type DeadLetterEntry struct {
	ID        string                 `json:"id"`
	Event     interface{}            `json:"event"`
	Error     string                 `json:"error"`
	Code      string                 `json:"code"`
	Context   map[string]interface{} `json:"context,omitempty"`
	Attempts  int                    `json:"attempts"`
	CreatedAt time.Time              `json:"created_at"`
	LastError time.Time              `json:"last_error"`
}

// DeadLetterQueue 死信队列
// 用于存储处理失败且不可重试的事件，便于后续人工处理或分析
type DeadLetterQueue struct {
	mu       sync.RWMutex
	entries  []DeadLetterEntry
	maxSize  int
	handler  DeadLetterHandler
	idSeq    int64
}

// DeadLetterHandler 死信处理器接口
type DeadLetterHandler interface {
	// OnDeadLetter 当事件进入死信队列时调用
	OnDeadLetter(ctx context.Context, entry DeadLetterEntry) error
}

// LogDeadLetterHandler 日志处理器 (默认实现)
type LogDeadLetterHandler struct{}

func (h *LogDeadLetterHandler) OnDeadLetter(ctx context.Context, entry DeadLetterEntry) error {
	data, _ := json.Marshal(entry)
	hlog.CtxErrorf(ctx, "dead letter: %s", string(data))
	return nil
}

// NewDeadLetterQueue 创建死信队列
func NewDeadLetterQueue(maxSize int, handler DeadLetterHandler) *DeadLetterQueue {
	if handler == nil {
		handler = &LogDeadLetterHandler{}
	}
	return &DeadLetterQueue{
		maxSize: maxSize,
		handler: handler,
	}
}

// Add 添加死信条目
func (q *DeadLetterQueue) Add(ctx context.Context, event interface{}, err error, attempts int) {
	q.mu.Lock()
	defer q.mu.Unlock()

	q.idSeq++
	entry := DeadLetterEntry{
		ID:        time.Now().Format("20060102150405") + "-" + string(rune(q.idSeq)),
		Event:     event,
		Error:     err.Error(),
		Code:      GetCode(err),
		Context:   GetContext(err),
		Attempts:  attempts,
		CreatedAt: time.Now(),
		LastError: time.Now(),
	}

	// 调用处理器
	if q.handler != nil {
		if handlerErr := q.handler.OnDeadLetter(ctx, entry); handlerErr != nil {
			hlog.CtxErrorf(ctx, "dead letter handler failed: %v", handlerErr)
		}
	}

	// 存储到内存队列
	q.entries = append(q.entries, entry)

	// 超过最大大小时移除最旧的
	if len(q.entries) > q.maxSize {
		q.entries = q.entries[1:]
	}
}

// List 列出所有死信
func (q *DeadLetterQueue) List() []DeadLetterEntry {
	q.mu.RLock()
	defer q.mu.RUnlock()

	result := make([]DeadLetterEntry, len(q.entries))
	copy(result, q.entries)
	return result
}

// Size 返回队列大小
func (q *DeadLetterQueue) Size() int {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return len(q.entries)
}

// Clear 清空队列
func (q *DeadLetterQueue) Clear() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.entries = nil
}

// Remove 移除指定 ID 的条目
func (q *DeadLetterQueue) Remove(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	for i, entry := range q.entries {
		if entry.ID == id {
			q.entries = append(q.entries[:i], q.entries[i+1:]...)
			return true
		}
	}
	return false
}

// RedisDeadLetterHandler Redis 死信处理器
// 将死信存储到 Redis List，支持持久化和跨实例共享
type RedisDeadLetterHandler struct {
	redisKey string
	maxSize  int
	// redis client would be injected here
}

// NewRedisDeadLetterHandler 创建 Redis 死信处理器
func NewRedisDeadLetterHandler(key string, maxSize int) *RedisDeadLetterHandler {
	return &RedisDeadLetterHandler{
		redisKey: key,
		maxSize:  maxSize,
	}
}

// OnDeadLetter 存储到 Redis
func (h *RedisDeadLetterHandler) OnDeadLetter(ctx context.Context, entry DeadLetterEntry) error {
	// 实际实现需要注入 Redis 客户端
	// data, _ := json.Marshal(entry)
	// return h.redis.LPush(ctx, h.redisKey, data).Err()
	hlog.CtxWarnf(ctx, "dead letter (would be stored to Redis): id=%s code=%s error=%s",
		entry.ID, entry.Code, entry.Error)
	return nil
}
