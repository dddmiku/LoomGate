package taskengine

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

type persisted struct {
	Version                  int                  `json:"version"`
	Schedules                map[string]Schedule  `json:"schedules"`
	Runs                     []Run                `json:"runs"`
	Completed                map[string]time.Time `json:"completed"`
	LegacyCompleted          map[string]time.Time `json:"legacy_completed,omitempty"`
	Work                     map[string]runWork   `json:"work,omitempty"`
	LegacyScheduleImportDone bool                 `json:"legacy_schedule_import_done,omitempty"`
	ScheduleDefaultImports   map[string]bool      `json:"schedule_default_imports,omitempty"`
	DeletedSchedules         map[string]bool      `json:"deleted_schedules,omitempty"`
	OfflineMigrationHold     bool                 `json:"offline_migration_hold,omitempty"`
	OfflineMigrationPause    *migrationPause      `json:"offline_migration_pause,omitempty"`
}

type runWork struct {
	Tasks            []Task          `json:"tasks"`
	Next             int             `json:"next"`
	SequenceAccounts []string        `json:"sequence_accounts"`
	SequenceAccount  int             `json:"sequence_account,omitempty"`
	SequenceIndex    int             `json:"sequence_index,omitempty"`
	SequenceCount    int             `json:"sequence_count,omitempty"`
	SequenceDone     map[string]bool `json:"sequence_done,omitempty"`
	Status           Status          `json:"status"`
	ErrorCode        string          `json:"error_code,omitempty"`
	Confirmed        map[string]bool `json:"confirmed,omitempty"`
	CancelRequested  bool            `json:"cancel_requested,omitempty"`
}

func cloneWork(work runWork) runWork {
	raw, _ := json.Marshal(work)
	var copy runWork
	_ = json.Unmarshal(raw, &copy)
	return copy
}

const maxStoreBytes = 32 << 20

// errStoreCorrupt marks bytes that are not valid JSON at all. Only this class
// is safe to isolate: no semantic check ever ran, so there is no receipt to
// trust or distrust. Every other readState error stays fail-closed.
var errStoreCorrupt = errors.New("task_store_corrupt")

func newState() persisted {
	return persisted{Version: 4, Schedules: map[string]Schedule{}, Runs: []Run{}, Completed: map[string]time.Time{}, Work: map[string]runWork{}, ScheduleDefaultImports: map[string]bool{}, DeletedSchedules: map[string]bool{}}
}

// A size limit says nothing about the validity of the ledger. Leave it in
// place and stop the open instead of isolating it and starting empty.
func readStateBytes(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, errors.New("task_store_unreadable")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxStoreBytes+1))
	if err != nil {
		return nil, errors.New("task_store_unreadable")
	}
	if len(b) > maxStoreBytes {
		return nil, errors.New("task_store_limit")
	}
	return b, nil
}

func readState(path string) (persisted, error) {
	s := newState()
	b, err := readStateBytes(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if !json.Valid(b) {
		return s, errStoreCorrupt
	}
	if json.Unmarshal(b, &s) != nil || (s.Version < 1 || s.Version > 4) || s.Schedules == nil || s.Completed == nil {
		return s, errors.New("task_store_invalid")
	}
	if s.OfflineMigrationHold && s.Version != 4 {
		return s, errors.New("task_migration_version_invalid")
	}
	if s.Version == 1 {
		// v1 inferred acceptance from nil errors (F11). Preserve history but
		// require authoritative inspection instead of trusting cached markers.
		s.LegacyCompleted = s.Completed
		s.Completed = map[string]time.Time{}
	}
	s.Version = 4
	if s.ScheduleDefaultImports == nil {
		s.ScheduleDefaultImports = map[string]bool{}
	}
	if s.DeletedSchedules == nil {
		s.DeletedSchedules = map[string]bool{}
	}
	if s.Work == nil {
		s.Work = map[string]runWork{}
	}
	// Older versions parked a run/task in a cross-run "待确认" state that
	// blocked every later execution. Those gates are gone: settle them as
	// failed and leave the execution history visible, so the next scheduled
	// run executes normally.
	for i := range s.Runs {
		run := &s.Runs[i]
		if run.Status == Status("uncertain") {
			run.Status = StatusFailed
		}
		for j := range run.Steps {
			if run.Steps[j].Status == Status("uncertain") {
				run.Steps[j].Status = StatusFailed
			}
		}
		for j := range run.TaskResults {
			if run.TaskResults[j].Status == Status("uncertain") {
				run.TaskResults[j].Status = StatusFailed
			}
		}
	}
	for id := range s.Work {
		found := false
		active := false
		for i := range s.Runs {
			if s.Runs[i].ID != id {
				continue
			}
			found = true
			if s.Runs[i].FinishedAt == nil {
				active = true
			}
			break
		}
		if found && !active {
			delete(s.Work, id)
		}
	}
	if len(s.Work) > 64 {
		return s, errors.New("task_work_limit")
	}
	for id, schedule := range s.Schedules {
		if id != schedule.ID || !validAccountScope(schedule.AccountIDs) || !validWeekdays(schedule.Weekdays) {
			return s, errors.New("task_schedule_scope_invalid")
		}
		if !validRunTaskKey(schedule.TaskKey, schedule.TaskSequence) || !validateTaskSequence(schedule.TaskSequence) {
			return s, errors.New("task_schedule_sequence_invalid")
		}
	}
	for id, work := range s.Work {
		if len(work.Tasks) > 1000 || work.Next < 0 || work.Next > len(work.Tasks) {
			return s, errors.New("task_work_invalid")
		}
		var run *Run
		for i := range s.Runs {
			if s.Runs[i].ID == id {
				run = &s.Runs[i]
				break
			}
		}
		if run == nil || run.FinishedAt != nil {
			return s, errors.New("task_work_orphan")
		}
		if run.FinishedAt == nil && run.Status != StatusQueued && run.Status != StatusRunning {
			return s, errors.New("task_work_status_invalid")
		}
		if len(run.TaskSequence) > 0 {
			if work.SequenceIndex < 0 || work.SequenceIndex >= len(run.TaskSequence) || work.SequenceCount < len(work.Tasks) || work.SequenceCount > 1000 || work.SequenceAccount < 0 || work.SequenceAccount > len(work.SequenceAccounts) || len(work.SequenceAccounts) > 500 {
				return s, errors.New("task_sequence_cursor_invalid")
			}
			accounts := map[string]bool{}
			for _, account := range work.SequenceAccounts {
				if !IDPattern.MatchString(account) || accounts[account] || len(run.AccountIDs) > 0 && !contains(run.AccountIDs, account) {
					return s, errors.New("task_sequence_scope_invalid")
				}
				accounts[account] = true
			}
			if work.SequenceAccounts != nil && len(run.AccountIDs) > 0 && !sameAccountScope(run.AccountIDs, work.SequenceAccounts) {
				return s, errors.New("task_sequence_scope_invalid")
			}
			if work.SequenceAccount == len(work.SequenceAccounts) && (work.Tasks != nil || work.SequenceIndex != 0 || work.Next != 0) {
				return s, errors.New("task_sequence_cursor_invalid")
			}
			for account, done := range work.SequenceDone {
				if !done || !accounts[account] {
					return s, errors.New("task_sequence_scope_invalid")
				}
				if work.SequenceAccount < len(work.SequenceAccounts) && work.SequenceAccounts[work.SequenceAccount] == account {
					return s, errors.New("task_sequence_cursor_invalid")
				}
			}
		} else if work.SequenceIndex != 0 || work.SequenceCount != 0 || work.SequenceAccount != 0 || work.SequenceAccounts != nil || len(work.SequenceDone) > 0 {
			return s, errors.New("task_sequence_cursor_invalid")
		}
		switch work.Status {
		case StatusSkipped, StatusSucceeded, StatusManual, StatusCanceled, StatusFailed:
		default:
			return s, errors.New("task_work_status_invalid")
		}
		keys := map[string]bool{}
		for _, t := range work.Tasks {
			if run.ExpectedPeriodKey != "" && t.PeriodKey != run.ExpectedPeriodKey {
				return s, errors.New("task_work_period_invalid")
			}
			if t.ProviderID != run.ProviderID || !IDPattern.MatchString(t.AccountID) || t.Key == "" || len(t.Key) > 512 || len(t.PeriodKey) > 512 || !taskIncluded(run.TaskKey, run.TaskSequence, t.Key) || len(run.TaskSequence) > 0 && (work.SequenceAccount >= len(work.SequenceAccounts) || t.AccountID != work.SequenceAccounts[work.SequenceAccount] || work.SequenceIndex >= len(run.TaskSequence) || !TaskKeyMatches(run.TaskSequence[work.SequenceIndex], t.Key)) || len(run.AccountIDs) > 0 && !contains(run.AccountIDs, t.AccountID) || t.Once && t.OncePerDay || t.OncePerDay && t.PeriodKey == "" || keys[taskKey(t)] {
				return s, errors.New("task_work_invalid")
			}
			keys[taskKey(t)] = true
		}
		for key, done := range work.Confirmed {
			if !done || !keys[key] {
				return s, errors.New("task_work_confirmation_invalid")
			}
		}
	}
	if err := validateOutput(s); err != nil {
		return s, err
	}
	if err := validateTaskResults(s); err != nil {
		return s, err
	}
	if err := initializeMigrationPause(&s); err != nil {
		return s, err
	}
	for i := range s.Runs {
		if len(s.Runs[i].ExpectedPeriodKey) > 512 || s.Runs[i].ExpectedPeriodKey != "" && (s.Runs[i].Trigger != "retry" || len(s.Runs[i].TaskSequence) != 0) {
			return s, errors.New("task_run_period_invalid")
		}
		if !validateTaskSequence(s.Runs[i].TaskSequence) || len(s.Runs[i].TaskSequence) > 0 && !IDPattern.MatchString(s.Runs[i].TaskKey) {
			return s, errors.New("task_run_sequence_invalid")
		}
		if migrationRunPaused(s, s.Runs[i].ID) {
			// Preserve the copied checkpoint and original run status. Merely
			// opening a migration copy is not a request to recover its work.
			continue
		}
		if s.Runs[i].Status == StatusRunning || s.Runs[i].Status == StatusQueued {
			// A run interrupted by shutdown cannot know whether its last
			// mutation was accepted. Mark it failed; the next schedule (or a
			// manual run) executes normally instead of waiting for an operator.
			s.Runs[i].Status = StatusFailed
			s.Runs[i].ErrorCode = "interrupted_restart"
			now := time.Now().UTC()
			s.Runs[i].FinishedAt = &now
			delete(s.Work, s.Runs[i].ID)
		}
	}
	return s, nil
}

// Write the new state before publishing it in memory. A failed write cannot
// silently turn a requested schedule into the active schedule.
func writeState(path string, s persisted) error {
	b, err := json.Marshal(s)
	if err != nil {
		return errors.New("task_store_encode_failed")
	}
	return writeStateBytes(path, b)
}

func writeStateBytes(path string, b []byte) error {
	if len(b) > maxStoreBytes {
		return errors.New("task_store_limit")
	}
	tmp := path + ".pending"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return errors.New("task_store_write_failed")
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	cerr := f.Close()
	if err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return errors.New("task_store_write_failed")
	}
	return nil
}
func cloneState(s persisted) persisted {
	b, _ := json.Marshal(s)
	var copy persisted
	_ = json.Unmarshal(b, &copy)
	if copy.ScheduleDefaultImports == nil {
		copy.ScheduleDefaultImports = map[string]bool{}
	}
	if copy.DeletedSchedules == nil {
		copy.DeletedSchedules = map[string]bool{}
	}
	return copy
}

func openState(path string) (*os.File, persisted, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, persisted{}, errors.New("task_store_directory_failed")
	}
	lock, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, persisted{}, errors.New("task_store_lock_failed")
	}
	if err = lockFile(lock); err != nil {
		lock.Close()
		return nil, persisted{}, ErrBusy
	}
	s, err := readState(path)
	if errors.Is(err, errStoreCorrupt) {
		// Syntax-level corruption (unparseable bytes) cannot be trusted for
		// anything, but it also cannot be a forged receipt — every semantic
		// check below never ran. Preserve the bytes and start clean so the
		// gateway still boots. Semantic failures (bad binding, orphan receipt,
		// invalid work) stay fail-closed: those can indicate tampering.
		if isolateErr := isolateCorruptStore(path); isolateErr != nil {
			lock.Close()
			return nil, persisted{}, err
		}
		s, err = newState(), nil
	}
	if err == nil {
		if s.OfflineMigrationHold {
			err = writeMigrationStateOnOpen(path, s)
		} else {
			err = writeState(path, s)
		}
	}
	if err != nil {
		lock.Close()
		return nil, persisted{}, err
	}
	return lock, s, nil
}

// isolateCorruptStore moves a damaged state file aside so the engine can start
// with an empty state. One fixed backup slot is used (no unbounded timestamps):
// the first corrupt file is kept for audit, later ones replace that single slot
// only after the previous one was already unusable anyway.
func isolateCorruptStore(path string) error {
	backup := path + ".corrupt"
	_ = os.Remove(backup)
	return os.Rename(path, backup)
}
