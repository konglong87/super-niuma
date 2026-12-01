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
	if _, err = t.Prompts.MarkFired(ctx, pr.ID, d.Slot, pr.Version); err != nil && !errors.Is(err, control.ErrConflict) && ctx.Err() == nil {
		// A conflict means the routine changed meanwhile; it is looked at again.
		t.logger.WarnContext(ctx, "Super routine slot not marked", "action", "team.routine", "scope", scope, "code", reconcileCode(err))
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
