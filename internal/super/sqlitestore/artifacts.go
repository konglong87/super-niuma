package sqlitestore

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/konglong87/super-niuma/internal/super/artifact"
)

var _ artifact.Repository = (*Store)(nil)

const (
	artifactSelect   = `SELECT a.id,v.version,v.sha256,a.scope,a.task_id,a.path,v.attempt,v.producer,v.bytes,v.created_at FROM super_artifacts a JOIN super_artifact_versions v ON v.scope=a.scope AND v.artifact_id=a.id`
	artifactIsLatest = `v.version=(SELECT max(version) FROM super_artifact_versions WHERE scope=a.scope AND artifact_id=a.id)`
)

func artifactStorageError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, sql.ErrNoRows) {
		return artifact.ErrNotFound
	}
	slog.WarnContext(ctx, "Super artifact storage operation failed", "component", "super.sqlitestore", "code", "storage_failed")
	return artifact.ErrUnavailable
}

func scanArtifact(row rowScanner) (artifact.Artifact, error) {
	var a artifact.Artifact
	if err := row.Scan(&a.Ref.ID, &a.Ref.Version, &a.Ref.SHA256, &a.Scope, &a.TaskID, &a.Path, &a.Attempt, &a.Producer, &a.Bytes, &a.CreatedAtMS); err != nil {
		return artifact.Artifact{}, err
	}
	if a.Validate() != nil {
		return artifact.Artifact{}, artifact.ErrUnavailable
	}
	return a, nil
}

func artifactResult(ctx context.Context, row rowScanner) (artifact.Artifact, error) {
	a, err := scanArtifact(row)
	if errors.Is(err, artifact.ErrUnavailable) {
		return artifact.Artifact{}, err
	}
	if err != nil {
		return artifact.Artifact{}, artifactStorageError(ctx, err)
	}
	return a, nil
}

// RecordArtifact adds the next version of a logical artifact in one transaction. A
// draft whose hash equals the latest version's returns that version unchanged.
func (s *Store) RecordArtifact(ctx context.Context, d artifact.Draft) (artifact.Artifact, error) {
	if err := d.Validate(); err != nil {
		return artifact.Artifact{}, err
	}
	id := artifact.NewID(d.Scope, d.TaskID, d.Path)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return artifact.Artifact{}, artifactStorageError(ctx, err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO super_artifacts(scope,id,task_id,path,created_at) VALUES(?,?,?,?,?)`, d.Scope, id, d.TaskID, d.Path, d.CreatedAtMS); err != nil {
		return artifact.Artifact{}, artifactStorageError(ctx, err)
	}
	var taskID, path string
	if err = tx.QueryRowContext(ctx, `SELECT task_id,path FROM super_artifacts WHERE scope=? AND id=?`, d.Scope, id).Scan(&taskID, &path); err != nil {
		return artifact.Artifact{}, artifactStorageError(ctx, err)
	}
	if taskID != d.TaskID || path != d.Path {
		return artifact.Artifact{}, artifact.ErrInvalid
	}
	var latest uint64
	var sha string
	err = tx.QueryRowContext(ctx, `SELECT version,sha256 FROM super_artifact_versions WHERE scope=? AND artifact_id=? ORDER BY version DESC LIMIT 1`, d.Scope, id).Scan(&latest, &sha)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return artifact.Artifact{}, artifactStorageError(ctx, err)
	}
	if latest > 0 && sha == d.SHA256 {
		return artifactResult(ctx, tx.QueryRowContext(ctx, artifactSelect+` WHERE a.scope=? AND a.id=? AND v.version=?`, d.Scope, id, latest))
	}
	next := latest + 1
	if _, err = tx.ExecContext(ctx, `INSERT INTO super_artifact_versions(scope,artifact_id,version,attempt,sha256,bytes,producer,created_at) VALUES(?,?,?,?,?,?,?,?)`, d.Scope, id, next, d.Attempt, d.SHA256, d.Bytes, d.Producer, d.CreatedAtMS); err != nil {
		return artifact.Artifact{}, artifactStorageError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return artifact.Artifact{}, artifactStorageError(ctx, err)
	}
	return artifact.Artifact{Ref: artifact.Ref{ID: id, Version: next, SHA256: d.SHA256}, Scope: d.Scope, TaskID: d.TaskID, Path: d.Path, Attempt: d.Attempt, Producer: d.Producer, Bytes: d.Bytes, CreatedAtMS: d.CreatedAtMS}, nil
}

// GetArtifact returns one version of an artifact in the given scope.
func (s *Store) GetArtifact(ctx context.Context, scope string, ref artifact.Ref) (artifact.Artifact, error) {
	if ref.Validate() != nil {
		return artifact.Artifact{}, artifact.ErrInvalid
	}
	return artifactResult(ctx, s.db.QueryRowContext(ctx, artifactSelect+` WHERE a.scope=? AND a.id=? AND v.version=?`, scope, ref.ID, ref.Version))
}

// LatestArtifact returns the newest version of (scope, taskID, path).
func (s *Store) LatestArtifact(ctx context.Context, scope, taskID, path string) (artifact.Artifact, error) {
	return artifactResult(ctx, s.db.QueryRowContext(ctx, artifactSelect+` WHERE a.scope=? AND a.task_id=? AND a.path=? AND `+artifactIsLatest, scope, taskID, path))
}

// ListArtifacts returns the newest version of every artifact of a task, ordered by path.
func (s *Store) ListArtifacts(ctx context.Context, scope, taskID string) ([]artifact.Artifact, error) {
	rows, err := s.db.QueryContext(ctx, artifactSelect+` WHERE a.scope=? AND a.task_id=? AND `+artifactIsLatest+` ORDER BY a.path LIMIT ?`, scope, taskID, artifact.MaxList)
	if err != nil {
		return nil, artifactStorageError(ctx, err)
	}
	defer rows.Close()
	out := []artifact.Artifact{}
	for rows.Next() {
		a, err := scanArtifact(rows)
		if errors.Is(err, artifact.ErrUnavailable) {
			return nil, err
		}
		if err != nil {
			return nil, artifactStorageError(ctx, err)
		}
		out = append(out, a)
	}
	if err = rows.Err(); err != nil {
		return nil, artifactStorageError(ctx, err)
	}
	return out, nil
}
