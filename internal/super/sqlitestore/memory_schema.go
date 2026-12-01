package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateMemories creates the bot memory tables. Owned by the bot memory work.
func migrateMemories(ctx context.Context, tx *sql.Tx) error { return nil }

// memorySchemaProbes are zero-row SELECTs that prove the bot memory tables exist.
var memorySchemaProbes []string
