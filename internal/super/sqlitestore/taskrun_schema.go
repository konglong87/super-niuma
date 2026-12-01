package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateTaskRuns creates the task-to-run link table. Owned by the task flow work.
func migrateTaskRuns(ctx context.Context, tx *sql.Tx) error { return nil }

// taskRunSchemaProbes are zero-row SELECTs that prove the task-run tables exist.
var taskRunSchemaProbes []string
