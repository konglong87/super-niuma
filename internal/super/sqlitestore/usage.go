package sqlitestore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
)

// Bounds that keep the ledger's sums far from integer overflow.
const (
	maxUsageTokens = control.MaxBudgetTokens
	maxUsageLimit  = 1 << 40
	usageDayLayout = "2006-01-02"
)

// ErrUsageExceeded means a reservation would take the day's tokens past its limit.
var ErrUsageExceeded = errors.New("classifier usage limit reached")

// ReserveClassifierUsage sets input+output tokens aside for one request of the
// scope on day (UTC, "2006-01-02") unless that would take what is already used
// plus what is still reserved past limit. The check and the update are one
// statement, so concurrent reservations cannot overshoot the limit.
func (s *Store) ReserveClassifierUsage(ctx context.Context, scope, day string, input, output, limit int) error {
	if !validUsageKey(scope, day) || input < 0 || output < 0 || input > maxUsageTokens || output > maxUsageTokens || limit < 1 || limit > maxUsageLimit {
		return control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO super_classifier_usage(scope,day) VALUES(?,?)", scope, day); err != nil {
		return controlStorageError(ctx, err)
	}
	res, err := tx.ExecContext(ctx, `UPDATE super_classifier_usage
SET reserved_input=reserved_input+?, reserved_output=reserved_output+?
WHERE scope=? AND day=? AND reserved_input+reserved_output+actual_input+actual_output+?<=?`,
		input, output, scope, day, input+output, limit)
	if err != nil {
		return controlStorageError(ctx, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return controlStorageError(ctx, err)
	}
	if n == 0 {
		return ErrUsageExceeded
	}
	if err = tx.Commit(); err != nil {
		return controlStorageError(ctx, err)
	}
	return nil
}

// SettleClassifierUsage replaces one request's reservation with what it really
// used. A request whose usage is unknown is simply never settled, so its
// reservation stays charged for the day.
func (s *Store) SettleClassifierUsage(ctx context.Context, scope, day string, reservedInput, reservedOutput, actualInput, actualOutput int) error {
	if !validUsageKey(scope, day) {
		return control.ErrInvalid
	}
	for _, v := range []int{reservedInput, reservedOutput, actualInput, actualOutput} {
		if v < 0 || v > maxUsageTokens {
			return control.ErrInvalid
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE super_classifier_usage
SET reserved_input=reserved_input-?, reserved_output=reserved_output-?, actual_input=actual_input+?, actual_output=actual_output+?
WHERE scope=? AND day=? AND reserved_input>=? AND reserved_output>=?`,
		reservedInput, reservedOutput, actualInput, actualOutput, scope, day, reservedInput, reservedOutput)
	if err != nil {
		return controlStorageError(ctx, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return controlStorageError(ctx, err)
	}
	if n == 0 {
		return control.ErrNotFound
	}
	if err = tx.Commit(); err != nil {
		return controlStorageError(ctx, err)
	}
	return nil
}

func validUsageKey(scope, day string) bool {
	if !control.ValidID(scope) {
		return false
	}
	t, err := time.Parse(usageDayLayout, day)
	return err == nil && t.Format(usageDayLayout) == day
}

// ClassifierUsage is one day's ledger row of a scope.
type ClassifierUsage struct{ ReservedInput, ReservedOutput, ActualInput, ActualOutput int }

// ReadClassifierUsage returns the scope's row for day; a day without one is all zeros.
func (s *Store) ReadClassifierUsage(ctx context.Context, scope, day string) (ClassifierUsage, error) {
	var u ClassifierUsage
	if !validUsageKey(scope, day) {
		return u, control.ErrInvalid
	}
	err := s.db.QueryRowContext(ctx, "SELECT reserved_input,reserved_output,actual_input,actual_output FROM super_classifier_usage WHERE scope=? AND day=?", scope, day).
		Scan(&u.ReservedInput, &u.ReservedOutput, &u.ActualInput, &u.ActualOutput)
	if errors.Is(err, sql.ErrNoRows) {
		return ClassifierUsage{}, nil
	}
	if err != nil {
		return ClassifierUsage{}, controlStorageError(ctx, err)
	}
	return u, nil
}
