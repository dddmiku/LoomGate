package upstream

import (
	"regexp"
	"testing"

	"workbuddy2api/internal/auth"
)

// hex32Re / hex16Re 32 位与 16 位 hex 合法格式断言（B3 与 trace id 的合规性）。
var hex32Re = regexp.MustCompile(`^[0-9a-f]{32}$`)

// uuidRe 官方会话头族的带横线 UUID 形态。
//
// 2026-12-15 最新客户端源码确证（applyGatewayHeaders）：
//
//	e.set(`X-Conversation-Message-ID`, (0,randomUUID)())
//	e.set(`X-Request-ID`, (0,randomUUID)())
//
// 即消息级头也是**带横线 UUID**，不是 32 hex。
var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var hex16Re = regexp.MustCompile(`^[0-9a-f]{16}$`)

// TestChatHeadersConversationFullMeta 全量 meta 出站头族：
// 聚合主键 X-Conversation-Request-ID 必发且等于传入值，消息级双头同值 UUID 形态，
// Trace 透传入站值，B3 链路族格式合法，既有账号头零回归。
//
// 2026-12-15 起不再发 X-Root-Request-ID（最新客户端源码里不存在该头）。
func TestChatHeadersConversationFullMeta(t *testing.T) {
	a := &auth.Auth{AccessToken: "at", UID: "u1"}
	req := mustRequest(t)
	c := &Client{}
	meta := ChatMeta{
		ConversationID:        "conv-1",
		ConversationRequestID: "0123456789abcdef0123456789abcdef",
		TraceID:               "trace-inbound",
	}
	c.ChatHeaders(req, a, "", meta)

	if got := req.Header.Get("X-Conversation-ID"); got != "conv-1" {
		t.Errorf("X-Conversation-ID = %q want conv-1", got)
	}
	if got := req.Header.Get("X-Conversation-Request-ID"); got != meta.ConversationRequestID {
		t.Errorf("X-Conversation-Request-ID = %q want %q", got, meta.ConversationRequestID)
	}
	msgID := req.Header.Get("X-Conversation-Message-ID")
	if msgID != req.Header.Get("X-Request-ID") {
		t.Errorf("X-Conversation-Message-ID(%q) != X-Request-ID(%q)", msgID, req.Header.Get("X-Request-ID"))
	}
	if !uuidRe.MatchString(msgID) {
		t.Errorf("message ID %q not UUID form (官方 randomUUID 形态)", msgID)
	}
	if got := req.Header.Get("X-Root-Request-ID"); got != "" {
		t.Errorf("X-Root-Request-ID = %q want empty（当前客户端不发该头）", got)
	}
	if got := req.Header.Get("X-Trace-ID"); got != "trace-inbound" {
		t.Errorf("X-Trace-ID = %q want trace-inbound", got)
	}
	if got := req.Header.Get("X-B3-TraceId"); got != meta.ConversationRequestID {
		t.Errorf("X-B3-TraceId = %q want %q (convReqID 32 hex)", got, meta.ConversationRequestID)
	}
	if got := req.Header.Get("X-B3-SpanId"); !hex16Re.MatchString(got) {
		t.Errorf("X-B3-SpanId = %q want 16 hex", got)
	}
	if got := req.Header.Get("X-B3-Sampled"); got != "1" {
		t.Errorf("X-B3-Sampled = %q want 1", got)
	}
	// 既有头零回归：common + chat 账号头仍旧在。
	if got := req.Header.Get("Authorization"); got != "Bearer at" {
		t.Errorf("Authorization = %q (regression)", got)
	}
}

// TestChatHeadersConversationNoConvID 入站没给 conversationId → 生成带横线 UUID 形态的
// X-Conversation-ID。2026-10-17 生产实测：该头缺失时上游对所有账号返回
// 400/11128 "request illegal"，补回即 200，因此它是必发项而非可选透传项。
func TestChatHeadersConversationNoConvID(t *testing.T) {
	a := &auth.Auth{AccessToken: "at", UID: "u1"}
	req := mustRequest(t)
	c := &Client{}
	c.ChatHeaders(req, a, "", ChatMeta{ConversationRequestID: "convreq-1"})

	got := req.Header.Get("X-Conversation-ID")
	if !uuidRe.MatchString(got) {
		t.Errorf("X-Conversation-ID = %q want UUID form (必发，缺失触发 11128)", got)
	}
	if same := req.Header.Get("X-Conversation-Message-ID"); got == same {
		t.Errorf("X-Conversation-ID 不应等于消息级 ID（会话级与消息级语义不同）")
	}
	if got := req.Header.Get("X-Conversation-Request-ID"); got != "convreq-1" {
		t.Errorf("X-Conversation-Request-ID = %q want convreq-1", got)
	}
	if got := req.Header.Get("X-Trace-ID"); got != "convreq-1" {
		t.Errorf("X-Trace-ID = %q want convreq-1 (fallback to convReqID)", got)
	}
}

// TestChatHeadersConversationEmptyMeta 零值 meta（如测试/直接调用方）也必发聚合主键：
// conversationRequestID 内部补一个 NewMessageID（32 hex），B3 TraceId 取其值。
func TestChatHeadersConversationEmptyMeta(t *testing.T) {
	a := &auth.Auth{AccessToken: "at", UID: "u1"}
	req := mustRequest(t)
	c := &Client{}
	c.ChatHeaders(req, a, "", ChatMeta{})

	convReqID := req.Header.Get("X-Conversation-Request-ID")
	if !hex32Re.MatchString(convReqID) {
		t.Errorf("X-Conversation-Request-ID = %q want 32 hex (必发)", convReqID)
	}
	if got := req.Header.Get("X-B3-TraceId"); got != convReqID {
		t.Errorf("X-B3-TraceId = %q want %q", got, convReqID)
	}
	if got := req.Header.Get("X-Conversation-ID"); !uuidRe.MatchString(got) {
		t.Errorf("X-Conversation-ID = %q want UUID form (必发)", got)
	}
}

// TestChatHeadersConversationInvalidTraceConvReqID 入站透传的 conversationRequestID
// 非法 B3 TraceId（含横线/长度非 16/32）→ 仍按聚合主键透传，B3 TraceId 回落消息级
// messageID（32 hex），SpanId 仍为 messageID[:16]。
func TestChatHeadersConversationInvalidTraceConvReqID(t *testing.T) {
	a := &auth.Auth{AccessToken: "at", UID: "u1"}
	req := mustRequest(t)
	c := &Client{}
	bad := "convreq-abc-123" // 非 hex：长度 13、含横线
	c.ChatHeaders(req, a, "", ChatMeta{ConversationRequestID: bad})

	if got := req.Header.Get("X-Conversation-Request-ID"); got != bad {
		t.Errorf("X-Conversation-Request-ID = %q want %q (透传不改)", got, bad)
	}
	trace := req.Header.Get("X-B3-TraceId")
	if trace == bad {
		t.Errorf("X-B3-TraceId = %q must NOT be invalid trace id", trace)
	}
	if !hex32Re.MatchString(trace) {
		t.Errorf("X-B3-TraceId = %q want 32 hex fallback", trace)
	}
	if !hex16Re.MatchString(req.Header.Get("X-B3-SpanId")) {
		t.Errorf("X-B3-SpanId = %q not 16 hex", req.Header.Get("X-B3-SpanId"))
	}
	if !uuidRe.MatchString(req.Header.Get("X-Conversation-Message-ID")) {
		t.Errorf("X-Conversation-Message-ID = %q want UUID form", req.Header.Get("X-Conversation-Message-ID"))
	}
}
