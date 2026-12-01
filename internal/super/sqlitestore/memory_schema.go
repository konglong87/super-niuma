package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/konglong87/super-niuma/internal/super/botmemory"
)

// migrateMemories creates the bot memory table. Identity fields and the text can
// never change after insert and a rejected entry can never leave that state or
// return to candidate, which the triggers enforce for every writer.
func migrateMemories(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS super_memories (
 scope TEXT NOT NULL, id TEXT NOT NULL, owner TEXT NOT NULL,
 layer TEXT NOT NULL CHECK(layer IN ('%[1]s','%[2]s','%[3]s','%[4]s')),
 layer_key TEXT NOT NULL CHECK(length(CAST(layer_key AS BLOB)) <= %[5]d AND ((layer = '%[1]s') = (layer_key = ''))),
 body TEXT NOT NULL CHECK(length(CAST(body AS BLOB)) BETWEEN 1 AND %[6]d),
 state TEXT NOT NULL CHECK(state IN ('%[7]s','%[8]s','%[9]s','%[10]s')),
 source TEXT NOT NULL,
 version INTEGER NOT NULL CHECK(version > 0),
 created_at_ms INTEGER NOT NULL, updated_at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,id)
);
CREATE INDEX IF NOT EXISTS super_memories_recall ON super_memories(scope, state, layer, layer_key, created_at_ms, id);
CREATE INDEX IF NOT EXISTS super_memories_owner ON super_memories(scope, owner, state, created_at_ms, id);
CREATE TRIGGER IF NOT EXISTS super_memories_immutable BEFORE UPDATE OF scope, id, owner, layer, layer_key, body, source, created_at_ms ON super_memories
BEGIN SELECT RAISE(ABORT, 'super_memories identity is immutable'); END;
CREATE TRIGGER IF NOT EXISTS super_memories_state BEFORE UPDATE OF state ON super_memories
WHEN OLD.state = '%[9]s' OR (NEW.state = '%[7]s' AND OLD.state <> '%[7]s')
BEGIN SELECT RAISE(ABORT, 'super_memories state change is not allowed'); END;`,
		botmemory.LayerGlobal, botmemory.LayerBot, botmemory.LayerChat, botmemory.LayerUser, botmemory.MaxKeyBytes, botmemory.MaxTextBytes,
		botmemory.StateCandidate, botmemory.StateActive, botmemory.StateRejected, botmemory.StateArchived))
	return err
}

// memorySchemaProbes are zero-row SELECTs that prove the bot memory tables exist.
var memorySchemaProbes = []string{
	"SELECT scope,id,owner,layer,layer_key,body,state,source,version,created_at_ms,updated_at_ms FROM super_memories LIMIT 0",
}
