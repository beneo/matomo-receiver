package starrocks

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// ensureDSNParams adds required parameters to the DSN if not present.
// - interpolateParams=true: Required for StarRocks (doesn't support all prepared statements)
// - loc=Local: Use local timezone (set to Asia/Shanghai in init()) for time.Time conversion
func ensureDSNParams(dsn string) string {
	// DSN format: user:password@tcp(host:port)/database?params
	hasQuery := strings.Contains(dsn, "?")

	// Add interpolateParams if not present
	if !strings.Contains(dsn, "interpolateParams=true") {
		if hasQuery {
			dsn += "&interpolateParams=true"
		} else {
			dsn += "?interpolateParams=true"
			hasQuery = true
		}
	}

	// Add loc=Local if not present (uses time.Local which is set to Asia/Shanghai)
	if !strings.Contains(dsn, "loc=") {
		if hasQuery {
			dsn += "&loc=Local"
		} else {
			dsn += "?loc=Local"
		}
	}

	return dsn
}

// Client wraps a sql.DB connection to StarRocks via MySQL protocol.
type Client struct {
	db *sql.DB
}

// New creates a client and pings the database to validate the connection.
func New(ctx context.Context, dsn string) (*Client, error) {
	if dsn == "" {
		return nil, errors.New("starrocks dsn required")
	}
	// Ensure required DSN params: interpolateParams=true, loc=Local
	dsn = ensureDSNParams(dsn)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(time.Hour)
	// 空闲连接提前回收：生产经 TiProxy(10.3.0.136:6000) 写入，代理会杀长时间空闲的
	// 后端连接，驱动拿到死连接即报 "invalid connection" 导致整批写入失败。
	db.SetConnMaxIdleTime(4 * time.Minute)

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return nil, err
	}
	return &Client{db: db}, nil
}

// Close closes the underlying DB.
func (c *Client) Close() error {
	return c.db.Close()
}

// DB returns the underlying sql.DB for direct queries.
func (c *Client) DB() *sql.DB {
	return c.db
}

// ExecContext executes a query without returning any rows.
func (c *Client) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	return c.db.ExecContext(ctx, query, args...)
}
