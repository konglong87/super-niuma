package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/konglong87/super-niuma/internal/super/handoff"
)

// migrateHandoffs creates the handoff audit table. A record is never edited or
// deleted after insert, which the triggers enforce for every writer. The
// derived child task id is unique per scope, so a task has at most one parent.
func migrateHandoffs(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS super_handoffs (
 scope TEXT NOT NULL, id TEXT NOT NULL, owner TEXT NOT NULL,
 parent_task TEXT NOT NULL CHECK(length(CAST(parent_task AS BLOB)) BETWEEN 1 AND %[1]d),
 child_task TEXT NOT NULL CHECK(length(CAST(child_task AS BLOB)) BETWEEN 1 AND %[1]d),
 seq INTEGER NOT NULL CHECK(seq BETWEEN 1 AND %[2]d),
 from_handle TEXT NOT NULL CHECK(length(from_handle) BETWEEN 2 AND 32),
 to_handle TEXT NOT NULL CHECK(length(to_handle) BETWEEN 2 AND 32),
 text TEXT NOT NULL CHECK(length(CAST(text AS BLOB)) <= %[3]d),
 refs TEXT NOT NULL CHECK(length(CAST(refs AS BLOB)) BETWEEN 2 AND 16384),
 state TEXT NOT NULL CHECK(state IN ('%[4]s','%[5]s')),
 reason TEXT NOT NULL,
 depth INTEGER NOT NULL CHECK(depth >= 1),
 created_at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,id),
 UNIQUE(scope,parent_task,seq),
 UNIQUE(scope,child_task),
 CHECK((state='%[4]s' AND reason='') OR (state='%[5]s' AND reason<>''))
);
CREATE INDEX IF NOT EXISTS super_handoffs_parent ON super_handoffs(scope,parent_task,state);
CREATE TRIGGER IF NOT EXISTS super_handoffs_no_update BEFORE UPDATE ON super_handoffs
BEGIN SELECT RAISE(ABORT, 'super_handoffs is append-only'); END;
CREATE TRIGGER IF NOT EXISTS super_handoffs_no_delete BEFORE DELETE ON super_handoffs
BEGIN SELECT RAISE(ABORT, 'super_handoffs is append-only'); END;`,
		handoff.MaxTaskIDBytes, handoff.MaxSeq, handoff.MaxTextBytes, handoff.StateAccepted, handoff.StateRejected))
	return err
}

// handoffSchemaProbes are zero-row SELECTs that prove the handoff tables exist.
var handoffSchemaProbes = []string{
	"SELECT scope,id,owner,parent_task,child_task,seq,from_handle,to_handle,text,refs,state,reason,depth,created_at_ms FROM super_handoffs LIMIT 0",
}
