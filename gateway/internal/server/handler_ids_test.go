package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/session"
	"workbuddy2api/internal/upstream"
)

func validDashedUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return false
			}
		}
	}
	return true
}

// TestChatRotationReusesConversationRequestID 轮转失败场景：同一入站请求的所有
// 账号尝试复用同一个 ConversationRequestID/ConversationID；每条出站消息 ID 独立，
// trace/B3 每次出站随机独立，Root 跟随当前轮 ConversationRequestID。
func TestChatRotationReusesConversationRequestID(t *testing.T) {
	var reqs []http.Header
	up := &upstream.Client{Presentation: "cli",
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			reqs = append(reqs, r.Header.Clone())
			return &http.Response{
				StatusCode: 402,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"code":1,"msg":"余额不足"}`)),
			}, nil
		})},
		ChatHTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			reqs = append(reqs, r.Header.Clone())
			return &http.Response{
				StatusCode: 402,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"code":1,"msg":"余额不足"}`)),
			}, nil
		})},
		ChatBaseCN:    "https://fake.example",
		BillingBaseCN: "https://fake.example",
	}
	p := testPoolWith(
		&auth.Auth{UID: "a1", AccessToken: "at-a1", ExpiresAt: 9999999999},
		&auth.Auth{UID: "a2", AccessToken: "at-a2", ExpiresAt: 9999999999},
		&auth.Auth{UID: "a3", AccessToken: "at-a3", ExpiresAt: 9999999999},
	)
	h := NewHandler(Config{Pool: p, Upstream: up})
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","messages":[],"metadata":{"conversation_id":"conv-1"}}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 503 {
		t.Fatalf("code=%d body=%s (want 503 all fail)", rec.Code, rec.Body)
	}
	if len(reqs) < 3 {
		t.Fatalf("upstream calls=%d want >=3 (rotation)", len(reqs))
	}
	firstReq := reqs[0].Get("X-Conversation-Request-ID")
	if firstReq == "" || !session.IsUUIDv7(firstReq) {
		t.Fatalf("X-Conversation-Request-ID=%q want 32-hex UUIDv7", firstReq)
	}
	firstConv := reqs[0].Get("X-Conversation-ID")
	if !validDashedUUID(firstConv) {
		t.Fatalf("X-Conversation-ID=%q want dashed UUID (not client metadata value)", firstConv)
	}
	for i, hdr := range reqs[1:] {
		if got := hdr.Get("X-Conversation-Request-ID"); got != firstReq {
			t.Errorf("outbound %d X-Conversation-Request-ID=%q want %q (reuse across rotation)", i+2, got, firstReq)
		}
		if got := hdr.Get("X-Conversation-ID"); got != firstConv {
			t.Errorf("outbound %d X-Conversation-ID=%q want %q (stable conversation)", i+2, got, firstConv)
		}
	}
	for i, hdr := range reqs {
		if got := hdr.Get("X-Root-Request-ID"); got != firstReq {
			t.Errorf("outbound %d X-Root-Request-ID=%q want %q", i+1, got, firstReq)
		}
	}
	msgIDs := map[string]bool{}
	traces := map[string]bool{}
	for i, hdr := range reqs {
		mid := hdr.Get("X-Conversation-Message-ID")
		if !session.IsUUIDv7(mid) || mid != hdr.Get("X-Request-ID") {
			t.Errorf("outbound %d message id mismatch: msg=%q request=%q", i+1, mid, hdr.Get("X-Request-ID"))
		}
		msgIDs[mid] = true
		trace := hdr.Get("X-Trace-ID")
		if trace == firstReq || !isValidB3Trace(trace) {
			t.Errorf("outbound %d X-Trace-ID=%q must be random 32 hex, not convReqID", i+1, trace)
		}
		traces[trace] = true
		if hdr.Get("X-B3-TraceId") != trace {
			t.Errorf("outbound %d X-B3-TraceId != X-Trace-ID", i+1)
		}
		if span := hdr.Get("X-B3-SpanId"); len(span) != 16 || !isValidB3Trace(span) {
			t.Errorf("outbound %d X-B3-SpanId=%q not 16 hex", i+1, span)
		}
		if got := hdr.Get("X-B3-Sampled"); got != "1" {
			t.Errorf("outbound %d X-B3-Sampled=%q want 1", i+1, got)
		}
	}
	if len(msgIDs) != len(reqs) {
		t.Errorf("each outbound message should have distinct message id, got %d unique for %d calls", len(msgIDs), len(reqs))
	}
	if len(traces) != len(reqs) {
		t.Errorf("each outbound attempt should have distinct random trace id, got %d unique for %d calls", len(traces), len(reqs))
	}
}

// TestChatConversationIDGenerated client-provided conversationId 不再原样发上游；
// 上游会话 ID 由网关按会话键生成官方形态（带横线 UUID）。
func TestChatConversationIDGenerated(t *testing.T) {
	var captured http.Header
	up := &upstream.Client{Presentation: "cli",
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			captured = r.Header.Clone()
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseOK)),
			}, nil
		})},
		ChatBaseCN:    "https://fake.example",
		BillingBaseCN: "https://fake.example",
	}
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: up})
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","stream":true,"messages":[],"conversationId":"conv-camel"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	got := captured.Get("X-Conversation-ID")
	if got == "conv-camel" {
		t.Errorf("client conversationId was echoed to upstream: %q", got)
	}
	if !validDashedUUID(got) {
		t.Errorf("X-Conversation-ID=%q want generated dashed UUID", got)
	}
	if !session.IsUUIDv7(captured.Get("X-Conversation-Request-ID")) {
		t.Error("X-Conversation-Request-ID missing/invalid")
	}
}

// TestChatConversationRequestIDInboundIgnored 入站自带的任意 request id 不直接
// 发往上游；官方要求每 user send 一个新的 UUIDv7。
func TestChatConversationRequestIDInboundIgnored(t *testing.T) {
	var captured http.Header
	up := &upstream.Client{Presentation: "cli",
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			captured = r.Header.Clone()
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseOK)),
			}, nil
		})},
		ChatBaseCN:    "https://fake.example",
		BillingBaseCN: "https://fake.example",
	}
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: up})
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","messages":[]}`))
	req.Header.Set("X-Conversation-Request-ID", "client-req-1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	if got := captured.Get("X-Conversation-Request-ID"); got == "client-req-1" || !session.IsUUIDv7(got) {
		t.Errorf("X-Conversation-Request-ID=%q want generated 32-hex UUIDv7", got)
	}
}

// TestChatAGlobalPathAndFallbackReuseConvReqID global realm /console → /v2 fallback：
// 同一 ChatStream 内两条候选路径出站复用同一 conversationRequestID。
func TestChatAGlobalPathAndFallbackReuseConvReqID(t *testing.T) {
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })

	var headers []http.Header
	reqs := 0
	up := &upstream.Client{Presentation: "cli",
		GlobalEnabled: true,
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			reqs++
			headers = append(headers, r.Header.Clone())
			if reqs == 1 {
				return &http.Response{
					StatusCode: 404,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"code":404}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseOK)),
			}, nil
		})},
		ChatBaseCN:     "https://fake.example",
		ChatBaseGlobal: "https://fake.example",
		BillingBaseCN:  "https://fake.example",
	}
	a := &auth.Auth{UID: "g1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"}
	p := testPoolWith(a)
	h := NewHandler(Config{Pool: p, Upstream: up})
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"global:glm-5.2","messages":[]}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s (global /v2 fallback)", rec.Code, rec.Body)
	}
	if reqs != 2 {
		t.Fatalf("reqs=%d want 2 (console 404 → fallback /v2)", reqs)
	}
	if headers[0].Get("X-Conversation-Request-ID") == "" {
		t.Fatal("console attempt missing X-Conversation-Request-ID")
	}
	if headers[0].Get("X-Conversation-Request-ID") != headers[1].Get("X-Conversation-Request-ID") {
		t.Errorf("console vs /v2 fallback conversationRequestID differ: %q vs %q",
			headers[0].Get("X-Conversation-Request-ID"), headers[1].Get("X-Conversation-Request-ID"))
	}
	if headers[0].Get("X-B3-TraceId") == "" || headers[0].Get("X-B3-SpanId") == "" {
		t.Errorf("global console attempt missing B3 family: trace=%q span=%q",
			headers[0].Get("X-B3-TraceId"), headers[0].Get("X-B3-SpanId"))
	}
}

func isValidB3Trace(s string) bool {
	if len(s) != 16 && len(s) != 32 {
		return false
	}
	for _, ch := range s {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

// turnHeadersForBody 发一次请求并返回出站头（成功路径）。
func turnHeadersForBody(t *testing.T, body string) http.Header {
	t.Helper()
	var captured http.Header
	up := &upstream.Client{Presentation: "cli",
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			captured = r.Header.Clone()
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseOK)),
			}, nil
		})},
		ChatBaseCN:    "https://fake.example",
		BillingBaseCN: "https://fake.example",
	}
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: up})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body)))
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	if captured == nil {
		t.Fatal("no outbound request captured")
	}
	return captured
}

func turnRequestIDForBody(t *testing.T, body string) string {
	t.Helper()
	return turnHeadersForBody(t, body).Get("X-Conversation-Request-ID")
}

// TestChatTurnKeyFallbackForSessionlessClient 无会话键客户端：按末条 user 消息
// 派生轮级键；同一轮同键，换 user 消息换键。
func TestChatTurnKeyFallbackForSessionlessClient(t *testing.T) {
	first := turnRequestIDForBody(t, `{"model":"glm-5.2","stream":true,"messages":[{"role":"user","content":"核查部署文档"}]}`)
	second := turnRequestIDForBody(t, `{"model":"glm-5.2","stream":true,"messages":[{"role":"user","content":"核查部署文档"}]}`)
	if !session.IsUUIDv7(first) {
		t.Fatalf("turn-level id %q want 32-hex UUIDv7", first)
	}
	if first != second {
		t.Errorf("同一轮（末条 user 消息相同）应复用聚合键: %q vs %q", first, second)
	}
	next := turnRequestIDForBody(t, `{"model":"glm-5.2","stream":true,"messages":[{"role":"user","content":"继续"}]}`)
	if next == first || !session.IsUUIDv7(next) {
		t.Errorf("换 user 消息应换新的 UUIDv7 聚合键: %q", next)
	}
}

// TestChatTurnKeyStableAcrossAgentSteps tool call 多步：末条 user 消息不变 →
// 复用同一个 ConversationRequestID。
func TestChatTurnKeyStableAcrossAgentSteps(t *testing.T) {
	step1 := turnRequestIDForBody(t, `{"model":"glm-5.2","stream":true,"messages":[{"role":"user","content":"跑一下"}]}`)
	step2 := turnRequestIDForBody(t, `{"model":"glm-5.2","stream":true,"messages":[`+
		`{"role":"user","content":"跑一下"},`+
		`{"role":"assistant","tool_calls":[{"id":"c1","function":{"name":"pwsh"}}]},`+
		`{"role":"tool","tool_call_id":"c1","content":"结果"}]}`)
	step3 := turnRequestIDForBody(t, `{"model":"glm-5.2","stream":true,"messages":[`+
		`{"role":"user","content":"跑一下"},`+
		`{"role":"assistant","tool_calls":[{"id":"c1","function":{"name":"pwsh"}}]},`+
		`{"role":"tool","tool_call_id":"c1","content":"结果"},`+
		`{"role":"assistant","tool_calls":[{"id":"c2","function":{"name":"read"}}]},`+
		`{"role":"tool","tool_call_id":"c2","content":"文件内容"}]}`)
	if step1 == "" {
		t.Fatal("X-Conversation-Request-ID missing on sessionless request")
	}
	if step1 != step2 || step2 != step3 {
		t.Errorf("轮内追加消息不应改变聚合键: step1=%q step2=%q step3=%q", step1, step2, step3)
	}
}

// TestChatSessionKeyDoesNotFreezeTurnID 带 conversationId 时：X-Conversation-ID
// 会话级稳定；X-Conversation-Request-ID 仍按 user send 变化（不能整会话恒定）。
func TestChatSessionKeyDoesNotFreezeTurnID(t *testing.T) {
	a := turnHeadersForBody(t, `{"model":"glm-5.2","stream":true,"conversationId":"conv-x","messages":[{"role":"user","content":"第一问"}]}`)
	b := turnHeadersForBody(t, `{"model":"glm-5.2","stream":true,"conversationId":"conv-x","messages":[{"role":"user","content":"第二问"}]}`)
	if a.Get("X-Conversation-Request-ID") == "" || b.Get("X-Conversation-Request-ID") == "" {
		t.Fatal("X-Conversation-Request-ID missing")
	}
	if a.Get("X-Conversation-Request-ID") == b.Get("X-Conversation-Request-ID") {
		t.Errorf("不同 user send 不应复用 ConversationRequestID: %q", a.Get("X-Conversation-Request-ID"))
	}
	if a.Get("X-Conversation-ID") != b.Get("X-Conversation-ID") {
		t.Errorf("同一会话的 X-Conversation-ID 应稳定: %q vs %q", a.Get("X-Conversation-ID"), b.Get("X-Conversation-ID"))
	}
	if !validDashedUUID(a.Get("X-Conversation-ID")) {
		t.Errorf("X-Conversation-ID=%q want dashed UUID", a.Get("X-Conversation-ID"))
	}
}
