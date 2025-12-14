package test

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// MatomoRequest 表示一个 Matomo 跟踪请求
type MatomoRequest struct {
	// Core parameters
	SiteID     int
	VisitorID  string
	URL        string
	ActionName string

	// Time parameters
	Hour   int
	Minute int
	Second int

	// Plugin detection
	Cookie       int
	PDF          int
	Flash        int
	Java         int
	QuickTime    int
	RealPlayer   int
	Silverlight  int
	WindowsMedia int

	// Browser info
	Resolution      string
	AcceptLanguage  string
	UserAgent       string

	// Custom dimensions
	Dimension1 string
	Dimension2 string
	Dimension3 string
	Dimension4 string
	Dimension5 string

	// Other
	PageviewID string
	Referer    string
	UserID     string
}

// DefaultMatomoRequest 返回一个包含所有字段的默认请求
func DefaultMatomoRequest() *MatomoRequest {
	return &MatomoRequest{
		SiteID:         1,
		VisitorID:      "d494dfc5e68d42c7",
		URL:            "http://smart-campus.yunzhiyuan100.com.cn/",
		ActionName:     "首页",
		Hour:           11,
		Minute:         0,
		Second:         4,
		Cookie:         1,
		PDF:            1,
		Flash:          0,
		Java:           0,
		QuickTime:      0,
		RealPlayer:     0,
		Silverlight:    0,
		WindowsMedia:   0,
		Resolution:     "1728x1117",
		AcceptLanguage: "en-US,en;q=0.9,zh-HK;q=0.8,zh-CN;q=0.7,zh;q=0.6",
		UserAgent:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36",
		PageviewID:     "abc123",
		Referer:        "http://smart-campus.yunzhiyuan100.com.cn/",
	}
}

// ToURLValues 将请求转换为 URL 参数
func (r *MatomoRequest) ToURLValues() url.Values {
	params := url.Values{}

	// Core parameters
	params.Set("idsite", fmt.Sprintf("%d", r.SiteID))
	params.Set("rec", "1")
	params.Set("_id", r.VisitorID)

	if r.URL != "" {
		params.Set("url", r.URL)
	}
	if r.ActionName != "" {
		params.Set("action_name", r.ActionName)
	}

	// Time parameters
	if r.Hour >= 0 {
		params.Set("h", fmt.Sprintf("%d", r.Hour))
	}
	if r.Minute >= 0 {
		params.Set("m", fmt.Sprintf("%d", r.Minute))
	}
	if r.Second >= 0 {
		params.Set("s", fmt.Sprintf("%d", r.Second))
	}

	// Plugin detection
	if r.Cookie >= 0 {
		params.Set("cookie", fmt.Sprintf("%d", r.Cookie))
	}
	if r.PDF >= 0 {
		params.Set("pdf", fmt.Sprintf("%d", r.PDF))
	}
	if r.Flash >= 0 {
		params.Set("fla", fmt.Sprintf("%d", r.Flash))
	}
	if r.Java >= 0 {
		params.Set("java", fmt.Sprintf("%d", r.Java))
	}
	if r.QuickTime >= 0 {
		params.Set("qt", fmt.Sprintf("%d", r.QuickTime))
	}
	if r.RealPlayer >= 0 {
		params.Set("realp", fmt.Sprintf("%d", r.RealPlayer))
	}
	if r.Silverlight >= 0 {
		params.Set("ag", fmt.Sprintf("%d", r.Silverlight))
	}
	if r.WindowsMedia >= 0 {
		params.Set("wma", fmt.Sprintf("%d", r.WindowsMedia))
	}

	// Browser info
	if r.Resolution != "" {
		params.Set("res", r.Resolution)
	}

	// Custom dimensions
	if r.Dimension1 != "" {
		params.Set("dimension1", r.Dimension1)
	}
	if r.Dimension2 != "" {
		params.Set("dimension2", r.Dimension2)
	}
	if r.Dimension3 != "" {
		params.Set("dimension3", r.Dimension3)
	}
	if r.Dimension4 != "" {
		params.Set("dimension4", r.Dimension4)
	}
	if r.Dimension5 != "" {
		params.Set("dimension5", r.Dimension5)
	}

	// Other
	if r.PageviewID != "" {
		params.Set("pv_id", r.PageviewID)
	}
	if r.UserID != "" {
		params.Set("uid", r.UserID)
	}

	return params
}

// MatomoClient 用于发送测试请求到 Matomo 服务器
type MatomoClient struct {
	BaseURL string
	client  *http.Client
}

// NewMatomoClient 创建一个新的 Matomo 客户端
func NewMatomoClient(baseURL string) *MatomoClient {
	return &MatomoClient{
		BaseURL: baseURL,
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// SendRequest 发送跟踪请求
func (c *MatomoClient) SendRequest(t *testing.T, req *MatomoRequest) {
	params := req.ToURLValues()
	fullURL := fmt.Sprintf("%s/matomo.php?%s", c.BaseURL, params.Encode())

	httpReq, err := http.NewRequest("POST", fullURL, nil)
	require.NoError(t, err, "创建 HTTP 请求失败")

	// 设置 headers
	if req.AcceptLanguage != "" {
		httpReq.Header.Set("Accept-Language", req.AcceptLanguage)
	}
	if req.UserAgent != "" {
		httpReq.Header.Set("User-Agent", req.UserAgent)
	}
	if req.Referer != "" {
		httpReq.Header.Set("Referer", req.Referer)
	}

	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")

	// 发送请求
	resp, err := c.client.Do(httpReq)
	require.NoError(t, err, "发送 HTTP 请求失败")
	defer resp.Body.Close()

	require.Equal(t, http.StatusNoContent, resp.StatusCode,
		"期望状态码 204，实际 %d", resp.StatusCode)
}

// WaitForBatchProcessing 等待批处理完成
func WaitForBatchProcessing() {
	// 默认批处理间隔是 3 秒，等待 5 秒确保完成
	time.Sleep(5 * time.Second)
}

// TestScenario 表示一个测试场景
type TestScenario struct {
	Name        string
	Description string
	Requests    []*MatomoRequest
	WaitTime    time.Duration // 请求之间的等待时间
}

// NewVisitorFirstVisit 新访客首次访问场景
func NewVisitorFirstVisit() *TestScenario {
	return &TestScenario{
		Name:        "新访客首次访问",
		Description: "新访客第一次访问网站，发送单个请求",
		Requests: []*MatomoRequest{
			DefaultMatomoRequest(),
		},
	}
}

// SameVisitTwoPageviews 同一访问内浏览2个页面
func SameVisitTwoPageviews() *TestScenario {
	req1 := DefaultMatomoRequest()
	req1.URL = "http://example.com/page1"
	req1.ActionName = "Page 1"
	req1.PageviewID = "pv1abc"

	req2 := DefaultMatomoRequest()
	req2.URL = "http://example.com/page2"
	req2.ActionName = "Page 2"
	req2.PageviewID = "pv2def"

	return &TestScenario{
		Name:        "同一访问内浏览2个页面",
		Description: "同一访客在同一访问内浏览2个页面，间隔10秒",
		Requests:    []*MatomoRequest{req1, req2},
		WaitTime:    10 * time.Second,
	}
}

// ReturningVisitorNewVisit 回访访客新访问
func ReturningVisitorNewVisit() *TestScenario {
	req1 := DefaultMatomoRequest()

	req2 := DefaultMatomoRequest()
	req2.PageviewID = "pv2xyz"

	return &TestScenario{
		Name:        "回访访客新访问",
		Description: "同一访客在31分钟后再次访问（新访问）",
		Requests:    []*MatomoRequest{req1, req2},
		WaitTime:    31 * time.Minute, // 超过30分钟访问超时
	}
}

// CustomDimensionsScenario 自定义维度测试场景
func CustomDimensionsScenario() *TestScenario {
	req := DefaultMatomoRequest()
	req.Dimension1 = "custom_value_1"
	req.Dimension2 = "custom_value_2"
	req.Dimension3 = "custom_value_3"

	return &TestScenario{
		Name:        "自定义维度",
		Description: "测试自定义维度字段是否正确存储",
		Requests:    []*MatomoRequest{req},
	}
}

// LongBrowserLanguageScenario 长浏览器语言截断测试
func LongBrowserLanguageScenario() *TestScenario {
	req := DefaultMatomoRequest()
	req.AcceptLanguage = "en-US,en;q=0.9,zh-HK;q=0.8,zh-CN;q=0.7,zh;q=0.6,ja;q=0.5,fr;q=0.4"

	return &TestScenario{
		Name:        "长浏览器语言截断",
		Description: "测试长 Accept-Language 头是否正确截断为主要语言",
		Requests:    []*MatomoRequest{req},
	}
}

// RunScenario 执行测试场景
func RunScenario(t *testing.T, client *MatomoClient, scenario *TestScenario) {
	t.Logf("运行场景: %s - %s", scenario.Name, scenario.Description)

	for i, req := range scenario.Requests {
		t.Logf("  发送请求 %d/%d", i+1, len(scenario.Requests))
		client.SendRequest(t, req)

		// 等待指定时间（除了最后一个请求）
		if i < len(scenario.Requests)-1 && scenario.WaitTime > 0 {
			t.Logf("  等待 %s...", scenario.WaitTime)
			time.Sleep(scenario.WaitTime)
		}
	}

	// 等待批处理完成
	t.Log("  等待批处理完成...")
	WaitForBatchProcessing()
}
