package starrocks

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	"github.com/google/uuid"

	apperrors "github.com/beneo/matomo-receiver/internal/errors"
)

// StreamLoadClient 使用 StarRocks Stream Load HTTP API 进行高吞吐量数据导入
//
// # 最佳实践 (基于 StarRocks 官方文档)
//
// 1. 使用 Merge Commit (v3.4+)：合并多个并发请求，减少事务开销
// 2. 启用压缩：减少网络带宽 (GZIP, LZ4_FRAME, ZSTD)
// 3. 设置合理的容错率：max_filter_ratio 控制数据质量
// 4. 使用 100-continue：避免无效数据传输
//
// # Stream Load vs INSERT
//
// | 特性 | INSERT | Stream Load |
// |------|--------|-------------|
// | 吞吐量 | ~1K rows/s | ~100K rows/s |
// | 协议 | MySQL | HTTP |
// | 事务 | 每条独立 | 批量原子 |
// | 压缩 | 不支持 | GZIP/LZ4/ZSTD |
//
// # 适用场景
//
// - 批量导入大量数据
// - 高并发写入
// - 需要原子性的批量更新
type StreamLoadClient struct {
	config     StreamLoadConfig
	httpClient *http.Client
}

// StreamLoadConfig Stream Load 配置
type StreamLoadConfig struct {
	// 连接配置
	FEAddr   string        // FE HTTP 地址，如 "fe-host:8030"
	DB       string        // 数据库名
	User     string        // 用户名
	Password string        // 密码
	Timeout  time.Duration // 请求超时时间 (默认 30s)

	// 性能配置
	EnableCompression bool   // 启用 GZIP 压缩 (减少 60-80% 带宽)
	MaxFilterRatio    float64 // 最大容错率 0-1 (默认 0，严格模式)
	StrictMode        bool   // 严格模式 (默认 true)

	// Merge Commit (StarRocks v3.4+)
	// 合并多个并发请求到单个事务，显著提升高并发场景性能
	EnableMergeCommit   bool // 启用 Merge Commit
	MergeCommitAsync    bool // 异步模式 (true=立即返回，false=等待提交)
	MergeCommitInterval int  // 合并窗口大小 (毫秒，推荐 5000-60000)
	MergeCommitParallel int  // 导入并行度 (受 BE 节点数限制)

	// 重试配置
	MaxRetries     int // 最大重试次数 (默认 3)
	RetryBackoffMs int // 重试退避时间 (毫秒，默认 1000)
}

// StreamLoadResponse Stream Load API 响应
type StreamLoadResponse struct {
	TxnID                  int64  `json:"TxnId"`
	Label                  string `json:"Label"`
	Status                 string `json:"Status"` // Success, Publish Timeout, Label Already Exists, Fail
	Message                string `json:"Message"`
	NumberTotalRows        int64  `json:"NumberTotalRows"`
	NumberLoadedRows       int64  `json:"NumberLoadedRows"`
	NumberFilteredRows     int64  `json:"NumberFilteredRows"`
	NumberUnselectedRows   int64  `json:"NumberUnselectedRows"`
	LoadBytes              int64  `json:"LoadBytes"`
	LoadTimeMs             int64  `json:"LoadTimeMs"`
	BeginTxnTimeMs         int64  `json:"BeginTxnTimeMs"`
	StreamLoadPutTimeMs    int64  `json:"StreamLoadPutTimeMs"`
	ReadDataTimeMs         int64  `json:"ReadDataTimeMs"`
	WriteDataTimeMs        int64  `json:"WriteDataTimeMs"`
	CommitAndPublishTimeMs int64  `json:"CommitAndPublishTimeMs"`
	ErrorURL               string `json:"ErrorURL,omitempty"`
}

// StreamLoadOption 可选配置函数
type StreamLoadOption func(req *http.Request)

// WithPartitions 指定目标分区
func WithPartitions(partitions ...string) StreamLoadOption {
	return func(req *http.Request) {
		if len(partitions) > 0 {
			req.Header.Set("partitions", joinStrings(partitions))
		}
	}
}

// WithColumns 指定列映射
func WithColumns(columns ...string) StreamLoadOption {
	return func(req *http.Request) {
		if len(columns) > 0 {
			req.Header.Set("columns", joinStrings(columns))
		}
	}
}

// WithWhere 指定过滤条件
func WithWhere(condition string) StreamLoadOption {
	return func(req *http.Request) {
		if condition != "" {
			req.Header.Set("where", condition)
		}
	}
}

// WithLabel 指定自定义 label
func WithLabel(label string) StreamLoadOption {
	return func(req *http.Request) {
		if label != "" {
			req.Header.Set("label", label)
		}
	}
}

// NewStreamLoadClient 创建 Stream Load 客户端
func NewStreamLoadClient(cfg StreamLoadConfig) *StreamLoadClient {
	// 设置默认值
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 3
	}
	if cfg.RetryBackoffMs == 0 {
		cfg.RetryBackoffMs = 1000
	}

	return &StreamLoadClient{
		config: cfg,
		httpClient: &http.Client{
			Timeout: cfg.Timeout,
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 20,
				IdleConnTimeout:     90 * time.Second,
				DisableCompression:  true, // 我们自己处理压缩
			},
		},
	}
}

// Load 使用 Stream Load 导入 JSON 数据到指定表
//
// 参数:
//   - ctx: 上下文
//   - table: 目标表名
//   - data: JSON 数组格式的数据 (如 [{"col1": "val1"}, {"col1": "val2"}])
//   - opts: 可选配置 (分区、列映射、过滤条件等)
//
// 返回:
//   - *StreamLoadResponse: 导入结果
//   - error: 错误信息 (可通过 errors.IsRetryable 判断是否可重试)
func (c *StreamLoadClient) Load(ctx context.Context, table string, data []byte, opts ...StreamLoadOption) (*StreamLoadResponse, error) {
	if len(data) == 0 {
		return &StreamLoadResponse{Status: "Success", NumberLoadedRows: 0}, nil
	}

	// 带重试的执行
	var lastResp *StreamLoadResponse
	var lastErr error

	for attempt := 0; attempt <= c.config.MaxRetries; attempt++ {
		if attempt > 0 {
			// 退避等待
			select {
			case <-ctx.Done():
				return nil, apperrors.Wrap(ctx.Err(), apperrors.CodeTimeout, "stream load cancelled")
			case <-time.After(time.Duration(c.config.RetryBackoffMs*attempt) * time.Millisecond):
			}
			hlog.CtxWarnf(ctx, "stream load retry attempt %d/%d for table %s", attempt, c.config.MaxRetries, table)
		}

		resp, err := c.doLoad(ctx, table, data, opts...)
		if err == nil {
			return resp, nil
		}

		lastResp = resp
		lastErr = err

		// 检查是否可重试
		if !apperrors.IsRetryable(err) {
			return resp, err
		}
	}

	return lastResp, apperrors.Wrap(lastErr, apperrors.CodeStreamLoad, "stream load max retries exceeded")
}

// doLoad 执行单次 Stream Load
func (c *StreamLoadClient) doLoad(ctx context.Context, table string, data []byte, opts ...StreamLoadOption) (*StreamLoadResponse, error) {
	url := fmt.Sprintf("http://%s/api/%s/%s/_stream_load", c.config.FEAddr, c.config.DB, table)

	// 准备请求体 (可能需要压缩)
	body, contentEncoding, err := c.prepareBody(data)
	if err != nil {
		return nil, apperrors.Wrap(err, apperrors.CodeStreamLoad, "prepare body failed")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, body)
	if err != nil {
		return nil, apperrors.Wrap(err, apperrors.CodeStreamLoad, "create request failed")
	}

	// 设置必要的 headers
	c.setHeaders(req, table, contentEncoding)

	// 应用可选配置
	for _, opt := range opts {
		opt(req)
	}

	// 发送请求
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, apperrors.WrapRetryable(err, apperrors.CodeNetwork, "stream load request failed")
	}
	defer resp.Body.Close()

	// 解析响应
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, apperrors.WrapRetryable(err, apperrors.CodeNetwork, "read response failed")
	}

	var result StreamLoadResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, apperrors.Wrap(err, apperrors.CodeStreamLoad,
			fmt.Sprintf("parse response failed, body: %s", string(respBody)))
	}

	// 检查状态
	return c.checkResponse(&result)
}

// prepareBody 准备请求体，可能进行压缩
func (c *StreamLoadClient) prepareBody(data []byte) (io.Reader, string, error) {
	if !c.config.EnableCompression || len(data) < 1024 { // 小于 1KB 不压缩
		return bytes.NewReader(data), "", nil
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(data); err != nil {
		return nil, "", err
	}
	if err := gz.Close(); err != nil {
		return nil, "", err
	}

	return &buf, "gzip", nil
}

// setHeaders 设置请求头
func (c *StreamLoadClient) setHeaders(req *http.Request, table, contentEncoding string) {
	// 基础 headers
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("format", "json")
	req.Header.Set("strip_outer_array", "true")
	req.Header.Set("Expect", "100-continue") // 避免无效数据传输
	req.SetBasicAuth(c.config.User, c.config.Password)

	// 生成唯一 label
	label := fmt.Sprintf("%s_%s_%d", table, uuid.NewString()[:8], time.Now().UnixNano())
	req.Header.Set("label", label)

	// 压缩
	if contentEncoding != "" {
		req.Header.Set("Content-Encoding", contentEncoding)
	}

	// 容错率
	if c.config.MaxFilterRatio > 0 {
		req.Header.Set("max_filter_ratio", strconv.FormatFloat(c.config.MaxFilterRatio, 'f', 2, 64))
	}

	// 严格模式
	if c.config.StrictMode {
		req.Header.Set("strict_mode", "true")
	}

	// Merge Commit (StarRocks v3.4+)
	if c.config.EnableMergeCommit {
		req.Header.Set("enable_merge_commit", "true")
		if c.config.MergeCommitAsync {
			req.Header.Set("merge_commit_async", "true")
		}
		if c.config.MergeCommitInterval > 0 {
			req.Header.Set("merge_commit_interval_ms", strconv.Itoa(c.config.MergeCommitInterval))
		}
		if c.config.MergeCommitParallel > 0 {
			req.Header.Set("merge_commit_parallel", strconv.Itoa(c.config.MergeCommitParallel))
		}
	}
}

// checkResponse 检查响应状态
func (c *StreamLoadClient) checkResponse(result *StreamLoadResponse) (*StreamLoadResponse, error) {
	switch result.Status {
	case "Success":
		return result, nil

	case "Publish Timeout":
		// 数据已提交但可能延迟可见，视为成功
		hlog.Warnf("stream load publish timeout: label=%s, txn=%d", result.Label, result.TxnID)
		return result, nil

	case "Label Already Exists":
		// 标签已存在，可能是重试导致，视为成功
		hlog.Warnf("stream load label already exists: label=%s", result.Label)
		return result, nil

	case "Fail":
		// 检查是否可重试
		if isRetryableError(result.Message) {
			return result, apperrors.WrapRetryable(
				fmt.Errorf("stream load failed: %s", result.Message),
				apperrors.CodeStreamLoad,
				result.Message,
			).WithContext("error_url", result.ErrorURL)
		}
		return result, apperrors.New(apperrors.CodeStreamLoad,
			fmt.Sprintf("stream load failed: %s, error_url: %s", result.Message, result.ErrorURL))

	default:
		return result, apperrors.New(apperrors.CodeStreamLoad,
			fmt.Sprintf("unknown status: %s, message: %s", result.Status, result.Message))
	}
}

// isRetryableError 判断错误是否可重试
func isRetryableError(message string) bool {
	retryablePatterns := []string{
		"timeout",
		"connection refused",
		"connection reset",
		"temporary failure",
		"try again",
		"too many connections",
		"service unavailable",
	}
	for _, pattern := range retryablePatterns {
		if containsIgnoreCase(message, pattern) {
			return true
		}
	}
	return false
}

// LoadJSON 导入结构体切片到指定表
func (c *StreamLoadClient) LoadJSON(ctx context.Context, table string, rows interface{}, opts ...StreamLoadOption) (*StreamLoadResponse, error) {
	data, err := json.Marshal(rows)
	if err != nil {
		return nil, apperrors.Wrap(err, apperrors.CodeStreamLoad, "marshal rows failed")
	}
	return c.Load(ctx, table, data, opts...)
}

// Close 关闭客户端
func (c *StreamLoadClient) Close() error {
	c.httpClient.CloseIdleConnections()
	return nil
}

// 辅助函数
func joinStrings(strs []string) string {
	if len(strs) == 0 {
		return ""
	}
	result := strs[0]
	for i := 1; i < len(strs); i++ {
		result += ", " + strs[i]
	}
	return result
}

func containsIgnoreCase(s, substr string) bool {
	return bytes.Contains(
		bytes.ToLower([]byte(s)),
		bytes.ToLower([]byte(substr)),
	)
}
