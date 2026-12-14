package taskengine

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestFailedActionDoesNotBlockImmediateNextRun(t *testing.T) {
	a := &actionFixture{task: actionTask()}
	a.action = func(task Task) (Observation, error) {
		if a.calls == 1 {
			return UnknownAction(task, StageClaim, Observation{}), errors.New("response lost")
		}
		return Accepted(task, StageClaim, Observation{Phase: "pending"}), nil
	}
	a.verify = func(Task) (Observation, error) { return Observation{Phase: "done"}, nil }
	e := actionEngine(t, filepath.Join(t.TempDir(), "state.json"), a)
	first := actionRun(t, e)
	second := actionRun(t, e)
	if first.Status != StatusFailed || len(first.TaskResults) != 1 || first.TaskResults[0].Status != StatusFailed || first.ErrorCode == "" || first.Steps[len(first.Steps)-1].Status != StatusFailed || second.ID == first.ID || second.Status != StatusSucceeded || a.calls != 2 {
		t.Fatalf("first=%s (%s), second=%s, calls=%d", first.Status, first.ErrorCode, second.Status, a.calls)
	}
}
