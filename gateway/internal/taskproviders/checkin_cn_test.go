package taskproviders

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/taskengine"
)

func TestCNCheckinDefinitionName(t *testing.T) {
	accounts, _, _ := setupModules(t)
	catalog, err := accounts.DiscoverCatalog(context.Background(), taskengine.Scope{}, "checkin")
	if err != nil || len(catalog.Tasks) != 1 {
		t.Fatalf("CN catalog: tasks=%d err=%v", len(catalog.Tasks), err)
	}
	if got := catalog.Tasks[0].Name; got != "cn每日签到" {
		t.Fatalf("name=%q", got)
	}
}

func TestCNCheckinExecutesOnlyOriginalCNAccounts(t *testing.T) {
	for _, globalEnabled := range []bool{true, false} {
		name := "global_enabled"
		if !globalEnabled {
			name = "global_disabled"
		}
		t.Run(name, func(t *testing.T) {
			prior := auth.GlobalEnabled()
			auth.SetGlobalEnabled(globalEnabled)
			t.Cleanup(func() { auth.SetGlobalEnabled(prior) })
			accounts, _, _ := setupModules(t)
			var mu sync.Mutex
			checked := false
			writes, wrong := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method != http.MethodPost || r.Header.Get("X-User-Id") != "cn-fixture" {
					wrong++
					http.Error(w, "wrong_account_or_method", http.StatusBadRequest)
					return
				}
				var data any
				switch r.URL.Path {
				case "/v2/billing/meter/checkin-activity-status":
					data = map[string]any{"active": true, "today_checked_in": checked}
				case "/v2/billing/meter/daily-checkin":
					writes++
					checked = true
					data = map[string]any{}
				default:
					wrong++
					http.Error(w, "wrong_endpoint", http.StatusNotFound)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
			}))
			t.Cleanup(server.Close)
			accounts.Upstream.HTTP = server.Client()
			accounts.Upstream.BillingBaseCN = server.URL
			accounts.Upstream.BillingBaseGlobal = server.URL
			catalog, err := accounts.DiscoverCatalog(context.Background(), taskengine.Scope{}, "checkin")
			if err != nil || len(catalog.Tasks) != 1 || catalog.Tasks[0].AccountID != "cn-fixture" {
				t.Fatalf("foreign account entered CN discovery: tasks=%v err=%v", catalog.Tasks, err)
			}
			engine, err := taskengine.Open(taskengine.Options{Path: filepath.Join(t.TempDir(), "tasks.json")})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = engine.Close() })
			if err := engine.Register("workbuddy", accounts); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				run, err := engine.Submit(taskengine.Request{ProviderID: "workbuddy", TaskKey: "checkin", AccountIDs: []string{"cn-fixture", "global-fixture", "trae-fixture"}})
				if err != nil {
					t.Fatal(err)
				}
				result := waitModuleRun(t, engine, run.ID)
				if i == 0 && result.Status != taskengine.StatusSucceeded {
					t.Fatalf("CN checkin status=%s", result.Status)
				}
				for _, step := range result.Steps {
					if step.AccountID != "cn-fixture" || step.TaskKey != "checkin" {
						t.Fatal("foreign account executed")
					}
				}
			}
			// Direct dispatch must also reject a forged CN task targeting a Global account.
			foreign := taskengine.Task{Definition: taskengine.Definition{ProviderID: "workbuddy", Key: "checkin"}, Target: taskengine.Target{AccountID: "global-fixture"}}
			if _, err := accounts.Execute(context.Background(), foreign); err == nil {
				t.Fatal("foreign dispatch accepted")
			}
			mu.Lock()
			defer mu.Unlock()
			if writes != 1 || wrong != 0 {
				t.Fatalf("CN writes=%d foreign/invalid requests=%d", writes, wrong)
			}
		})
	}
}
