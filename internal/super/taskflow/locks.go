package taskflow

import (
	"context"
	"sync"
)

// keyedLocks gives each key its own mutex, held only while some caller wants
// it: an entry is dropped as soon as the last caller lets go, so the map never
// grows with the number of tasks seen. The zero value is ready to use.
type keyedLocks struct {
	mu sync.Mutex
	m  map[string]*lockEntry
}

type lockEntry struct {
	held chan struct{} // holds one token while the key is locked
	refs int           // callers that hold or are waiting for the key
}

// enter registers interest in key and returns its entry.
func (k *keyedLocks) enter(key string) *lockEntry {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]*lockEntry{}
	}
	e := k.m[key]
	if e == nil {
		e = &lockEntry{held: make(chan struct{}, 1)}
		k.m[key] = e
	}
	e.refs++
	return e
}

// leave drops one interest in key and deletes the entry when nobody is left.
func (k *keyedLocks) leave(key string, e *lockEntry) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e.refs--; e.refs == 0 {
		delete(k.m, key)
	}
}

func (k *keyedLocks) release(key string, e *lockEntry) {
	<-e.held
	k.leave(key, e)
}

// lock waits for key until ctx ends. The returned function unlocks it.
func (k *keyedLocks) lock(ctx context.Context, key string) (func(), error) {
	e := k.enter(key)
	select {
	case e.held <- struct{}{}:
		return func() { k.release(key, e) }, nil
	case <-ctx.Done():
		k.leave(key, e)
		return nil, ctx.Err()
	}
}

// tryLock locks key if nobody holds it and reports whether it did.
func (k *keyedLocks) tryLock(key string) (func(), bool) {
	e := k.enter(key)
	select {
	case e.held <- struct{}{}:
		return func() { k.release(key, e) }, true
	default:
		k.leave(key, e)
		return nil, false
	}
}

// size is the number of keys currently registered.
func (k *keyedLocks) size() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.m)
}

// taskKey names one task across scopes.
func taskKey(scope, id string) string { return scope + "\x00" + id }
