package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateV8 adds the classifier usage ledger: one row per scope and UTC day
// holding the tokens reserved for requests still in flight and the tokens
// reported as used by finished ones. It runs only inside initialize's
// transaction, after migrateV7, and is safe to repeat.
func migrateV8(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS super_classifier_usage (
 scope TEXT NOT NULL,
 day TEXT NOT NULL CHECK(length(day) = 10),
 reserved_input INTEGER NOT NULL DEFAULT 0 CHECK(reserved_input >= 0),
 reserved_output INTEGER NOT NULL DEFAULT 0 CHECK(reserved_output >= 0),
 actual_input INTEGER NOT NULL DEFAULT 0 CHECK(actual_input >= 0),
 actual_output INTEGER NOT NULL DEFAULT 0 CHECK(actual_output >= 0),
 PRIMARY KEY(scope,day)
);`)
	return err
}

// v8SchemaProbes are zero-row SELECTs that prove the v8 tables exist.
var v8SchemaProbes = []string{
	"SELECT scope,day,reserved_input,reserved_output,actual_input,actual_output FROM super_classifier_usage LIMIT 0",
}

func validateV8Schema(ctx context.Context, tx *sql.Tx) error {
	if err := validateV7Schema(ctx, tx); err != nil {
		return err
	}
	for _, q := range v8SchemaProbes {
		rows, err := tx.QueryContext(ctx, q)
		if err != nil {
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}
	}
	return nil
}
