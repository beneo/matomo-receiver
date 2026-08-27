package starrocks

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

// noUnhexMatcher 断言 SQL 不含 UNHEX：conversion 三表的 idvisitor 已是 VARCHAR(16)
// 十六进制字符串契约（与 log_visit/log_link 一致），UNHEX() 会把 16 字符 hex 变成
// 8 个原始字节写进 VARCHAR，造成乱码且无法与 visit/link 表 JOIN。
var noUnhexMatcher = sqlmock.QueryMatcherFunc(func(expectedSQL, actualSQL string) error {
	if strings.Contains(strings.ToUpper(actualSQL), "UNHEX") {
		return fmt.Errorf("SQL must not use UNHEX for VARCHAR(16) idvisitor, got: %s", actualSQL)
	}
	if expectedSQL != "" && !strings.Contains(actualSQL, expectedSQL) {
		return fmt.Errorf("SQL %q does not contain %q", actualSQL, expectedSQL)
	}
	return nil
})

// TestConversionInsertsUseHexVisitorID pins the hex-string contract for all three
// conversion writers: no UNHEX() wrapper; idvisitor is bound as the 16-char hex string.
func TestConversionInsertsUseHexVisitorID(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(noUnhexMatcher))
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()
	mock.MatchExpectationsInOrder(false)

	w := NewConversionWriter(db, "matomo_log_conversion", "matomo_log_conversion_unique", "matomo_log_conversion_item", nil, nil)

	now := time.Date(2026, 7, 2, 3, 0, 0, 0, time.UTC)
	conv := ConversionRow{
		IDVisit: 100, IDGoal: 1, Buster: 0,
		IDSite: 1, IDVisitor: "abcd1234abcd1234", ServerTime: now,
		IDOrder: "order-1", URL: "https://example.com/checkout",
	}
	item := ConversionItemRow{
		IDVisit: 100, IDOrder: "order-1", IDActionSKU: 7,
		IDSite: 1, IDVisitor: "abcd1234abcd1234", ServerTime: now,
	}

	mock.ExpectExec("INSERT INTO matomo_log_conversion ").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO matomo_log_conversion_unique ").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO matomo_log_conversion_item ").WillReturnResult(sqlmock.NewResult(0, 1))

	ctx := context.Background()
	if err := w.insertConversions(ctx, []ConversionRow{conv}); err != nil {
		t.Fatalf("insertConversions: %v", err)
	}
	if err := w.insertConversionOrders(ctx, []ConversionRow{conv}); err != nil {
		t.Fatalf("insertConversionOrders: %v", err)
	}
	if err := w.insertConversionItems(ctx, []ConversionItemRow{item}); err != nil {
		t.Fatalf("insertConversionItems: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}
