package starrocks

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSQLEcommerceCartFactSourceLoadsCartAndActiveItemsInBatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT idvisit FROM `matomo_log_conversion` WHERE idgoal = ? AND buster = ? AND ((idsite = ? AND idvisitor = ?)) ORDER BY idvisit",
	)).WithArgs(GoalIDCart, 0, int64(1), "1111111111111111").WillReturnRows(
		sqlmock.NewRows([]string{"idvisit"}).AddRow(int64(987654)),
	)
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT idvisit, idaction_sku, idaction_name, idaction_category, idaction_category2, idaction_category3, idaction_category4, idaction_category5, price, quantity, deleted FROM `matomo_log_conversion_item` WHERE idorder = ? AND idvisit IN (?) ORDER BY idvisit, idaction_sku",
	)).WithArgs("0", int64(987654)).WillReturnRows(
		sqlmock.NewRows([]string{
			"idvisit", "idaction_sku", "idaction_name", "idaction_category", "idaction_category2",
			"idaction_category3", "idaction_category4", "idaction_category5", "price", "quantity", "deleted",
		}).
			AddRow(int64(987654), int64(777), int64(778), int64(779), int64(0), int64(0), int64(0), int64(0), 8.5, 2, 0).
			AddRow(int64(987654), int64(888), int64(889), int64(0), int64(0), int64(0), int64(0), int64(0), 4.0, 1, 1),
	)

	source, err := NewSQLEcommerceCartFactSource(
		db,
		"matomo_log_conversion",
		"matomo_log_conversion_item",
	)
	if err != nil {
		t.Fatalf("NewSQLEcommerceCartFactSource: %v", err)
	}
	facts, err := source.FindCarts(t.Context(), []EcommerceCartFactKey{{
		SiteID:    1,
		VisitorID: "1111111111111111",
	}})
	if err != nil {
		t.Fatalf("FindCarts: %v", err)
	}
	cart := facts[987654]
	if cart == nil || len(cart.Items) != 1 {
		t.Fatalf("cart facts = %+v, want one active item", facts)
	}
	item := cart.Items[777]
	if item.IDActionSKU != 777 || item.IDActionName != 778 || item.IDActionCategories[0] != 779 || item.Price != 8.5 || item.Quantity != 2 {
		t.Fatalf("active item = %+v", item)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL expectations: %v", err)
	}
}
