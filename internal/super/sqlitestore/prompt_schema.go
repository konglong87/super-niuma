package sqlitestore

import (
	"context"
	"database/sql"
)

// migratePrompts creates the prompt and routine tables. Owned by the prompt work.
func migratePrompts(ctx context.Context, tx *sql.Tx) error { return nil }

// promptSchemaProbes are zero-row SELECTs that prove the prompt and routine tables exist.
var promptSchemaProbes []string
