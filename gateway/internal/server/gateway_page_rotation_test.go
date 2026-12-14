// 2026-12-13：上游 APISIX/openresty 授权页的账号维度与整域维度必须分开。
//
// 生产实测（cn 池，同一分钟）：
//   - uid d6b8b619 收到 401 + APISIX HTML，last_success 停在 12-11；
//   - uid a2689910 / 4e183777 同一时段正常 200。
//
// 旧实现把 ErrUpstreamGateway 一律当作「整域风控」，直接回 503 且不换号，
// 于是池里健康号根本没被选中；调用方看到的 503 与协议无关（Chat 与
// Responses 共用这条选号路径），只取决于随机选到哪个号。
package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/upstream"
)

// gatewayPageUpstream 让第一次上游调用命中网关授权页，之后正常返回 SSE。
// 这样即可验证「被拒 → 换号 → 成功」的轮转路径。
func gatewayPageUpstream(t *testing.T, calls *[]string) *upstream.Client {
	t.Helper()
	return newFakeUpstream(t, func(string) (int, string, bool) {
		*calls = append(*calls, "call")
		if len(*calls) == 1 {
			return http.StatusUnauthorized, apisixGatewayPage, false
		}
		return http.StatusOK, sseOK, true
	})
}

// TestChatGatewayPageRotatesToHealthyAccount 锁定：单账号命中网关页时换号重试，
// 只要池里还有别的账号，就必须拿到 200，而不是把 503 直接甩给调用方。
func TestChatGatewayPageRotatesToHealthyAccount(t *testing.T) {
	var calls []string
	up := gatewayPageUpstream(t, &calls)
	pool := testPoolWith(
		&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u2", AccessToken: "at2", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u3", AccessToken: "at3", ExpiresAt: 9999999999},
	)
	handler := NewHandler(Config{
		Pool:             pool,
		Upstream:         up,
		MaxSoftRotations: 3,
	})
	payload, err := json.Marshal(map[string]any{
		"model":    "glm-5.2",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(string(payload))))

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d want 200 after rotating away from the rejected account; body=%s",
			rec.Code, rec.Body)
	}
	if len(calls) < 2 {
		t.Fatalf("upstream called %d time(s); want a retry on another account", len(calls))
	}
	// 同一请求里一个账号被网关页拒绝、另一个账号成功 → 被拒账号记一次失败，
	// 连续命中达到熔断阈值后自动退避，避免失效账号反复被选中。
	failed := 0
	for _, uid := range []string{"u1", "u2", "u3"} {
		if st, ok := pool.Status(uid); ok && st.BreakerFails > 0 {
			failed++
		}
	}
	if failed != 1 {
		t.Fatalf("want exactly one rejected peer counted as a failure, got %d", failed)
	}
}

// TestResponsesGatewayPageRotatesToHealthyAccount 同一个缺陷在 Responses 路径上
// 必须同样修好：两条路径共用选号循环，不能只修 Chat。
func TestResponsesGatewayPageRotatesToHealthyAccount(t *testing.T) {
	var calls []string
	up := gatewayPageUpstream(t, &calls)
	handler := NewHandler(Config{
		Pool: testPoolWith(
			&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999},
			&auth.Auth{UID: "u2", AccessToken: "at2", ExpiresAt: 9999999999},
			&auth.Auth{UID: "u3", AccessToken: "at3", ExpiresAt: 9999999999},
		),
		Upstream:         up,
		MaxSoftRotations: 3,
	})
	payload := `{"model":"glm-5.2","input":"hi","stream":false}`
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(payload)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d want 200 on Responses after rotation; body=%s",
			rec.Code, rec.Body)
	}
	if len(calls) < 2 {
		t.Fatalf("upstream called %d time(s); want a retry on another account", len(calls))
	}
}

// TestChatGatewayPageOnAllAccountsStillReturns503 保留原语义：所有账号都被
// 网关页拒绝时，仍回 503 可重试，且不回显 HTML、不把代理页当参数错误。
func TestChatGatewayPageOnAllAccountsStillReturns503(t *testing.T) {
	up := newFakeUpstream(t, func(string) (int, string, bool) {
		return http.StatusUnauthorized, apisixGatewayPage, false
	})
	handler := NewHandler(Config{
		Pool: testPoolWith(
			&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999},
			&auth.Auth{UID: "u2", AccessToken: "at2", ExpiresAt: 9999999999},
		),
		Upstream:         up,
		MaxSoftRotations: 3,
	})
	payload, _ := json.Marshal(map[string]any{
		"model":    "glm-5.2",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(string(payload))))

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status=%d want 503 when every account is rejected; body=%s", rec.Code, rec.Body)
	}
	if !assertJSONErrorCode(t, rec.Body.String(), "upstream_gateway_unavailable") {
		t.Errorf("wrong error code: %s", rec.Body)
	}
	body := rec.Body.String()
	for _, leaked := range []string{"<html", "openresty", "APISIX", "Authorization Required"} {
		if strings.Contains(body, leaked) {
			t.Errorf("proxy page leaked into the client response (%q): %s", leaked, body)
		}
	}
}
