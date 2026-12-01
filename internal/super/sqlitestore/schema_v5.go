package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateV5 adds the M1 tables (bot roster and task-to-run links). It runs
// only inside initialize's transaction, after migrateV4. Each table's DDL lives
// next to its repository; this file only orders them.
func migrateV5(ctx context.Context, tx *sql.Tx) error {
	for _, migrate := range []func(context.Context, *sql.Tx) error{migrateBots, migrateTaskRuns} {
		if err := migrate(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

func validateV5Schema(ctx context.Context, tx *sql.Tx) error {
	if err := validateV4Schema(ctx, tx); err != nil {
		return err
	}
	probes := append(append([]string{}, botSchemaProbes...), taskRunSchemaProbes...)
	for _, q := range probes {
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
