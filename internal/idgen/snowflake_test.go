package idgen

import (
	"sync"
	"testing"
)

func TestSnowflakeIDGeneration(t *testing.T) {
	if err := Initialize(1); err != nil {
		t.Fatalf("Initialize 失败: %v", err)
	}

	// 测试 Visit ID 生成
	id1, err := NextVisitID()
	if err != nil {
		t.Fatalf("NextVisitID 失败: %v", err)
	}

	id2, err := NextVisitID()
	if err != nil {
		t.Fatalf("NextVisitID 失败: %v", err)
	}

	if id1 == id2 {
		t.Errorf("ID 应该唯一，但发现重复: %d", id1)
	}
}

func TestSnowflakeNoDuplicates(t *testing.T) {
	if err := Initialize(2); err != nil {
		t.Fatalf("Initialize 失败: %v", err)
	}

	const count = 10000
	ids := make(map[int64]bool)
	var mu sync.Mutex
	var wg sync.WaitGroup

	// 并发生成测试
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < count/10; j++ {
				id, err := NextVisitID()
				if err != nil {
					t.Errorf("NextVisitID 失败: %v", err)
					return
				}
				mu.Lock()
				if ids[id] {
					t.Errorf("检测到重复 ID: %d", id)
				}
				ids[id] = true
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if len(ids) != count {
		t.Errorf("期望 %d 个唯一 ID，实际得到 %d", count, len(ids))
	}
}

func TestBatchIDGeneration(t *testing.T) {
	if err := Initialize(3); err != nil {
		t.Fatalf("Initialize 失败: %v", err)
	}

	ids, err := NextActionIDBatch(100)
	if err != nil {
		t.Fatalf("NextActionIDBatch 失败: %v", err)
	}

	if len(ids) != 100 {
		t.Errorf("期望 100 个 ID，实际得到 %d", len(ids))
	}

	// 检查唯一性
	seen := make(map[int64]bool)
	for _, id := range ids {
		if seen[id] {
			t.Errorf("批量中发现重复 ID: %d", id)
		}
		seen[id] = true
	}
}
