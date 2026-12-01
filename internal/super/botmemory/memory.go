// Package botmemory owns the durable notes a Super bot is reminded of: short
// facts about the team, a bot, a chat or a user. Bots only propose notes; a
// person approves them before they are recalled. It is a feature package: it
// depends only on the standard library and kernel packages, never on storage or
// wiring.
package botmemory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/control"
)

type Layer string

const (
	LayerGlobal Layer = "global"
	LayerBot    Layer = "bot"
	LayerChat   Layer = "chat"
	LayerUser   Layer = "user"
)

// Layers lists the layers in recall order.
var Layers = []Layer{LayerGlobal, LayerBot, LayerChat, LayerUser}

type State string

const (
	StateCandidate State = "candidate"
	StateActive    State = "active"
	StateRejected  State = "rejected"
	StateArchived  State = "archived"
)

const (
	MaxTextBytes = 1000
	MaxKeyBytes  = 256
	// MaxActivePerScope and MaxCandidatesPerScope bound one scope's entries by
	// state; the stores return control.ErrCapacity past them.
	MaxActivePerScope     = 500
	MaxCandidatesPerScope = 200
	// MaxRecallEntries and MaxRecallBytes bound what one Recall returns.
	MaxRecallEntries = 20
	MaxRecallBytes   = 2048
)

func ValidLayer(l Layer) bool {
	return l == LayerGlobal || l == LayerBot || l == LayerChat || l == LayerUser
}

func ValidState(s State) bool {
	return s == StateCandidate || s == StateActive || s == StateRejected || s == StateArchived
}

// Entry is one note. Key says whom it is about: empty for global, a bot handle
// for bot, a chat or user identifier otherwise. Text is whitespace-normalized
// but keeps its letter case; ID derives from the normalized identity, so the
// same note in the same scope, layer and key is always the same entry. Source is
// the id of the task whose bot proposed it, empty when a person added it.
type Entry struct {
	Scope     string    `json:"scope"`
	Owner     string    `json:"owner"`
	ID        string    `json:"id"`
	Layer     Layer     `json:"layer"`
	Key       string    `json:"key"`
	Text      string    `json:"text"`
	State     State     `json:"state"`
	Source    string    `json:"source,omitempty"`
	Version   uint64    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Repository is the durable port. Reads are scoped: another scope's entry is
// control.ErrNotFound.
//
// InsertMemory stores a new entry unless one with the same ID exists in the
// scope; then it returns that entry unchanged and created=false, whatever its
// state. A new candidate past MaxCandidatesPerScope and a new active entry past
// MaxActivePerScope return control.ErrCapacity.
// SaveMemory is a version CAS that replaces only the state: it returns
// control.ErrConflict when the stored version is not expected or the transition
// is illegal, control.ErrDenied when the owner differs, and control.ErrCapacity
// when activating would pass MaxActivePerScope.
// ListMemory returns the owner's entries in the state, oldest first.
// ListActiveMemory returns up to limit active entries of one layer and key,
// oldest first, ties broken by ID.
type Repository interface {
	InsertMemory(ctx context.Context, e Entry) (stored Entry, created bool, err error)
	GetMemory(ctx context.Context, scope, id string) (Entry, error)
	ListMemory(ctx context.Context, scope, owner string, state State) ([]Entry, error)
	SaveMemory(ctx context.Context, expected uint64, next Entry) (Entry, error)
	ListActiveMemory(ctx context.Context, scope string, layer Layer, key string, limit int) ([]Entry, error)
}

// NormalizeText collapses every run of whitespace to one space and trims the
// ends. It is the form stored in Entry.Text.
func NormalizeText(s string) string { return strings.Join(strings.Fields(s), " ") }

// foldText is the form two notes are compared in: normalized, with ASCII
// letters lowercased.
func foldText(s string) string {
	b := []byte(NormalizeText(s))
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// EntryID is the id of the entry for a layer, key and text in a scope. Notes
// that differ only in whitespace or ASCII letter case share it.
func EntryID(scope string, l Layer, key, text string) string {
	h := sha256.New()
	for _, part := range []string{scope, string(l), key, foldText(text)} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return "mem-" + hex.EncodeToString(h.Sum(nil)[:16])
}

func hasBadRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return true
		}
	}
	return false
}

// ValidKey checks a key against its layer.
func ValidKey(l Layer, key string) bool {
	switch l {
	case LayerGlobal:
		return key == ""
	case LayerBot:
		return validHandle(key)
	case LayerChat, LayerUser:
		return key != "" && len(key) <= MaxKeyBytes && utf8.ValidString(key) && !hasBadRune(key)
	}
	return false
}

// ValidText reports whether s, already normalized, is a legal note text.
func ValidText(s string) bool {
	return s != "" && len(s) <= MaxTextBytes && utf8.ValidString(s) && !hasBadRune(s) && s == NormalizeText(s)
}

// Validate checks an entry's own invariants.
func (e Entry) Validate() error {
	if !control.ValidID(e.Scope) || !control.ValidID(e.Owner) || !ValidLayer(e.Layer) || !ValidKey(e.Layer, e.Key) ||
		!ValidText(e.Text) || e.ID != EntryID(e.Scope, e.Layer, e.Key, e.Text) || !ValidState(e.State) ||
		(e.Source != "" && !control.ValidID(e.Source)) || e.Version == 0 || e.CreatedAt.IsZero() || e.UpdatedAt.Before(e.CreatedAt) {
		return control.ErrInvalid
	}
	return nil
}

// CanMove reports whether a review may move an entry from one state to another.
// Candidates are approved or rejected, active entries are archived, an archived
// entry may be restored, and a rejected entry stays rejected.
func CanMove(from, to State) bool {
	switch {
	case from == StateCandidate && (to == StateActive || to == StateRejected):
		return true
	case from == StateActive && to == StateArchived:
		return true
	case from == StateArchived && to == StateActive:
		return true
	}
	return false
}
