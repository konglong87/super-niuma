package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/prompt"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// routineTaskID is the task one slot of a routine becomes. It depends only on
// the routine and the slot, so a slot that is submitted twice (a crash before
// it was marked fired, or two passes at once) is still one task.
func routineTaskID(routineID string, slot time.Time) string {
	sum := sha256.Sum256([]byte("super-routine\x00" + routineID + "\x00" + strconv.FormatInt(slot.Unix(), 10)))
	return "routine-" + hex.EncodeToString(sum[:])[:40]
}

// fireRoutines submits a task for every routine slot that has come due. The
// task is submitted first and the slot marked fired afterwards: if the process
// stops in between, the next pass finds the slot still due, submits the same
// task ID again (a no-op) and then marks it. A slot is therefore never lost and
// never runs twice. Routines run in the configured team time zone.
func (t *Team) fireRoutines(ctx context.Context) {
	cfg, err := t.service.config.load()
	if err != nil || cfg.Team == nil {
		return
	}
	loc, err := cfg.Team.location()
	if err != nil {
		t.logger.WarnContext(ctx, "Super routine time zone unavailable", "action", "team.routine", "code", "timezone_invalid")
		return
	}
	now := t.now().In(loc)
	for _, scope := range teamScopes(cfg) {
		if ctx.Err() != nil {
			return
		}
		due, err := t.Prompts.Due(ctx, scope, now)
		if err != nil {
			t.logger.WarnContext(ctx, "Super routines not read", "action", "team.routine", "scope", scope, "code", reconcileCode(err))
			continue
		}
		for _, d := range due {
			if ctx.Err() != nil {
				return
			}
			t.fireRoutine(ctx, scope, d)
		}
	}
}

func (t *Team) fireRoutine(ctx context.Context, scope string, d prompt.DueRoutine) {
	pr := d.Prompt
	p := control.Principal{Scope: scope, Owner: pr.Owner}
	if pr.BotHandle != "" {
		usable, err := t.routineBotUsable(ctx, p, pr.BotHandle)
		if err != nil {
			if ctx.Err() == nil {
				t.logger.WarnContext(ctx, "Super routine bot not checked; trying again", "action", "team.routine", "scope", scope, "code", reconcileCode(err))
			}
			return
		}
		if !usable {
			t.skipRoutineSlot(ctx, p, d)
			t.markRoutineFired(ctx, scope, d)
			return
		}
	}
	res, err := t.Flow.Submit(ctx, p, taskflow.SubmitInput{ID: routineTaskID(pr.ID, d.Slot), Text: pr.Body, Handle: pr.BotHandle})
	switch {
	case err == nil:
		if res.Clarify {
			t.logger.WarnContext(ctx, "Super routine task waits for a bot", "action", "team.routine", "scope", scope, "task", res.Task.ID)
		}
	case permanentSubmitError(err):
		// The task cannot be created as it stands (an edited body met the old
		// task, say). Retrying would repeat the same answer forever.
		t.logger.WarnContext(ctx, "Super routine task refused", "action", "team.routine", "scope", scope, "code", reconcileCode(err))
	default:
		if ctx.Err() == nil {
			t.logger.WarnContext(ctx, "Super routine task not submitted; trying again", "action", "team.routine", "scope", scope, "code", reconcileCode(err))
		}
		return
	}
	t.markRoutineFired(ctx, scope, d)
}

func (t *Team) markRoutineFired(ctx context.Context, scope string, d prompt.DueRoutine) {
	if _, err := t.Prompts.MarkFired(ctx, d.Prompt.ID, d.Slot, d.Prompt.Version); err != nil && !errors.Is(err, control.ErrConflict) && ctx.Err() == nil {
		// A conflict means the routine changed meanwhile; it is looked at again.
		t.logger.WarnContext(ctx, "Super routine slot not marked", "action", "team.routine", "scope", scope, "code", reconcileCode(err))
	}
}

// routineSkipReason is the reason recorded on the task that stands for a
// skipped routine slot.
const routineSkipReason = "routine bot disabled or missing; slot skipped"

// routineBotUsable reports whether the bot a routine is bound to still exists
// and is enabled. A bot that is gone or disabled is an answer; any other
// error is not, and the slot is tried again on the next pass.
func (t *Team) routineBotUsable(ctx context.Context, p control.Principal, handle string) (bool, error) {
	b, err := t.Bots.Get(ctx, p, handle)
	switch {
	case err == nil:
		return b.Enabled, nil
	case errors.Is(err, control.ErrNotFound), errors.Is(err, control.ErrDenied), errors.Is(err, control.ErrInvalid):
		return false, nil
	}
	return false, err
}

// skipRoutineSlot leaves the audit trail of a slot that was not submitted: a
// task with the slot's ID, created and cancelled at once, whose event says why.
// It is never routed, so nothing waits on it. The log line carries no task
// text. A failure here is only logged: the slot is not retried, because the
// skip itself is the decision.
func (t *Team) skipRoutineSlot(ctx context.Context, p control.Principal, d prompt.DueRoutine) {
	pr := d.Prompt
	id := routineTaskID(pr.ID, d.Slot)
	t.logger.WarnContext(ctx, "Super routine slot skipped: bot disabled or missing", "action", "team.routine", "scope", p.Scope, "routine", pr.ID, "task", id, "code", "bot_unavailable")
	tk, err := t.Tasks.Create(ctx, p, task.CreateInput{ID: id, Title: "Routine skipped: " + pr.Name})
	if errors.Is(err, control.ErrConflict) {
		tk, err = t.Tasks.Get(ctx, p, id)
	}
	if err == nil && tk.State == task.Recorded {
		_, err = t.Tasks.Cancel(ctx, p, id, tk.Version, routineSkipReason)
	}
	if err != nil && ctx.Err() == nil {
		t.logger.WarnContext(ctx, "Super routine skip not recorded", "action", "team.routine", "scope", p.Scope, "task", id, "code", reconcileCode(err))
	}
}

func permanentSubmitError(err error) bool {
	return errors.Is(err, control.ErrInvalid) || errors.Is(err, control.ErrDenied) || errors.Is(err, control.ErrConflict) || errors.Is(err, control.ErrNotFound)
}

// submitSkill expands the named skill around the user's text and submits the
// result as a task. The skill's bot, if it has one, is the explicit handle
// unless the caller named another. No model is asked to read the request.
func (t *Team) submitSkill(ctx context.Context, p control.Principal, id, name, text, handle string, origin taskflow.Origin) (Submission, error) {
	pr, err := t.Prompts.GetByName(ctx, p, name)
	if err != nil {
		return Submission{}, err
	}
	if pr.Kind != prompt.KindSkill {
		return Submission{}, control.ErrInvalid
	}
	if !pr.Enabled {
		return Submission{}, control.ErrNotFound
	}
	body, err := prompt.ExpandBody(pr.Body, text)
	if err != nil {
		return Submission{}, err
	}
	if handle == "" {
		handle = pr.BotHandle
	}
	return t.submit(ctx, p, taskflow.SubmitInput{ID: id, Text: body, Handle: handle, Origin: origin})
}

// submitSkillHTTP is submitSkill for a task submitted through the HTTP API,
// which has no chat or person behind it.
func (t *Team) submitSkillHTTP(ctx context.Context, p control.Principal, id, skill, text, handle string) (Submission, error) {
	return t.submitSkill(ctx, p, id, skill, text, handle, taskflow.Origin{})
}
