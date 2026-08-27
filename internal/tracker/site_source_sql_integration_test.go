//go:build integration

package tracker_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/beneo/matomo-receiver/internal/tracker"
)

func TestSQLSiteFactSourceAgainstStarRocks(t *testing.T) {
	dsn := os.Getenv("STARROCKS_TEST_DSN")
	if dsn == "" {
		t.Skip("STARROCKS_TEST_DSN is not set")
	}
	parsedDSN, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse STARROCKS_TEST_DSN: %v", err)
	}
	if !strings.HasPrefix(parsedDSN.DBName, "matomo_receiver_test_") {
		t.Fatalf("refusing integration writes outside isolated database: %q", parsedDSN.DBName)
	}
	parsedDSN.InterpolateParams = true
	dsn = parsedDSN.FormatDSN()

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open StarRocks: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatalf("ping StarRocks: %v", err)
	}

	table := fmt.Sprintf("matomo_site_fact_source_test_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
			t.Errorf("drop isolated site table: %v", err)
		}
	})
	create := fmt.Sprintf(`CREATE TABLE %s (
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
PROPERTIES ("replication_num"="1")`, table)
	if _, err := db.ExecContext(t.Context(), create); err != nil {
		t.Fatalf("create isolated site table: %v", err)
	}

	insert := "INSERT INTO " + table + " VALUES " +
		`(1,'one','https://one.test','UTC','192.0.2.*, 198.51.100.1','crawler','secret, token',1,'q,query'),` +
		`(2,'two','https://two.test','Asia/Shanghai','','','',0,'')`
	if _, err := db.ExecContext(t.Context(), insert); err != nil {
		t.Fatalf("insert isolated site facts: %v", err)
	}

	source, err := tracker.NewSQLSiteFactSource(db, table)
	if err != nil {
		t.Fatalf("create SQL site source: %v", err)
	}
	sites, err := source.FindSites(t.Context(), []int64{2, 999, 1, 2})
	if err != nil {
		t.Fatalf("find site facts: %v", err)
	}
	if len(sites) != 2 || sites[999] != nil {
		t.Fatalf("resolved sites = %#v, want only 1 and 2", sites)
	}
	if got := sites[1]; got == nil || got.Name != "one" || len(got.ExcludedIPs) != 2 || len(got.ExcludedParams) != 2 || !got.SiteSearchEnabled {
		t.Fatalf("site 1 = %#v", got)
	}
	if got := sites[2]; got == nil || got.Name != "two" || got.Timezone != "Asia/Shanghai" || got.SiteSearchEnabled {
		t.Fatalf("site 2 = %#v", got)
	}
}

func TestSQLAuthFactSourceAgainstStarRocks(t *testing.T) {
	dsn := os.Getenv("STARROCKS_TEST_DSN")
	if dsn == "" {
		t.Skip("STARROCKS_TEST_DSN is not set")
	}
	parsedDSN, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse STARROCKS_TEST_DSN: %v", err)
	}
	if !strings.HasPrefix(parsedDSN.DBName, "matomo_receiver_test_") {
		t.Fatalf("refusing integration writes outside isolated database: %q", parsedDSN.DBName)
	}
	parsedDSN.InterpolateParams = true
	dsn = parsedDSN.FormatDSN()

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open StarRocks: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatalf("ping StarRocks: %v", err)
	}

	suffix := time.Now().UnixNano()
	tokenTable := fmt.Sprintf("matomo_token_fact_source_test_%d", suffix)
	userTable := fmt.Sprintf("matomo_user_fact_source_test_%d", suffix)
	accessTable := fmt.Sprintf("matomo_access_fact_source_test_%d", suffix)
	createStatements := []string{
		fmt.Sprintf(`CREATE TABLE %s (
password VARCHAR(191) NOT NULL,
login VARCHAR(100) NOT NULL,
date_expired DATETIME NULL,
secure_only TINYINT NOT NULL
) ENGINE=OLAP DUPLICATE KEY(password)
DISTRIBUTED BY HASH(password) BUCKETS 1
PROPERTIES ("replication_num"="1")`, tokenTable),
		fmt.Sprintf(`CREATE TABLE %s (
login VARCHAR(100) NOT NULL,
superuser_access TINYINT NOT NULL
) ENGINE=OLAP DUPLICATE KEY(login)
DISTRIBUTED BY HASH(login) BUCKETS 1
PROPERTIES ("replication_num"="1")`, userTable),
		fmt.Sprintf(`CREATE TABLE %s (
login VARCHAR(100) NOT NULL,
idsite BIGINT NOT NULL,
access VARCHAR(50) NOT NULL
) ENGINE=OLAP DUPLICATE KEY(login,idsite)
DISTRIBUTED BY HASH(login) BUCKETS 1
		PROPERTIES ("replication_num"="1")`, accessTable),
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, table := range []string{accessTable, userTable, tokenTable} {
			if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
				t.Errorf("drop isolated auth table %s: %v", table, err)
			}
		}
	})
	for _, statement := range createStatements {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("create isolated auth table: %v", err)
		}
	}

	writeTokenHash := "b925f9abb6f2c6d3f345c6da1bac03ba8b083acf39f9938c0c4dca719f9a676143849c849e1fb71ac553b89ad31909a1f0faa122bdc7bb2e1f16e5ae987ff306"
	superTokenHash := "f5f566235f3bae310ca2ccf867986c2fcd58108857be789d751d11c53e1b04015e075c7b8ba7b5aca1c23370bc36ae1fee332590006af950601e24c5f0d81b35"
	insertStatements := []string{
		fmt.Sprintf("INSERT INTO %s VALUES ('%s','writer',NULL,0),('%s','root',NULL,0)", tokenTable, writeTokenHash, superTokenHash),
		fmt.Sprintf("INSERT INTO %s VALUES ('writer',0),('root',1)", userTable),
		fmt.Sprintf("INSERT INTO %s VALUES ('writer',1,'write')", accessTable),
	}
	for _, statement := range insertStatements {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("insert isolated auth facts: %v", err)
		}
	}

	source, err := tracker.NewSQLAuthFactSource(
		db,
		"fixture-salt",
		tokenTable,
		userTable,
		accessTable,
	)
	if err != nil {
		t.Fatalf("create SQL auth source: %v", err)
	}
	writeToken := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	superToken := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	writeSiteOne := tracker.AuthFactQuery{Token: writeToken, SiteID: 1}
	writeSiteTwo := tracker.AuthFactQuery{Token: writeToken, SiteID: 2}
	superGlobal := tracker.AuthFactQuery{Token: superToken, SiteID: 0}
	results, err := source.FindAuthResults(t.Context(), []tracker.AuthFactQuery{
		writeSiteOne,
		writeSiteTwo,
		superGlobal,
	})
	if err != nil {
		t.Fatalf("find auth facts: %v", err)
	}
	if got := results[writeSiteOne]; !got.IsValid || !got.HasWriteAccess || !got.CanSetIPTime || got.IsSuperUser {
		t.Fatalf("write site 1 result = %#v", got)
	}
	if got := results[writeSiteTwo]; !got.IsValid || got.HasWriteAccess || got.CanSetIPTime || got.IsSuperUser {
		t.Fatalf("write site 2 result = %#v", got)
	}
	if got := results[superGlobal]; !got.IsValid || !got.IsSuperUser || !got.HasAdminAccess || !got.CanSetIPTime {
		t.Fatalf("superuser result = %#v", got)
	}
}

func TestSQLGoalFactSourceAgainstStarRocks(t *testing.T) {
	dsn := os.Getenv("STARROCKS_TEST_DSN")
	if dsn == "" {
		t.Skip("STARROCKS_TEST_DSN is not set")
	}
	parsedDSN, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse STARROCKS_TEST_DSN: %v", err)
	}
	if !strings.HasPrefix(parsedDSN.DBName, "matomo_receiver_test_") {
		t.Fatalf("refusing integration writes outside isolated database: %q", parsedDSN.DBName)
	}
	parsedDSN.InterpolateParams = true
	dsn = parsedDSN.FormatDSN()

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open StarRocks: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatalf("ping StarRocks: %v", err)
	}

	table := fmt.Sprintf("matomo_goal_fact_source_test_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
			t.Errorf("drop isolated goal table: %v", err)
		}
	})
	create := fmt.Sprintf(`CREATE TABLE %s (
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
) ENGINE=OLAP DUPLICATE KEY(idsite,idgoal)
DISTRIBUTED BY HASH(idsite) BUCKETS 1
PROPERTIES ("replication_num"="1")`, table)
	if _, err := db.ExecContext(t.Context(), create); err != nil {
		t.Fatalf("create isolated goal table: %v", err)
	}
	insert := "INSERT INTO " + table + " VALUES " +
		`(1,41,'manual','manual goal','manually','contains','',0,1,12.5,0,0),` +
		`(1,42,'deleted','deleted goal','url','exact','/old',1,0,0,0,1),` +
		`(2,51,'event','event goal','event_action','contains','purchase',0,0,3.25,1,0)`
	if _, err := db.ExecContext(t.Context(), insert); err != nil {
		t.Fatalf("insert isolated goal facts: %v", err)
	}

	source, err := tracker.NewSQLGoalFactSource(db, table)
	if err != nil {
		t.Fatalf("create SQL goal source: %v", err)
	}
	goals, err := source.FindGoals(t.Context(), []int64{2, 999, 1, 2})
	if err != nil {
		t.Fatalf("find goal facts: %v", err)
	}
	if len(goals[1]) != 2 || goals[1][0].IDGoal != 41 || !goals[1][0].AllowMultiple || goals[1][1].IDGoal != 42 || !goals[1][1].Deleted {
		t.Fatalf("site 1 goals = %#v", goals[1])
	}
	if len(goals[2]) != 1 || goals[2][0].IDGoal != 51 || goals[2][0].PatternType != "contains" || goals[2][0].Revenue != 3.25 || !goals[2][0].EventValueAsRevenue {
		t.Fatalf("site 2 goals = %#v", goals[2])
	}
	if goals[999] != nil {
		t.Fatalf("unknown site goals = %#v, want nil", goals[999])
	}
}

func TestSQLOrderFactSourceAgainstStarRocks(t *testing.T) {
	dsn := os.Getenv("STARROCKS_TEST_DSN")
	if dsn == "" {
		t.Skip("STARROCKS_TEST_DSN is not set")
	}
	parsedDSN, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse STARROCKS_TEST_DSN: %v", err)
	}
	if !strings.HasPrefix(parsedDSN.DBName, "matomo_receiver_test_") {
		t.Fatalf("refusing integration writes outside isolated database: %q", parsedDSN.DBName)
	}
	parsedDSN.InterpolateParams = true
	dsn = parsedDSN.FormatDSN()

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open StarRocks: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatalf("ping StarRocks: %v", err)
	}

	table := fmt.Sprintf("matomo_order_fact_source_test_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
			t.Errorf("drop isolated order table: %v", err)
		}
	})
	create := fmt.Sprintf(`CREATE TABLE %s (
idsite BIGINT NOT NULL,
idorder VARCHAR(255) NOT NULL
) ENGINE=OLAP PRIMARY KEY(idsite,idorder)
DISTRIBUTED BY HASH(idsite,idorder) BUCKETS 1
PROPERTIES ("replication_num"="1")`, table)
	if _, err := db.ExecContext(t.Context(), create); err != nil {
		t.Fatalf("create isolated order table: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO "+table+" VALUES (1,'ORDER-1'),(2,'ORDER-2')"); err != nil {
		t.Fatalf("insert isolated order facts: %v", err)
	}

	source, err := tracker.NewSQLOrderFactSource(db, table)
	if err != nil {
		t.Fatalf("create SQL order source: %v", err)
	}
	first := tracker.OrderKey{SiteID: 1, OrderID: "ORDER-1"}
	second := tracker.OrderKey{SiteID: 2, OrderID: "ORDER-2"}
	missing := tracker.OrderKey{SiteID: 1, OrderID: "ORDER-MISSING"}
	existing, err := source.FindExistingOrders(t.Context(), []tracker.OrderKey{missing, second, first, first})
	if err != nil {
		t.Fatalf("find existing orders: %v", err)
	}
	if !existing[first] || !existing[second] || existing[missing] || len(existing) != 2 {
		t.Fatalf("existing orders = %#v", existing)
	}
}
