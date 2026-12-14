package taskengine_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"workbuddy2api/internal/taskengine"
)

func TestDeferredBroadPlanContinuesAfterOneAccountFails(t *testing.T) {
	for _, scope := range []struct {
		name string
		ids  []string
	}{
		{name: "all-accounts"},
		{name: "multiple-accounts", ids: []string{"account-a", "account-b"}},
	} {
		t.Run(scope.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tasks.json")
			var aExecutes, bExecutes, reservations atomic.Int32
			base := &behaviorAdapter{}
			base.discover = func(_ context.Context, requested taskengine.Scope) ([]taskengine.Task, error) {
				var tasks []taskengine.Task
				for _, account := range []string{"account-a", "account-b"} {
					included := len(requested.AccountIDs) == 0
					for _, id := range requested.AccountIDs {
						included = included || id == account
					}
					if !included {
						continue
					}
					task := syntheticTask("fake", account, "checkin")
					task.OncePerDay = true
					task.PeriodKey = "synthetic-business-day"
					task.Stages = []taskengine.Stage{taskengine.StageInspect, taskengine.StageExecute, taskengine.StageVerify}
					tasks = append(tasks, task)
				}
				return tasks, nil
			}
			base.execute = func(_ context.Context, task taskengine.Task) (taskengine.Observation, error) {
				if task.AccountID == "account-a" {
					aExecutes.Add(1)
					return taskengine.UnknownAction(task, taskengine.StageExecute, phase("pending")), errors.New("synthetic response lost")
				}
				bExecutes.Add(1)
				return taskengine.Accepted(task, taskengine.StageExecute, phase("pending")), nil
			}
			base.verify = func(_ context.Context, task taskengine.Task) (taskengine.Observation, error) {
				if task.AccountID == "account-a" {
					return phase("pending"), nil
				}
				return phase("done"), nil
			}
			adapter := &deferredAdapter{behaviorAdapter: base}
			adapter.take = func(_ context.Context, _ time.Time, plans []taskengine.Schedule) ([]taskengine.Request, error) {
				if len(plans) != 1 || plans[0].ID != "fake-plan" || !reflect.DeepEqual(plans[0].AccountIDs, scope.ids) {
					t.Errorf("failed account hid or changed the broad plan: %+v", plans)
					return nil, nil
				}
				reservations.Add(1)
				return []taskengine.Request{{ProviderID: "fake", TaskKey: "checkin", ScheduleID: "fake-plan", AccountIDs: []string{"account-b"}, ExpectedPeriodKey: "synthetic-business-day"}}, nil
			}
			e := openBehaviorEngine(t, taskengine.Options{Path: path})
			if err := e.Register("fake", adapter); err != nil {
				t.Fatal(err)
			}
			original := awaitBehaviorRun(t, e, submitBehavior(t, e, taskengine.Request{ProviderID: "fake", TaskKey: "checkin", AccountIDs: []string{"account-a"}}).ID)
			if original.Status != taskengine.StatusFailed || aExecutes.Load() != 1 {
				t.Fatalf("account A did not finish as failed: status=%s executes=%d", original.Status, aExecutes.Load())
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var document map[string]json.RawMessage
			if err := json.Unmarshal(raw, &document); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"uncertain", "pending_tasks", "receipts", "attempts"} {
				if _, present := document[field]; present {
					t.Fatalf("removed pending-verification field %q was persisted", field)
				}
			}
			e = openBehaviorEngine(t, taskengine.Options{Path: path})
			if err := e.Register("fake", adapter); err != nil {
				t.Fatal(err)
			}
			plan, err := e.SaveSchedule(taskengine.Schedule{ID: "fake-plan", ProviderID: "fake", TaskKey: "checkin", Enabled: true, Hours: []int{0}, Minute: 5, Timezone: "Asia/Shanghai", AccountIDs: scope.ids, OncePerDay: true})
			if err != nil || plan.NextRun == nil {
				t.Fatalf("could not save the broad recovery plan: %v", err)
			}
			// Keep the ordinary dispatch in the future: only the deferred path
			// may create B's run, rather than a broad scheduled execution.
			if err = e.Tick(plan.NextRun.Add(-time.Nanosecond)); err != nil {
				t.Fatal(err)
			}
			if reservations.Load() != 1 || len(e.Runs()) != 2 {
				t.Fatalf("account A blocked B's recovery: reservations=%d runs=%d", reservations.Load(), len(e.Runs()))
			}
			var retry taskengine.Run
			for _, run := range e.Runs() {
				if run.ID != original.ID {
					retry = run
				}
			}
			retry = awaitBehaviorRun(t, e, retry.ID)
			if retry.Status != taskengine.StatusSucceeded || retry.Trigger != "retry" || retry.ScheduleID != plan.ID || !reflect.DeepEqual(retry.AccountIDs, []string{"account-b"}) {
				t.Fatalf("account B did not finish through the exact deferred scope: %+v", retry)
			}
			if aExecutes.Load() != 1 || bExecutes.Load() != 1 {
				t.Fatalf("recovery replayed A or did not execute B once: A=%d B=%d", aExecutes.Load(), bExecutes.Load())
			}
		})
	}
}
