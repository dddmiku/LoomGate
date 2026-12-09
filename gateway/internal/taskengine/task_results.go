package taskengine

import (
	"context"
	"errors"
	"unicode/utf8"
)

const maxTaskResults = 1000

type taskResultIdentity struct {
	account, task, period string
}

func resultIdentity(r TaskResult) taskResultIdentity {
	return taskResultIdentity{r.AccountID, r.TaskKey, r.PeriodKey}
}

func terminalTaskResult(status Status) bool {
	switch status {
	case StatusSucceeded, StatusFailed, StatusCanceled, StatusUncertain, StatusSkipped, StatusManual:
		return true
	default:
		return false
	}
}

func normalizeTaskResult(status Status, err error) Status {
	if err == nil {
		return status
	}
	status = mergeStatus(status, StatusFailed)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		status = StatusCanceled
	}
	if errors.Is(err, ErrUncertain) {
		status = StatusUncertain
	}
	return status
}

func validTaskResult(run Run, result TaskResult) bool {
	return IDPattern.MatchString(result.AccountID) && len(result.TaskKey) > 0 && len(result.TaskKey) <= 512 && utf8.ValidString(result.TaskKey) && len(result.PeriodKey) <= 512 && utf8.ValidString(result.PeriodKey) && terminalTaskResult(result.Status) && taskIncluded(run.TaskKey, run.TaskSequence, result.TaskKey) && (len(run.AccountIDs) == 0 || contains(run.AccountIDs, result.AccountID)) && (run.ExpectedPeriodKey == "" || result.PeriodKey == run.ExpectedPeriodKey)
}

// recordTaskResultDone 记一条「本周期此前已完成」的结果：状态是 Skipped
// （没有发起任何操作），但带 AlreadyDone 标记，统计时计入成功。
func (e *Engine) recordTaskResultDone(runID string, task Task) error {
	return e.recordTaskResultWith(runID, task, StatusSkipped, true)
}

// taskResultAlreadyDone 报告这条任务在本轮是否已记为「此前已完成」。
func (e *Engine) taskResultAlreadyDone(runID string, task Task) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, run := range e.state.Runs {
		if run.ID != runID {
			continue
		}
		for _, result := range run.TaskResults {
			if result.AccountID == task.AccountID && result.TaskKey == task.Key && result.PeriodKey == task.PeriodKey && result.AlreadyDone {
				return true
			}
		}
	}
	return false
}

// recordTaskResult is best effort and never touches action evidence. The caller
// must return its original business outcome even when this projection cannot be
// written. An existing result can be reconciled; the bound never evicts evidence.
func (e *Engine) recordTaskResult(runID string, task Task, status Status) error {
	return e.recordTaskResultWith(runID, task, status, false)
}

func (e *Engine) recordTaskResultWith(runID string, task Task, status Status, alreadyDone bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, pending := e.state.Uncertain[taskKey(task)]; pending {
		status = StatusUncertain
	}
	if !terminalTaskResult(status) {
		return nil
	}
	for _, run := range e.state.Runs {
		if run.ID != runID {
			continue
		}
		if !run.TaskResultTracking {
			return nil
		}
		result := TaskResult{AccountID: task.AccountID, TaskKey: task.Key, PeriodKey: task.PeriodKey, Status: status, AlreadyDone: alreadyDone}
		if !validTaskResult(run, result) {
			return ErrInvalid
		}
		index := -1
		for i, old := range run.TaskResults {
			if resultIdentity(old) == resultIdentity(result) {
				index = i
				if old == result {
					return nil
				}
				break
			}
		}
		if index < 0 && len(run.TaskResults) >= maxTaskResults {
			return nil
		}
		return e.commit(func(state *persisted) {
			for i := range state.Runs {
				if state.Runs[i].ID == runID {
					if index >= 0 {
						state.Runs[i].TaskResults[index] = result
					} else {
						state.Runs[i].TaskResults = append(state.Runs[i].TaskResults, result)
					}
					return
				}
			}
		})
	}
	return ErrNotFound
}

func validateTaskResults(state persisted) error {
	for _, run := range state.Runs {
		if len(run.TaskResults) > maxTaskResults {
			return errors.New("task_result_limit")
		}
		seen := map[taskResultIdentity]bool{}
		for _, result := range run.TaskResults {
			identity := resultIdentity(result)
			if !validTaskResult(run, result) || seen[identity] {
				return errors.New("task_result_invalid")
			}
			seen[identity] = true
		}
	}
	return nil
}
