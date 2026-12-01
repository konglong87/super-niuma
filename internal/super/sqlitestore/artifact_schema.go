package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateArtifacts creates the artifact tables. Owned by the artifact store work.
func migrateArtifacts(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS super_artifacts (
 scope TEXT NOT NULL, id TEXT NOT NULL, task_id TEXT NOT NULL, path TEXT NOT NULL,
 created_at INTEGER NOT NULL CHECK(created_at>0),
 PRIMARY KEY(scope,id),
 UNIQUE(scope,task_id,path)
);
CREATE TABLE IF NOT EXISTS super_artifact_versions (
 scope TEXT NOT NULL, artifact_id TEXT NOT NULL,
 version INTEGER NOT NULL CHECK(version>0),
 attempt INTEGER NOT NULL CHECK(attempt>0),
 sha256 TEXT NOT NULL CHECK(length(sha256)=64),
 bytes INTEGER NOT NULL CHECK(bytes>=0),
 producer TEXT NOT NULL,
 created_at INTEGER NOT NULL CHECK(created_at>0),
 PRIMARY KEY(scope,artifact_id,version),
 FOREIGN KEY(scope,artifact_id) REFERENCES super_artifacts(scope,id)
);`)
	return err
}

// artifactSchemaProbes are zero-row SELECTs that prove the artifact tables exist.
var artifactSchemaProbes = []string{
	`SELECT scope,id,task_id,path,created_at FROM super_artifacts LIMIT 0`,
	`SELECT scope,artifact_id,version,attempt,sha256,bytes,producer,created_at FROM super_artifact_versions LIMIT 0`,
}
