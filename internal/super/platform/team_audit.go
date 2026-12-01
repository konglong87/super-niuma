package platform

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"sort"
	"time"

	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// The audit timeline merges four durable sources into one newest-first list:
// task transition events, routing decisions, handoff records and memory
// entries (a memory yields one entry for its creation and, once its state was
// changed, one more for that change).
//
// Two items can share a millisecond, so the order is total: time, then the
// source's rank, then the source's own key, all descending. A cursor names the
// last item of a page by exactly those fields; the next page is everything that
// sorts after it. Every source is read with the same bound and the same order,
// so pages never repeat or skip an item.

// AuditKind says which source an item came from.
type AuditKind string

const (
	AuditTaskEvent  AuditKind = "task_event"
	AuditAssignment AuditKind = "assignment"
	AuditHandoff    AuditKind = "handoff"
	AuditMemory     AuditKind = "memory"
)

const (
	// AuditPageMax is the most items one page holds; AuditPageDefault is used
	// when the caller names no size.
	AuditPageMax     = 100
	AuditPageDefault = 50

	// auditDetailMax bounds an item's detail text, in bytes.
	auditDetailMax = 1000
	maxCursorBytes = 512
)

// Ranks order the sources inside one millisecond (higher comes first).
const (
	rankTaskEvent = iota + 1
	rankAssignment
	rankHandoff
	rankMemoryCreated
	rankMemoryUpdated
)

// AuditItem is one entry of the timeline. Summary is a short stable token the
// UI can translate; Detail is free text taken from the record (reasons, text)
// and is cut to a safe length.
//
//	task_event  summary "<from>-><to>" ("->recorded" for creation), detail the reason
//	assignment  summary the basis (explicit, rule, llm, fallback), actor the assignee, detail the reason
//	handoff     summary accepted or rejected, actor the proposer, task_id the parent, detail "<to>: <text or reason code>"
//	memory      summary "created" or the state it was moved to, actor the owner, task_id its source task, detail "[layer] text"
type AuditItem struct {
	At      time.Time `json:"at"`
	Kind    AuditKind `json:"kind"`
	TaskID  string    `json:"task_id"`
	Actor   string    `json:"actor"`
	Summary string    `json:"summary"`
	Detail  string    `json:"detail"`

	rank int
	key1 string
	key2 int64
}

// AuditPage is one page of the timeline. Next is an opaque cursor for the page
// after it, empty when this was the last.
type AuditPage struct {
	Items []AuditItem `json:"items"`
	Next  string      `json:"next"`
}

// auditStore is what the timeline needs from the durable store.
type auditStore interface {
	AuditTaskEvents(ctx context.Context, scope, owner string, b sqlitestore.AuditBound, limit int) ([]task.Event, error)
	AuditAssignments(ctx context.Context, scope, owner string, b sqlitestore.AuditBound, limit int) ([]task.Assignment, error)
	AuditHandoffs(ctx context.Context, scope, owner string, b sqlitestore.AuditBound, limit int) ([]handoff.Handoff, error)
	AuditMemories(ctx context.Context, scope, owner string, updated bool, b sqlitestore.AuditBound, limit int) ([]botmemory.Entry, error)
}

// auditCursor is the decoded form of a cursor.
type auditCursor struct {
	At   int64  `json:"a"`
	Rank int    `json:"r"`
	Key1 string `json:"k"`
	Key2 int64  `json:"n"`
}

func encodeCursor(it AuditItem) string {
	data, _ := json.Marshal(auditCursor{At: it.At.UnixMilli(), Rank: it.rank, Key1: it.key1, Key2: it.key2})
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeCursor(s string) (auditCursor, error) {
	var c auditCursor
	if len(s) > maxCursorBytes {
		return c, control.ErrInvalid
	}
	data, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(data, &c) != nil {
		return c, control.ErrInvalid
	}
	if c.At < 0 || c.Rank < rankTaskEvent || c.Rank > rankMemoryUpdated || !control.ValidID(c.Key1) || c.Key2 < 0 {
		return c, control.ErrInvalid
	}
	return c, nil
}

// boundFor is where a source of the given rank resumes after the cursor c: a
// source that sorts before the cursor's within one millisecond has already
// shown that millisecond; one that sorts after it has not.
func boundFor(c *auditCursor, rank int) sqlitestore.AuditBound {
	switch {
	case c == nil:
		return sqlitestore.AuditBound{}
	case rank > c.Rank:
		return sqlitestore.AuditBound{Mode: sqlitestore.AuditTimeBefore, AtMS: c.At}
	case rank < c.Rank:
		return sqlitestore.AuditBound{Mode: sqlitestore.AuditTimeAtOrBefore, AtMS: c.At}
	}
	return sqlitestore.AuditBound{Mode: sqlitestore.AuditKeyBefore, AtMS: c.At, Key1: c.Key1, Key2: c.Key2}
}

// auditLess orders items newest first.
func auditLess(a, b AuditItem) bool {
	if !a.At.Equal(b.At) {
		return a.At.After(b.At)
	}
	if a.rank != b.rank {
		return a.rank > b.rank
	}
	if a.key1 != b.key1 {
		return a.key1 > b.key1
	}
	return a.key2 > b.key2
}

// Audit returns one page of the principal's audit timeline, newest first. before
// is the Next of the previous page, empty for the first page. limit is clamped to
// 1..AuditPageMax and defaults to AuditPageDefault when not positive. A cursor
// this method did not issue is control.ErrInvalid.
func (t *Team) Audit(ctx context.Context, p control.Principal, before string, limit int) (AuditPage, error) {
	store, ok := t.store.(auditStore)
	if !ok {
		return AuditPage{}, control.ErrUnavailable
	}
	if !control.ValidID(p.Scope) || !control.ValidID(p.Owner) {
		return AuditPage{}, control.ErrInvalid
	}
	switch {
	case limit < 1:
		limit = AuditPageDefault
	case limit > AuditPageMax:
		limit = AuditPageMax
	}
	var cur *auditCursor
	if before != "" {
		c, err := decodeCursor(before)
		if err != nil {
			return AuditPage{}, err
		}
		cur = &c
	}
	// One more than a page from every source: the page's items and the proof
	// that there is another page are both within the union of those.
	n := limit + 1
	var all []AuditItem
	events, err := store.AuditTaskEvents(ctx, p.Scope, p.Owner, boundFor(cur, rankTaskEvent), n)
	if err != nil {
		return AuditPage{}, err
	}
	for _, e := range events {
		all = append(all, eventItem(e))
	}
	assignments, err := store.AuditAssignments(ctx, p.Scope, p.Owner, boundFor(cur, rankAssignment), n)
	if err != nil {
		return AuditPage{}, err
	}
	for _, a := range assignments {
		all = append(all, assignmentItem(a))
	}
	handoffs, err := store.AuditHandoffs(ctx, p.Scope, p.Owner, boundFor(cur, rankHandoff), n)
	if err != nil {
		return AuditPage{}, err
	}
	for _, h := range handoffs {
		all = append(all, handoffItem(h))
	}
	for _, updated := range []bool{false, true} {
		rank := rankMemoryCreated
		if updated {
			rank = rankMemoryUpdated
		}
		entries, err := store.AuditMemories(ctx, p.Scope, p.Owner, updated, boundFor(cur, rank), n)
		if err != nil {
			return AuditPage{}, err
		}
		for _, e := range entries {
			all = append(all, memoryItem(e, updated))
		}
	}
	sort.Slice(all, func(i, j int) bool { return auditLess(all[i], all[j]) })
	page := AuditPage{Items: all}
	if len(all) > limit {
		page.Items = all[:limit]
		page.Next = encodeCursor(page.Items[limit-1])
	}
	if page.Items == nil {
		page.Items = []AuditItem{}
	}
	return page, nil
}

func eventItem(e task.Event) AuditItem {
	return AuditItem{At: e.At, Kind: AuditTaskEvent, TaskID: e.TaskID, Actor: e.Actor, Summary: string(e.From) + "->" + string(e.To),
		Detail: clip(e.Reason), rank: rankTaskEvent, key1: e.TaskID, key2: int64(e.Seq)}
}

func assignmentItem(a task.Assignment) AuditItem {
	return AuditItem{At: a.DecidedAt, Kind: AuditAssignment, TaskID: a.TaskID, Actor: a.Assignee, Summary: string(a.Basis),
		Detail: clip(a.Reason), rank: rankAssignment, key1: a.TaskID, key2: int64(a.Attempt)}
}

func handoffItem(h handoff.Handoff) AuditItem {
	detail := h.To + ": " + h.Text
	if h.State == handoff.StateRejected {
		detail = h.To + ": " + string(h.Reason)
	}
	return AuditItem{At: h.CreatedAt, Kind: AuditHandoff, TaskID: h.ParentTask, Actor: h.From, Summary: string(h.State),
		Detail: clip(detail), rank: rankHandoff, key1: h.ID}
}

func memoryItem(e botmemory.Entry, updated bool) AuditItem {
	it := AuditItem{At: e.CreatedAt, Kind: AuditMemory, TaskID: e.Source, Actor: e.Owner, Summary: "created",
		Detail: clip("[" + string(e.Layer) + "] " + e.Text), rank: rankMemoryCreated, key1: e.ID}
	if updated {
		it.At, it.Summary, it.rank = e.UpdatedAt, string(e.State), rankMemoryUpdated
	}
	return it
}

// clip cuts s to auditDetailMax bytes without splitting a character.
func clip(s string) string {
	if len(s) <= auditDetailMax {
		return s
	}
	cut := auditDetailMax
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut]
}
