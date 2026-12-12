package autoclaw

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestWeeklyLedgerAuthenticationRecoveryRestartsPaginationForOriginalPeriod(t *testing.T) {
	const period = "2026-11-30"
	const amount int64 = 10000
	expiresAt := time.Date(2026, time.December, 14, 0, 0, 0, 0, time.UTC).Unix()
	renewed := "Bearer renewed-" + weeklyToken()
	var oldAuthorization string
	var p *Provider
	var id string
	var trace []string
	reads, refreshes, initializations, staleCursorRequests := 0, 0, 0, 0
	previousTransport := http.DefaultTransport
	http.DefaultTransport = refreshTransport(func(*http.Request) (*http.Response, error) {
		t.Error("provider bypassed the isolated transport")
		return nil, errors.New("fixture network disabled")
	})
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
	p, id = weeklyProvider(t, true, func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != apiBase || r.Header.Get("X-Channel") != "official" || r.Header.Get("X-Authorization") != "" {
			t.Error("unexpected activity request destination or headers")
		}
		switch r.URL.Path {
		case weeklyLedgerPath:
			reads++
			if r.Method != http.MethodGet || r.URL.Query().Get("flow_direction") != "income" {
				t.Error("unexpected ledger request")
			}
			credential := "unknown"
			switch r.Header.Get("Authorization") {
			case oldAuthorization:
				credential = "old"
			case renewed:
				credential = "new"
			}
			cursor := r.URL.Query().Get("cursor")
			step := credential + "/" + cursor
			trace = append(trace, step)
			if credential == "new" && cursor == "cursor-old" {
				staleCursorRequests++
				t.Error("replacement credential reused the previous pagination cursor")
			}
			switch step {
			case "old/":
				return creditResponse(r, http.StatusOK, `{"code":0,"data":{"entries":[],"next_page_token":"cursor-old"}}`)
			case "old/cursor-old":
				return creditResponse(r, http.StatusOK, `{"code":410000}`)
			case "new/":
				// A valid reward for another week must not replace the caller's
				// original period when the refreshed scan starts over.
				return creditResponse(r, http.StatusOK, `{"code":0,"data":{"entries":[{"amount":20000,"occurred_at":"2026-12-08T00:05:00+08:00","wallet_expires_at":1800000000,"metadata":{"event_type":"autoclaw_user_active","grant_date":"2026-12-07"}}],"next_page_token":"cursor-new"}}`)
			case "new/cursor-new":
				body, err := json.Marshal(map[string]any{"code": 0, "data": map[string]any{"entries": []any{
					map[string]any{"amount": amount, "occurred_at": "2026-12-02T00:05:00+08:00", "wallet_expires_at": expiresAt,
						"metadata": map[string]string{"event_type": "autoclaw_user_active", "grant_date": period}},
				}}})
				if err != nil {
					return nil, err
				}
				return creditResponse(r, http.StatusOK, string(body))
			}
		case refreshPt:
			refreshes++
			trace = append(trace, "refresh")
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "" {
				t.Error("unexpected credential exchange request")
			}
			var payload map[string]string
			if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["refresh_token"] != "fixture-rotation-token" || payload["device_id"] != "acg-fixture-existing-device" || payload["source_id"] != "autoclaw" {
				t.Error("exchange did not use the canonical stored credential")
			}
			_, saved := readRefreshState(t, p.Vault, id)
			if saved["refresh_pending"] != true {
				t.Error("pagination recovery submitted without durable intent")
			}
			body, err := json.Marshal(map[string]any{"code": 0, "data": map[string]string{"access_token": renewed, "refresh_token": "fixture-next-refresh"}})
			if err != nil {
				return nil, err
			}
			return creditResponse(r, http.StatusOK, string(body))
		case loginInitializePath:
			initializations++
			t.Error("ledger pagination recovery entered activation")
		}
		t.Error("unexpected pagination recovery operation")
		return nil, errors.New("fixture unexpected request")
	})
	_, raw, err := p.Vault.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	var initial stored
	decodeErr := json.Unmarshal(raw, &initial)
	wipe(raw)
	if decodeErr != nil || initial.Identity == nil || initial.Identity.AccessToken == "" {
		t.Fatal("fixture activity credential missing")
	}
	oldAuthorization = "Bearer " + initial.Identity.AccessToken
	receipt, err := p.WeeklyCredits(t.Context(), id, period)
	if err != nil || !receipt.Found || receipt.Amount != amount || receipt.ExpiresAt.Unix() != expiresAt {
		t.Fatalf("original-period receipt not verified: error=%v found=%v amount=%d", err != nil, receipt.Found, receipt.Amount)
	}
	want := []string{"old/", "old/cursor-old", "refresh", "new/", "new/cursor-new"}
	if !slices.Equal(trace, want) || reads != 4 || refreshes != 1 || initializations != 0 || staleCursorRequests != 0 {
		t.Fatalf("unexpected pagination recovery trace: steps=%v reads=%d refresh=%d activation=%d stale_cursor=%d", trace, reads, refreshes, initializations, staleCursorRequests)
	}
	t.Logf("original_period=%s trace=%v reads=%d refresh=%d activation=%d stale_cursor=%d found=%v amount=%d", period, trace, reads, refreshes, initializations, staleCursorRequests, receipt.Found, receipt.Amount)
}
