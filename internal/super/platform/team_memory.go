package platform

import (
	"context"
	"strings"

	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

var _ taskflow.Memory = (*Team)(nil)

// Recall implements taskflow.Memory: the reviewed memories a worker attempt is
// reminded of, as one block of text. The first answer for a task and attempt is
// stored and returned for every later call, so a replayed Start builds the same
// objective even when memories were approved, archived or added in between;
// otherwise the engine would see the same request key with a different
// objective and refuse it. An attempt with no memories stores an empty text for
// the same reason.
func (t *Team) Recall(ctx context.Context, p control.Principal, taskID string, attempt int, assignee string, origin taskflow.Origin) (string, error) {
	if text, ok, err := t.store.GetRecall(ctx, p.Scope, taskID, attempt); err != nil || ok {
		return text, err
	}
	entries, err := t.Memory.Recall(ctx, p.Scope, botmemory.RecallKey{
		Bot:  usableKey(botmemory.LayerBot, assignee),
		Chat: usableKey(botmemory.LayerChat, origin.Chat),
		User: usableKey(botmemory.LayerUser, origin.User),
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range entries {
		b.WriteString("- [" + string(e.Layer) + "] " + e.Text + "\n")
	}
	return t.store.StoreRecall(ctx, p.Scope, taskID, attempt, b.String(), t.now().UTC())
}

// usableKey drops a chat or person identifier memory cannot be keyed by, so one
// odd identifier costs that layer instead of every memory.
func usableKey(l botmemory.Layer, key string) string {
	if key == "" || !botmemory.ValidKey(l, key) {
		return ""
	}
	return key
}
