package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/konglong87/super-niuma/internal/super/bot"
)

// migrateBots creates the bot roster table. scope, handle, owner and created_at
// can never change after insert, which the trigger enforces for every writer.
func migrateBots(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS super_bots (
 scope TEXT NOT NULL, handle TEXT NOT NULL, owner TEXT NOT NULL,
 display_name TEXT NOT NULL CHECK(length(CAST(display_name AS BLOB)) BETWEEN 1 AND %[1]d),
 responsibility TEXT NOT NULL CHECK(length(CAST(responsibility AS BLOB)) BETWEEN 1 AND %[2]d),
 profile_id TEXT NOT NULL CHECK(profile_id <> ''),
 role TEXT NOT NULL CHECK(role IN ('%[3]s','%[4]s')),
 enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
 version INTEGER NOT NULL CHECK(version > 0),
 created_at_ms INTEGER NOT NULL, updated_at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,handle),
 CHECK(length(handle) BETWEEN 2 AND 32)
);
CREATE TRIGGER IF NOT EXISTS super_bots_immutable BEFORE UPDATE OF scope, handle, owner, created_at_ms ON super_bots
BEGIN SELECT RAISE(ABORT, 'super_bots identity is immutable'); END;`,
		bot.MaxDisplayNameBytes, bot.MaxResponsibilityBytes, bot.RoleWorker, bot.RoleReviewer))
	return err
}

// botSchemaProbes are zero-row SELECTs that prove the bot tables exist.
var botSchemaProbes = []string{
	"SELECT scope,handle,owner,display_name,responsibility,profile_id,role,enabled,version,created_at_ms,updated_at_ms FROM super_bots LIMIT 0",
}
