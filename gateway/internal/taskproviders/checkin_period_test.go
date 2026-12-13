package taskproviders

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/taskengine"
)

type checkinPeriodFixture struct {
	clock                           atomic.Int64
	checked, loseWrite, advanceRead atomic.Bool
	reads, writes                   atomic.Int32
}

func periodAccounts(t *testing.T, realm checkinRealm) (*Accounts, *checkinPeriodFixture, string) {
	t.Helper()
	prior := auth.GlobalEnabled()
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(prior) })
	accounts, _, p := setupModules(t)
	f := &checkinPeriodFixture{}
	f.clock.Store(time.Date(2099, 1, 2, 12, 0, 0, 0, time.FixedZone("CST", 8*3600)).UnixNano())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		switch {
		case strings.HasSuffix(r.URL.Path, "/checkin-activity-status"):
			f.reads.Add(1)
			if f.advanceRead.Load() {
				f.clock.Add(int64(24 * time.Hour))
			}
			data = map[string]any{"active": true, "today_checked_in": f.checked.Load()}
		case strings.HasSuffix(r.URL.Path, "/daily-checkin"):
			f.writes.Add(1)
			if f.loseWrite.Load() {
				http.Error(w, "synthetic_response_lost", 503)
				return
			}
			f.checked.Store(true)
			data = map[string]any{}
		default:
			http.Error(w, "unexpected_path", 404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	t.Cleanup(server.Close)
	accounts.Upstream.HTTP = server.Client()
	accounts.Upstream.BillingBaseCN, accounts.Upstream.BillingBaseGlobal = server.URL, server.URL
	accounts, err := NewAccounts(p, accounts.Upstream, "workbuddy", time.Hour, AccountsOptions{Now: func() time.Time { return time.Unix(0, f.clock.Load()) }})
	if err != nil {
		t.Fatal(err)
	}
	return accounts, f, realm.realm + "-fixture"
}

func periodTask(t *testing.T, a *Accounts, key, id string) taskengine.Task {
	t.Helper()
	catalog, err := a.DiscoverCatalog(context.Background(), taskengine.Scope{AccountIDs: []string{id}}, key)
	if err != nil || len(catalog.Tasks) != 1 {
		t.Fatalf("catalog count=%d err=%v", len(catalog.Tasks), err)
	}
	return catalog.Tasks[0]
}

func TestCheckinPeriodGuardsEveryStageAndMissingLegacyPeriod(t *testing.T) {
	for _, realm := range checkinRealms {
		for _, stage := range []string{"inspect", "execute", "verify"} {
			for _, period := range []string{"old", "future", "missing", "current"} {
				for _, checked := range []bool{false, true} {
					t.Run(realm.realm+"/"+stage+"/"+period+"/checked="+map[bool]string{false: "false", true: "true"}[checked], func(t *testing.T) {
						a, f, id := periodAccounts(t, realm)
						f.checked.Store(checked)
						task := periodTask(t, a, realm.key, id)
						if task.PeriodKey != "2099-01-02" {
							t.Fatal("discovery did not bind business day")
						}
						switch period {
						case "old":
							task.PeriodKey = "2099-01-01"
						case "future":
							task.PeriodKey = "2099-01-03"
						case "missing":
							task.PeriodKey = ""
						}
						task.PendingVerification = stage == "verify"
						fn := a.Inspect
						if stage == "execute" {
							fn = a.Execute
						} else if stage == "verify" {
							fn = a.Verify
						}
						o, err := fn(context.Background(), task)
						if err != nil {
							t.Fatal(err)
						}
						if period != "current" {
							if o.Phase != "blocked" || f.reads.Load() != 0 || f.writes.Load() != 0 {
								t.Fatalf("foreign period escaped: phase=%s reads=%d writes=%d", o.Phase, f.reads.Load(), f.writes.Load())
							}
						} else if checked {
							if o.Phase != "done" || f.writes.Load() != 0 {
								t.Fatal("same-day already-done behavior changed")
							}
						} else if stage == "execute" {
							if o.Phase != "pending" || f.writes.Load() != 1 {
								t.Fatal("same-day check-in did not execute once")
							}
						} else if o.Phase != "ready" {
							t.Fatal("same-day available state changed")
						}
					})
				}
			}
		}
	}
}

func TestCheckinReadCrossingMidnightCannotWriteOrConfirm(t *testing.T) {
	for _, stage := range []string{"inspect", "execute", "verify"} {
		t.Run(stage, func(t *testing.T) {
			a, f, id := periodAccounts(t, checkinRealms[0])
			task := periodTask(t, a, "checkin", id)
			f.advanceRead.Store(true)
			f.checked.Store(stage != "execute")
			fn := a.Inspect
			if stage == "execute" {
				fn = a.Execute
			} else if stage == "verify" {
				fn = a.Verify
				task.PendingVerification = true
			}
			o, err := fn(context.Background(), task)
			if err != nil || o.Phase != "blocked" || f.reads.Load() != 1 || f.writes.Load() != 0 {
				t.Fatalf("midnight read: phase=%s reads=%d writes=%d err=%v", o.Phase, f.reads.Load(), f.writes.Load(), err)
			}
		})
	}
}

func TestCheckinUnknownOldDaySurvivesRestartAndTodaysDone(t *testing.T) {
	a, f, id := periodAccounts(t, checkinRealms[0])
	f.loseWrite.Store(true)
	path := filepath.Join(t.TempDir(), "engine.json")
	e := keepaliveEngine(t, path, "workbuddy", a)
	req := taskengine.Request{ProviderID: "workbuddy", TaskKey: "checkin", AccountIDs: []string{id}}
	run, err := e.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	if r := waitModuleRun(t, e, run.ID); r.Status != taskengine.StatusUncertain {
		t.Fatal("lost response did not preserve unknown")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(int64(24 * time.Hour))
	f.checked.Store(true)
	f.loseWrite.Store(false)
	e = keepaliveEngine(t, path, "workbuddy", a)
	defer e.Close()
	run, err = e.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	if r := waitModuleRun(t, e, run.ID); r.Status != taskengine.StatusUncertain {
		t.Fatalf("today confirmed yesterday: %s", r.Status)
	}
	catalog, err := e.CatalogDetails(context.Background(), "workbuddy", taskengine.Scope{AccountIDs: []string{id}}, "checkin")
	if err != nil || len(catalog.Tasks) != 1 || catalog.Tasks[0].PeriodKey != "2099-01-02" || !catalog.Tasks[0].PendingVerification || f.writes.Load() != 1 {
		t.Fatal("old unknown was lost or replayed after restart")
	}
}

type parkedCheckinAdapter struct {
	*Accounts
	entered chan struct{}
}

func (a *parkedCheckinAdapter) AcquireTask(ctx context.Context, _ taskengine.Task) (func(), error) {
	close(a.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestCheckinSavedWorkDoesNotExecuteAfterNextDayRestart(t *testing.T) {
	a, f, id := periodAccounts(t, checkinRealms[0])
	path := filepath.Join(t.TempDir(), "engine.json")
	e, err := taskengine.Open(taskengine.Options{Path: path, Timeout: time.Second, PollMin: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	parked := &parkedCheckinAdapter{Accounts: a, entered: make(chan struct{})}
	if err = e.Register("workbuddy", parked); err != nil {
		t.Fatal(err)
	}
	run, err := e.Submit(taskengine.Request{ProviderID: "workbuddy", TaskKey: "checkin", AccountIDs: []string{id}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-parked.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("work was not captured")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(int64(24 * time.Hour))
	e = keepaliveEngine(t, path, "workbuddy", a)
	defer e.Close()
	r := waitModuleRun(t, e, run.ID)
	if r.Status != taskengine.StatusFailed || f.writes.Load() != 0 || f.reads.Load() != 0 {
		t.Fatalf("restored old work executed: status=%s reads=%d writes=%d", r.Status, f.reads.Load(), f.writes.Load())
	}
}
