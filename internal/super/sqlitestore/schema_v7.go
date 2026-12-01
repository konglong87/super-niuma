package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateV7 adds what wiring M3 into the task flow needs: where a task came
// from and which artifacts it was handed (new columns on super_task_inputs),
// the memory section each worker attempt was shown, and how many proposals a
// Run has made. It runs only inside initialize's transaction, after migrateV6.
// Columns are added only when missing, so a database whose v5 tables were
// recreated on top of v7 ones migrates the same way as an untouched v6 one.
func migrateV7(ctx context.Context, tx *sql.Tx) error {
	columns := []struct{ table, name, ddl string }{
		{"super_task_inputs", "origin_chat", "origin_chat TEXT NOT NULL DEFAULT ''"},
		{"super_task_inputs", "origin_user", "origin_user TEXT NOT NULL DEFAULT ''"},
		{"super_task_inputs", "refs_json", "refs_json TEXT NOT NULL DEFAULT '[]'"},
	}
	for _, c := range columns {
		has, err := hasColumn(ctx, tx, c.table, c.name)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if _, err = tx.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s", c.table, c.ddl)); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS super_task_recalls (
 scope TEXT NOT NULL, task_id TEXT NOT NULL,
 attempt INTEGER NOT NULL CHECK(attempt > 0),
 text TEXT NOT NULL,
 created_at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,task_id,attempt)
);
CREATE TABLE IF NOT EXISTS super_proposal_counts (
 scope TEXT NOT NULL, run_id TEXT NOT NULL,
 kind TEXT NOT NULL CHECK(kind IN ('memory','handoff')),
 n INTEGER NOT NULL CHECK(n >= 0),
 PRIMARY KEY(scope,run_id,kind)
);`)
	return err
}

func hasColumn(ctx context.Context, tx *sql.Tx, table, name string) (bool, error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var col, typ string
		var dflt sql.NullString
		if err = rows.Scan(&cid, &col, &typ, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if col == name {
			return true, nil
		}
	}
	return false, rows.Err()
}

// v7SchemaProbes are zero-row SELECTs that prove the v7 columns and tables exist.
var v7SchemaProbes = []string{
	"SELECT origin_chat,origin_user,refs_json FROM super_task_inputs LIMIT 0",
	"SELECT scope,task_id,attempt,text,created_at_ms FROM super_task_recalls LIMIT 0",
	"SELECT scope,run_id,kind,n FROM super_proposal_counts LIMIT 0",
}

func validateV7Schema(ctx context.Context, tx *sql.Tx) error {
	if err := validateV6Schema(ctx, tx); err != nil {
		return err
	}
	for _, q := range v7SchemaProbes {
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
