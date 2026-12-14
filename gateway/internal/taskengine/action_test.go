package taskengine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type actionFixture struct {
	task     Task
	action   func(Task) (Observation, error)
	verified Stage
	verify   func(Task) (Observation, error)
	calls    int
}

func (a *actionFixture) Discover(context.Context, Scope) ([]Task, error) { return []Task{a.task}, nil }
func (a *actionFixture) Inspect(context.Context, Task) (Observation, error) {
	return Observation{Phase: "claimable"}, nil
}
func (a *actionFixture) Execute(context.Context, Task) (Observation, error) {
	return Observation{}, errors.New("unused")
}
func (a *actionFixture) Claim(_ context.Context, t Task) (Observation, error) {
	a.calls++
	return a.action(t)
}
func (a *actionFixture) Verify(_ context.Context, t Task) (Observation, error) {
	a.verified = t.AcceptedStage
	if a.verify != nil {
		return a.verify(t)
	}
	return Observation{Phase: "claimable"}, nil
}
func actionEngine(t *testing.T, path string, a *actionFixture) *Engine {
	t.Helper()
	e, err := Open(Options{Path: path, PollMin: time.Millisecond, PollMax: time.Millisecond, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Register("synthetic", a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}
func actionRun(t *testing.T, e *Engine) Run {
	t.Helper()
	r, err := e.Submit(Request{ProviderID: "synthetic", TaskKey: "reward", AccountIDs: []string{"account"}})
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		for _, run := range e.Runs() {
			if run.ID == r.ID && run.FinishedAt != nil {
				return run
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("run not finished")
	return Run{}
}
func actionTask() Task {
	return Task{Definition: Definition{ProviderID: "synthetic", Key: "reward", PeriodKey: "period", SideEffect: true}, Target: Target{AccountID: "account"}}
}

func TestActionEvidenceNeverInferredFromErrorOrPhase(t *testing.T) {
	for _, phase := range []string{"pending", "manual", "blocked", "done"} {
		t.Run(phase, func(t *testing.T) {
			a := &actionFixture{task: actionTask(), action: func(Task) (Observation, error) { return Observation{Phase: phase}, nil }}
			e := actionEngine(t, filepath.Join(t.TempDir(), "tasks.json"), a)
			defer e.Close()
			if run := actionRun(t, e); run.Status == StatusSucceeded || a.verified != "" {
				t.Fatal("nil error or phase manufactured an accepted action")
			}
		})
	}
}
func TestExplicitNoSubmissionReleasesOnlyThisAttemptAcrossRestart(t *testing.T) {
	for _, phase := range []string{"manual", "blocked", "done", "pending"} {
		t.Run(phase, func(t *testing.T) {
			a := &actionFixture{task: actionTask(), action: func(task Task) (Observation, error) {
				return NotSubmitted(task, StageClaim, Observation{Phase: phase}), nil
			}}
			path := filepath.Join(t.TempDir(), "tasks.json")
			e := actionEngine(t, path, a)
			result := actionRun(t, e)
			if result.Status == StatusSucceeded {
				t.Fatal("no-op created success")
			}
			e.Close()
			e = actionEngine(t, path, a)
			defer e.Close()
			actionRun(t, e)
			if a.calls != 2 {
				t.Fatal("proven no-submission blocked later explicit run")
			}
		})
	}
}
func TestAcceptedEvidenceBindsAccountPeriodActionAndAttempt(t *testing.T) {
	for _, mismatch := range []string{"account", "period", "key", "stage", "attempt"} {
		t.Run(mismatch, func(t *testing.T) {
			a := &actionFixture{task: actionTask(), action: func(task Task) (Observation, error) {
				stage := StageClaim
				switch mismatch {
				case "account":
					task.AccountID = "foreign"
				case "period":
					task.PeriodKey = "other"
				case "key":
					task.Key = "other"
				case "stage":
					stage = StageExecute
				case "attempt":
					task.actionAttempt = "old"
				}
				return Accepted(task, stage, Observation{Phase: "pending"}), nil
			}}
			e := actionEngine(t, filepath.Join(t.TempDir(), "tasks.json"), a)
			defer e.Close()
			if run := actionRun(t, e); run.Status != StatusFailed || a.verified != "" {
				t.Fatal("foreign evidence was accepted")
			}
		})
	}
}
func TestV1CompletionCacheRequiresInspection(t *testing.T) {
	task := actionTask()
	key := taskKey(task)
	old := persisted{Version: 1, Schedules: map[string]Schedule{}, Runs: []Run{}, Completed: map[string]time.Time{key: time.Now()}}
	path := filepath.Join(t.TempDir(), "tasks.json")
	raw, _ := json.Marshal(old)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	a := &actionFixture{task: task}
	a.action = func(Task) (Observation, error) { return Accepted(task, StageClaim, Observation{Phase: "pending"}), nil }
	a.verify = func(Task) (Observation, error) { return Observation{Phase: "done"}, nil }
	e := actionEngine(t, path, a)
	defer e.Close()
	if e.state.Version != 4 || len(e.state.Completed) != 0 || len(e.state.LegacyCompleted) != 1 {
		t.Fatal("v1 completion cache was trusted")
	}
	if actionRun(t, e).Status != StatusSucceeded || a.calls != 1 {
		t.Fatal("v1 completion cache suppressed a real run")
	}
}
func TestAcceptedButCanceledMutationDoesNotBlockNextRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	called := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	a := &actionFixture{task: actionTask(), action: func(task Task) (Observation, error) {
		once.Do(func() { close(called) })
		<-release
		return Accepted(task, StageClaim, Observation{Phase: "pending"}), nil
	}}
	a.verify = func(Task) (Observation, error) { return Observation{Phase: "done"}, nil }
	e := actionEngine(t, path, a)
	run, err := e.Submit(Request{ProviderID: "synthetic", TaskKey: "reward"})
	if err != nil {
		t.Fatal(err)
	}
	<-called
	e.Cancel(run.ID)
	close(release)
	until := time.Now().Add(time.Second)
	for time.Now().Before(until) {
		if rows := e.Runs(); len(rows) == 1 && rows[0].FinishedAt != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if rows := e.Runs(); len(rows) != 1 || rows[0].Status != StatusCanceled {
		t.Fatalf("canceled accepted request status=%s", rows[0].Status)
	}
	if next := actionRun(t, e); next.Status != StatusSucceeded || a.calls != 2 {
		t.Fatalf("next run status=%s calls=%d", next.Status, a.calls)
	}
}

func TestNoSubmissionAfterCallerCancellationDoesNotBlockNextRun(t *testing.T) {
	called, release := make(chan struct{}), make(chan struct{})
	a := &actionFixture{task: actionTask(), action: func(task Task) (Observation, error) {
		close(called)
		<-release
		return NotSubmitted(task, StageClaim, Observation{Phase: "manual"}), context.Canceled
	}}
	e := actionEngine(t, filepath.Join(t.TempDir(), "tasks.json"), a)
	run, err := e.Submit(Request{ProviderID: "synthetic", TaskKey: "reward"})
	if err != nil {
		t.Fatal(err)
	}
	<-called
	e.Cancel(run.ID)
	close(release)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if rows := e.Runs(); len(rows) == 1 && rows[0].FinishedAt != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if rows := e.Runs(); rows[0].Status != StatusCanceled {
		t.Fatal("proven canceled no-op was treated as an uncertain write")
	}
	a.action = func(task Task) (Observation, error) {
		return Accepted(task, StageClaim, Observation{Phase: "pending"}), nil
	}
	a.verify = func(Task) (Observation, error) { return Observation{Phase: "done"}, nil }
	if next := actionRun(t, e); next.Status != StatusSucceeded || a.calls != 2 {
		t.Fatalf("next run status=%s calls=%d", next.Status, a.calls)
	}
}
