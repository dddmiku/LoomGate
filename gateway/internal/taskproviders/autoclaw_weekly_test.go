package taskproviders

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"workbuddy2api/internal/accountvault"
	"workbuddy2api/internal/providers/autoclaw"
	"workbuddy2api/internal/taskengine"
)

type weeklyFake struct {
	mu                       sync.Mutex
	receipts                 map[string]bool
	posts                    int
	unknown, unauth, noAward bool
}

func (f *weeklyFake) WeeklyCredits(_ context.Context, id, period string) (autoclaw.WeeklyReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return autoclaw.WeeklyReceipt{Found: f.receipts[period], Amount: 10000, ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (f *weeklyFake) ActivateWeekly(_ context.Context, id, period string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.posts++
	if f.unauth {
		return &autoclaw.ActivityError{Code: 410000, Kind: "authentication_required", Submitted: true}
	}
	if f.unknown {
		return &autoclaw.ActivityError{Kind: "unconfirmed", Submitted: true}
	}
	if !f.noAward {
		f.receipts[period] = true
	}
	return nil
}
func weeklyFixture(t *testing.T) (*AutoClawWeekly, *weeklyFake) {
	t.Helper()
	v, err := accountvault.Open(filepath.Join(t.TempDir(), "vault"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	if _, err = v.Put(accountvault.Account{ID: "autoclaw-fixture", Provider: "autoclaw", Enabled: true}, []byte(`{"accessToken":"fixture"}`), 0); err != nil {
		t.Fatal(err)
	}
	f := &weeklyFake{receipts: map[string]bool{}}
	return &AutoClawWeekly{Vault: v, Client: f}, f
}
func waitWeeklyRun(t *testing.T, e *taskengine.Engine, id string) taskengine.Run {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		for _, r := range e.Runs() {
			if r.ID == id && r.FinishedAt != nil {
				return r
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("task did not complete")
	return taskengine.Run{}
}
func TestAutoClawWeeklyEngineDeduplicatesAcrossRestartAndNewWeek(t *testing.T) {
	a, f := weeklyFixture(t)
	now := time.Now()
	a.Now = func() time.Time { return now }
	path := filepath.Join(t.TempDir(), "tasks.json")
	open := func() *taskengine.Engine {
		e, err := taskengine.Open(taskengine.Options{Path: path, PollMin: time.Millisecond, PollMax: time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		if err = e.Register("autoclaw", a); err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	r, err := e.Submit(taskengine.Request{ProviderID: "autoclaw", TaskKey: AutoClawWeeklyKey})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitWeeklyRun(t, e, r.ID); done.Status != taskengine.StatusSucceeded {
		t.Fatalf("status=%s", done.Status)
	}
	e.Close()
	e = open()
	defer e.Close()
	r, err = e.Submit(taskengine.Request{ProviderID: "autoclaw", TaskKey: AutoClawWeeklyKey})
	if err != nil {
		t.Fatal(err)
	}
	waitWeeklyRun(t, e, r.ID)
	f.mu.Lock()
	posts := f.posts
	f.mu.Unlock()
	if posts != 1 {
		t.Fatalf("replayed after restart posts=%d", posts)
	}
	now = now.AddDate(0, 0, 7)
	r, err = e.Submit(taskengine.Request{ProviderID: "autoclaw", TaskKey: AutoClawWeeklyKey})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitWeeklyRun(t, e, r.ID); done.Status != taskengine.StatusSucceeded {
		t.Fatalf("next week status=%s", done.Status)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.posts != 2 {
		t.Fatalf("next week not dispatched: %d", f.posts)
	}
}
func TestAutoClawWeeklyUnknownNeverReplaysOrClaimsSuccess(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{true: "accepted_without_award", false: "transport_unknown"}[missing], func(t *testing.T) {
			a, f := weeklyFixture(t)
			f.unknown = !missing
			f.noAward = missing
			e, err := taskengine.Open(taskengine.Options{Path: filepath.Join(t.TempDir(), "tasks.json"), Timeout: 80 * time.Millisecond, PollMin: time.Millisecond, PollMax: 10 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			e.Register("autoclaw", a)
			for i := 0; i < 2; i++ {
				r, err := e.Submit(taskengine.Request{ProviderID: "autoclaw", TaskKey: AutoClawWeeklyKey})
				if err != nil {
					t.Fatal(err)
				}
				done := waitWeeklyRun(t, e, r.ID)
				if done.Status != taskengine.StatusUncertain {
					t.Fatalf("claimed complete without ledger: %s", done.Status)
				}
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.posts != 1 {
				t.Fatalf("unknown replay %d", f.posts)
			}
		})
	}
}
func TestAutoClawWeeklyDiscoveryIsLocalAndAccountScoped(t *testing.T) {
	a, f := weeklyFixture(t)
	rows, err := a.Discover(t.Context(), taskengine.Scope{})
	if err != nil || len(rows) != 1 {
		t.Fatal("discovery failed")
	}
	if rows[0].PeriodKey != autoclaw.ActivityWeek(time.Now()) {
		t.Fatal("wrong weekly identity")
	}
	rows, err = a.Discover(t.Context(), taskengine.Scope{AccountIDs: []string{"other"}})
	if err != nil || len(rows) != 0 {
		t.Fatal("scope broadened")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.posts != 0 {
		t.Fatal("discovery submitted activity")
	}
}
