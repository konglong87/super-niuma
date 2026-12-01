package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// migrateTaskRuns creates the tables of the task flow: the requester's input
// per task and the link from each attempt to its worker and review Runs.
// Inputs are written before the task row, so they carry no foreign key.
func migrateTaskRuns(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS super_task_inputs (
 scope TEXT NOT NULL, task_id TEXT NOT NULL,
 text TEXT NOT NULL CHECK(length(CAST(text AS BLOB)) BETWEEN 1 AND %[1]d),
 handle TEXT NOT NULL,
 clarify INTEGER NOT NULL CHECK(clarify IN (0,1)),
 created_at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,task_id)
);
CREATE TABLE IF NOT EXISTS super_task_runs (
 scope TEXT NOT NULL, task_id TEXT NOT NULL,
 attempt INTEGER NOT NULL CHECK(attempt > 0),
 kind TEXT NOT NULL CHECK(kind IN ('%[2]s','%[3]s')),
 run_id TEXT NOT NULL CHECK(length(run_id) BETWEEN 1 AND 128),
 findings_json TEXT NOT NULL CHECK(json_valid(findings_json)),
 created_at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,task_id,attempt,kind),
 UNIQUE(scope,run_id),
 FOREIGN KEY(scope,task_id) REFERENCES super_tasks(scope,id)
);`, taskflow.MaxTextBytes, taskflow.KindWorker, taskflow.KindReview))
	return err
}

// taskRunSchemaProbes are zero-row SELECTs that prove the task-run tables exist.
var taskRunSchemaProbes = []string{
	"SELECT scope,task_id,text,handle,clarify,created_at_ms FROM super_task_inputs LIMIT 0",
	"SELECT scope,task_id,attempt,kind,run_id,findings_json,created_at_ms FROM super_task_runs LIMIT 0",
}
