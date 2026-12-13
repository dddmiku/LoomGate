package taskengine

import (
	"sort"
	"time"
)

// PendingAction is one current unresolved action, not a historical run. Its
// original task metadata is retained even when discovery moves to a new period.
type PendingAction struct {
	ProviderID  string     `json:"provider_id"`
	AccountID   string     `json:"account_id"`
	TaskKey     string     `json:"task_key"`
	TaskName    string     `json:"task_name"`
	PeriodKey   string     `json:"period_key"`
	Stage       Stage      `json:"stage"`
	UncertainAt *time.Time `json:"uncertain_at,omitempty"`
}

type PendingSnapshot struct {
	Items             []PendingAction
	UnidentifiedCount int
}

// PendingActions reads only durable engine state under one lock. In particular,
// it never discovers tasks, asks providers to verify, or changes unknown writes.
// Legacy uncertain keys without matching task metadata remain unidentified;
// historical runs are not evidence of their identity or current status.
func (e *Engine) PendingActions() PendingSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := PendingSnapshot{Items: []PendingAction{}}
	for key, stage := range e.state.Uncertain {
		task, ok := e.state.PendingTasks[key]
		if !ok || key != taskKey(task) || !IDPattern.MatchString(task.ProviderID) || !IDPattern.MatchString(task.AccountID) || task.Key == "" {
			out.UnidentifiedCount++
			continue
		}
		item := PendingAction{ProviderID: task.ProviderID, AccountID: task.AccountID, TaskKey: task.Key, TaskName: task.Name, PeriodKey: task.PeriodKey, Stage: stage}
		if at := e.state.UncertainAt[key]; !at.IsZero() {
			stamp := at.UTC()
			item.UncertainAt = &stamp
		}
		out.Items = append(out.Items, item)
	}
	sort.Slice(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		if a.ProviderID != b.ProviderID {
			return a.ProviderID < b.ProviderID
		}
		if a.TaskKey != b.TaskKey {
			return a.TaskKey < b.TaskKey
		}
		if a.AccountID != b.AccountID {
			return a.AccountID < b.AccountID
		}
		return a.PeriodKey < b.PeriodKey
	})
	return out
}
