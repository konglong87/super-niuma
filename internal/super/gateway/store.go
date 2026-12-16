package gateway

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// KeepDays is how long routing decisions are kept on disk.
const KeepDays = 30

// Store keeps routing decisions as one JSON line each, in a file per local
// day (requests-2026-12-16.jsonl). Decisions hold no prompts or answers:
// only who asked, which model, which routes were tried, status, time and
// tokens.
type Store struct {
	Dir string
	mu  sync.Mutex
}

func dayFile(dir string, t time.Time) string {
	return filepath.Join(dir, "requests-"+t.Local().Format("2006-01-02")+".jsonl")
}

// Append adds one decision and drops files older than KeepDays.
func (s *Store) Append(d Decision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(d)
	if err != nil {
		return err
	}
	path := dayFile(s.Dir, d.At)
	_, statErr := os.Stat(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	if os.IsNotExist(statErr) {
		s.pruneLocked(d.At)
	}
	return nil
}

func (s *Store) pruneLocked(now time.Time) {
	cutoff := "requests-" + now.Local().AddDate(0, 0, -KeepDays).Format("2006-01-02") + ".jsonl"
	entries, _ := os.ReadDir(s.Dir)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "requests-") && strings.HasSuffix(name, ".jsonl") && name < cutoff {
			_ = os.Remove(filepath.Join(s.Dir, name))
		}
	}
}

// Since returns the decisions at or after since, newest first.
func (s *Store) Since(since, now time.Time) ([]Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Decision
	for day := since.Local(); !day.After(now.Local().Add(24 * time.Hour)); day = day.AddDate(0, 0, 1) {
		f, err := os.Open(dayFile(s.Dir, day))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 64<<10), 4<<20)
		for scanner.Scan() {
			var d Decision
			if json.Unmarshal(scanner.Bytes(), &d) == nil && !d.At.Before(since) {
				out = append(out, d)
			}
		}
		f.Close()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, nil
}
