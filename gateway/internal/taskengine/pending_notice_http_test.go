package taskengine_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"workbuddy2api/internal/taskengine"
)

func TestPendingNoticeHTTPTracksLiveUncertaintyInsteadOfHistoricalRuns(t *testing.T) {
	e := openBehaviorEngine(t, taskengine.Options{})
	task := syntheticTask("fake", "account-a", "checkin")
	task.Name, task.PeriodKey = "Synthetic daily check-in", "original-business-day"
	var confirmed atomic.Bool
	var reads, writes atomic.Int32
	a := singleAdapter(task)
	a.discover = func(context.Context, taskengine.Scope) ([]taskengine.Task, error) {
		reads.Add(1)
		return []taskengine.Task{task}, nil
	}
	a.inspect = func(context.Context, taskengine.Task) (taskengine.Observation, error) {
		reads.Add(1)
		if confirmed.Load() {
			return phase("done"), nil
		}
		return phase("ready"), nil
	}
	a.execute = func(_ context.Context, task taskengine.Task) (taskengine.Observation, error) {
		writes.Add(1)
		return taskengine.UnknownAction(task, taskengine.StageExecute, phase("pending")), errors.New("synthetic response lost")
	}
	a.verify = func(context.Context, taskengine.Task) (taskengine.Observation, error) {
		reads.Add(1)
		return phase("pending"), nil
	}
	registerBehavior(t, e, "fake", a)

	read := func(want int) []map[string]any {
		t.Helper()
		beforeReads, beforeWrites := reads.Load(), writes.Load()
		w := workbenchHTTP(t, e, http.MethodGet, "/workbench", "")
		var body map[string]json.RawMessage
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("workbench read failed: status=%d", w.Code)
		}
		var pending []map[string]any
		if string(body["pending_actions"]) == "null" || json.Unmarshal(body["pending_actions"], &pending) != nil {
			t.Fatal("workbench must return a current pending_actions array, including when empty")
		}
		var unidentified int
		if json.Unmarshal(body["pending_unidentified_count"], &unidentified) != nil || unidentified != 0 {
			t.Fatal("workbench must explicitly identify missing pending metadata")
		}
		if len(pending) != want {
			t.Fatalf("current pending actions=%d, want %d; historical runs=%d", len(pending), want, len(e.Runs()))
		}
		if reads.Load() != beforeReads || writes.Load() != beforeWrites {
			t.Fatal("GET /workbench performed provider discovery, inspection, verification or mutation")
		}
		return pending
	}
	read(0)
	for i := 0; i < 4; i++ {
		run := awaitBehaviorRun(t, e, submitBehavior(t, e, taskengine.Request{ProviderID: "fake", TaskKey: "checkin", AccountIDs: []string{"account-a"}}).ID)
		if run.Status != taskengine.StatusUncertain {
			t.Fatalf("lost response status=%s, want uncertain", run.Status)
		}
		pending := read(1)[0]
		for field, want := range map[string]string{"provider_id": "fake", "account_id": "account-a", "task_key": "checkin", "task_name": task.Name, "period_key": task.PeriodKey, "stage": "execute"} {
			if pending[field] != want {
				t.Errorf("pending %s=%v, want %q", field, pending[field], want)
			}
		}
		stamp, ok := pending["uncertain_at"].(string)
		if at, err := time.Parse(time.RFC3339Nano, stamp); !ok || err != nil || at.IsZero() {
			t.Fatal("current pending action lost its original uncertainty time")
		}
		if _, guessed := pending["run_id"]; guessed {
			t.Fatal("pending action guessed an associated historical run")
		}
	}
	if writes.Load() != 1 {
		t.Fatalf("unknown action repeated %d mutations", writes.Load())
	}
	confirmed.Store(true)
	awaitBehaviorRun(t, e, submitBehavior(t, e, taskengine.Request{ProviderID: "fake", TaskKey: "checkin", AccountIDs: []string{"account-a"}}).ID)
	read(0)
	var historical int
	for _, run := range e.Runs() {
		if run.Status == taskengine.StatusUncertain {
			historical++
		}
	}
	if historical != 4 {
		t.Fatalf("confirmation must leave the historical audit intact: uncertain runs=%d", historical)
	}
}
