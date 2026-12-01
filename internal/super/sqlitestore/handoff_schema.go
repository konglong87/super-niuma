package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateHandoffs creates the handoff tables. Owned by the handoff work.
func migrateHandoffs(ctx context.Context, tx *sql.Tx) error { return nil }

// handoffSchemaProbes are zero-row SELECTs that prove the handoff tables exist.
var handoffSchemaProbes []string
