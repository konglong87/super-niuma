package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/konglong87/super-niuma/internal/super/task"
)

// migrateTasks creates the task lifecycle and assignment decision tables.
func migrateTasks(ctx context.Context, tx *sql.Tx) error {
	states := make([]string, 0, len(task.States()))
	for _, s := range task.States() {
		states = append(states, "'"+string(s)+"'")
	}
	stateList := strings.Join(states, ",")
	_, err := tx.ExecContext(ctx, fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS super_tasks (
 scope TEXT NOT NULL, id TEXT NOT NULL, owner TEXT NOT NULL,
 title TEXT NOT NULL CHECK(length(CAST(title AS BLOB)) BETWEEN 1 AND %[1]d),
 state TEXT NOT NULL CHECK(state IN (%[2]s)),
 version INTEGER NOT NULL CHECK(version > 0),
 attempt INTEGER NOT NULL CHECK(attempt >= 0),
 failures INTEGER NOT NULL CHECK(failures >= 0),
 review_cycles INTEGER NOT NULL CHECK(review_cycles >= 0),
 assignee TEXT NOT NULL,
 created_at_ms INTEGER NOT NULL, updated_at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,id)
);
CREATE TABLE IF NOT EXISTS super_task_assignments (
 scope TEXT NOT NULL, task_id TEXT NOT NULL,
 attempt INTEGER NOT NULL CHECK(attempt > 0),
 assignee TEXT NOT NULL,
 candidates TEXT NOT NULL CHECK(json_valid(candidates)),
 excluded TEXT NOT NULL CHECK(json_valid(excluded)),
 basis TEXT NOT NULL CHECK(basis IN ('%[3]s','%[4]s','%[5]s','%[6]s')),
 model TEXT NOT NULL,
 reason TEXT NOT NULL CHECK(length(CAST(reason AS BLOB)) <= %[7]d),
 decided_at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,task_id,attempt),
 FOREIGN KEY(scope,task_id) REFERENCES super_tasks(scope,id)
);
CREATE TABLE IF NOT EXISTS super_task_events (
 scope TEXT NOT NULL, task_id TEXT NOT NULL,
 seq INTEGER NOT NULL CHECK(seq > 0),
 from_state TEXT NOT NULL CHECK(from_state = '' OR from_state IN (%[2]s)),
 to_state TEXT NOT NULL CHECK(to_state IN (%[2]s)),
 attempt INTEGER NOT NULL CHECK(attempt >= 0),
 actor TEXT NOT NULL,
 reason TEXT NOT NULL CHECK(length(CAST(reason AS BLOB)) <= %[7]d),
 at_ms INTEGER NOT NULL,
 PRIMARY KEY(scope,task_id,seq),
 FOREIGN KEY(scope,task_id) REFERENCES super_tasks(scope,id)
);`, task.MaxTitleBytes, stateList, task.BasisExplicit, task.BasisRule, task.BasisLLM, task.BasisFallback, task.MaxReasonBytes))
	return err
}

// taskSchemaProbes are zero-row SELECTs that prove the task tables exist.
var taskSchemaProbes = []string{
	"SELECT scope,id,owner,title,state,version,attempt,failures,review_cycles,assignee,created_at_ms,updated_at_ms FROM super_tasks LIMIT 0",
	"SELECT scope,task_id,attempt,assignee,candidates,excluded,basis,model,reason,decided_at_ms FROM super_task_assignments LIMIT 0",
	"SELECT scope,task_id,seq,from_state,to_state,attempt,actor,reason,at_ms FROM super_task_events LIMIT 0",
}
