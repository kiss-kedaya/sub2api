package ledger

import (
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestNilCreditorReturnsErrorWithoutPanicking(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		mock.ExpectClose()
		_ = db.Close()
	}()
	tr := depositTransfer(5_000_000)
	l := New(db, nil, fixedResolver{userID: 42, ours: true}, 1, 100, 1)
	expectDepositState(mock, tr, stateRows())
	mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))

	credited, err := l.Process(t.Context(), tr, 6)
	if credited {
		t.Fatal("expected credited=false when creditor is nil")
	}
	if err == nil || !strings.Contains(err.Error(), "creditor unavailable") {
		t.Fatalf("expected nil-creditor error, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
