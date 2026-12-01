// Package artifact stores versioned, hash-verified snapshots of files that a
// task attempt produced. A logical artifact is (scope, task_id, path); every
// registered content change adds a version. Snapshots live in a private
// directory owned by the caller, so a later change to the working tree can
// never alter what a reference points at.
package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/control"
)

const (
	// MaxBytes bounds one snapshot. It is enforced on register and on read.
	MaxBytes = 4 << 20
	// MaxAttempt bounds the attempt number accepted from callers.
	MaxAttempt = 1 << 16
	// MaxList bounds how many artifacts List returns.
	MaxList = 1000
)

var (
	ErrInvalid     = errors.New("invalid Super artifact request")
	ErrNotFound    = errors.New("Super artifact not found")
	ErrChanged     = errors.New("Super artifact file changed after its write receipt")
	ErrTampered    = errors.New("Super artifact snapshot failed verification")
	ErrUnavailable = errors.New("Super artifact store unavailable")
)

// Ref identifies one immutable artifact version. Its text form is id@version;
// SHA256 is optional when a Ref is parsed from text and, when present, must
// match the stored version.
type Ref struct {
	ID      string
	Version uint64
	SHA256  string
}

func (r Ref) String() string { return r.ID + "@" + strconv.FormatUint(r.Version, 10) }

// ParseRef parses the canonical id@version text form.
func ParseRef(s string) (Ref, error) {
	i := strings.LastIndexByte(s, '@')
	if i <= 0 {
		return Ref{}, ErrInvalid
	}
	version, err := strconv.ParseUint(s[i+1:], 10, 64)
	r := Ref{ID: s[:i], Version: version}
	if err != nil || r.Validate() != nil || r.String() != s {
		return Ref{}, ErrInvalid
	}
	return r, nil
}

func (r Ref) Validate() error {
	if !validName(r.ID) || r.Version == 0 || (r.SHA256 != "" && !validSHA256(r.SHA256)) {
		return ErrInvalid
	}
	return nil
}

// Artifact is one stored version of a logical artifact.
type Artifact struct {
	Ref         Ref
	Scope       string
	TaskID      string
	Path        string
	Attempt     int
	Producer    string
	Bytes       int64
	CreatedAtMS int64
}

// Draft is a version that is about to be recorded. The repository assigns the
// version number.
type Draft struct {
	Scope       string
	TaskID      string
	Path        string
	Attempt     int
	Producer    string
	SHA256      string
	Bytes       int64
	CreatedAtMS int64
}

// Repository persists artifact metadata. Implementations must make Record
// atomic: concurrent calls for one logical artifact never share a version.
type Repository interface {
	// RecordArtifact adds the next version of the logical artifact, or, when the latest
	// version already has the same SHA-256, returns that version unchanged.
	RecordArtifact(ctx context.Context, d Draft) (Artifact, error)
	// GetArtifact returns one version. A version in another scope is ErrNotFound.
	GetArtifact(ctx context.Context, scope string, ref Ref) (Artifact, error)
	// LatestArtifact returns the newest version of (scope, taskID, path).
	LatestArtifact(ctx context.Context, scope, taskID, path string) (Artifact, error)
	// ListArtifacts returns the newest version of every artifact of a task, ordered by
	// path and capped at MaxList.
	ListArtifacts(ctx context.Context, scope, taskID string) ([]Artifact, error)
}

// NewID derives the stable logical artifact ID.
func NewID(scope, taskID, path string) string {
	h := sha256.Sum256([]byte(scope + "\x00" + taskID + "\x00" + path))
	return "art-" + hex.EncodeToString(h[:16])
}

func (d Draft) Validate() error {
	if !validName(d.Scope) || !validName(d.TaskID) || !validName(d.Producer) || !ValidPath(d.Path) || d.Attempt < 1 || d.Attempt > MaxAttempt || !validSHA256(d.SHA256) || d.Bytes < 0 || d.Bytes > MaxBytes || d.CreatedAtMS <= 0 {
		return ErrInvalid
	}
	return nil
}

// Validate checks a stored version, as read back from a repository.
func (a Artifact) Validate() error {
	d := Draft{Scope: a.Scope, TaskID: a.TaskID, Path: a.Path, Attempt: a.Attempt, Producer: a.Producer, SHA256: a.Ref.SHA256, Bytes: a.Bytes, CreatedAtMS: a.CreatedAtMS}
	if d.Validate() != nil || a.Ref.Validate() != nil || a.Ref.SHA256 == "" || a.Ref.ID != NewID(a.Scope, a.TaskID, a.Path) {
		return ErrInvalid
	}
	return nil
}

// ValidPath accepts only the clean relative slash paths the control layer
// accepts, plus valid UTF-8 without control characters.
func ValidPath(p string) bool {
	if !control.ValidPath(p) || !utf8.ValidString(p) {
		return false
	}
	for _, c := range p {
		if unicode.IsControl(c) {
			return false
		}
	}
	return true
}

// validName accepts control IDs that are safe as one directory name.
func validName(s string) bool { return control.ValidID(s) && s[0] != '.' }

func validSHA256(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
