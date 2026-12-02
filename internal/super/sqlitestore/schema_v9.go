package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// migrateV9 adds the recoverable-retry record of the task flow: one row per
// retry of a task attempt, holding why it was scheduled, when it may start and,
// once started, its Run. It only adds a table, so every older database keeps
// its data. It runs only inside initialize's transaction, after migrateV8, and
// is safe to repeat.
func migrateV9(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS super_task_retries (
 scope TEXT NOT NULL, task_id TEXT NOT NULL,
 attempt INTEGER NOT NULL CHECK(attempt > 0),
 n INTEGER NOT NULL CHECK(n BETWEEN 1 AND %[1]d),
 kind TEXT NOT NULL CHECK(kind IN ('%[2]s','%[3]s')),
 safe_code TEXT NOT NULL CHECK(length(safe_code) BETWEEN 1 AND 128),
 due_at_ms INTEGER NOT NULL,
 run_id TEXT NOT NULL DEFAULT '' CHECK(length(run_id) <= 128),
 created_at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,task_id,attempt,n),
 FOREIGN KEY(scope,task_id) REFERENCES super_tasks(scope,id)
);`, taskflow.MaxRecoverableRetries, taskflow.KindWorker, taskflow.KindReview))
	return err
}

// v9SchemaProbes are zero-row SELECTs that prove the v9 tables exist.
var v9SchemaProbes = []string{
	"SELECT scope,task_id,attempt,n,kind,safe_code,due_at_ms,run_id,created_at_ms FROM super_task_retries LIMIT 0",
}

func validateV9Schema(ctx context.Context, tx *sql.Tx) error {
	if err := validateV8Schema(ctx, tx); err != nil {
		return err
	}
	for _, q := range v9SchemaProbes {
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
