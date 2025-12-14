package starrocks

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// ensureInterpolateParams adds interpolateParams=true to the DSN if not present.
// This is required for StarRocks which doesn't support all prepared statement operations.
func ensureInterpolateParams(dsn string) string {
	if strings.Contains(dsn, "interpolateParams=true") {
		return dsn
	}
	// DSN format: user:password@tcp(host:port)/database?params
	if strings.Contains(dsn, "?") {
		return dsn + "&interpolateParams=true"
	}
	return dsn + "?interpolateParams=true"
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
	// Ensure interpolateParams=true to avoid prepared statement issues with StarRocks
	// StarRocks doesn't support all prepared statement operations
	dsn = ensureInterpolateParams(dsn)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(time.Hour)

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
