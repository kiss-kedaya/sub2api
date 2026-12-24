package cryptopay

import (
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestWalletUsesPersistentInstallationKeyWithoutDedicatedPaymentKey(t *testing.T) {
	t.Setenv("SUB2API_DISABLE_BACKGROUND_JOBS", "true")
	for _, persistent := range []bool{false, true} {
		t.Run(map[bool]string{false: "process-local", true: "persisted"}[persistent], func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			settings := readOnlyConfigStore{raw: "{}"}
			var masterKey string
			if persistent {
				masterKey = strings.Repeat("ab", 32)
			}
			s := NewService(db, settings, nil, nil, ServiceOptions{MasterKey: masterKey})
			mock.ExpectQuery("SELECT value FROM settings").WithArgs("crypto.signer.vault").
				WillReturnRows(sqlmock.NewRows([]string{"value"}))
			if persistent {
				mock.ExpectQuery(`SELECT value, COALESCE\(updated_at::text \|\| ':' \|\| xmin::text, ''\) FROM settings WHERE key = \$1`).
					WithArgs("crypto.wallet.security.v1").
					WillReturnRows(sqlmock.NewRows([]string{"value", "ver"}))
			}
			status, err := s.WalletStatus(t.Context())
			if err != nil || status.OK != persistent {
				t.Fatalf("wallet encryption ready = %v, want %v, err=%v", status, persistent, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
