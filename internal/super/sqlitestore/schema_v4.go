package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateV4 adds the M0 kernel tables (artifacts, tasks and assignment
// decisions). It runs only inside initialize's transaction. Each table's DDL
// lives next to its repository; this file only orders them.
func migrateV4(ctx context.Context, tx *sql.Tx) error {
	for _, migrate := range []func(context.Context, *sql.Tx) error{migrateArtifacts, migrateTasks} {
		if err := migrate(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

func validateV4Schema(ctx context.Context, tx *sql.Tx) error {
	if err := validateV3Schema(ctx, tx); err != nil {
		return err
	}
	probes := append(append([]string{}, artifactSchemaProbes...), taskSchemaProbes...)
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
