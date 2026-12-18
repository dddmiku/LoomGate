package upstream

import (
	"regexp"
	"strings"
	"testing"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/session"
)

var hex32Re = regexp.MustCompile(`^[0-9a-f]{32}$`)
var hex16Re = regexp.MustCompile(`^[0-9a-f]{16}$`)
var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// TestChatHeadersConversationFullMeta 全量 meta：官方 5.13.1/5.12.5 的 ID 形态。
func TestChatHeadersConversationFullMeta(t *testing.T) {
	a := &auth.Auth{AccessToken: "at", UID: "u1"}
	req := mustRequest(t)
	c := &Client{Presentation: "cli"}
	meta := ChatMeta{
		ConversationID:        session.NewUUIDv4Hyphenated(),
		ConversationRequestID: session.NewMessageID(),
		ACPConnectionID:       session.NewUUIDv7Hyphenated(),
		ACPSessionToken:       "fixture-acp-token",
		TraceID:               "trace-inbound-must-not-leak",
	}
	c.ChatHeaders(req, a, "", meta)

	if got := req.Header.Get("X-Conversation-ID"); got != meta.ConversationID {
		t.Errorf("X-Conversation-ID = %q want %q", got, meta.ConversationID)
	}
	if got := req.Header.Get("X-Conversation-Request-ID"); got != meta.ConversationRequestID {
		t.Errorf("X-Conversation-Request-ID = %q want %q", got, meta.ConversationRequestID)
	}
	if got := req.Header.Get("X-Root-Request-ID"); got != meta.ConversationRequestID {
		t.Errorf("X-Root-Request-ID = %q want %q", got, meta.ConversationRequestID)
	}
	msgID := req.Header.Get("X-Conversation-Message-ID")
	if msgID != req.Header.Get("X-Request-ID") {
		t.Errorf("X-Conversation-Message-ID(%q) != X-Request-ID(%q)", msgID, req.Header.Get("X-Request-ID"))
	}
	if !session.IsUUIDv7(msgID) {
		t.Errorf("message ID %q want 32-hex UUIDv7", msgID)
	}
	if strings.Contains(msgID, "-") {
		t.Errorf("message ID %q must not be dashed", msgID)
	}
	if !session.IsUUIDv7(meta.ConversationRequestID) {
		t.Errorf("conversationRequestID %q want 32-hex UUIDv7", meta.ConversationRequestID)
	}

	trace := req.Header.Get("X-Trace-ID")
	if !hex32Re.MatchString(trace) || strings.Contains(trace, "-") {
		t.Errorf("X-Trace-ID = %q want random 32 hex", trace)
	}
	if trace == meta.ConversationRequestID || trace == "trace-inbound-must-not-leak" {
		t.Errorf("X-Trace-ID 不能复用 convReqID/入站 trace，得到 %q", trace)
	}
	if got := req.Header.Get("X-B3-TraceId"); got != trace {
		t.Errorf("X-B3-TraceId = %q want X-Trace-ID %q", got, trace)
	}
	if !hex16Re.MatchString(req.Header.Get("X-B3-SpanId")) || !hex16Re.MatchString(req.Header.Get("X-B3-ParentSpanId")) {
		t.Errorf("B3 span/parent = %q/%q want 16 hex", req.Header.Get("X-B3-SpanId"), req.Header.Get("X-B3-ParentSpanId"))
	}
	if got := req.Header.Get("X-B3-Sampled"); got != "1" {
		t.Errorf("X-B3-Sampled = %q want 1", got)
	}
	if tp := req.Header.Get("traceparent"); !strings.HasPrefix(tp, "00-"+trace+"-"+req.Header.Get("X-B3-SpanId")+"-01") {
		t.Errorf("traceparent = %q inconsistent", tp)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer at" {
		t.Errorf("Authorization = %q (regression)", got)
	}
}

// TestChatHeadersConversationNoConvID 缺 conversationID 时生成带横线 UUID；
// 非官方形状的 conversationRequestID 也会被替换，不把 hash/任意客户端值发往上游。
func TestChatHeadersConversationNoConvID(t *testing.T) {
	a := &auth.Auth{AccessToken: "at", UID: "u1"}
	req := mustRequest(t)
	c := &Client{Presentation: "cli"}
	c.ChatHeaders(req, a, "", ChatMeta{ConversationRequestID: "convreq-1"})

	gotConv := req.Header.Get("X-Conversation-ID")
	if !uuidRe.MatchString(gotConv) {
		t.Errorf("X-Conversation-ID = %q want dashed UUID", gotConv)
	}
	if gotConv == req.Header.Get("X-Conversation-Message-ID") {
		t.Error("X-Conversation-ID 不应等于消息级 ID")
	}
	convReq := req.Header.Get("X-Conversation-Request-ID")
	if !session.IsUUIDv7(convReq) {
		t.Errorf("X-Conversation-Request-ID = %q want 32 hex v7 (invalid input replaced)", convReq)
	}
	if got := req.Header.Get("X-Root-Request-ID"); got != convReq {
		t.Errorf("X-Root-Request-ID = %q want %q", got, convReq)
	}
	trace := req.Header.Get("X-Trace-ID")
	if trace == convReq || !hex32Re.MatchString(trace) {
		t.Errorf("X-Trace-ID = %q must be independent random 32 hex", trace)
	}
}

func TestChatHeadersConversationEmptyMeta(t *testing.T) {
	a := &auth.Auth{AccessToken: "at", UID: "u1"}
	req := mustRequest(t)
	c := &Client{Presentation: "cli"}
	c.ChatHeaders(req, a, "", ChatMeta{})

	convReqID := req.Header.Get("X-Conversation-Request-ID")
	if !session.IsUUIDv7(convReqID) {
		t.Errorf("X-Conversation-Request-ID = %q want 32 hex v7", convReqID)
	}
	if req.Header.Get("X-Root-Request-ID") != convReqID {
		t.Error("X-Root-Request-ID 应等于当前顶层轮次的 ConversationRequestID")
	}
	if trace := req.Header.Get("X-Trace-ID"); trace == convReqID || !hex32Re.MatchString(trace) {
		t.Errorf("X-Trace-ID = %q must be independent random 32 hex", trace)
	}
	if got := req.Header.Get("X-Conversation-ID"); !uuidRe.MatchString(got) {
		t.Errorf("X-Conversation-ID = %q want dashed UUID", got)
	}
}

// TestChatHeadersConversationInvalidConvReqID 输入不是 UUIDv7 时不能原样透传。
func TestChatHeadersConversationInvalidConvReqID(t *testing.T) {
	a := &auth.Auth{AccessToken: "at", UID: "u1"}
	req := mustRequest(t)
	c := &Client{Presentation: "cli"}
	bad := "convreq-abc-123"
	c.ChatHeaders(req, a, "", ChatMeta{ConversationRequestID: bad})

	got := req.Header.Get("X-Conversation-Request-ID")
	if got == bad || !session.IsUUIDv7(got) {
		t.Errorf("X-Conversation-Request-ID = %q want fresh 32-hex UUIDv7", got)
	}
	if req.Header.Get("X-Root-Request-ID") != got {
		t.Error("X-Root-Request-ID 应与规范化后的 ConversationRequestID 同值")
	}
	if msgID := req.Header.Get("X-Conversation-Message-ID"); !session.IsUUIDv7(msgID) {
		t.Errorf("X-Conversation-Message-ID = %q want 32 hex v7", msgID)
	}
}
