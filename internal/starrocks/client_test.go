package starrocks

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestClientExecContext(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock init failed: %v", err)
	}
	defer db.Close()

	client := &Client{db: db}

	mock.ExpectExec("INSERT INTO matomo_log_visit").
		WithArgs("visitor1", int64(1)).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err = client.ExecContext(context.Background(), "INSERT INTO matomo_log_visit (visitor_id, idsite) VALUES (?, ?)", "visitor1", int64(1))
	if err != nil {
		t.Fatalf("exec failed: %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}

func TestClientDB(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock init failed: %v", err)
	}
	defer db.Close()

	client := &Client{db: db}

	if client.DB() != db {
		t.Fatal("DB() should return underlying db")
	}
}
