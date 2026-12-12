package autoclaw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const agentRefreshPath = "/userapi/v1/agent-refresh"
const weeklyLedgerPath = "/agent-assetmgr/api/v1/ledgers_std"

type activityIdentity struct {
	AccessToken string `json:"accessToken"`
	ExpiresAt   int64  `json:"expiresAt"`
}

// WeeklyReceipt is evidence from the provider ledger, never inferred from a
// successful initialization or an unrelated change in the wallet total.
type WeeklyReceipt struct {
	Found     bool
	Amount    int64
	ExpiresAt time.Time
}

type ActivityError struct {
	Code      int
	Kind      string
	Submitted bool
}

func (e *ActivityError) Error() string { return "autoclaw_activity_" + e.Kind }
func (e *ActivityError) TaskFailure() (string, *int) {
	code := e.Code
	if e.Kind == "authentication_required" {
		return "authentication_required", &code
	}
	if e.Kind == "rejected" {
		return "provider_rejected", &code
	}
	return "operation_unconfirmed", nil
}

func ActivityWeek(now time.Time) string {
	local := now.In(time.FixedZone("Asia/Shanghai", 8*3600))
	days := (int(local.Weekday()) + 6) % 7
	return local.AddDate(0, 0, -days).Format("2006-01-02")
}

func activityPeriod(period string) (time.Time, time.Time, error) {
	start, err := time.ParseInLocation("2006-01-02", period, time.FixedZone("Asia/Shanghai", 8*3600))
	if err != nil || start.Weekday() != time.Monday {
		return time.Time{}, time.Time{}, errors.New("autoclaw_activity_period_invalid")
	}
	return start, start.AddDate(0, 0, 7), nil
}

func setActivityHeaders(req *http.Request, token string) {
	setHeaders(req, token, "")
	req.Header.Set("X-Channel", "official")
	for _, key := range []string{"X-Authorization", "X-Agent-Id", "X-Request-Model", "X-Query-Id", "X-Session-Id", "x_trace_id"} {
		req.Header.Del(key)
	}
}

func (p *Provider) activityRequest(ctx context.Context, token, method, path string, payload any, out any) error {
	if ctx.Err() != nil {
		return &ActivityError{Kind: "canceled"}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var raw []byte
	if payload != nil {
		var err error
		raw, err = json.Marshal(payload)
		if err != nil {
			return &ActivityError{Kind: "invalid_request"}
		}
		defer wipe(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+apiBase+path, bytes.NewReader(raw))
	if err != nil {
		return &ActivityError{Kind: "invalid_request"}
	}
	setActivityHeaders(req, token)
	client := *p.httpClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return &ActivityError{Kind: "unconfirmed", Submitted: method == http.MethodPost}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (512<<10)+1))
	defer wipe(body)
	if err != nil || len(body) > 512<<10 {
		return &ActivityError{Kind: "unconfirmed", Submitted: method == http.MethodPost}
	}
	var envelope struct {
		Code *int            `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if resp.StatusCode == 401 {
		return &ActivityError{Code: 401, Kind: "authentication_required", Submitted: method == http.MethodPost}
	}
	if resp.StatusCode != 200 || json.Unmarshal(body, &envelope) != nil || envelope.Code == nil {
		return &ActivityError{Kind: "unconfirmed", Submitted: method == http.MethodPost}
	}
	if *envelope.Code != 0 {
		kind := "rejected"
		if *envelope.Code == 410000 || *envelope.Code == 400000 || *envelope.Code == 400002 || *envelope.Code == 410004 || *envelope.Code == 410005 {
			kind = "authentication_required"
		}
		return &ActivityError{Code: *envelope.Code, Kind: kind, Submitted: method == http.MethodPost}
	}
	if out != nil && (len(envelope.Data) == 0 || json.Unmarshal(envelope.Data, out) != nil) {
		return &ActivityError{Kind: "unconfirmed", Submitted: method == http.MethodPost}
	}
	return nil
}

// WeeklyCredits scans only income records. An incomplete or malformed ledger
// is not evidence that the reward is missing and must never authorize a POST.
func (p *Provider) WeeklyCredits(ctx context.Context, id, period string) (WeeklyReceipt, error) {
	start, end, err := activityPeriod(period)
	if err != nil {
		return WeeklyReceipt{}, err
	}
	_, session, err := p.loadSession(id)
	if err != nil {
		return WeeklyReceipt{}, err
	}
	readToken := session.AccessToken
	if session.Identity != nil && session.Identity.ExpiresAt > time.Now().Unix()+30 {
		readToken = session.Identity.AccessToken
	}
	receipt, err := p.readWeeklyCredits(ctx, readToken, period, start, end)
	var rejected *ActivityError
	if !errors.As(err, &rejected) || rejected.Kind != "authentication_required" {
		return receipt, err
	}
	// Pending and previous-week tasks may only read back their original grant.
	// Renew the rejected read credential without entering the activation path.
	renewed, err := p.prepareActivityIdentity(ctx, id, false, readToken)
	if err != nil {
		return WeeklyReceipt{}, err
	}
	// Restart pagination with the replacement credential, with one recovery
	// budget for the whole scan. A second rejection must not rotate again.
	return p.readWeeklyCredits(ctx, renewed.AccessToken, period, start, end)
}

func (p *Provider) readWeeklyCredits(ctx context.Context, readToken, period string, start, end time.Time) (WeeklyReceipt, error) {
	cursor := ""
	seen := map[string]bool{}
	for page := 0; page < 5; page++ {
		query := url.Values{"asset_type": {"point"}, "wallet_type": {"all"}, "page_size": {"100"}, "flow_direction": {"income"}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		var data struct {
			Entries *[]struct {
				Amount     json.Number `json:"amount"`
				OccurredAt string      `json:"occurred_at"`
				ExpiresAt  int64       `json:"wallet_expires_at"`
				Metadata   struct {
					EventType  string `json:"event_type"`
					GrantDate  string `json:"grant_date"`
					ActivityID string `json:"activity_id"`
				} `json:"metadata"`
			} `json:"entries"`
			Next string `json:"next_page_token"`
		}
		if err := p.activityRequest(ctx, readToken, http.MethodGet, weeklyLedgerPath+"?"+query.Encode(), nil, &data); err != nil {
			return WeeklyReceipt{}, err
		}
		if data.Entries == nil || len(*data.Entries) > 100 {
			return WeeklyReceipt{}, &ActivityError{Kind: "ledger_invalid"}
		}
		for _, entry := range *data.Entries {
			if entry.Metadata.EventType != "autoclaw_user_active" || entry.Metadata.GrantDate != period {
				continue
			}
			amount, parseErr := entry.Amount.Int64()
			occurred, stampErr := time.Parse(time.RFC3339Nano, entry.OccurredAt)
			if parseErr != nil || amount <= 0 || stampErr != nil || occurred.Before(start) || !occurred.Before(end) || entry.ExpiresAt <= start.Unix() {
				return WeeklyReceipt{}, &ActivityError{Kind: "ledger_invalid"}
			}
			return WeeklyReceipt{Found: true, Amount: amount, ExpiresAt: time.Unix(entry.ExpiresAt, 0)}, nil
		}
		if data.Next == "" {
			return WeeklyReceipt{}, nil
		}
		if len(data.Next) > 1024 || seen[data.Next] {
			return WeeklyReceipt{}, &ActivityError{Kind: "ledger_incomplete"}
		}
		seen[data.Next] = true
		cursor = data.Next
	}
	return WeeklyReceipt{}, &ActivityError{Kind: "ledger_incomplete"}
}

// prepareActivityIdentity rotates the one canonical refresh token under the
// same durable CAS intent used by model refresh. It never duplicates a refresh
// token into a second credential store or replays an uncertain exchange.
func (p *Provider) prepareActivityIdentity(ctx context.Context, id string, agentOnly bool, rejectedToken string) (stored, error) {
	a, session, err := p.loadSession(id)
	if err != nil {
		return stored{}, err
	}
	if !isDeviceID(session.DeviceID) {
		return stored{}, &ActivityError{Kind: "authentication_required"}
	}
	if !agentOnly && session.Identity != nil && session.Identity.AccessToken != "" && session.Identity.ExpiresAt > time.Now().Unix()+60 && authorizationValue(session.Identity.AccessToken) != authorizationValue(rejectedToken) {
		return stored{AccessToken: session.Identity.AccessToken, DeviceID: session.DeviceID, ExpiresAt: session.Identity.ExpiresAt}, nil
	}
	if session.RefreshToken == "" {
		return stored{}, &ActivityError{Kind: "authentication_required"}
	}
	if ctx.Err() != nil {
		return stored{}, ctx.Err()
	}
	session.RefreshPending = true
	session.RefreshAttempt = newTraceID()
	session.RefreshStartedAt = time.Now().Unix()
	intent, _ := json.Marshal(session)
	pending, err := p.Vault.Put(a, intent, a.Revision)
	wipe(intent)
	if err != nil {
		return stored{}, &ActivityError{Kind: "refresh_conflict"}
	}
	var reply struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	payload := map[string]string{"refresh_token": session.RefreshToken, "source_id": "autoclaw", "device_id": session.DeviceID}
	endpoint := refreshPt
	if agentOnly {
		endpoint = agentRefreshPath
	}
	err = p.activityRequest(ctx, "", http.MethodPost, endpoint, payload, &reply)
	// The official client tries agent-refresh only after an explicit 400002;
	// a timeout or any other response must not replay a single-use token.
	var first *ActivityError
	if !agentOnly && errors.As(err, &first) && first.Code == 400002 {
		err = p.activityRequest(ctx, "", http.MethodPost, agentRefreshPath, payload, &reply)
	}
	if err != nil {
		var rejected *ActivityError
		if errors.As(err, &rejected) && rejected.Kind == "authentication_required" {
			// Explicit business rejection issued no replacement token.
			session.RefreshPending = false
			session.RefreshAttempt = ""
			session.RefreshStartedAt = 0
			b, _ := json.Marshal(session)
			_, saveErr := p.Vault.Put(pending, b, pending.Revision)
			wipe(b)
			if saveErr != nil {
				return stored{}, &ActivityError{Kind: "refresh_conflict", Submitted: true}
			}
		}
		return stored{}, err
	}
	expiry := tokenExpiry(reply.AccessToken)
	if strings.TrimSpace(reply.AccessToken) == "" || strings.TrimSpace(reply.RefreshToken) == "" || expiry <= time.Now().Unix()+60 {
		return stored{}, &ActivityError{Kind: "refresh_unconfirmed", Submitted: true}
	}
	session.Identity = &activityIdentity{AccessToken: reply.AccessToken, ExpiresAt: expiry}
	session.RefreshToken = reply.RefreshToken
	session.RefreshPending = false
	session.RefreshAttempt = ""
	session.RefreshStartedAt = 0
	b, _ := json.Marshal(session)
	_, err = p.Vault.Put(pending, b, pending.Revision)
	wipe(b)
	if err != nil {
		return stored{}, &ActivityError{Kind: "refresh_conflict", Submitted: true}
	}
	return stored{AccessToken: reply.AccessToken, DeviceID: session.DeviceID, ExpiresAt: expiry}, nil
}

// ActivateWeekly uses the existing account's ordinary active-user endpoint.
// A nil error acknowledges initialization, not a reward: verify the ledger.
func (p *Provider) ActivateWeekly(ctx context.Context, id, period string) error {
	if period != ActivityWeek(time.Now()) {
		return errors.New("autoclaw_activity_period_expired")
	}
	session, err := p.prepareActivityIdentity(ctx, id, false, "")
	if err != nil {
		return err
	}
	// Recheck after any credential exchange and immediately before the grant
	// trigger. Concurrent official-client activity may have already granted it.
	receipt, err := p.WeeklyCredits(ctx, id, period)
	if err != nil {
		return err
	}
	if receipt.Found {
		return nil
	}
	// The ledger read may have recovered a rejected identity. Use the latest
	// persisted credential rather than the snapshot taken before that read.
	session, err = p.prepareActivityIdentity(ctx, id, false, "")
	if err != nil {
		return err
	}
	err = p.activityRequest(ctx, session.AccessToken, http.MethodPost, loginInitializePath, map[string]string{"source_id": "autoclaw", "device_id": session.DeviceID}, nil)
	var rejected *ActivityError
	if errors.As(err, &rejected) && rejected.Code == 410000 {
		// An explicit authentication refusal did not initialize the account.
		// Recover the identity using the latest canonical token, not the token
		// already consumed by the preceding exchange. Never retry an unknown POST.
		session, err = p.prepareActivityIdentity(ctx, id, true, "")
		if err != nil {
			return err
		}
		receipt, err = p.WeeklyCredits(ctx, id, period)
		if err != nil {
			return err
		}
		if receipt.Found {
			return nil
		}
		session, err = p.prepareActivityIdentity(ctx, id, false, "")
		if err != nil {
			return err
		}
		err = p.activityRequest(ctx, session.AccessToken, http.MethodPost, loginInitializePath, map[string]string{"source_id": "autoclaw", "device_id": session.DeviceID}, nil)
	}
	if err != nil {
		return err
	}
	return nil
}

func (r WeeklyReceipt) Summary() string {
	return fmt.Sprintf("官方账本确认本周已到账 %d 积分；到期 %s。", r.Amount, r.ExpiresAt.In(time.FixedZone("Asia/Shanghai", 8*3600)).Format("2006-01-02 15:04:05"))
}
