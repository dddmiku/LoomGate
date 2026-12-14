package taskengine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Legacy versions parked incomplete writes in a cross-run "待确认" state that
// blocked later runs. Opening that state must settle it as failed, clear the
// gate, and let the next explicit run execute normally.
func TestLegacyPendingStateIsSettledAsFailedOnOpen(t *testing.T) {
	task := actionTask()
	key := taskKey(task)
	now := time.Now().UTC()
	s := newState()
	s.Runs = []Run{{
		ID: "old-run", ProviderID: "synthetic", TaskKey: "reward", AccountIDs: []string{"account"},
		Status: Status("uncertain"), ErrorCode: "verification_required", StartedAt: now,
		TaskResults: []TaskResult{{AccountID: "account", TaskKey: "reward", PeriodKey: "period", Status: Status("uncertain")}},
	}}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["uncertain"] = map[string]any{key: "claim"}
	doc["pending_tasks"] = map[string]any{key: task}
	doc["attempts"] = map[string]any{key: map[string]any{"attempt": "00000000000000000000000000000001", "stage": "claim", "binding": "x"}}
	doc["receipts"] = map[string]any{key: map[string]any{"attempt": "00000000000000000000000000000001", "stage": "claim", "binding": "x"}}
	path := filepath.Join(t.TempDir(), "tasks.json")
	legacy, _ := json.Marshal(doc)
	if err := os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	a := &actionFixture{task: task}
	a.action = func(Task) (Observation, error) { return Accepted(task, StageClaim, Observation{Phase: "pending"}), nil }
	a.verify = func(Task) (Observation, error) { return Observation{Phase: "done"}, nil }
	e := actionEngine(t, path, a)
	defer e.Close()
	run := e.Runs()[0]
	if run.ID != "old-run" || run.Status != StatusFailed || len(run.TaskResults) != 1 || run.TaskResults[0].Status != StatusFailed {
		t.Fatalf("legacy pending state not settled: %+v", run)
	}
	if next := actionRun(t, e); next.Status != StatusSucceeded || a.calls != 1 {
		t.Fatalf("next run status=%s calls=%d", next.Status, a.calls)
	}
}
