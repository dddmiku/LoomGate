package taskproviders

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"workbuddy2api/internal/pool"
	"workbuddy2api/internal/taskengine"
)

// Keep the production registered modules and transport; vary only the Buddy
// response at the HTTP seam. All accounts, writes and stores are synthetic.
func travelBuddyContractSetup(t *testing.T, data string) (*Accounts, *lifecycleFixture, *pool.Pool) {
	t.Helper()
	a, f, p := lifecycleSetup(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/activity/growth/buddy/info" {
			f.serve(w, r)
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("Buddy discovery used method %s", r.Method)
			http.Error(w, "unexpected_method", http.StatusMethodNotAllowed)
			return
		}
		f.mu.Lock()
		f.counts[r.URL.Path]++
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"code":0,"data":`+data+`}`)
	}))
	t.Cleanup(s.Close)
	a.Upstream.ChatBaseCN = s.URL
	return a, f, p
}

// The 2026-12-12 read-only capture returned instance_id and no id. This is its
// minimal structural reproduction; no private response values are retained.
func TestTravelInstanceIDBuddyReachesRegisteredLifecycle(t *testing.T) {
	a, f, p := travelBuddyContractSetup(t, `{"buddy":{"instance_id":17,"name":"Synthetic Buddy"}}`)
	e := lifecycleEngine(t, a, filepath.Join(t.TempDir(), "tasks.json"))
	defer e.Close()

	catalog, err := e.CatalogDetails(context.Background(), "workbuddy", taskengine.Scope{AccountIDs: []string{"synthetic-cn"}}, "travel/")
	if err != nil {
		t.Fatal(err)
	}
	issues := make([]string, 0, len(catalog.Issues))
	for _, issue := range catalog.Issues {
		issues = append(issues, issue.ErrorCode)
	}
	if len(issues) != 0 || len(catalog.Tasks) != 2 {
		t.Fatalf("travel discovery lost observed instance_id Buddy: tasks=%d issues=%v", len(catalog.Tasks), issues)
	}
	for _, task := range catalog.Tasks {
		want := "manual"
		if task.Key == "travel/depart" {
			want = "ready"
		} else if task.Key != "travel/claim" {
			t.Fatalf("unexpected travel task %s", task.Key)
		}
		if task.State == nil || task.State.Phase != want {
			t.Fatalf("travel task %s did not expose authoritative phase %s", task.Key, want)
		}
	}
	buddy, err := a.Upstream.TaskBuddy(context.Background(), p.AuthByUID("synthetic-cn"))
	if err != nil || buddy == nil || buddy.ID != 17 {
		t.Fatal("observed instance_id was not preserved as the Buddy identity")
	}

	first := runLifecycle(t, e, "travel/depart")
	if first.Status != taskengine.StatusSucceeded || len(first.Steps) == 0 {
		t.Fatalf("discovered departure did not run: status=%s steps=%d", first.Status, len(first.Steps))
	}
	runLifecycle(t, e, "travel/depart")
	f.mu.Lock()
	defer f.mu.Unlock()
	posts := f.counts["/activity/growth/buddy/travel/depart"]
	if posts != 1 {
		t.Fatalf("departure was replayed: posts=%d", posts)
	}
	t.Logf("discovery_tasks=%d discovery_issues=%d run_status=%s steps=%d departure_posts=%d", len(catalog.Tasks), len(issues), first.Status, len(first.Steps), posts)
}

func TestTravelUnknownBuddyDoesNotCreateTasksOrWrites(t *testing.T) {
	for _, tc := range []struct{ name, data string }{
		{"missing_buddy", `{}`},
		{"unknown_identity", `{"buddy":{"buddy_id":17}}`},
		{"bad_instance_id", `{"buddy":{"instance_id":0}}`},
		{"conflicting_ids", `{"buddy":{"instance_id":17,"id":18}}`},
		{"malformed_alias", `{"buddy":{"instance_id":17,"id":null}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, f, _ := travelBuddyContractSetup(t, tc.data)
			e := lifecycleEngine(t, a, filepath.Join(t.TempDir(), "tasks.json"))
			defer e.Close()
			catalog, err := e.CatalogDetails(context.Background(), "workbuddy", taskengine.Scope{AccountIDs: []string{"synthetic-cn"}}, "travel/")
			if err != nil || len(catalog.Tasks) != 0 || len(catalog.Issues) != 1 || catalog.Issues[0].ErrorCode != "buddy_unrecognized" {
				t.Fatal("unrecognized Buddy did not remain a discovery issue")
			}
			run := runLifecycle(t, e, "travel/")
			if run.Status != taskengine.StatusFailed || run.ErrorCode != "partial_discovery_failed" || len(run.Steps) != 0 {
				t.Fatal("unknown Buddy manufactured a runnable task or completion")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.writeBodies) != 0 || f.counts["/activity/growth/buddy/travel/status"] != 0 {
				t.Fatal("unknown Buddy passed the profile preflight")
			}
		})
	}
}

func TestTravelExplicitNoBuddyRemainsManual(t *testing.T) {
	a, f, _ := travelBuddyContractSetup(t, `{"buddy":null}`)
	e := lifecycleEngine(t, a, filepath.Join(t.TempDir(), "tasks.json"))
	defer e.Close()
	catalog, err := e.CatalogDetails(context.Background(), "workbuddy", taskengine.Scope{AccountIDs: []string{"synthetic-cn"}}, "travel/")
	if err != nil || len(catalog.Issues) != 0 || len(catalog.Tasks) != 1 || catalog.Tasks[0].Key != "travel/adopt" {
		t.Fatal("explicitly absent Buddy lost manual adoption")
	}
	if run := runLifecycle(t, e, "travel/"); run.Status != taskengine.StatusManual {
		t.Fatal("explicit no-Buddy status did not remain manual")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.writeBodies) != 0 || f.counts["/activity/growth/buddy/travel/status"] != 0 {
		t.Fatal("manual adoption advanced to travel or wrote upstream")
	}
}

func TestTravelInstanceIDUnknownActionSurvivesRestartWithoutReplay(t *testing.T) {
	for _, key := range []string{"travel/depart", "travel/claim"} {
		t.Run(key, func(t *testing.T) {
			a, f, _ := travelBuddyContractSetup(t, `{"buddy":{"instance_id":17,"name":"Synthetic Buddy"}}`)
			f.reject = true
			if key == "travel/claim" {
				f.travel, f.record = "arrived", 812
			}
			path := filepath.Join(t.TempDir(), "tasks.json")
			e := lifecycleEngine(t, a, path)
			defer func() { e.Close() }()
			if run := runLifecycle(t, e, key); run.Status != taskengine.StatusUncertain {
				t.Fatal("unknown travel action was not retained")
			}
			e.Close()
			f.mu.Lock()
			f.reject, f.travel, f.record = false, "idle", 0
			f.mu.Unlock()
			e = lifecycleEngine(t, a, path)
			if run := runLifecycle(t, e, key); run.Status != taskengine.StatusUncertain {
				t.Fatal("restart cleared an unconfirmed travel action")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			posts := f.counts["/activity/growth/buddy/"+key]
			if posts != 1 {
				t.Fatalf("unknown action was replayed after restart: posts=%d", posts)
			}
			t.Logf("action=%s restart_status=uncertain action_posts=%d", key, posts)
		})
	}
}
