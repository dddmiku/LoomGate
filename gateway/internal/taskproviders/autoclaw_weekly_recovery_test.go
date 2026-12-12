package taskproviders

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"workbuddy2api/internal/accountvault"
	"workbuddy2api/internal/providers/autoclaw"
	"workbuddy2api/internal/taskengine"
)

type weeklyRecoveryTransport func(*http.Request) (*http.Response, error)

func (f weeklyRecoveryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func weeklyRecoveryResponse(r *http.Request, body any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw))), Request: r}, nil
}

// The official stored shape has independent Bearer-prefixed model and activity
// credentials but only one rotating refresh token. All values here are synthetic.
func weeklyRecoveryToken(t *testing.T, audience string, expiry int64) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"aud": audience, "exp": expiry})
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer fixture." + base64.RawURLEncoding.EncodeToString(raw) + ".fixture"
}

func TestAutoClawWeeklyEngineRecoversLedgerAuthenticationForPendingVerification(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		expired, receipt, unknown bool
	}{
		{name: "rejected_identity", receipt: true},
		{name: "expired_credentials", expired: true, receipt: true},
		{name: "expired_without_receipt", expired: true},
		{name: "unknown_activation_expired", expired: true, receipt: true, unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testWeeklyPendingAuthenticationRecovery(t, tc.expired, tc.receipt, tc.unknown)
		})
	}
}

func testWeeklyPendingAuthenticationRecovery(t *testing.T, expired, receipt, unknown bool) {
	t.Helper()
	v, err := accountvault.Open(filepath.Join(t.TempDir(), "vault"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	now := time.Now()
	expiry := now.Add(time.Hour).Unix()
	modelToken := weeklyRecoveryToken(t, "model", expiry)
	identityToken := weeklyRecoveryToken(t, "activity", expiry)
	renewedToken := weeklyRecoveryToken(t, "recovered-activity", expiry)
	profile, err := json.Marshal(map[string]any{
		"accessToken": modelToken, "refreshToken": "fixture-canonical-refresh", "deviceId": "acg-fixture-existing-device", "expiresAt": expiry, "phone": "",
		"activity_identity": map[string]any{"accessToken": identityToken, "expiresAt": expiry},
	})
	if err != nil {
		t.Fatal(err)
	}
	account, err := v.Put(accountvault.Account{ID: "autoclaw-recovery-fixture", Provider: "autoclaw", Enabled: true}, profile, 0)
	if err != nil {
		t.Fatal(err)
	}
	period := autoclaw.ActivityWeek(now)
	grantTime := now.Format(time.RFC3339Nano)
	var mu sync.Mutex
	invalidIdentity, awarded, recovered := false, false, false
	posts, refreshes, rejectedReads := 0, 0, 0
	previousTransport := http.DefaultTransport
	http.DefaultTransport = weeklyRecoveryTransport(func(*http.Request) (*http.Response, error) {
		t.Error("provider bypassed the isolated transport")
		return nil, errors.New("fixture network disabled")
	})
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
	p := &autoclaw.Provider{Vault: v, Client: &http.Client{Transport: weeklyRecoveryTransport(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("X-Channel") != "official" || r.Header.Get("X-Authorization") != "" {
			t.Error("activity request used model authentication headers")
		}
		switch r.URL.Path {
		case "/agent-assetmgr/api/v1/ledgers_std":
			if r.Method != http.MethodGet || r.URL.Query().Get("flow_direction") != "income" {
				t.Error("unexpected ledger request")
			}
			want := identityToken
			if invalidIdentity && expired {
				want = modelToken
			}
			if recovered {
				want = renewedToken
			}
			if r.Header.Get("Authorization") != want {
				t.Error("ledger request used a stale or malformed credential")
			}
			if invalidIdentity && !recovered {
				rejectedReads++
				return weeklyRecoveryResponse(r, map[string]any{"code": 410000})
			}
			if awarded && !invalidIdentity {
				return weeklyRecoveryResponse(r, map[string]any{"code": 500000})
			}
			entries := []any{}
			if awarded && receipt {
				entries = append(entries, map[string]any{
					"amount": 10000, "occurred_at": grantTime, "wallet_expires_at": now.AddDate(0, 0, 14).Unix(),
					"metadata": map[string]string{"event_type": "autoclaw_user_active", "grant_date": period},
				})
			}
			return weeklyRecoveryResponse(r, map[string]any{"code": 0, "data": map[string]any{"entries": entries}})
		case "/userapi/v1/refresh":
			refreshes++
			var body map[string]string
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil || body["refresh_token"] != "fixture-canonical-refresh" || body["device_id"] != "acg-fixture-existing-device" {
				t.Error("identity recovery did not use the canonical credential and device")
			}
			_, raw, readErr := v.Get(account.ID)
			if readErr != nil {
				return nil, readErr
			}
			var saved struct {
				Pending bool `json:"refresh_pending"`
			}
			if json.Unmarshal(raw, &saved) != nil || !saved.Pending {
				t.Error("credential exchange lacked a durable intent")
			}
			for i := range raw {
				raw[i] = 0
			}
			recovered = true
			return weeklyRecoveryResponse(r, map[string]any{"code": 0, "data": map[string]string{"access_token": renewedToken, "refresh_token": "fixture-next-refresh"}})
		case "/userapi/v1/user-info":
			posts++
			awarded = true
			if unknown {
				return nil, errors.New("fixture initialization response lost")
			}
			return weeklyRecoveryResponse(r, map[string]any{"code": 0})
		default:
			t.Error("unexpected upstream operation")
			return nil, errors.New("fixture unexpected request")
		}
	})}}
	a := &AutoClawWeekly{Vault: v, Client: p, Now: func() time.Time { return now }}
	path := filepath.Join(t.TempDir(), "tasks.json")
	open := func() *taskengine.Engine {
		e, openErr := taskengine.Open(taskengine.Options{Path: path, Timeout: time.Second, PollMin: time.Millisecond, PollMax: time.Millisecond})
		if openErr != nil {
			t.Fatal(openErr)
		}
		if registerErr := e.Register("autoclaw", a); registerErr != nil {
			e.Close()
			t.Fatal(registerErr)
		}
		return e
	}
	e := open()
	r, err := e.Submit(taskengine.Request{ProviderID: "autoclaw", TaskKey: AutoClawWeeklyKey})
	if err != nil {
		e.Close()
		t.Fatal(err)
	}
	if done := waitWeeklyRun(t, e, r.ID); done.Status != taskengine.StatusUncertain {
		e.Close()
		t.Fatalf("accepted activation without ledger confirmation was not retained: status=%s", done.Status)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if expired {
		// Reproduce the stored camelCase expiry and JWT exp actually being past,
		// rather than advancing only the adapter's business-week clock.
		expiredAt := time.Now().Add(-time.Hour).Unix()
		modelToken = weeklyRecoveryToken(t, "model", expiredAt)
		identityToken = weeklyRecoveryToken(t, "activity", expiredAt)
		current, raw, getErr := v.Get(account.ID)
		if getErr != nil {
			t.Fatal(getErr)
		}
		var saved map[string]any
		if json.Unmarshal(raw, &saved) != nil {
			t.Fatal("invalid stored fixture")
		}
		for i := range raw {
			raw[i] = 0
		}
		saved["accessToken"], saved["expiresAt"] = modelToken, expiredAt
		saved["activity_identity"] = map[string]any{"accessToken": identityToken, "expiresAt": expiredAt}
		profile, err = json.Marshal(saved)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = v.Put(current, profile, current.Revision); err != nil {
			t.Fatal(err)
		}
	}
	invalidIdentity = true
	now = now.AddDate(0, 0, 7)
	e = open()
	defer e.Close()
	tasks, err := e.Catalog(t.Context(), "autoclaw", taskengine.Scope{})
	accepted := taskengine.StageExecute
	if unknown {
		accepted = ""
	}
	if err != nil || len(tasks) != 1 || tasks[0].PeriodKey != period || !tasks[0].PendingVerification || tasks[0].AcceptedStage != accepted {
		t.Fatal("restart did not retain the previous-week task and its acceptance evidence")
	}
	r, err = e.Submit(taskengine.Request{ProviderID: "autoclaw", TaskKey: AutoClawWeeklyKey})
	if err != nil {
		t.Fatal(err)
	}
	done := waitWeeklyRun(t, e, r.ID)
	wantStatus := taskengine.StatusSucceeded
	if !receipt {
		wantStatus = taskengine.StatusUncertain
	}
	if done.Status != wantStatus {
		var code string
		var upstream int
		for _, step := range done.Steps {
			if step.ErrorCode != "" {
				code = step.ErrorCode
			}
			if step.UpstreamCode != nil {
				upstream = *step.UpstreamCode
			}
		}
		t.Fatalf("pending ledger verification stopped before authentication recovery: status=%s stage=%s error_code=%s upstream_code=%d", done.Status, done.Stage, code, upstream)
	}
	for _, step := range done.Steps {
		if step.Stage == taskengine.StageExecute || step.Stage == taskengine.StageClaim {
			t.Fatal("previous-week verification entered a mutating stage")
		}
	}
	if !receipt {
		tasks, err = e.Catalog(t.Context(), "autoclaw", taskengine.Scope{})
		if err != nil || len(tasks) != 1 || tasks[0].PeriodKey != period || !tasks[0].PendingVerification || tasks[0].AcceptedStage != accepted {
			t.Fatal("missing ledger receipt cleared the previous-week protection")
		}
	}
	_, raw, err := v.Get(account.ID)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
		Pending      bool   `json:"refresh_pending"`
		Identity     struct {
			AccessToken string `json:"accessToken"`
			ExpiresAt   int64  `json:"expiresAt"`
		} `json:"activity_identity"`
	}
	if json.Unmarshal(raw, &saved) != nil || saved.AccessToken != modelToken || saved.RefreshToken != "fixture-next-refresh" || saved.Pending || saved.Identity.AccessToken != renewedToken || saved.Identity.ExpiresAt != expiry {
		t.Fatal("read authentication recovery did not persist the canonical rotation independently of the model credential")
	}
	for i := range raw {
		raw[i] = 0
	}
	mu.Lock()
	defer mu.Unlock()
	if posts != 1 || refreshes != 1 || rejectedReads != 1 {
		t.Fatalf("recovery replayed or skipped an operation: activation=%d refresh=%d rejected_reads=%d", posts, refreshes, rejectedReads)
	}
}
