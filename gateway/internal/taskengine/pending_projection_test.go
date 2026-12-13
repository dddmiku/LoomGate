package taskengine

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPendingNoticeProjectionPreservesPeriodsLegacyMetadataAndReadOnlyState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	state := newState()
	task := Task{Definition: Definition{ProviderID: "synthetic", Key: "checkin", Name: "Synthetic check-in", PeriodKey: "day-a"}, Target: Target{AccountID: "account-a"}}
	first := taskKey(task)
	state.Uncertain[first], state.PendingTasks[first] = StageExecute, task
	state.UncertainAt = map[string]time.Time{first: time.Date(2026, 12, 11, 2, 3, 4, 0, time.UTC)}
	task.PeriodKey = "day-b"
	second := taskKey(task)
	state.Uncertain[second], state.PendingTasks[second] = StageClaim, task
	// An orphan task is not pending; an unknown key has no identity to guess.
	task.AccountID = "account-b"
	state.PendingTasks[taskKey(task)] = task
	state.Uncertain["legacy-unknown-without-metadata"] = StageExecute
	if err := writeState(path, state); err != nil {
		t.Fatal(err)
	}
	e, err := Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pending := e.PendingActions()
	if len(pending.Items) != 2 || pending.UnidentifiedCount != 1 {
		t.Fatalf("live projection lost original periods or counted an orphan: items=%d unidentified=%d", len(pending.Items), pending.UnidentifiedCount)
	}
	if pending.Items[0].PeriodKey != "day-a" || pending.Items[0].Stage != StageExecute || pending.Items[0].UncertainAt == nil || pending.Items[1].PeriodKey != "day-b" || pending.Items[1].Stage != StageClaim || pending.Items[1].UncertainAt != nil {
		t.Fatal("projection invented or mixed original stage, period, or legacy time")
	}
	// A caller owns its snapshot, including the optional time pointer.
	*pending.Items[0].UncertainAt = time.Time{}
	pending.Items[0].AccountID = "changed-by-reader"
	next := e.PendingActions()
	if next.Items[0].AccountID != "account-a" || next.Items[0].UncertainAt.IsZero() {
		t.Fatal("snapshot mutation changed engine state")
	}
	w := httptest.NewRecorder()
	e.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/workbench", nil))
	if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"pending_unidentified_count":1`)) {
		t.Fatal("workbench omitted the unidentified legacy record count")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("read-only pending projection changed persisted task state")
	}
}
