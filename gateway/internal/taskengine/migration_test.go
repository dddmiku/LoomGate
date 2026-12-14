package taskengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type migrationAdapter struct {
	base     string
	client   *http.Client
	deferred atomic.Int32
}

func (a *migrationAdapter) request(ctx context.Context, method, path string) error {
	r, err := http.NewRequestWithContext(ctx, method, a.base+path, nil)
	if err != nil {
		return err
	}
	res, err := a.client.Do(r)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, res.Body)
	return res.Body.Close()
}
func (a *migrationAdapter) Discover(ctx context.Context, scope Scope) ([]Task, error) {
	if err := a.request(ctx, "GET", "/discover"); err != nil {
		return nil, err
	}
	id := "plan-account"
	if len(scope.AccountIDs) == 1 {
		id = scope.AccountIDs[0]
	}
	task := actionTask()
	task.AccountID, task.PeriodKey = id, "new-period"
	return []Task{task}, nil
}
func (a *migrationAdapter) Inspect(ctx context.Context, task Task) (Observation, error) {
	if err := a.request(ctx, "GET", "/inspect"); err != nil {
		return Observation{}, err
	}
	return Observation{Phase: "ready"}, nil
}
func (a *migrationAdapter) Execute(ctx context.Context, task Task) (Observation, error) {
	err := a.request(ctx, "POST", "/execute?period="+task.PeriodKey)
	return Accepted(task, StageExecute, Observation{Phase: "pending"}), err
}
func (a *migrationAdapter) Claim(context.Context, Task) (Observation, error) {
	return Observation{Phase: "blocked"}, nil
}
func (a *migrationAdapter) Verify(ctx context.Context, _ Task) (Observation, error) {
	err := a.request(ctx, "GET", "/verify")
	return Observation{Phase: "done"}, err
}
func (a *migrationAdapter) TakeDeferredRequests(context.Context, time.Time, []Schedule) ([]Request, error) {
	a.deferred.Add(1)
	return nil, nil
}

func migrationState() persisted {
	s := newState()
	s.OfflineMigrationHold = true
	now := time.Now().UTC()
	due := now.Add(-time.Hour)
	for _, id := range []string{"plan-a", "plan-b"} {
		s.Schedules[id] = Schedule{ID: id, ProviderID: "synthetic", TaskKey: "reward", AccountIDs: []string{"plan-account"}, Enabled: false, Hours: []int{9}, Timezone: "UTC", NextRun: &due}
	}
	for _, id := range []string{"ready", "unknown", "sequence"} {
		task := actionTask()
		task.AccountID, task.PeriodKey = id+"-account", "original-period"
		run := Run{ID: id, ProviderID: "synthetic", TaskKey: "reward", AccountIDs: []string{task.AccountID}, Status: StatusRunning, StartedAt: now}
		work := runWork{Tasks: []Task{task}, Status: StatusSkipped}
		if id == "unknown" {
			work.CancelRequested = true
		}
		if id == "sequence" {
			run.TaskKey, run.TaskSequence = "ordered", []string{"reward", "read"}
			work.SequenceAccounts, work.SequenceCount = []string{task.AccountID}, 1
		}
		s.Runs = append(s.Runs, run)
		s.Work[id] = work
	}
	s.Completed["historical-completion"] = due
	s.ScheduleDefaultImports["previous-generation"] = true
	s.DeletedSchedules["legacy-deleted"] = true
	return s
}

func readMigrationJSON(t *testing.T, path string) persisted {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state persisted
	if err = json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func assertMigrationBusinessUnchanged(t *testing.T, before, after persisted) {
	t.Helper()
	before.OfflineMigrationPause, after.OfflineMigrationPause = nil, nil
	if !reflect.DeepEqual(before, after) {
		left, right := reflect.ValueOf(before), reflect.ValueOf(after)
		for i := 0; i < left.NumField(); i++ {
			if !reflect.DeepEqual(left.Field(i).Interface(), right.Field(i).Interface()) {
				beforeJSON, _ := json.Marshal(left.Field(i).Interface())
				afterJSON, _ := json.Marshal(right.Field(i).Interface())
				t.Logf("migration field %s changed: before=%s after=%s", left.Type().Field(i).Name, beforeJSON, afterJSON)
			}
		}
		t.Fatal("opening/ticking the migration changed copied business state")
	}
}

func TestOfflineMigrationOversizeNeverStartsWithEmptyLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.json")
	data, err := json.Marshal(migrationState())
	if err != nil {
		t.Fatal(err)
	}
	const limit = 32 << 20
	raw := bytes.Repeat([]byte{' '}, limit+1)
	copy(raw, data)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	e, err := Open(Options{Path: path})
	if err == nil {
		closeRollbackEngine(t, e)
		t.Fatal("oversized valid ledger was accepted as an empty store")
	}
	if err.Error() != "task_store_limit" {
		t.Fatalf("unexpected size error: %v", err)
	}
	if saved, err := os.ReadFile(path); err != nil || !bytes.Equal(saved, raw) {
		t.Fatal("oversized ledger was modified")
	}
	if _, err := os.Stat(path + ".corrupt"); !os.IsNotExist(err) {
		t.Fatal("size alone must not quarantine an existing ledger")
	}
	if err = os.WriteFile(path, raw[:limit], 0600); err != nil {
		t.Fatal(err)
	}
	e, err = Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	closeRollbackEngine(t, e)
	if saved := readMigrationJSON(t, path); len(saved.Completed) != 1 || len(saved.Work) != 3 || !saved.OfflineMigrationHold {
		t.Fatal("exact-limit migration lost business state")
	}
}

func TestOfflineMigrationPausedPresentation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.json")
	s := migrationState()
	s.Runs[0].Status = StatusQueued
	s.Runs[0].StartedAt = s.Runs[0].StartedAt.Add(time.Second)
	finished := s.Runs[0].StartedAt.Add(-time.Hour)
	s.Runs = append(s.Runs, Run{ID: "done", Status: StatusSucceeded, StartedAt: finished, FinishedAt: &finished})
	if err := writeState(path, s); err != nil {
		t.Fatal(err)
	}
	before := readMigrationJSON(t, path)
	e, err := Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer closeRollbackEngine(t, e)
	view := httptest.NewRecorder()
	e.Handler().ServeHTTP(view, httptest.NewRequest("GET", "/workbench", nil))
	var payload struct {
		Runs []Run `json:"runs"`
	}
	if view.Code != 200 || json.Unmarshal(view.Body.Bytes(), &payload) != nil || len(payload.Runs) != 4 {
		t.Fatal("workbench missing copied runs")
	}
	for _, run := range payload.Runs {
		want := Status("migration_paused")
		if run.ID == "done" {
			want = StatusSucceeded
		}
		if run.Status != want {
			t.Errorf("workbench %s: got %s, want %s", run.ID, run.Status, want)
		}
	}
	for _, key := range []string{"reward", "ordered"} {
		log, err := e.TaskLogFor("synthetic", key)
		if err != nil || log.Running || log.Statistics == nil || log.Statistics.Running != 0 || log.Statistics.Waiting != 0 || log.Statistics.Paused != 1 || !strings.Contains(strings.Join(log.Lines, "\n"), "迁移暂停") {
			t.Errorf("%s: frozen task reported as active or missing pause notice", key)
		}
	}
	if e.state.Runs[0].Status != StatusQueued || e.state.Runs[1].Status != StatusRunning {
		t.Fatal("presentation mutated the in-memory checkpoint")
	}
	assertMigrationBusinessUnchanged(t, before, readMigrationJSON(t, path))
}

func TestOfflineMigrationOpenRegisterTickPreservesCopiedWorkWithoutRequests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.json")
	if err := writeState(path, migrationState()); err != nil {
		t.Fatal(err)
	}
	before := readMigrationJSON(t, path)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(200) }))
	defer server.Close()
	for i := 0; i < 2; i++ {
		e, err := Open(Options{Path: path, Timeout: time.Second, PollMin: time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		a := &migrationAdapter{base: server.URL, client: server.Client()}
		if err = e.Register("synthetic", a); err != nil {
			t.Fatal(err)
		}
		if err = e.Tick(time.Now().Add(48 * time.Hour)); err != nil {
			t.Fatal(err)
		}
		defaultPlan := Schedule{ID: "default-new", ProviderID: "synthetic", TaskKey: "reward", Enabled: true, Hours: []int{9}, Timezone: "UTC"}
		if n, err := e.ImportDefaultSchedulesOnce("new-generation", []Schedule{defaultPlan}); err != nil || n != 0 {
			t.Fatal("migration imported new default plans")
		}
		if imported, err := e.ImportLegacySchedulesOnce([]Schedule{defaultPlan}); err != nil || imported {
			t.Fatal("migration imported legacy plans")
		}
		view := httptest.NewRecorder()
		e.Handler().ServeHTTP(view, httptest.NewRequest("GET", "/workbench", nil))
		if view.Code != 200 {
			t.Fatal("local workbench read failed")
		}
		closeRollbackEngine(t, e)
		if calls.Load() != 0 || a.deferred.Load() != 0 {
			t.Fatalf("migration boot contacted provider: http=%d deferred=%d", calls.Load(), a.deferred.Load())
		}
		after := readMigrationJSON(t, path)
		if after.OfflineMigrationPause == nil || len(after.OfflineMigrationPause.Runs) != 3 || len(after.OfflineMigrationPause.Schedules) != 2 {
			t.Fatal("migration hold snapshot missing")
		}
		assertMigrationBusinessUnchanged(t, before, after)
	}
}

func TestOfflineMigrationExplicitPlanAndRequestDoNotReleaseCopiedWork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.json")
	if err := writeState(path, migrationState()); err != nil {
		t.Fatal(err)
	}
	before := readMigrationJSON(t, path)
	var writes, oldPeriodWrites atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			writes.Add(1)
			if r.URL.Query().Get("period") == "original-period" {
				oldPeriodWrites.Add(1)
			}
		}
		w.WriteHeader(200)
	}))
	defer server.Close()
	a := &migrationAdapter{base: server.URL, client: server.Client()}
	e, err := Open(Options{Path: path, Timeout: time.Second, PollMin: time.Millisecond, PollMax: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeRollbackEngine(t, e) })
	if err = e.Register("synthetic", a); err != nil {
		t.Fatal(err)
	}
	request := Request{ProviderID: "synthetic", TaskKey: "ordered", TaskSequence: []string{"reward", "read"}, AccountIDs: []string{"sequence-account"}}
	if run := rollbackRun(t, e, request); run.Status != StatusSucceeded {
		t.Fatal("explicit sequence request was blocked by copied work")
	}
	plan := before.Schedules["plan-a"]
	plan.Enabled = true
	raw, _ := json.Marshal(plan)
	reply := httptest.NewRecorder()
	e.Handler().ServeHTTP(reply, httptest.NewRequest("POST", "/workbench/schedule", bytes.NewReader(raw)))
	if reply.Code != 200 {
		t.Fatal("explicit plan enable failed")
	}
	for _, p := range e.Schedules() {
		if p.ID == plan.ID {
			plan = p
		}
	}
	if err = e.Tick(*plan.NextRun); err != nil {
		t.Fatal(err)
	}
	for _, p := range e.Schedules() {
		if p.ID == plan.ID {
			plan = p
		}
	}
	awaitMigrationRun(t, e, plan.LastRunID)
	if writes.Load() != 2 || oldPeriodWrites.Load() != 0 {
		t.Fatalf("explicit actions released old work: writes=%d old=%d", writes.Load(), oldPeriodWrites.Load())
	}
	e.mu.Lock()
	snapshot := cloneState(e.state)
	e.mu.Unlock()
	if !reflect.DeepEqual(before.Work, snapshot.Work) || len(snapshot.OfflineMigrationPause.Runs) != 3 || migrationSchedulePaused(snapshot, "plan-a") || !migrationSchedulePaused(snapshot, "plan-b") {
		t.Fatal("single plan enable altered other migration holds")
	}
	closeRollbackEngine(t, e)
	e, err = Open(Options{Path: path, Timeout: time.Second, PollMin: time.Millisecond, PollMax: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Register("synthetic", a); err != nil {
		t.Fatal(err)
	}
	for _, p := range e.Schedules() {
		if p.ID == plan.ID {
			plan = p
		}
	}
	if err = e.Tick(*plan.NextRun); err != nil {
		t.Fatal(err)
	}
	for _, p := range e.Schedules() {
		if p.ID == plan.ID {
			plan = p
		}
	}
	awaitMigrationRun(t, e, plan.LastRunID)
	if writes.Load() != 3 || oldPeriodWrites.Load() != 0 {
		t.Fatal("enabled plan did not remain enabled across restart")
	}
	resumed, err := e.ResumeMigrationRun("ready")
	if err != nil {
		t.Fatal(err)
	}
	awaitMigrationRun(t, e, resumed.ID)
	if oldPeriodWrites.Load() != 1 {
		t.Fatal("explicit resume did not keep the frozen task period")
	}
	if _, err = e.ResumeMigrationRun("ready"); err == nil {
		t.Fatal("already released run resumed again")
	}
	e.mu.Lock()
	snapshot = cloneState(e.state)
	e.mu.Unlock()
	if len(snapshot.OfflineMigrationPause.Runs) != 2 || !reflect.DeepEqual(snapshot.Work["unknown"], before.Work["unknown"]) || !reflect.DeepEqual(snapshot.Work["sequence"], before.Work["sequence"]) {
		t.Fatal("selected resume released another checkpoint")
	}
}

func awaitMigrationRun(t *testing.T, e *Engine, id string) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for time.Now().Before(until) {
		for _, r := range e.Runs() {
			if r.ID == id && r.FinishedAt != nil {
				if r.Status != StatusSucceeded {
					t.Fatalf("run status=%s", r.Status)
				}
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("explicit migration action did not finish")
}

func TestOfflineMigrationEmptyPauseDoesNotRefreezeNewWork(t *testing.T) {
	s := newState()
	s.OfflineMigrationHold = true
	path := filepath.Join(t.TempDir(), "engine.json")
	if err := writeState(path, s); err != nil {
		t.Fatal(err)
	}
	e, err := Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	closeRollbackEngine(t, e)
	s = readMigrationJSON(t, path)
	if s.OfflineMigrationPause == nil {
		t.Fatal("empty hold snapshot not persisted")
	}
	task := actionTask()
	s.Runs = append(s.Runs, Run{ID: "later-work", ProviderID: "synthetic", TaskKey: task.Key, AccountIDs: []string{task.AccountID}, Status: StatusRunning, StartedAt: time.Now()})
	s.Work = map[string]runWork{"later-work": {Tasks: []Task{task}, Status: StatusSkipped}}
	if err = writeState(path, s); err != nil {
		t.Fatal(err)
	}
	e, err = Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	closeRollbackEngine(t, e)
	recovered := readMigrationJSON(t, path)
	if migrationRunPaused(recovered, "later-work") || recovered.Runs[0].Status != StatusFailed || len(recovered.Work) != 0 {
		t.Fatal("reopen froze newly accepted work or left it waiting for recovery")
	}
	if recovered.Work == nil {
		recovered.Work = map[string]runWork{}
	}
	recovered.Work["later-work"] = runWork{Tasks: []Task{task}, Status: StatusSkipped, CancelRequested: true}
	recovered.Runs[0].Status = StatusRunning
	if err = writeState(path, recovered); err != nil {
		t.Fatal(err)
	}
	e, err = Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	closeRollbackEngine(t, e)
	recovered = readMigrationJSON(t, path)
	if recovered.Runs[0].Status != StatusFailed || recovered.Runs[0].FinishedAt == nil || len(recovered.Work) != 0 {
		t.Fatal("interrupted new work was not settled as failed without leaving a resume gate")
	}
}

// Optional cross-language acceptance: the migration agent supplies a synthetic
// Python-produced engine document outside the repository; this test copies it
// before Open so the original evidence remains unchanged.
func TestOfflineMigrationPythonCopyHasNoProviderRequests(t *testing.T) {
	fixture := os.Getenv("LOOMGATE_MIGRATION_ENGINE_FIXTURE")
	if fixture == "" {
		t.Skip("external Python migration fixture not selected")
	}
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "engine.json")
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	before := readMigrationJSON(t, path)
	if before.Version != 4 || !before.OfflineMigrationHold {
		t.Fatal("fixture is not a held v4 migration copy")
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(200) }))
	defer server.Close()
	e, err := Open(Options{Path: path, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, run := range before.Runs {
		ids[run.ProviderID] = true
	}
	for _, plan := range before.Schedules {
		ids[plan.ProviderID] = true
	}
	for id := range ids {
		if err = e.Register(id, &migrationAdapter{base: server.URL, client: server.Client()}); err != nil {
			t.Fatal(err)
		}
	}
	if err = e.Tick(time.Now().Add(365 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	view := httptest.NewRecorder()
	e.Handler().ServeHTTP(view, httptest.NewRequest("GET", "/workbench", nil))
	if view.Code != 200 {
		t.Fatal("migration workbench read failed")
	}
	closeRollbackEngine(t, e)
	if calls.Load() != 0 {
		t.Fatal("Python migration copy contacted provider during boot")
	}
	afterRaw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if diagnostic := os.Getenv("LOOMGATE_MIGRATION_DIAGNOSTIC_DIR"); diagnostic != "" {
		if err = os.MkdirAll(diagnostic, 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(diagnostic, "before-open.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(diagnostic, "after-open.json"), afterRaw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var originalFields, persistedFields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &originalFields); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(afterRaw, &persistedFields); err != nil {
		t.Fatal(err)
	}
	for key := range originalFields {
		if _, present := persistedFields[key]; !present {
			t.Errorf("migration raw field omitted on open: %s", key)
		}
	}
	assertMigrationBusinessUnchanged(t, before, readMigrationJSON(t, path))
	assertMigrationRawPreserved(t, raw, afterRaw)
	// A second boot must retain the same raw business fields too, not merely
	// the parsed Go representation or a newly generated hold snapshot.
	e, err = Open(Options{Path: path, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for id := range ids {
		if err = e.Register(id, &migrationAdapter{base: server.URL, client: server.Client()}); err != nil {
			t.Fatal(err)
		}
	}
	if err = e.Tick(time.Now().Add(365 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertMigrationRawPreserved(t, raw, again)
	if calls.Load() != 0 {
		t.Fatal("second migration boot contacted provider")
	}
	// The first explicit save uses the ordinary v4 transaction writer. Its
	// business evidence stays intact; opaque extensions are startup-only data.
	_, err = e.SaveSchedule(Schedule{ID: "interop-explicit", ProviderID: "synthetic", TaskKey: "reward", Hours: []int{9}, Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	closeRollbackEngine(t, e)
	afterSave, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(afterSave) {
		t.Fatal("explicit plan save produced invalid JSON")
	}
	committed := readMigrationJSON(t, path)
	if !reflect.DeepEqual(before.Work, committed.Work) || !reflect.DeepEqual(before.Completed, committed.Completed) {
		t.Fatal("explicit plan save changed copied business evidence")
	}
	t.Log("initial/repeated boot preserved every original JSON field; explicit plan save retained frozen business evidence; provider requests=0")
}

func assertMigrationRawPreserved(t *testing.T, before, after []byte) {
	t.Helper()
	var left, right map[string]any
	if err := json.Unmarshal(before, &left); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(after, &right); err != nil {
		t.Fatal(err)
	}
	delete(left, "offline_migration_pause")
	delete(right, "offline_migration_pause")
	for key, value := range left {
		if !reflect.DeepEqual(value, right[key]) {
			t.Errorf("raw migration business field changed: %s", key)
		}
	}
	if !reflect.DeepEqual(left, right) {
		t.Fatal("migration boot changed original JSON beyond its control snapshot")
	}
}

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
		t.Fatal("Submit/Runs lost liveness")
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
		t.Error("Close lost liveness")
	}
}
