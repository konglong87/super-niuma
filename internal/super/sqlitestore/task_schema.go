package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateTasks creates the task lifecycle and assignment decision tables. Owned by the task work.
func migrateTasks(ctx context.Context, tx *sql.Tx) error { return nil }

// taskSchemaProbes are zero-row SELECTs that prove the task tables exist.
var taskSchemaProbes []string
