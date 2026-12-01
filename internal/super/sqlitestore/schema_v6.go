package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateV6 adds the M3 tables (prompts, bot memory and handoffs). It runs
// only inside initialize's transaction, after migrateV5. Each table's DDL lives
// next to its repository; this file only orders them.
func migrateV6(ctx context.Context, tx *sql.Tx) error {
	for _, migrate := range []func(context.Context, *sql.Tx) error{migratePrompts, migrateMemories, migrateHandoffs} {
		if err := migrate(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

func validateV6Schema(ctx context.Context, tx *sql.Tx) error {
	if err := validateV5Schema(ctx, tx); err != nil {
		return err
	}
	probes := append(append(append([]string{}, promptSchemaProbes...), memorySchemaProbes...), handoffSchemaProbes...)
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
