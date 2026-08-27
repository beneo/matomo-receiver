//go:build integration
// +build integration

package starrocks

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/ingest"
	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/tracker"
	"github.com/redis/go-redis/v9"
)

const testSiteID = 99 // 使用独立的测试站点ID

// TestIntegration100Requests 模拟 100 条请求并验证数据库字段
func TestIntegration100Requests(t *testing.T) {
	ctx := context.Background()

	redisAddr := os.Getenv("REDIS_TEST_ADDR")
	if redisAddr == "" {
		t.Skip("REDIS_TEST_ADDR is required for destructive integration tests")
	}
	redisDB, err := strconv.Atoi(os.Getenv("REDIS_TEST_DB"))
	if err != nil || redisDB <= 0 {
		t.Fatalf("REDIS_TEST_DB must be a dedicated database greater than zero")
	}
	dsn := testDSN(t)

	t.Logf("🔧 Configuration:")
	t.Logf("  Redis: %s db=%d", redisAddr, redisDB)
	t.Log("  StarRocks: isolated STARROCKS_TEST_DSN")
	t.Log()

	// 1. 连接 Redis
	t.Log("📡 Connecting to Redis...")
	cacheClient, err := cache.NewRedisClient(cache.RedisConfig{
		Addr: redisAddr,
		DB:   redisDB,
	})
	if err != nil {
		t.Skipf("Redis not available: %v", err)
	}
	redisClient := cacheClient.Client()
	defer cacheClient.Close()
	t.Log("✅ Redis connected\n")

	// 2. 连接 StarRocks (使用 interpolateParams=true，配合 UNHEX() 处理二进制数据)
	t.Log("📡 Connecting to StarRocks...")
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("Failed to connect to StarRocks: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("isolated StarRocks is not available: %v", err)
	}
	t.Log("✅ StarRocks connected\n")

	// 3. 清理测试数据
	cleanupTestData(t, db, testSiteID)
	// 清理 Redis
	cleanupRedis(t, redisClient)

	// 4. 创建独立事实源和处理器
	siteTable, goalTable := setupIntegrationFacts(t, db)
	srv, batcher := setupTestServer(t, cacheClient, db, dsn, siteTable, goalTable)
	defer srv.Close()
	t.Cleanup(batcher.Close)

	// 5. 生成并发送 100 条请求
	t.Log("Generating and sending 100 requests...")
	gen := newRequestGenerator(testSiteID)
	requests := gen.Generate100Requests()
	client := &http.Client{}

	for i, req := range requests {
		httpReq, err := http.NewRequest("POST", srv.URL+"/matomo.php?"+req.query, nil)
		if err != nil {
			t.Fatalf("Request %d: failed to create request: %v", i, err)
		}
		// Set User-Agent header based on visitor
		httpReq.Header.Set("User-Agent", gen.getUserAgent(req.visitorIdx))
		httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, err := client.Do(httpReq)
		if err != nil {
			t.Fatalf("Request %d failed: %v", i, err)
		}
		resp.Body.Close()
		if resp.StatusCode != 204 && resp.StatusCode != 200 {
			t.Errorf("Request %d: expected 204 or 200, got %d", i, resp.StatusCode)
		}

		// 模拟用户行为间隔 - 每个请求后短暂等待以确保 Redis 保存完成
		time.Sleep(10 * time.Millisecond)
	}

	// 6. 停止接收并同步排空已接收事件，再查询 StarRocks。
	t.Log("Draining accepted asynchronous writes...")
	batcher.Close()
	assertIntegrationRowCount(t, db, "matomo_log_action", "", nil, 53)
	for _, expectation := range []struct {
		table string
		want  int
	}{
		{"matomo_log_visit", 15},
		{"matomo_log_link_visit_action", 90},
		{"matomo_log_conversion", 10},
		{"matomo_log_conversion_unique", 5},
		{"matomo_log_conversion_item", 10},
	} {
		assertIntegrationRowCount(t, db, expectation.table, "idsite = ?", []any{testSiteID}, expectation.want)
	}

	// 7. 验证数据并输出报告
	t.Log("\n=== 字段覆盖率报告 ===\n")
	verifyLogVisit(t, db, testSiteID)
	verifyLogLinkAction(t, db, testSiteID)
	verifyLogConversion(t, db, testSiteID)

	// 8. 输出所有数据样本
	printDataSamples(t, db, testSiteID)
}

// testRequest holds a request with its visitor info for UA matching
type testRequest struct {
	query      string
	visitorIdx int
}

// requestGenerator 生成测试请求
type requestGenerator struct {
	siteID   int64
	visitors []string
	rand     *rand.Rand
}

func newRequestGenerator(siteID int64) *requestGenerator {
	g := &requestGenerator{
		siteID: siteID,
		rand:   rand.New(rand.NewSource(time.Now().UnixNano())),
	}
	// 预生成 10 个访客 ID
	g.visitors = make([]string, 10)
	for i := range g.visitors {
		g.visitors[i] = fmt.Sprintf("%016x", g.rand.Uint64())
	}
	return g
}

// Generate100Requests 生成 100 条请求
func (g *requestGenerator) Generate100Requests() []testRequest {
	var requests []testRequest
	now := time.Now()

	// 50 条普通 pageview (5 个访客，每个 10 页)
	pages := []string{"首页", "产品列表", "产品详情", "购物车", "结算", "订单确认", "个人中心", "帮助中心", "关于我们", "联系我们"}
	urls := []string{
		"http://example.com/",
		"http://example.com/products",
		"http://example.com/product/123",
		"http://example.com/cart",
		"http://example.com/checkout",
		"http://example.com/order/confirm",
		"http://example.com/user",
		"http://example.com/help",
		"http://example.com/about",
		"http://example.com/contact",
	}

	for v := 0; v < 5; v++ {
		for p := 0; p < 10; p++ {
			t := now.Add(time.Duration(v*10+p) * time.Second)
			requests = append(requests, testRequest{
				query:      g.pageview(v, pages[p], urls[p], t, fmt.Sprintf("user_%d", v)),
				visitorIdx: v,
			})
		}
	}

	// 20 条新访客 pageview (访客 5-9，各 4 页)
	for v := 5; v < 10; v++ {
		for p := 0; p < 4; p++ {
			t := now.Add(time.Duration(50+(v-5)*4+p) * time.Second)
			requests = append(requests, testRequest{
				query:      g.pageview(v, pages[p%10], urls[p%10], t, ""),
				visitorIdx: v,
			})
		}
	}

	// 10 条事件追踪
	events := []struct{ cat, act, name string }{
		{"Button", "Click", "Submit"},
		{"Video", "Play", "Intro"},
		{"Form", "Submit", "Contact"},
		{"Link", "Click", "External"},
		{"Banner", "View", "Promo"},
	}
	for i := 0; i < 10; i++ {
		e := events[i%5]
		t := now.Add(time.Duration(70+i) * time.Second)
		requests = append(requests, testRequest{
			query:      g.event(i%5, e.cat, e.act, e.name, float64(i+1), t),
			visitorIdx: i % 5,
		})
	}

	// 5 条站内搜索
	searches := []string{"手机", "电脑", "耳机", "平板", "配件"}
	for i := 0; i < 5; i++ {
		t := now.Add(time.Duration(80+i) * time.Second)
		requests = append(requests, testRequest{
			query:      g.search(i%5, searches[i], "电子产品", 10+i*5, t),
			visitorIdx: i % 5,
		})
	}

	// 5 条目标转化
	for i := 0; i < 5; i++ {
		t := now.Add(time.Duration(85+i) * time.Second)
		requests = append(requests, testRequest{
			query:      g.goal(i%5, 1, float64(100+i*50), t),
			visitorIdx: i % 5,
		})
	}

	// 5 条电商订单
	for i := 0; i < 5; i++ {
		t := now.Add(time.Duration(90+i) * time.Second)
		orderID := fmt.Sprintf("ORD-%d", 1000+i)
		requests = append(requests, testRequest{
			query:      g.ecommerce(i%5, orderID, float64(500+i*100), t),
			visitorIdx: i % 5,
		})
	}

	// 3 条外链点击
	for i := 0; i < 3; i++ {
		t := now.Add(time.Duration(95+i) * time.Second)
		requests = append(requests, testRequest{
			query:      g.outlink(i%5, fmt.Sprintf("http://external-%d.com", i), t),
			visitorIdx: i % 5,
		})
	}

	// 2 条下载追踪
	for i := 0; i < 2; i++ {
		t := now.Add(time.Duration(98+i) * time.Second)
		requests = append(requests, testRequest{
			query:      g.download(i%5, fmt.Sprintf("http://example.com/file-%d.pdf", i), t),
			visitorIdx: i % 5,
		})
	}

	return requests
}

// User-Agent strings for different device types (used in tests)
var testUserAgents = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15",
	"Mozilla/5.0 (X11; Linux x86_64; rv:109.0) Gecko/20100101 Firefox/121.0",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1",
	"Mozilla/5.0 (Linux; Android 14; SM-S918B) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 Edg/120.0.0.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Linux; Android 13; Pixel 7 Pro) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:109.0) Gecko/20100101 Firefox/121.0",
}

func (g *requestGenerator) baseParams(visitorIdx int, t time.Time) url.Values {
	v := url.Values{}
	v.Set("idsite", strconv.FormatInt(g.siteID, 10))
	v.Set("rec", "1")
	v.Set("r", strconv.FormatInt(g.rand.Int63(), 10))
	v.Set("h", strconv.Itoa(t.Hour()))
	v.Set("m", strconv.Itoa(t.Minute()))
	v.Set("s", strconv.Itoa(t.Second()))
	v.Set("_id", g.visitors[visitorIdx%len(g.visitors)])
	v.Set("res", "1920x1080")
	v.Set("cookie", "1")
	v.Set("pdf", "1")
	v.Set("qt", "0")
	v.Set("realp", "0")
	v.Set("wma", "0")
	v.Set("fla", "0")
	v.Set("java", "0")
	v.Set("ag", "0")
	v.Set("pv_id", g.randomPvID())
	return v
}

// getUserAgent returns the User-Agent string for a given visitor
func (g *requestGenerator) getUserAgent(visitorIdx int) string {
	return testUserAgents[visitorIdx%len(testUserAgents)]
}

func (g *requestGenerator) pageview(visitorIdx int, actionName, pageURL string, t time.Time, userID string) string {
	v := g.baseParams(visitorIdx, t)
	v.Set("action_name", actionName)
	v.Set("url", pageURL)
	if userID != "" {
		v.Set("uid", userID)
	}
	return v.Encode()
}

func (g *requestGenerator) event(visitorIdx int, category, action, name string, value float64, t time.Time) string {
	v := g.baseParams(visitorIdx, t)
	v.Set("e_c", category)
	v.Set("e_a", action)
	v.Set("e_n", name)
	v.Set("e_v", strconv.FormatFloat(value, 'f', 2, 64))
	v.Set("url", "http://example.com/events")
	return v.Encode()
}

func (g *requestGenerator) search(visitorIdx int, keyword, category string, count int, t time.Time) string {
	v := g.baseParams(visitorIdx, t)
	v.Set("search", keyword)
	v.Set("search_cat", category)
	v.Set("search_count", strconv.Itoa(count))
	v.Set("url", "http://example.com/search?q="+url.QueryEscape(keyword))
	return v.Encode()
}

func (g *requestGenerator) goal(visitorIdx int, goalID int, revenue float64, t time.Time) string {
	v := g.baseParams(visitorIdx, t)
	v.Set("idgoal", strconv.Itoa(goalID))
	v.Set("revenue", strconv.FormatFloat(revenue, 'f', 2, 64))
	v.Set("url", "http://example.com/thank-you")
	v.Set("action_name", "感谢页面")
	return v.Encode()
}

func (g *requestGenerator) ecommerce(visitorIdx int, orderID string, total float64, t time.Time) string {
	v := g.baseParams(visitorIdx, t)
	v.Set("idgoal", "0") // ecommerce order
	v.Set("ec_id", orderID)
	v.Set("revenue", strconv.FormatFloat(total, 'f', 2, 64))
	v.Set("ec_st", strconv.FormatFloat(total*0.9, 'f', 2, 64))
	v.Set("ec_tx", strconv.FormatFloat(total*0.1, 'f', 2, 64))
	v.Set("ec_sh", "10.00")
	// ec_items: [[sku, name, category, price, quantity]]
	v.Set("ec_items", `[["SKU001","商品A","电子产品",100,2],["SKU002","商品B","配件",50,1]]`)
	v.Set("url", "http://example.com/order/"+orderID)
	v.Set("action_name", "订单完成")
	return v.Encode()
}

func (g *requestGenerator) outlink(visitorIdx int, linkURL string, t time.Time) string {
	v := g.baseParams(visitorIdx, t)
	v.Set("link", linkURL)
	v.Set("url", "http://example.com/page")
	return v.Encode()
}

func (g *requestGenerator) download(visitorIdx int, downloadURL string, t time.Time) string {
	v := g.baseParams(visitorIdx, t)
	v.Set("download", downloadURL)
	v.Set("url", "http://example.com/downloads")
	return v.Encode()
}

func (g *requestGenerator) randomPvID() string {
	const chars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 6)
	for i := range b {
		b[i] = chars[g.rand.Intn(len(chars))]
	}
	return string(b)
}

// setupTestServer 创建测试服务器 - ALL FEATURES ENABLED
func setupTestServer(
	t *testing.T,
	cacheClient *cache.RedisClient,
	db *sql.DB,
	dsn string,
	siteTable string,
	goalTable string,
) (*httptest.Server, *ingest.Batcher) {
	t.Log("🏗️  Setting up full-featured tracker (ALL features enabled)...")

	// 创建 action cache
	actionCache := cache.NewActionCache(cacheClient, 24*time.Hour)

	// 创建 visitor profile store
	visitorProfileStore := cache.NewVisitorProfileStore(cacheClient)

	// 创建 visit state store
	visitStore := cache.NewVisitStateStore(cacheClient, 30*time.Minute, visitorProfileStore)

	// 创建 visitor count store
	visitorCountStore := cache.NewVisitorCountStore(cacheClient, 0)

	// 创建 token auth cache
	tokenCache := cache.NewTokenAuthCache(cacheClient, 10*time.Minute)

	// 创建 site cache store
	siteCacheStore := cache.NewSiteCacheStore(cacheClient, 5*time.Minute)
	siteFactSource, err := tracker.NewSQLSiteFactSource(db, siteTable)
	if err != nil {
		t.Fatalf("create site fact source: %v", err)
	}
	goalFactSource, err := tracker.NewSQLGoalFactSource(db, goalTable)
	if err != nil {
		t.Fatalf("create goal fact source: %v", err)
	}
	siteCache := tracker.NewSiteCacheWithFactSources(siteCacheStore, siteFactSource, goalFactSource)
	orderFactSource, err := tracker.NewSQLOrderFactSource(db, "matomo_log_conversion_unique")
	if err != nil {
		t.Fatalf("create order fact source: %v", err)
	}

	// 创建 StarRocks client
	srClient := &Client{db: db}
	actionFactSource, err := NewSQLActionFactSource(db, "matomo_log_action")
	if err != nil {
		t.Fatalf("create action fact source: %v", err)
	}
	actionCache.SetFactSource(actionFactSource)

	// 创建 multi-table sink with conversion support
	sink := NewMultiTableSinkWithConversions(
		srClient,
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		visitorProfileStore,
	)
	sink.SetMatomoSalt("test_salt_integration_100")
	sink.SetGoalProvider(siteCache)
	ecommerceCartSource, err := NewSQLEcommerceCartFactSource(
		db,
		"matomo_log_conversion",
		"matomo_log_conversion_item",
	)
	if err != nil {
		t.Fatalf("create ecommerce cart fact source: %v", err)
	}
	sink.SetEcommerceCartFactSource(ecommerceCartSource)
	orderGuard := tracker.NewOrderGuard(orderFactSource)
	sink.SetOrderGuard(orderGuard)

	parsedDSN, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse isolated StarRocks DSN: %v", err)
	}
	feHTTP := os.Getenv("STARROCKS_TEST_FE_HTTP")
	if feHTTP == "" {
		t.Fatal("STARROCKS_TEST_FE_HTTP is required when STARROCKS_TEST_DSN is set")
	}
	streamClient := NewStreamLoadClient(StreamLoadConfig{
		FEAddr:                 feHTTP,
		DB:                     parsedDSN.DBName,
		User:                   parsedDSN.User,
		Password:               parsedDSN.Passwd,
		Timeout:                30 * time.Second,
		StrictMode:             true,
		MaxFilterRatio:         0,
		RetryBackoffMs:         10,
		DisableInternalRetries: true,
	})
	t.Cleanup(func() { _ = streamClient.Close() })
	sink.SetStreamLoadClient(streamClient)

	// 创建 batcher，使用小批量以便测试
	batcher := ingest.NewBatcher(sink, 10, 500*time.Millisecond, 1000, 5*time.Second)
	batcher.Start()

	// ✅ 创建 DeviceDetector with brand detection
	deviceDetector, err := tracker.NewDeviceDetector("")
	if err != nil {
		t.Fatalf("Failed to create DeviceDetector: %v", err)
	}
	t.Log("  ✅ DeviceDetector (uasurfer + slipros/devicedetector)")

	// ✅ 创建 GeoIP lookup
	var geoIP tracker.GeoIPLookup
	geoipPath := "../../data/GeoLite2-City.mmdb"
	geoIP, err = tracker.NewGeoIPLookup(geoipPath)
	if err != nil {
		t.Logf("  ⚠️  GeoIP disabled: %v", err)
	} else {
		t.Log("  ✅ GeoIP enabled")
	}

	// ✅ 创建 Referrer parser
	referrerParser, err := tracker.NewReferrerParser()
	if err != nil {
		t.Logf("  ⚠️  Referrer parser disabled: %v", err)
	} else {
		t.Log("  ✅ Referrer parser enabled")
	}

	// ✅ 创建 tracker - ALL FEATURES ENABLED
	trk := tracker.New(tracker.Config{
		Batcher:          batcher,
		DefaultSendImage: false,
		BacktrackWindow:  4 * time.Hour,

		// ✅ Enable ALL core features
		EnableVisitManager: true,
		EnableAuth:         true,
		EnableGoals:        true,
		EnableExclusions:   true,

		// Security settings (relaxed for testing)
		RequireAuthForIP:   false,
		RequireAuthForTime: false,

		// IP processing
		IPConfig: &tracker.IPConfig{
			TrustedProxies:      []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"},
			EnableAnonymization: false,
		},

		// URL normalization
		URLConfig: &tracker.URLConfig{
			ExcludeParams: []string{"utm_source", "utm_medium", "utm_campaign"},
			KeepFragment:  false,
		},

		// Wire up all implementations
		VisitManager: tracker.NewVisitManager(tracker.VisitConfig{
			VisitStateStore:   visitStore,
			VisitorCountStore: visitorCountStore,
			VisitTimeout:      30 * time.Minute,
			MatomoSalt:        "test_salt_integration_100",
		}),
		Authenticator:    tracker.NewAuthenticator(tracker.AuthConfig{TokenCache: tokenCache, AllowAnonymous: true}),
		ExclusionChecker: tracker.NewExclusionChecker(),
		GoalManager:      tracker.NewGoalManager(tracker.GoalManagerConfig{SiteCache: siteCache}),
		SiteCache:        siteCache,
		OrderGuard:       orderGuard,

		// Data enrichment
		DeviceDetector: deviceDetector,
		GeoIPLookup:    geoIP,
		ReferrerParser: referrerParser,
	})

	t.Log("  ✅ VisitManager (with visitor_count_visits)")
	t.Log("  ✅ Authenticator (token validation, anonymous allowed)")
	t.Log("  ✅ ExclusionChecker (IP/UA/Bot filtering)")
	t.Log("  ✅ GoalManager (goal conversions)")
	t.Log("✅ Full-featured tracker initialized\n")

	// 创建简单的 HTTP handler
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		// 构建 RequestMeta
		headers := make(map[string]string)
		for k, v := range r.Header {
			if len(v) > 0 {
				headers[k] = v[0]
			}
		}

		// 解析查询参数
		queryParams := r.URL.Query()

		// 如果是 POST，也解析 body
		if r.Method == "POST" {
			body, _ := io.ReadAll(r.Body)
			r.Body.Close()
			if len(body) > 0 {
				postValues, _ := url.ParseQuery(string(body))
				for k, v := range postValues {
					for _, val := range v {
						queryParams.Add(k, val)
					}
				}
			}
		}

		// Extract IP from RemoteAddr (which is IP:port format from httptest)
		// Use the same pattern as Hertz's ClientIP()
		remoteIP := r.RemoteAddr
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
			remoteIP = host
		}

		req := &tracker.RequestMeta{
			Method:      r.Method,
			Headers:     headers,
			QueryParams: queryParams,
			RemoteIP:    remoteIP,
			ReceivedAt:  time.Now(),
		}

		resp, err := trk.Handle(ctx, req)
		if err != nil {
			w.WriteHeader(500)
			return
		}

		for k, v := range resp.Headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(resp.StatusCode)
		if len(resp.Body) > 0 {
			w.Write(resp.Body)
		}
	})

	srv := httptest.NewServer(handler)

	// Return batcher so caller can close it before Redis
	return srv, batcher
}

func setupIntegrationFacts(t *testing.T, db *sql.DB) (string, string) {
	t.Helper()
	suffix := time.Now().UnixNano()
	siteTable := fmt.Sprintf("matomo_site_integration_100_%d", suffix)
	goalTable := fmt.Sprintf("matomo_goal_integration_100_%d", suffix)
	createStatements := []string{
		fmt.Sprintf(`CREATE TABLE %s (
idsite BIGINT NOT NULL,
name VARCHAR(90) NOT NULL,
main_url VARCHAR(255) NOT NULL,
timezone VARCHAR(50) NOT NULL,
excluded_ips STRING NOT NULL,
excluded_user_agents STRING NOT NULL,
excluded_parameters STRING NOT NULL,
sitesearch TINYINT NOT NULL,
sitesearch_keyword_parameters STRING NOT NULL
) ENGINE=OLAP
DUPLICATE KEY(idsite)
DISTRIBUTED BY HASH(idsite) BUCKETS 1
PROPERTIES ("replication_num"="1")`, siteTable),
		fmt.Sprintf(`CREATE TABLE %s (
idsite BIGINT NOT NULL,
idgoal INT NOT NULL,
name VARCHAR(50) NOT NULL,
description VARCHAR(255) NOT NULL,
match_attribute VARCHAR(20) NOT NULL,
pattern_type VARCHAR(25) NOT NULL,
pattern VARCHAR(255) NOT NULL,
case_sensitive TINYINT NOT NULL,
allow_multiple TINYINT NOT NULL,
revenue DOUBLE NOT NULL,
event_value_as_revenue TINYINT NOT NULL,
deleted TINYINT NOT NULL
) ENGINE=OLAP
DUPLICATE KEY(idsite,idgoal)
DISTRIBUTED BY HASH(idsite) BUCKETS 1
PROPERTIES ("replication_num"="1")`, goalTable),
	}
	for _, statement := range createStatements {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("create isolated intake fact table: %v", err)
		}
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, table := range []string{goalTable, siteTable} {
			if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
				t.Errorf("drop isolated intake fact table %s: %v", table, err)
			}
		}
	})
	if _, err := db.ExecContext(
		t.Context(),
		"INSERT INTO "+siteTable+" VALUES (99,'integration','https://example.com','UTC','','','',1,'q,query')",
	); err != nil {
		t.Fatalf("insert isolated site fact: %v", err)
	}
	if _, err := db.ExecContext(
		t.Context(),
		"INSERT INTO "+goalTable+" VALUES (99,1,'manual','integration manual goal','manually','contains','',0,1,0,0,0)",
	); err != nil {
		t.Fatalf("insert isolated goal fact: %v", err)
	}
	return siteTable, goalTable
}

// convertToModelEvents 转换事件类型
func convertToModelEvents(events []any) []model.Event {
	result := make([]model.Event, 0, len(events))
	for _, e := range events {
		if evt, ok := e.(model.Event); ok {
			result = append(result, evt)
		}
	}
	return result
}

func cleanupTestData(t *testing.T, db *sql.DB, siteID int64) {
	// Tables with idsite column
	tablesWithSite := []string{"matomo_log_visit", "matomo_log_link_visit_action", "matomo_log_conversion", "matomo_log_conversion_unique", "matomo_log_conversion_item"}
	for _, table := range tablesWithSite {
		_, err := db.Exec(fmt.Sprintf("DELETE FROM %s WHERE idsite = %d", table, siteID))
		if err != nil {
			t.Logf("Warning: cleanup %s failed: %v", table, err)
		}
	}
	// matomo_log_action has no idsite column, truncate it
	_, err := db.Exec("TRUNCATE TABLE matomo_log_action")
	if err != nil {
		t.Logf("Warning: cleanup matomo_log_action failed: %v", err)
	}
}

func cleanupRedis(t *testing.T, client *redis.Client) {
	if err := client.FlushDB(t.Context()).Err(); err != nil {
		t.Fatalf("flush isolated Redis test database: %v", err)
	}
}

func assertIntegrationRowCount(
	t *testing.T,
	db *sql.DB,
	table string,
	where string,
	args []any,
	want int,
) {
	t.Helper()
	query := "SELECT COUNT(*) FROM " + table
	if where != "" {
		query += " WHERE " + where
	}
	var got int
	if err := db.QueryRowContext(t.Context(), query, args...).Scan(&got); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	if got != want {
		t.Fatalf("%s row count = %d, want %d", table, got, want)
	}
}

func verifyLogVisit(t *testing.T, db *sql.DB, siteID int64) {
	query := `SELECT
		COUNT(*) as total,
		COALESCE(SUM(CASE WHEN user_id IS NOT NULL AND user_id != '' THEN 1 ELSE 0 END), 0) as user_id_filled,
		COALESCE(SUM(CASE WHEN config_resolution IS NOT NULL AND config_resolution != '' THEN 1 ELSE 0 END), 0) as resolution_filled,
		COALESCE(SUM(CASE WHEN visitor_returning IS NOT NULL THEN 1 ELSE 0 END), 0) as returning_filled,
		COALESCE(SUM(CASE WHEN referer_type IS NOT NULL THEN 1 ELSE 0 END), 0) as referer_type_filled,
		COALESCE(SUM(CASE WHEN config_browser_name IS NOT NULL AND config_browser_name != '' THEN 1 ELSE 0 END), 0) as browser_filled,
		COALESCE(SUM(CASE WHEN config_os IS NOT NULL AND config_os != '' THEN 1 ELSE 0 END), 0) as os_filled,
		COALESCE(SUM(CASE WHEN config_device_type IS NOT NULL THEN 1 ELSE 0 END), 0) as device_type_filled,
		COALESCE(SUM(CASE WHEN visit_entry_idaction_url IS NOT NULL THEN 1 ELSE 0 END), 0) as entry_url_filled,
		COALESCE(SUM(CASE WHEN visit_exit_idaction_url IS NOT NULL THEN 1 ELSE 0 END), 0) as exit_url_filled,
		COALESCE(SUM(CASE WHEN visitor_count_visits > 0 THEN 1 ELSE 0 END), 0) as count_visits_filled,
		COALESCE(SUM(CASE WHEN visit_total_time >= 0 THEN 1 ELSE 0 END), 0) as total_time_filled,
		COALESCE(SUM(CASE WHEN visit_total_actions > 0 THEN 1 ELSE 0 END), 0) as total_actions_filled
	FROM matomo_log_visit WHERE idsite = ?`

	var total, userID, resolution, returning, refererType, browser, os, deviceType int
	var entryURL, exitURL, countVisits, totalTime, totalActions int
	err := db.QueryRow(query, siteID).Scan(
		&total, &userID, &resolution, &returning, &refererType,
		&browser, &os, &deviceType, &entryURL, &exitURL,
		&countVisits, &totalTime, &totalActions,
	)
	if err != nil {
		t.Fatalf("matomo_log_visit query failed: %v", err)
	}

	t.Logf("matomo_log_visit (共 %d 条):", total)
	printField(t, "user_id", userID, total)
	printField(t, "config_resolution", resolution, total)
	printField(t, "visitor_returning", returning, total)
	printField(t, "referer_type", refererType, total)
	printField(t, "config_browser_name", browser, total)
	printField(t, "config_os", os, total)
	printField(t, "config_device_type", deviceType, total)
	printField(t, "visit_entry_idaction_url", entryURL, total)
	printField(t, "visit_exit_idaction_url", exitURL, total)
	printField(t, "visitor_count_visits", countVisits, total)
	printField(t, "visit_total_time", totalTime, total)
	printField(t, "visit_total_actions", totalActions, total)
	t.Log("")
}

func verifyLogLinkAction(t *testing.T, db *sql.DB, siteID int64) {
	query := `SELECT
		COUNT(*) as total,
		COALESCE(SUM(CASE WHEN idaction_url IS NOT NULL THEN 1 ELSE 0 END), 0) as url_filled,
		COALESCE(SUM(CASE WHEN idaction_name IS NOT NULL THEN 1 ELSE 0 END), 0) as name_filled,
		COALESCE(SUM(CASE WHEN time_spent IS NOT NULL THEN 1 ELSE 0 END), 0) as time_spent_filled,
		COALESCE(SUM(CASE WHEN time_spent_ref_action IS NOT NULL THEN 1 ELSE 0 END), 0) as time_spent_ref_filled,
		COALESCE(SUM(CASE WHEN pageview_position IS NOT NULL THEN 1 ELSE 0 END), 0) as pageview_pos_filled,
		COALESCE(SUM(CASE WHEN idaction_event_category IS NOT NULL THEN 1 ELSE 0 END), 0) as event_cat_filled,
		COALESCE(SUM(CASE WHEN idaction_event_action IS NOT NULL THEN 1 ELSE 0 END), 0) as event_act_filled,
		COALESCE(SUM(CASE WHEN custom_float IS NOT NULL THEN 1 ELSE 0 END), 0) as custom_float_filled,
		COALESCE(SUM(CASE WHEN search_cat IS NOT NULL AND search_cat != '' THEN 1 ELSE 0 END), 0) as search_cat_filled
	FROM matomo_log_link_visit_action WHERE idsite = ?`

	var total, urlFilled, nameFilled, timeSpent, timeSpentRef, pageviewPos int
	var eventCat, eventAct, customFloat, searchCat int
	err := db.QueryRow(query, siteID).Scan(
		&total, &urlFilled, &nameFilled, &timeSpent, &timeSpentRef, &pageviewPos,
		&eventCat, &eventAct, &customFloat, &searchCat,
	)
	if err != nil {
		t.Fatalf("matomo_log_link_visit_action query failed: %v", err)
	}

	t.Logf("matomo_log_link_visit_action (共 %d 条):", total)
	printField(t, "idaction_url", urlFilled, total)
	printField(t, "idaction_name", nameFilled, total)
	printField(t, "time_spent", timeSpent, total)
	printField(t, "time_spent_ref_action", timeSpentRef, total)
	printField(t, "pageview_position", pageviewPos, total)
	printField(t, "idaction_event_category", eventCat, total)
	printField(t, "idaction_event_action", eventAct, total)
	printField(t, "custom_float (e_v)", customFloat, total)
	printField(t, "search_cat", searchCat, total)
	t.Log("")
}

func verifyLogConversion(t *testing.T, db *sql.DB, siteID int64) {
	query := `SELECT
		COUNT(*) as total,
		COALESCE(SUM(CASE WHEN idaction_url IS NOT NULL THEN 1 ELSE 0 END), 0) as action_url_filled,
		COALESCE(SUM(CASE WHEN idlink_va IS NOT NULL THEN 1 ELSE 0 END), 0) as link_va_filled,
		COALESCE(SUM(CASE WHEN visitor_returning IS NOT NULL THEN 1 ELSE 0 END), 0) as returning_filled,
		COALESCE(SUM(CASE WHEN referer_type IS NOT NULL THEN 1 ELSE 0 END), 0) as referer_type_filled,
		COALESCE(SUM(CASE WHEN revenue IS NOT NULL THEN 1 ELSE 0 END), 0) as revenue_filled,
		COALESCE(SUM(CASE WHEN idorder IS NOT NULL AND idorder != '' THEN 1 ELSE 0 END), 0) as order_id_filled
	FROM matomo_log_conversion WHERE idsite = ?`

	var total, actionURL, linkVA, returning, refererType, revenue, orderID int
	err := db.QueryRow(query, siteID).Scan(
		&total, &actionURL, &linkVA, &returning, &refererType, &revenue, &orderID,
	)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			t.Log("matomo_log_conversion (共 0 条): 无转化数据")
			return
		}
		t.Fatalf("matomo_log_conversion query failed: %v", err)
	}

	t.Logf("matomo_log_conversion (共 %d 条):", total)
	if total > 0 {
		printField(t, "idaction_url", actionURL, total)
		printField(t, "idlink_va", linkVA, total)
		printField(t, "visitor_returning", returning, total)
		printField(t, "referer_type", refererType, total)
		printField(t, "revenue", revenue, total)
		printField(t, "idorder", orderID, total)
	}
	t.Log("")
}

func printField(t *testing.T, name string, filled, total int) {
	pct := 0.0
	if total > 0 {
		pct = float64(filled) / float64(total) * 100
	}
	status := "✓"
	if pct < 100 && pct > 0 {
		status = "⚠"
	} else if pct == 0 {
		status = "✗"
	}
	t.Logf("  %s %-25s: %d/%d (%.0f%%)", status, name, filled, total, pct)
}

func printDataSamples(t *testing.T, db *sql.DB, siteID int64) {
	t.Log("\n=== 数据样本 ===\n")

	// matomo_log_visit 样本
	rows, err := db.Query(`SELECT idvisit, user_id, config_resolution, visitor_returning,
		visit_total_actions, visit_total_time, config_browser_name, config_os
		FROM matomo_log_visit WHERE idsite = ? LIMIT 3`, siteID)
	if err == nil {
		defer rows.Close()
		t.Log("matomo_log_visit 样本:")
		for rows.Next() {
			var idvisit int64
			var userID, resolution, browser, os sql.NullString
			var returning sql.NullInt64
			var actions, totalTime sql.NullInt64
			rows.Scan(&idvisit, &userID, &resolution, &returning, &actions, &totalTime, &browser, &os)
			t.Logf("  idvisit=%d user_id=%v res=%v returning=%v actions=%v time=%v browser=%v os=%v",
				idvisit, userID.String, resolution.String, returning.Int64, actions.Int64, totalTime.Int64, browser.String, os.String)
		}
	}
	t.Log("")

	// matomo_log_link_visit_action 样本
	rows2, err := db.Query(`SELECT idlink_va, idaction_url, idaction_name, time_spent, time_spent_ref_action, pageview_position
		FROM matomo_log_link_visit_action WHERE idsite = ? LIMIT 5`, siteID)
	if err == nil {
		defer rows2.Close()
		t.Log("matomo_log_link_visit_action 样本:")
		for rows2.Next() {
			var idlinkVA int64
			var actionURL, actionName, timeSpent, timeSpentRef, pageviewPos sql.NullInt64
			rows2.Scan(&idlinkVA, &actionURL, &actionName, &timeSpent, &timeSpentRef, &pageviewPos)
			t.Logf("  idlink_va=%d url=%v name=%v time_spent=%v time_spent_ref=%v pos=%v",
				idlinkVA, actionURL.Int64, actionName.Int64, timeSpent.Int64, timeSpentRef.Int64, pageviewPos.Int64)
		}
	}
}
