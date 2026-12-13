package migrate

import (
	"testing"

	entschema "entgo.io/ent/dialect/sql/schema"
	"github.com/stretchr/testify/require"
)

func TestAccountsParentAccountForeignKey(t *testing.T) {
	fk := findForeignKeyByColumn(t, AccountsTable, "parent_account_id")
	require.Len(t, fk.Columns, 1)
	require.Equal(t, "parent_account_id", fk.Columns[0].Name)
	require.False(t, fk.Columns[0].Unique, "active-shadow uniqueness is enforced by the partial uq_accounts_spark_shadow_per_parent index")
	require.Len(t, fk.RefColumns, 1)
	require.Equal(t, "id", fk.RefColumns[0].Name)
	require.Equal(t, entschema.Restrict, fk.OnDelete)
}

func findForeignKeyByColumn(t *testing.T, table *entschema.Table, column string) *entschema.ForeignKey {
	t.Helper()

	for _, fk := range table.ForeignKeys {
		for _, col := range fk.Columns {
			if col.Name == column {
				return fk
			}
		}
	}

	require.Failf(t, "missing foreign key", "table %s should include foreign key for column %s", table.Name, column)
	return nil
}
