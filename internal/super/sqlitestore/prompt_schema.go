package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/konglong87/super-niuma/internal/super/prompt"
)

// migratePrompts creates the skill and routine table. Identity columns
// (scope, id, owner, name, kind, created_at) can never change after insert,
// which the trigger enforces for every writer. A skill never has a schedule or
// a fired slot; a routine always has a bot and a schedule.
func migratePrompts(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS super_prompts (
 scope TEXT NOT NULL, id TEXT NOT NULL, owner TEXT NOT NULL, name TEXT NOT NULL,
 kind TEXT NOT NULL CHECK(kind IN ('%[1]s','%[2]s')),
 bot_handle TEXT NOT NULL,
 body TEXT NOT NULL CHECK(length(CAST(body AS BLOB)) BETWEEN 1 AND %[3]d),
 schedule TEXT NOT NULL CHECK(length(CAST(schedule AS BLOB)) <= 128),
 enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
 version INTEGER NOT NULL CHECK(version > 0),
 last_slot_ms INTEGER,
 created_at_ms INTEGER NOT NULL, updated_at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,id),
 UNIQUE(scope,name),
 UNIQUE(id),
 CHECK(length(name) BETWEEN 2 AND 32),
 CHECK((kind='%[2]s' AND bot_handle<>'' AND schedule<>'') OR (kind='%[1]s' AND schedule='' AND last_slot_ms IS NULL))
);
CREATE INDEX IF NOT EXISTS super_prompts_routines ON super_prompts(scope) WHERE kind='%[2]s' AND enabled=1;
CREATE TRIGGER IF NOT EXISTS super_prompts_immutable BEFORE UPDATE OF scope, id, owner, name, kind, created_at_ms ON super_prompts
BEGIN SELECT RAISE(ABORT, 'super_prompts identity is immutable'); END;`,
		prompt.KindSkill, prompt.KindRoutine, prompt.MaxBodyBytes))
	return err
}

// promptSchemaProbes are zero-row SELECTs that prove the prompt and routine tables exist.
var promptSchemaProbes = []string{
	"SELECT scope,id,owner,name,kind,bot_handle,body,schedule,enabled,version,last_slot_ms,created_at_ms,updated_at_ms FROM super_prompts LIMIT 0",
}
