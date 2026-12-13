package taskengine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

type rollbackEvidence struct {
	stage      Stage
	stamp      time.Time
	stamped    bool
	task       Task
	receipt    actionReceipt
	hasReceipt bool
	attempt    actionReceipt
}

func readRollbackEvidence(e *Engine, key string) rollbackEvidence {
	e.mu.Lock()
	defer e.mu.Unlock()
	at, stamped := e.state.UncertainAt[key]
	receipt, hasReceipt := e.state.Receipts[key]
	return rollbackEvidence{e.state.Uncertain[key], at, stamped, e.state.PendingTasks[key], receipt, hasReceipt, e.state.Attempts[key]}
}

type rollbackAdapter struct {
	engine             *Engine
	task               Task
	accepted, rejected bool
	stampMode          string
	before             rollbackEvidence
}

func (a *rollbackAdapter) Discover(_ context.Context, scope Scope) ([]Task, error) {
	task := a.task
	if len(scope.AccountIDs) == 1 && scope.AccountIDs[0] == "independent" {
		task.AccountID, task.Key = "independent", "read"
	}
	return []Task{task}, nil
}
func (a *rollbackAdapter) Inspect(_ context.Context, task Task) (Observation, error) {
	if task.AccountID == "independent" {
		return Observation{Phase: "done"}, nil
	}
	return Observation{Phase: "ready"}, nil
}
func (a *rollbackAdapter) Execute(_ context.Context, task Task) (Observation, error) {
	if a.accepted {
		return Accepted(task, StageExecute, Observation{Phase: "pending"}), nil
	}
	return UnknownAction(task, StageExecute, Observation{Phase: "pending"}), nil
}
func (a *rollbackAdapter) Verify(_ context.Context, task Task) (Observation, error) {
	key := taskKey(task)
	err := func() error {
		a.engine.mu.Lock()
		defer a.engine.mu.Unlock()
		return a.engine.commit(func(s *persisted) {
			switch a.stampMode {
			case "missing":
				delete(s.UncertainAt, key)
			case "zero":
				s.UncertainAt[key] = time.Time{}
			default:
				s.UncertainAt[key] = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			}
		})
	}()
	if err != nil {
		return Observation{}, err
	}
	a.before = readRollbackEvidence(a.engine, key)
	return Observation{Phase: "claimable"}, nil
}
func (a *rollbackAdapter) Claim(_ context.Context, task Task) (Observation, error) {
	if a.rejected {
		return Rejected(task, StageClaim, 7, Observation{Phase: "manual"}), nil
	}
	return NotSubmitted(task, StageClaim, Observation{Phase: "manual"}), nil
}

// A locked Runs/Close must fail the regression quickly, not consume the whole
// package's default test timeout. These guards also cover independent work.
func rollbackRun(t *testing.T, e *Engine, req Request) Run {
	t.Helper()
	type result struct {
		run Run
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, err := e.Submit(req)
		if err != nil {
			done <- result{err: err}
			return
		}
		until := time.Now().Add(3 * time.Second)
		for time.Now().Before(until) {
			for _, run := range e.Runs() {
				if run.ID == r.ID && run.FinishedAt != nil {
					done <- result{run: run}
					return
				}
			}
			time.Sleep(time.Millisecond)
		}
		done <- result{err: errors.New("run did not finish")}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		return got.run
	case <-time.After(4 * time.Second):
		t.Fatal("Submit/Runs lost liveness after rollback")
	}
	return Run{}
}

func closeRollbackEngine(t *testing.T, e *Engine) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- e.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("Close lost liveness after rollback")
	}
}

func TestActionRollbackPreservesPriorEvidenceAndEngineLiveness(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		for _, rejected := range []bool{false, true} {
			for _, extra := range []bool{false, true} {
				for _, stamp := range []string{"present", "missing", "zero"} {
					t.Run(fmt.Sprintf("accepted=%t/rejected=%t/extra=%t/stamp=%s", accepted, rejected, extra, stamp), func(t *testing.T) {
						path := filepath.Join(t.TempDir(), "tasks.json")
						e, err := Open(Options{Path: path, PollMin: time.Millisecond, PollMax: time.Millisecond, Timeout: time.Second})
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { closeRollbackEngine(t, e) })
						a := &rollbackAdapter{engine: e, task: actionTask(), accepted: accepted, rejected: rejected, stampMode: stamp}
						other := actionTask()
						other.Key, other.AccountID = "other-receipt", "other-account"
						other.actionAttempt, other.actionStage = randomID(), StageExecute
						other.PendingVerification, other.AcceptedStage = true, StageExecute
						otherKey := taskKey(other)
						if extra {
							e.mu.Lock()
							err = e.commit(func(s *persisted) {
								r := actionReceipt{Attempt: other.actionAttempt, Stage: StageExecute, Binding: actionBinding(other, StageExecute)}
								s.Uncertain[otherKey] = StageExecute
								s.PendingTasks = map[string]Task{otherKey: other}
								s.Receipts = map[string]actionReceipt{otherKey: r}
								s.Attempts = map[string]actionReceipt{otherKey: r}
							})
							e.mu.Unlock()
							if err != nil {
								t.Fatal(err)
							}
						}
						if err = e.Register("synthetic", a); err != nil {
							t.Fatal(err)
						}
						r := rollbackRun(t, e, Request{ProviderID: "synthetic", TaskKey: "reward", AccountIDs: []string{"account"}})
						if r.Status != StatusUncertain {
							t.Fatalf("rollback status=%s", r.Status)
						}
						key := taskKey(a.task)
						if got := readRollbackEvidence(e, key); !reflect.DeepEqual(got, a.before) {
							t.Fatalf("previous evidence changed: before=%+v after=%+v", a.before, got)
						}
						if a.before.hasReceipt != accepted || a.before.stage != StageExecute || a.before.attempt.Attempt == "" {
							t.Fatal("predecessor action was not captured")
						}
						if _, ok := e.uncertainAge(key); ok != (stamp == "present") {
							t.Fatal("rollback changed age eligibility")
						}
						if independent := rollbackRun(t, e, Request{ProviderID: "synthetic", TaskKey: "read", AccountIDs: []string{"independent"}}); independent.Status != StatusSucceeded {
							t.Fatal("independent account did not progress")
						}
						if extra && readRollbackEvidence(e, otherKey).receipt.Attempt != other.actionAttempt {
							t.Fatal("sibling receipt changed")
						}
						closeRollbackEngine(t, e)
						reopened, err := Open(Options{Path: path})
						if err != nil {
							t.Fatal(err)
						}
						defer closeRollbackEngine(t, reopened)
						if got := readRollbackEvidence(reopened, key); !reflect.DeepEqual(got, a.before) {
							t.Fatal("restart changed restored predecessor evidence")
						}
						if _, ok := reopened.uncertainAge(key); ok != (stamp == "present") {
							t.Fatal("restart changed age eligibility")
						}
					})
				}
			}
		}
	}
}
