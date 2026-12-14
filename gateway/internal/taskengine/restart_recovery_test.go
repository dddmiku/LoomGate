package taskengine

import (
	"path/filepath"
	"testing"
)

// A run interrupted by restart cannot know whether its last mutation was
// accepted. It is settled as failed with its recovery cursor dropped so the
// next schedule (or a manual run) starts normally instead of waiting for
// verification or replaying from a stale cursor.
func TestRestartSettlesInterruptedRunsAsFailed(t *testing.T) {
	for _, withWork := range []bool{false, true} {
		name := "no_work"
		if withWork {
			name = "with_work"
		}
		t.Run(name, func(t *testing.T) {
			task := actionTask()
			s := newState()
			s.Runs = []Run{{ID: "run-a", ProviderID: task.ProviderID, AccountIDs: []string{task.AccountID}, Status: StatusQueued}}
			if withWork {
				s.Work["run-a"] = runWork{Tasks: []Task{task}, Next: 1, Status: StatusSkipped}
			}
			path := filepath.Join(t.TempDir(), "state.json")
			if err := writeState(path, s); err != nil {
				t.Fatal(err)
			}
			restored, err := readState(path)
			if err != nil {
				t.Fatal(err)
			}
			run := restored.Runs[0]
			if run.Status != StatusFailed || run.ErrorCode != "interrupted_restart" || run.FinishedAt == nil {
				t.Fatalf("interrupted run was not settled as failed: %+v", run)
			}
			if _, kept := restored.Work["run-a"]; kept {
				t.Fatal("interrupted run kept a blocking work cursor")
			}
		})
	}
}
