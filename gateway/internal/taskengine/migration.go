package taskengine

import (
	"encoding/json"
	"errors"
)

type migrationFields map[string]json.RawMessage

// Startup changes only the control snapshot. Re-encoding the typed v4 state
// would omit empty containers and fields owned by another compatible writer.
// readState has already validated every known business field under the lock.
func writeMigrationStateOnOpen(path string, state persisted) error {
	raw, err := readStateBytes(path)
	if err != nil {
		return err
	}
	var document migrationFields
	if json.Unmarshal(raw, &document) != nil || document == nil || state.OfflineMigrationPause == nil {
		return errors.New("task_migration_pause_invalid")
	}
	var priorRuns []Run
	if json.Unmarshal(document["runs"], &priorRuns) != nil {
		return errors.New("task_store_invalid")
	}
	for _, run := range priorRuns {
		if !migrationRunPaused(state, run.ID) && (run.Status == StatusRunning || run.Status == StatusQueued) {
			// Later explicit work follows normal crash/cancellation recovery.
			// Its normalized cursor/run state must be durable on this open.
			return writeState(path, state)
		}
	}
	control, err := json.Marshal(state.OfflineMigrationPause)
	if err != nil {
		return errors.New("task_store_encode_failed")
	}
	document["offline_migration_pause"] = control
	encoded, err := json.Marshal(document)
	if err != nil {
		return errors.New("task_store_encode_failed")
	}
	return writeStateBytes(path, encoded)
}

// A migration requests the hold with one boolean. On its first open we freeze
// exactly the copied work/plans, without changing any of their business state.
// Keep empty maps in the serialized object: an empty snapshot means all copied
// work was individually released, not that the next boot should freeze new work.
type migrationPause struct {
	Runs      map[string]bool `json:"runs"`
	Schedules map[string]bool `json:"schedules"`
}

func initializeMigrationPause(s *persisted) error {
	if !s.OfflineMigrationHold {
		if s.OfflineMigrationPause != nil {
			return errors.New("task_migration_pause_invalid")
		}
		return nil
	}
	if s.OfflineMigrationPause == nil {
		pause := &migrationPause{Runs: map[string]bool{}, Schedules: map[string]bool{}}
		for _, run := range s.Runs {
			_, hasWork := s.Work[run.ID]
			if run.FinishedAt == nil || hasWork {
				pause.Runs[run.ID] = true
			}
		}
		for id := range s.Schedules {
			pause.Schedules[id] = true
		}
		s.OfflineMigrationPause = pause
	}
	pause := s.OfflineMigrationPause
	if pause.Runs == nil || pause.Schedules == nil {
		return errors.New("task_migration_pause_invalid")
	}
	for id, held := range pause.Runs {
		found := false
		for _, run := range s.Runs {
			if run.ID == id {
				found = true
				break
			}
		}
		if !held || !found {
			return errors.New("task_migration_pause_invalid")
		}
	}
	for id, held := range pause.Schedules {
		if _, exists := s.Schedules[id]; !held || !exists {
			return errors.New("task_migration_pause_invalid")
		}
	}
	return nil
}

func migrationRunPaused(s persisted, id string) bool {
	return s.OfflineMigrationPause != nil && s.OfflineMigrationPause.Runs[id]
}

func migrationSchedulePaused(s persisted, id string) bool {
	return s.OfflineMigrationPause != nil && s.OfflineMigrationPause.Schedules[id]
}

// ResumeMigrationRun is an explicit, single-checkpoint operation for internal
// callers. No request fields can replace its provider, frozen accounts, task
// periods, confirmed work or action evidence. This is not exposed as a new panel
// route. Ordinary Submit and enabling a plan never call it for copied work.
func (e *Engine) ResumeMigrationRun(id string) (Run, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.draining || !migrationRunPaused(e.state, id) {
		return Run{}, ErrInvalid
	}
	if e.running[id] != nil || len(e.running) >= 64 {
		return Run{}, ErrBusy
	}
	work, exists := e.state.Work[id]
	// An undiscovered intent has no frozen task period. Start it as a fresh
	// explicit request instead of treating today's catalog as its old result.
	if !exists || work.Tasks == nil && work.SequenceAccounts == nil {
		return Run{}, ErrInvalid
	}
	var resumed Run
	for _, run := range cloneState(e.state).Runs {
		if run.ID == id {
			resumed = run
			break
		}
	}
	if resumed.ID == "" || e.adapters[resumed.ProviderID] == nil {
		return Run{}, ErrNotFound
	}
	resumed.Status, resumed.ErrorCode, resumed.FinishedAt = StatusQueued, "", nil
	if err := e.commit(func(s *persisted) {
		delete(s.OfflineMigrationPause.Runs, id)
		w := s.Work[id]
		w.CancelRequested = false
		s.Work[id] = w
		for i := range s.Runs {
			if s.Runs[i].ID == id {
				s.Runs[i] = resumed
				break
			}
		}
	}); err != nil {
		return Run{}, err
	}
	e.startLocked(resumed)
	return resumed, nil
}
