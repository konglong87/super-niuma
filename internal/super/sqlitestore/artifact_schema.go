package sqlitestore

import (
	"context"
	"database/sql"
)

// migrateArtifacts creates the artifact tables. Owned by the artifact store work.
func migrateArtifacts(ctx context.Context, tx *sql.Tx) error { return nil }

// artifactSchemaProbes are zero-row SELECTs that prove the artifact tables exist.
var artifactSchemaProbes []string
