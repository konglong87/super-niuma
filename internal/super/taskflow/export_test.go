package taskflow

import "github.com/konglong87/super-niuma/internal/super/execution"

// WorkerObjectiveForTest builds a worker objective with files handed over with
// the task, for tests outside the package.
func WorkerObjectiveForTest(text string, findings []Finding, grants []execution.ArtifactGrant, memory string) string {
	return workerObjective(text, findings, refSet{Grants: grants, Handed: true}, memory)
}

// LockedTasksForTest is the number of tasks the service currently holds a lock
// entry for; it is zero when no call is in flight.
func LockedTasksForTest(s *Service) int { return s.locks.size() }
