//go:build integration

package test

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/go-redis/redis/v8"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 集成测试配置
type IntegrationTestConfig struct {
	StarRocksDSN string
	RedisAddr    string
	ServerURL    string
}

// 测试数据库连接
type TestDB struct {
	db     *sql.DB
	redis  *redis.Client
	dbName string
}

func setupTestDB(t *testing.T) *TestDB {
	t.Helper()

	dsn := os.Getenv("STARROCKS_TEST_DSN")
	if dsn == "" {
		t.Skip("STARROCKS_TEST_DSN is required for destructive integration tests")
	}
	dsnCfg, err := mysql.ParseDSN(dsn)
	require.NoError(t, err, "解析 STARROCKS_TEST_DSN 失败")
	if !strings.HasPrefix(dsnCfg.DBName, "matomo_receiver_test_") {
		t.Fatalf("STARROCKS_TEST_DSN database must start with matomo_receiver_test_, got %q", dsnCfg.DBName)
	}

	redisAddr := os.Getenv("REDIS_TEST_ADDR")
	redisDBText := os.Getenv("REDIS_TEST_DB")
	if redisAddr == "" || redisDBText == "" {
		t.Skip("REDIS_TEST_ADDR and a non-zero REDIS_TEST_DB are required")
	}
	redisDB, err := strconv.Atoi(redisDBText)
	require.NoError(t, err, "解析 REDIS_TEST_DB 失败")
	if redisDB <= 0 {
		t.Fatalf("REDIS_TEST_DB must be greater than zero, got %d", redisDB)
	}

	// StarRocks 连接
	db, err := sql.Open("mysql", dsn)
	require.NoError(t, err, "连接 StarRocks 失败")

	err = db.PingContext(t.Context())
	require.NoError(t, err, "StarRocks ping 失败")

	// Redis 连接
	rdb := redis.NewClient(&redis.Options{
		Addr: redisAddr,
		DB:   redisDB,
	})

	err = rdb.Ping(t.Context()).Err()
	require.NoError(t, err, "Redis ping 失败")

	return &TestDB{
		db:     db,
		redis:  rdb,
		dbName: dsnCfg.DBName,
	}
}

func (tdb *TestDB) cleanup(t *testing.T) {
	t.Helper()
	// 清空 Redis
	err := tdb.redis.FlushDB(t.Context()).Err()
	require.NoError(t, err, "清空 Redis 失败")

	// 清空 StarRocks 表
	tables := []string{"matomo_log_visit", "matomo_log_action", "matomo_log_link_visit_action", "matomo_log_conversion"}
	for _, table := range tables {
		_, err := tdb.db.ExecContext(t.Context(), "TRUNCATE TABLE "+tdb.table(table))
		require.NoError(t, err, "清空表 %s 失败", table)
	}
}

func (tdb *TestDB) table(name string) string {
	return fmt.Sprintf("`%s`.`%s`", tdb.dbName, name)
}

func testServerURL(t *testing.T) string {
	t.Helper()
	serverURL := os.Getenv("MATOMO_RECEIVER_TEST_SERVER_URL")
	if serverURL == "" {
		t.Skip("MATOMO_RECEIVER_TEST_SERVER_URL is required and must use the same isolated stores")
	}
	return serverURL
}

func (tdb *TestDB) close() {
	if tdb.db != nil {
		tdb.db.Close()
	}
	if tdb.redis != nil {
		tdb.redis.Close()
	}
}

// VisitRow 表示 log_visit 表的一行数据
type VisitRow struct {
	IDVisit                int64
	VisitorLocaltime       string
	ConfigCookie           int
	ConfigPDF              int
	ConfigFlash            int
	ConfigJava             int
	ConfigQuickTime        int
	ConfigRealPlayer       int
	ConfigSilverlight      int
	ConfigWindowsMedia     int
	VisitEntryActionURL    sql.NullInt64
	VisitEntryActionName   sql.NullInt64
	VisitExitActionURL     sql.NullInt64
	VisitExitActionName    sql.NullInt64
	VisitTotalActions      int
	VisitTotalInteractions int
	LocationBrowserLang    string
	VisitorCountVisits     int
	VisitorReturning       int
	CustomDimension1       sql.NullString
	CustomDimension2       sql.NullString
	CustomDimension3       sql.NullString
	CustomDimension4       sql.NullString
	CustomDimension5       sql.NullString
}

// ActionRow 表示 log_action 表的一行数据
type ActionRow struct {
	IDAction  int64
	Name      string
	Hash      int64
	Type      int
	URLPrefix sql.NullInt64
}

// LinkVisitActionRow 表示 log_link_visit_action 表的一行数据
type LinkVisitActionRow struct {
	IDLinkVA         int64
	IDVisit          int64
	IDActionURL      sql.NullInt64
	IDActionName     sql.NullInt64
	PageviewPosition sql.NullInt64
	TimeSpent        sql.NullInt64
}

// 查询 log_visit 表（按 idvisit 查询）
func (tdb *TestDB) queryVisit(t *testing.T, idVisit int64) *VisitRow {
	query := fmt.Sprintf(`
		SELECT
			idvisit,
			visitor_localtime,
			config_cookie, config_pdf, config_flash, config_java,
			config_quicktime, config_realplayer, config_silverlight, config_windowsmedia,
			visit_entry_idaction_url, visit_entry_idaction_name,
			visit_exit_idaction_url, visit_exit_idaction_name,
			visit_total_actions, visit_total_interactions,
			location_browser_lang,
			visitor_count_visits, visitor_returning,
			custom_dimension_1, custom_dimension_2, custom_dimension_3,
			custom_dimension_4, custom_dimension_5
		FROM %s
		WHERE idvisit = ?
	`, tdb.table("matomo_log_visit"))

	var v VisitRow
	err := tdb.db.QueryRow(query, idVisit).Scan(
		&v.IDVisit,
		&v.VisitorLocaltime,
		&v.ConfigCookie, &v.ConfigPDF, &v.ConfigFlash, &v.ConfigJava,
		&v.ConfigQuickTime, &v.ConfigRealPlayer, &v.ConfigSilverlight, &v.ConfigWindowsMedia,
		&v.VisitEntryActionURL, &v.VisitEntryActionName,
		&v.VisitExitActionURL, &v.VisitExitActionName,
		&v.VisitTotalActions, &v.VisitTotalInteractions,
		&v.LocationBrowserLang,
		&v.VisitorCountVisits, &v.VisitorReturning,
		&v.CustomDimension1, &v.CustomDimension2, &v.CustomDimension3,
		&v.CustomDimension4, &v.CustomDimension5,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	require.NoError(t, err, "查询 log_visit 失败")
	return &v
}

// 查询最新的 visit 记录（按 visit_first_action_time 降序）
func (tdb *TestDB) queryLatestVisit(t *testing.T) *VisitRow {
	query := fmt.Sprintf(`
		SELECT
			idvisit,
			visitor_localtime,
			config_cookie, config_pdf, config_flash, config_java,
			config_quicktime, config_realplayer, config_silverlight, config_windowsmedia,
			visit_entry_idaction_url, visit_entry_idaction_name,
			visit_exit_idaction_url, visit_exit_idaction_name,
			visit_total_actions, visit_total_interactions,
			location_browser_lang,
			visitor_count_visits, visitor_returning,
			custom_dimension_1, custom_dimension_2, custom_dimension_3,
			custom_dimension_4, custom_dimension_5
		FROM %s
		ORDER BY visit_first_action_time DESC
		LIMIT 1
	`, tdb.table("matomo_log_visit"))

	var v VisitRow
	err := tdb.db.QueryRow(query).Scan(
		&v.IDVisit,
		&v.VisitorLocaltime,
		&v.ConfigCookie, &v.ConfigPDF, &v.ConfigFlash, &v.ConfigJava,
		&v.ConfigQuickTime, &v.ConfigRealPlayer, &v.ConfigSilverlight, &v.ConfigWindowsMedia,
		&v.VisitEntryActionURL, &v.VisitEntryActionName,
		&v.VisitExitActionURL, &v.VisitExitActionName,
		&v.VisitTotalActions, &v.VisitTotalInteractions,
		&v.LocationBrowserLang,
		&v.VisitorCountVisits, &v.VisitorReturning,
		&v.CustomDimension1, &v.CustomDimension2, &v.CustomDimension3,
		&v.CustomDimension4, &v.CustomDimension5,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	require.NoError(t, err, "查询最新 log_visit 失败")
	return &v
}

// 查询所有 log_action 记录
func (tdb *TestDB) queryAllActions(t *testing.T) []ActionRow {
	query := "SELECT idaction, name, hash, type, url_prefix FROM " + tdb.table("matomo_log_action")

	rows, err := tdb.db.Query(query)
	require.NoError(t, err, "查询 log_action 失败")
	defer rows.Close()

	var actions []ActionRow
	for rows.Next() {
		var a ActionRow
		err := rows.Scan(&a.IDAction, &a.Name, &a.Hash, &a.Type, &a.URLPrefix)
		require.NoError(t, err, "扫描 log_action 行失败")
		actions = append(actions, a)
	}

	return actions
}

// 查询 log_link_visit_action 记录
func (tdb *TestDB) queryLinks(t *testing.T, idVisit int64) []LinkVisitActionRow {
	query := fmt.Sprintf(`
		SELECT idlink_va, idvisit, idaction_url, idaction_name,
		       pageview_position, time_spent
		FROM %s
		WHERE idvisit = ?
		ORDER BY server_time
	`, tdb.table("matomo_log_link_visit_action"))

	rows, err := tdb.db.Query(query, idVisit)
	require.NoError(t, err, "查询 log_link_visit_action 失败")
	defer rows.Close()

	var links []LinkVisitActionRow
	for rows.Next() {
		var l LinkVisitActionRow
		err := rows.Scan(&l.IDLinkVA, &l.IDVisit, &l.IDActionURL, &l.IDActionName,
			&l.PageviewPosition, &l.TimeSpent)
		require.NoError(t, err, "扫描 log_link_visit_action 行失败")
		links = append(links, l)
	}

	return links
}

// 查询表记录数
func (tdb *TestDB) countRows(t *testing.T, table string) int {
	var count int
	query := "SELECT COUNT(*) FROM " + tdb.table("matomo_"+table)
	err := tdb.db.QueryRow(query).Scan(&count)
	require.NoError(t, err, "查询 %s 表记录数失败", table)
	return count
}

// TestMultiTableEnrichedFields 测试所有 EnrichedFields 是否正确插入
func TestMultiTableEnrichedFields(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过集成测试")
	}

	tdb := setupTestDB(t)
	defer tdb.close()
	client := NewMatomoClient(testServerURL(t))

	t.Run("插件检测字段", func(t *testing.T) {
		tdb.cleanup(t)

		// 发送包含所有插件参数的请求
		scenario := NewVisitorFirstVisit()
		RunScenario(t, client, scenario)

		// 验证字段
		visit := tdb.queryLatestVisit(t)
		require.NotNil(t, visit, "visit 应该存在")

		assert.Equal(t, 1, visit.ConfigCookie, "config_cookie 应该为 1")
		assert.Equal(t, 1, visit.ConfigPDF, "config_pdf 应该为 1")
		assert.Equal(t, 0, visit.ConfigFlash, "config_flash 应该为 0")
		assert.Equal(t, 0, visit.ConfigJava, "config_java 应该为 0")
		assert.Equal(t, 0, visit.ConfigQuickTime, "config_quicktime 应该为 0")
		assert.Equal(t, 0, visit.ConfigRealPlayer, "config_realplayer 应该为 0")
		assert.Equal(t, 0, visit.ConfigSilverlight, "config_silverlight 应该为 0")
		assert.Equal(t, 0, visit.ConfigWindowsMedia, "config_windowsmedia 应该为 0")
	})

	t.Run("访客本地时间", func(t *testing.T) {
		tdb.cleanup(t)

		scenario := NewVisitorFirstVisit()
		RunScenario(t, client, scenario)

		visit := tdb.queryLatestVisit(t)
		require.NotNil(t, visit)
		assert.Equal(t, "11:00:04", visit.VisitorLocaltime, "visitor_localtime 应该为 11:00:04")
	})

	t.Run("浏览器语言截断", func(t *testing.T) {
		tdb.cleanup(t)

		scenario := LongBrowserLanguageScenario()
		RunScenario(t, client, scenario)

		visit := tdb.queryLatestVisit(t)
		require.NotNil(t, visit)
		assert.Equal(t, "en-US", visit.LocationBrowserLang, "location_browser_lang 应该截断为 en-US")
		assert.LessOrEqual(t, len(visit.LocationBrowserLang), 20, "location_browser_lang 长度不应超过 20")
	})

	t.Run("自定义维度", func(t *testing.T) {
		tdb.cleanup(t)

		scenario := CustomDimensionsScenario()
		RunScenario(t, client, scenario)

		visit := tdb.queryLatestVisit(t)
		require.NotNil(t, visit)
		assert.True(t, visit.CustomDimension1.Valid, "custom_dimension_1 应该有值")
		assert.Equal(t, "custom_value_1", visit.CustomDimension1.String)
		assert.True(t, visit.CustomDimension2.Valid, "custom_dimension_2 应该有值")
		assert.Equal(t, "custom_value_2", visit.CustomDimension2.String)
		assert.True(t, visit.CustomDimension3.Valid, "custom_dimension_3 应该有值")
		assert.Equal(t, "custom_value_3", visit.CustomDimension3.String)
	})
}

// TestMultiTableActions 测试 Action 创建和关联
func TestMultiTableActions(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过集成测试")
	}

	tdb := setupTestDB(t)
	defer tdb.close()
	client := NewMatomoClient(testServerURL(t))

	t.Run("Actions 应该插入到 log_action 表", func(t *testing.T) {
		tdb.cleanup(t)

		scenario := NewVisitorFirstVisit()
		RunScenario(t, client, scenario)

		// 验证 log_action 表有记录
		actions := tdb.queryAllActions(t)
		assert.Greater(t, len(actions), 0, "log_action 表应该有记录")

		// 验证 action types
		hasURLAction := false
		hasNameAction := false
		for _, a := range actions {
			if a.Type == 1 { // ActionTypeURL
				hasURLAction = true
			}
			if a.Type == 4 { // ActionTypePageTitle
				hasNameAction = true
			}
		}
		assert.True(t, hasURLAction, "应该有 URL action")
		assert.True(t, hasNameAction, "应该有 PageTitle action")
	})

	t.Run("Entry actions 应该正确设置", func(t *testing.T) {
		tdb.cleanup(t)

		scenario := NewVisitorFirstVisit()
		RunScenario(t, client, scenario)

		visit := tdb.queryLatestVisit(t)
		require.NotNil(t, visit)

		// Entry actions 应该设置为第一个动作的 IDs
		assert.True(t, visit.VisitEntryActionURL.Valid, "visit_entry_idaction_url 应该有值")
		assert.True(t, visit.VisitEntryActionName.Valid, "visit_entry_idaction_name 应该有值")
		assert.Greater(t, visit.VisitEntryActionURL.Int64, int64(0), "entry action URL ID 应该 > 0")
		assert.Greater(t, visit.VisitEntryActionName.Int64, int64(0), "entry action Name ID 应该 > 0")
	})

	t.Run("Exit actions 应该更新为最新动作", func(t *testing.T) {
		tdb.cleanup(t)

		scenario := SameVisitTwoPageviews()
		RunScenario(t, client, scenario)

		visit := tdb.queryLatestVisit(t)
		require.NotNil(t, visit)

		// Exit actions 应该指向最后一个动作
		assert.True(t, visit.VisitExitActionURL.Valid, "visit_exit_idaction_url 应该有值")
		assert.True(t, visit.VisitExitActionName.Valid, "visit_exit_idaction_name 应该有值")

		// 应该有 2 个 actions
		assert.Equal(t, 2, visit.VisitTotalActions, "应该有 2 个 actions")

		// Entry 和 Exit 应该不同（因为浏览了不同页面）
		if visit.VisitEntryActionURL.Valid && visit.VisitExitActionURL.Valid {
			assert.NotEqual(t, visit.VisitEntryActionURL.Int64, visit.VisitExitActionURL.Int64,
				"entry 和 exit action URL 应该不同")
		}
	})
}

// TestMultiTableVisitBehavior 测试访问行为逻辑
func TestMultiTableVisitBehavior(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过集成测试")
	}

	tdb := setupTestDB(t)
	defer tdb.close()
	client := NewMatomoClient(testServerURL(t))

	t.Run("新访客首次访问", func(t *testing.T) {
		tdb.cleanup(t)

		scenario := NewVisitorFirstVisit()
		RunScenario(t, client, scenario)

		visit := tdb.queryLatestVisit(t)
		require.NotNil(t, visit)

		assert.Equal(t, 1, visit.VisitorCountVisits, "visitor_count_visits 应该为 1")
		assert.Equal(t, 0, visit.VisitorReturning, "visitor_returning 应该为 0（新访客）")
		assert.Equal(t, 1, visit.VisitTotalActions, "visit_total_actions 应该为 1")
		assert.Equal(t, 1, visit.VisitTotalInteractions, "visit_total_interactions 应该为 1")
	})

	t.Run("同一访问内的第二次请求", func(t *testing.T) {
		tdb.cleanup(t)

		scenario := SameVisitTwoPageviews()
		RunScenario(t, client, scenario)

		// 应该只有 1 个 visit 记录
		visitCount := tdb.countRows(t, "log_visit")
		assert.Equal(t, 1, visitCount, "应该只有 1 个 visit")

		visit := tdb.queryLatestVisit(t)
		require.NotNil(t, visit)

		assert.Equal(t, 2, visit.VisitTotalActions, "visit_total_actions 应该为 2")
		assert.Equal(t, 2, visit.VisitTotalInteractions, "visit_total_interactions 应该为 2")

		// 应该有 2 条 link 记录
		links := tdb.queryLinks(t, visit.IDVisit)
		assert.Len(t, links, 2, "应该有 2 条 log_link_visit_action 记录")
	})

	t.Run("回访访客（30分钟后新访问）", func(t *testing.T) {
		t.Skip("此测试需要等待31分钟，跳过自动化测试")

		tdb.cleanup(t)

		scenario := ReturningVisitorNewVisit()
		RunScenario(t, client, scenario)

		// 应该有 2 个 visit 记录
		visitCount := tdb.countRows(t, "log_visit")
		assert.Equal(t, 2, visitCount, "应该有 2 个 visit（新访问）")

		// 最新的 visit 应该标记为 returning
		visit2 := tdb.queryLatestVisit(t)
		require.NotNil(t, visit2)

		assert.Equal(t, 2, visit2.VisitorCountVisits, "visitor_count_visits 应该为 2")
		assert.Equal(t, 1, visit2.VisitorReturning, "visitor_returning 应该为 1（回访）")
	})
}

// TestMultiTableDataIntegrity 测试数据完整性
func TestMultiTableDataIntegrity(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过集成测试")
	}

	tdb := setupTestDB(t)
	defer tdb.close()
	client := NewMatomoClient(testServerURL(t))

	t.Run("log_link_visit_action 的 action IDs 应该存在于 log_action", func(t *testing.T) {
		tdb.cleanup(t)

		scenario := SameVisitTwoPageviews()
		RunScenario(t, client, scenario)

		visit := tdb.queryLatestVisit(t)
		require.NotNil(t, visit, "visit 应该存在")

		links := tdb.queryLinks(t, visit.IDVisit)
		require.Greater(t, len(links), 0, "应该有 link 记录")

		actions := tdb.queryAllActions(t)
		require.Greater(t, len(actions), 0, "应该有 action 记录")

		// 构建 action ID 集合
		actionIDs := make(map[int64]bool)
		for _, a := range actions {
			actionIDs[a.IDAction] = true
		}

		// 验证所有 link 引用的 action IDs 都存在
		for i, link := range links {
			if link.IDActionURL.Valid {
				assert.True(t, actionIDs[link.IDActionURL.Int64],
					"link %d: idaction_url %d 应该存在于 log_action", i, link.IDActionURL.Int64)
			}
			if link.IDActionName.Valid {
				assert.True(t, actionIDs[link.IDActionName.Int64],
					"link %d: idaction_name %d 应该存在于 log_action", i, link.IDActionName.Int64)
			}
		}
	})

	t.Run("visit 的 entry/exit action IDs 应该存在于 log_action", func(t *testing.T) {
		tdb.cleanup(t)

		scenario := NewVisitorFirstVisit()
		RunScenario(t, client, scenario)

		visit := tdb.queryLatestVisit(t)
		require.NotNil(t, visit)

		actions := tdb.queryAllActions(t)
		require.Greater(t, len(actions), 0, "应该有 action 记录")

		actionIDs := make(map[int64]bool)
		for _, a := range actions {
			actionIDs[a.IDAction] = true
		}

		// 验证 entry/exit actions 存在
		if visit.VisitEntryActionURL.Valid {
			assert.True(t, actionIDs[visit.VisitEntryActionURL.Int64],
				"visit_entry_idaction_url %d 应该存在于 log_action", visit.VisitEntryActionURL.Int64)
		}
		if visit.VisitEntryActionName.Valid {
			assert.True(t, actionIDs[visit.VisitEntryActionName.Int64],
				"visit_entry_idaction_name %d 应该存在于 log_action", visit.VisitEntryActionName.Int64)
		}
		if visit.VisitExitActionURL.Valid {
			assert.True(t, actionIDs[visit.VisitExitActionURL.Int64],
				"visit_exit_idaction_url %d 应该存在于 log_action", visit.VisitExitActionURL.Int64)
		}
		if visit.VisitExitActionName.Valid {
			assert.True(t, actionIDs[visit.VisitExitActionName.Int64],
				"visit_exit_idaction_name %d 应该存在于 log_action", visit.VisitExitActionName.Int64)
		}
	})
}
