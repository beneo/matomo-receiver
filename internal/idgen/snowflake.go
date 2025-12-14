package idgen

import (
	"fmt"
	"hash/fnv"
	"os"
	"strconv"
	"sync"

	"github.com/bwmarrin/snowflake"
)

var (
	visitNode  *snowflake.Node
	actionNode *snowflake.Node
	once       sync.Once
	initErr    error
)

// Initialize 初始化 Snowflake ID 生成器
// machineID 应在每个实例中唯一（0-1023）
// 如果 machineID 为 0，将从 MACHINE_ID 环境变量或主机名哈希派生
func Initialize(machineID int64) error {
	once.Do(func() {
		if machineID == 0 {
			machineID = deriveMachineID()
		}

		// 验证范围（Snowflake 支持 10-bit 节点 ID，即 0-1023）
		if machineID < 0 || machineID > 1023 {
			initErr = fmt.Errorf("machine ID 必须在 0-1023 范围内，当前值: %d", machineID)
			return
		}

		// 为 Visit 和 Action ID 创建独立节点
		// 避免不同实体类型之间的 ID 冲突
		visitNode, initErr = snowflake.NewNode(machineID)
		if initErr != nil {
			return
		}

		// Action 节点使用 (machineID + 512) % 1024，确保不同 ID 空间
		actionNodeID := (machineID + 512) % 1024
		actionNode, initErr = snowflake.NewNode(actionNodeID)
	})
	return initErr
}

// deriveMachineID 从环境变量或主机名派生机器 ID
func deriveMachineID() int64 {
	// 优先级 1：MACHINE_ID 环境变量
	if envID := os.Getenv("MACHINE_ID"); envID != "" {
		if id, err := strconv.ParseInt(envID, 10, 64); err == nil {
			return id
		}
	}

	// 优先级 2：主机名哈希
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "default-host"
	}

	h := fnv.New32a()
	h.Write([]byte(hostname))
	return int64(h.Sum32() % 1024)
}

// NextVisitID 生成新的 Visit ID
func NextVisitID() (int64, error) {
	if visitNode == nil {
		return 0, fmt.Errorf("snowflake 未初始化，请先调用 Initialize()")
	}
	return visitNode.Generate().Int64(), nil
}

// NextActionID 生成新的 Action ID
func NextActionID() (int64, error) {
	if actionNode == nil {
		return 0, fmt.Errorf("snowflake 未初始化，请先调用 Initialize()")
	}
	return actionNode.Generate().Int64(), nil
}

// NextActionIDBatch 批量生成 Action ID
func NextActionIDBatch(count int) ([]int64, error) {
	if actionNode == nil {
		return nil, fmt.Errorf("snowflake 未初始化，请先调用 Initialize()")
	}

	ids := make([]int64, count)
	for i := 0; i < count; i++ {
		ids[i] = actionNode.Generate().Int64()
	}
	return ids, nil
}
