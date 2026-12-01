package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateBots creates the bot roster table. Owned by the bot roster work.
func migrateBots(ctx context.Context, tx *sql.Tx) error { return nil }

// botSchemaProbes are zero-row SELECTs that prove the bot tables exist.
var botSchemaProbes []string
