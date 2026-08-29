package starrocks

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	"github.com/google/uuid"

	apperrors "github.com/beneo/matomo-receiver/internal/errors"
)

const maxStreamLoadErrorLogBytes = 1 << 20

// StreamLoadClient 使用 StarRocks Stream Load HTTP API 进行高吞吐量数据导入
//
// # Receiver 写入契约
//
// 1. 每个固定批次和写入类型使用稳定 label
// 2. strict_mode=true 且 max_filter_ratio=0
// 3. 普通同步 Stream Load，不使用 Merge Commit 或 2PC
// 4. 可选 GZIP 压缩，并使用 100-continue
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
	EnableCompression bool    // 启用 GZIP 压缩 (减少 60-80% 带宽)
	MaxFilterRatio    float64 // 最大容错率 0-1 (默认 0，严格模式)
	StrictMode        bool    // 严格模式 (默认 true)

	// 重试配置
	MaxRetries             int  // 最大重试次数 (默认 3)
	RetryBackoffMs         int  // 重试退避时间 (毫秒，默认 1000)
	DisableInternalRetries bool // 一次 Load 只发一次 HTTP；由固定批次层统一重试
}

// StreamLoadResponse Stream Load API 响应
type StreamLoadResponse struct {
	TxnID                  int64  `json:"TxnId"`
	Label                  string `json:"Label"`
	Status                 string `json:"Status"` // Success, Publish Timeout, Label Already Exists, Fail
	ExistingJobStatus      string `json:"ExistingJobStatus"`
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
			CheckRedirect: func(request *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return fmt.Errorf("stream load redirect limit exceeded")
				}
				request.Header = via[0].Header.Clone()
				request.SetBasicAuth(cfg.User, cfg.Password)
				return nil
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

	maxRetries := c.config.MaxRetries
	if c.config.DisableInternalRetries {
		maxRetries = 0
	}
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			// 退避等待
			select {
			case <-ctx.Done():
				return nil, apperrors.Wrap(ctx.Err(), apperrors.CodeTimeout, "stream load cancelled")
			case <-time.After(time.Duration(c.config.RetryBackoffMs*attempt) * time.Millisecond):
			}
			hlog.CtxWarnf(ctx, "stream load retry attempt %d/%d for table %s", attempt, maxRetries, table)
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

// fetchRejectedRows reads the bounded StarRocks ErrorURL only after a failed
// load. It extracts rejected JSON rows for in-memory attribution, but callers
// must never place the returned row payloads in ordinary logs.
func (c *StreamLoadClient) fetchRejectedRows(ctx context.Context, errorURL string) ([]json.RawMessage, error) {
	parsed, err := url.Parse(errorURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return nil, fmt.Errorf("invalid StarRocks ErrorURL")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create ErrorURL request: %w", err)
	}
	client := *c.httpClient
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return fmt.Errorf("ErrorURL redirect limit exceeded")
		}
		if len(via) > 0 && next.URL.Hostname() != via[0].URL.Hostname() {
			return fmt.Errorf("ErrorURL redirected to another host")
		}
		return nil
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch ErrorURL: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("fetch ErrorURL: HTTP %d", response.StatusCode)
	}
	limited := io.LimitReader(response.Body, maxStreamLoadErrorLogBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read ErrorURL: %w", err)
	}
	if len(body) > maxStreamLoadErrorLogBytes {
		return nil, fmt.Errorf("ErrorURL exceeds %d bytes", maxStreamLoadErrorLogBytes)
	}
	marker := []byte("Row: ")
	rows := make([]json.RawMessage, 0)
	for line := range bytes.SplitSeq(body, []byte{'\n'}) {
		index := bytes.LastIndex(line, marker)
		if index < 0 {
			continue
		}
		row, ok := normalizeRejectedRow(line[index+len(marker):])
		if !ok {
			continue
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("ErrorURL contains no parseable rejected JSON row")
	}
	return rows, nil
}

// normalizeRejectedRow accepts both ErrorURL forms observed on StarRocks
// 3.4.5: the original JSON object and the transformed table-order array. The
// latter uses SQL-style single-quoted strings and uppercase NULL, so it must be
// normalized before primary-key attribution.
func normalizeRejectedRow(raw []byte) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if json.Valid(trimmed) {
		return append(json.RawMessage(nil), trimmed...), true
	}
	normalized, err := normalizeStarRocksArrayLiteral(trimmed)
	if err != nil || !json.Valid(normalized) {
		return nil, false
	}
	return append(json.RawMessage(nil), normalized...), true
}

func normalizeStarRocksArrayLiteral(raw []byte) ([]byte, error) {
	if len(raw) < 2 || raw[0] != '[' || raw[len(raw)-1] != ']' {
		return nil, fmt.Errorf("rejected row is not an array")
	}
	var result bytes.Buffer
	result.Grow(len(raw) + 8)
	inString := false
	for index := 0; index < len(raw); index++ {
		current := raw[index]
		if inString {
			switch current {
			case '\'':
				inString = false
				result.WriteByte('"')
			case '\\':
				if index+1 >= len(raw) {
					return nil, fmt.Errorf("unterminated rejected-row escape")
				}
				index++
				next := raw[index]
				switch next {
				case '\'':
					result.WriteByte('\'')
				case '\\', '"', '/', 'b', 'f', 'n', 'r', 't':
					result.WriteByte('\\')
					result.WriteByte(next)
				default:
					result.WriteString(`\\`)
					result.WriteByte(next)
				}
			case '"':
				result.WriteString(`\"`)
			default:
				if current < 0x20 {
					_, _ = fmt.Fprintf(&result, `\u%04x`, current)
				} else {
					result.WriteByte(current)
				}
			}
			continue
		}

		if current == '\'' {
			inString = true
			result.WriteByte('"')
			continue
		}
		if index+4 <= len(raw) && string(raw[index:index+4]) == "NULL" {
			beforeBoundary := index == 0 || raw[index-1] == '[' || raw[index-1] == ',' || raw[index-1] == ' ' || raw[index-1] == '\t'
			afterIndex := index + 4
			afterBoundary := afterIndex == len(raw) || raw[afterIndex] == ']' || raw[afterIndex] == ',' || raw[afterIndex] == ' ' || raw[afterIndex] == '\t'
			if beforeBoundary && afterBoundary {
				result.WriteString("null")
				index += 3
				continue
			}
		}
		result.WriteByte(current)
	}
	if inString {
		return nil, fmt.Errorf("unterminated rejected-row string")
	}
	return result.Bytes(), nil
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

	// Always send the strict no-filter contract explicitly. Omitting zero makes
	// the request depend on server/session defaults and hides configuration drift.
	req.Header.Set("max_filter_ratio", strconv.FormatFloat(c.config.MaxFilterRatio, 'f', -1, 64))

	// 严格模式
	if c.config.StrictMode {
		req.Header.Set("strict_mode", "true")
	}

}

// checkResponse 检查响应状态
func (c *StreamLoadClient) checkResponse(result *StreamLoadResponse) (*StreamLoadResponse, error) {
	if result.NumberFilteredRows > 0 {
		return result, apperrors.WrapRetryable(
			fmt.Errorf("stream load unexpectedly filtered %d rows", result.NumberFilteredRows),
			apperrors.CodeStreamLoad,
			"stream load violated zero-filter contract",
		).WithContext("error_url", result.ErrorURL)
	}
	switch result.Status {
	case "Success":
		return result, nil

	case "Publish Timeout":
		// 数据已提交但可能延迟可见，视为成功
		hlog.Warnf("stream load publish timeout: label=%s, txn=%d", result.Label, result.TxnID)
		return result, nil

	case "Label Already Exists":
		if result.ExistingJobStatus == "FINISHED" {
			hlog.Warnf("stream load label already finished: label=%s", result.Label)
			return result, nil
		}
		return result, apperrors.WrapRetryable(
			fmt.Errorf("existing label is not terminal: %s", result.ExistingJobStatus),
			apperrors.CodeStreamLoad,
			"stream load label still pending",
		).WithContext("existing_job_status", result.ExistingJobStatus)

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
func (c *StreamLoadClient) LoadJSON(ctx context.Context, table string, rows any, opts ...StreamLoadOption) (*StreamLoadResponse, error) {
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
