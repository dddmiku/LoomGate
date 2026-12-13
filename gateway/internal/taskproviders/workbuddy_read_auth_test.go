package taskproviders

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"workbuddy2api/internal/taskengine"
	"workbuddy2api/internal/upstream"
)

func TestWorkBuddyReadAuthenticationFailureHasActionableReason(t *testing.T) {
	for _, response := range []struct {
		name string
		body string
		code string
		kind upstream.ErrKind
	}{
		{"plain", "fixture-expired-access", "authentication_required", upstream.ErrClient},
		{"proxy", "<html><title>401 Authorization Required</title><body>openresty APISIX</body></html>", "upstream_gateway_rejected", upstream.ErrUpstreamGateway},
	} {
		for _, key := range []string{"checkin", "balance"} {
			t.Run(response.name+"/"+key, func(t *testing.T) {
				if upstream.Classify(http.StatusUnauthorized, response.body) != response.kind {
					t.Fatal("response lost its existing upstream classification")
				}
				accounts, _, pool := setupModules(t)
				pool.SetCreditsDetailed("cn-fixture", 900, 200)
				var writes atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/v2/billing/meter/checkin-activity-status" && r.URL.Path != "/v2/billing/meter/get-user-resource" {
						writes.Add(1)
					}
					http.Error(w, response.body, http.StatusUnauthorized)
				}))
				t.Cleanup(server.Close)
				accounts.Upstream.HTTP = server.Client()
				accounts.Upstream.ChatBaseCN = server.URL
				accounts.Upstream.BillingBaseCN = server.URL
				engine, err := taskengine.Open(taskengine.Options{Path: filepath.Join(t.TempDir(), "tasks.json")})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = engine.Close() })
				if err := engine.Register("workbuddy", accounts); err != nil {
					t.Fatal(err)
				}
				run, err := engine.Submit(taskengine.Request{ProviderID: "workbuddy", TaskKey: key, AccountIDs: []string{"cn-fixture"}})
				if err != nil {
					t.Fatal(err)
				}
				result := waitModuleRun(t, engine, run.ID)
				if result.Status != taskengine.StatusFailed || len(result.Steps) != 1 {
					t.Fatalf("read must fail without writes: status=%s steps=%d", result.Status, len(result.Steps))
				}
				step := result.Steps[0]
				if step.Stage != taskengine.StageInspect || step.ErrorCode != response.code || step.UpstreamCode == nil || *step.UpstreamCode != http.StatusUnauthorized {
					t.Fatalf("HTTP 401 lost its task reason: stage=%s code=%s upstream=%v", step.Stage, step.ErrorCode, step.UpstreamCode)
				}
				log, err := engine.TaskLogFor("workbuddy", key)
				if err != nil {
					t.Fatal(err)
				}
				text := strings.Join(log.Lines, "\n")
				if response.name == "proxy" {
					for _, want := range []string{"读取状态失败", "上游网关", "HTTP 401"} {
						if !strings.Contains(text, want) {
							t.Fatalf("log lost %q: %s", want, text)
						}
					}
					if strings.Contains(text, "需要重新登录") {
						t.Fatal("gateway page was treated as expired account")
					}
				}
				if strings.Contains(text, response.body) || strings.Contains(text, "<html>") {
					t.Fatal("raw upstream response leaked into operator log")
				}
				status, _ := pool.Status("cn-fixture")
				if status.Credits != 900 || status.CreditsExpiring != 200 || writes.Load() != 0 {
					t.Fatal("authentication failure changed credits or submitted a write")
				}
			})
		}
	}
}
