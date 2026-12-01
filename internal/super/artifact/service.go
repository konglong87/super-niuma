package artifact

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/konglong87/super-niuma/internal/super/execution"
)

const (
	directoryMode = 0700
	fileMode      = 0600
)

// Service registers and reads artifact snapshots. Snapshots live under the
// directory given to NewService, normally <state>/artifacts.
type Service struct {
	repo     Repository
	dir      string
	maxBytes int64
	now      func() time.Time
}

func NewService(repo Repository, snapshotDir string) (*Service, error) {
	if repo == nil || !filepath.IsAbs(snapshotDir) || filepath.Clean(snapshotDir) != snapshotDir || strings.ContainsAny(snapshotDir, "\x00\n\r") {
		return nil, ErrInvalid
	}
	if err := os.MkdirAll(snapshotDir, directoryMode); err != nil {
		return nil, ErrUnavailable
	}
	info, err := os.Lstat(snapshotDir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != directoryMode {
		return nil, ErrUnavailable
	}
	return &Service{repo: repo, dir: snapshotDir, maxBytes: MaxBytes, now: time.Now}, nil
}

// RegisterInput describes one file a task attempt wrote. Receipt comes from
// the trusted file tool, never from model text.
type RegisterInput struct {
	Scope    string
	TaskID   string
	Attempt  int
	Producer string
	WorkRoot string
	Receipt  execution.WriteReceipt
}

// Register verifies the file against its write receipt, stores a private
// snapshot, then records the version. A snapshot may exist without a record
// after a crash; a record never exists without its snapshot.
func (s *Service) Register(ctx context.Context, in RegisterInput) (Artifact, error) {
	if err := ctx.Err(); err != nil {
		return Artifact{}, err
	}
	d := Draft{Scope: in.Scope, TaskID: in.TaskID, Path: in.Receipt.Path, Attempt: in.Attempt, Producer: in.Producer, SHA256: in.Receipt.SHA256, Bytes: in.Receipt.Bytes, CreatedAtMS: s.now().UnixMilli()}
	if d.Validate() != nil || d.Bytes > s.maxBytes || !filepath.IsAbs(in.WorkRoot) || filepath.Clean(in.WorkRoot) != in.WorkRoot || strings.ContainsAny(in.WorkRoot, "\x00\n\r") {
		return Artifact{}, ErrInvalid
	}
	data, err := readWorkFile(ctx, in.WorkRoot, d.Path, d.Bytes, s.maxBytes)
	if err != nil {
		return Artifact{}, err
	}
	if sum := sha256.Sum256(data); subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(d.SHA256)) != 1 {
		return Artifact{}, ErrChanged
	}
	// An identical latest version needs no new snapshot.
	latest, err := s.repo.LatestArtifact(ctx, d.Scope, d.TaskID, d.Path)
	if err == nil && latest.Ref.SHA256 == d.SHA256 {
		return latest, nil
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Artifact{}, err
	}
	if err = s.writeSnapshot(ctx, snapshotPath(d.Scope, d.TaskID, d.Attempt, d.SHA256, d.Path), data); err != nil {
		return Artifact{}, err
	}
	return s.repo.RecordArtifact(ctx, d)
}

// Read returns a version and its verified content. Anything outside the scope
// is ErrNotFound; a snapshot that no longer matches its recorded hash is
// ErrTampered.
func (s *Service) Read(ctx context.Context, scope string, ref Ref) (Artifact, []byte, error) {
	if err := ctx.Err(); err != nil {
		return Artifact{}, nil, err
	}
	if !validName(scope) || ref.Validate() != nil {
		return Artifact{}, nil, ErrInvalid
	}
	a, err := s.repo.GetArtifact(ctx, scope, ref)
	if err != nil {
		return Artifact{}, nil, err
	}
	if a.Scope != scope || a.Ref.ID != ref.ID || a.Ref.Version != ref.Version || a.Validate() != nil {
		return Artifact{}, nil, ErrUnavailable
	}
	if ref.SHA256 != "" && ref.SHA256 != a.Ref.SHA256 {
		return Artifact{}, nil, ErrNotFound
	}
	data, err := s.readSnapshot(ctx, snapshotPath(a.Scope, a.TaskID, a.Attempt, a.Ref.SHA256, a.Path), a.Bytes)
	if err != nil {
		return Artifact{}, nil, err
	}
	if sum := sha256.Sum256(data); subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(a.Ref.SHA256)) != 1 {
		return Artifact{}, nil, ErrTampered
	}
	return a, data, nil
}

// Latest returns the newest version of one logical artifact.
func (s *Service) Latest(ctx context.Context, scope, taskID, path string) (Artifact, error) {
	if !validName(scope) || !validName(taskID) || !ValidPath(path) {
		return Artifact{}, ErrInvalid
	}
	return s.repo.LatestArtifact(ctx, scope, taskID, path)
}

// List returns the newest version of every artifact a task produced.
func (s *Service) List(ctx context.Context, scope, taskID string) ([]Artifact, error) {
	if !validName(scope) || !validName(taskID) {
		return nil, ErrInvalid
	}
	return s.repo.ListArtifacts(ctx, scope, taskID)
}
