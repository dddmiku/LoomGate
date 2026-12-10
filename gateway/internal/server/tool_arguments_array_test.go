// ═══ 更新日志 ═══
// 2026-12-10：上游把工具参数发成 JSON 数组时，Anthropic/Responses/Chat 三条
// 交付路径都把参数解码进 map[string]any，数组解进 map 会失败 → 判成
// response_contract_violation，正文已经吐出去之后硬转错误帧。客户端看到的就是
// "Connection lost mid-response"。生产 requests.jsonl 里 4 条 anthropic_messages
// 契约违规全部是 finish_reason=tool_calls 且已产出 150–886 token，形状完全吻合。
package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// arrayArgumentsReply 上游用 JSON 数组作为工具参数。JSON 数组是合法 JSON，
// 只是不是对象。模型在调用「接收列表」形状的工具时完全可能这么发。
const arrayArgumentsReply = "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"lookup\",\"arguments\":\"[1,2,3]\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"

// TestAnthropicArrayToolArgumentsAreDelivered Anthropic 路径：数组参数不该
// 让整轮失败。messagesTool.input() 之前只接受 map。
func TestAnthropicArrayToolArgumentsAreDelivered(t *testing.T) {
	h, _, calls, _ := messagesFixture(t, arrayArgumentsReply)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(
		`{"model":"cn:fixture","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"lookup"}],"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{}}}]}`))
	r.Header.Set("X-API-Key", "fixture-key")
	h.ServeHTTP(rec, r)
	_ = calls
	body := rec.Body.String()
	if rec.Code != 200 || strings.Contains(body, "incomplete or invalid tool arguments") {
		t.Fatalf("数组参数被拒: status=%d body=%s", rec.Code, body)
	}
	if !strings.Contains(body, "tool_use") {
		t.Fatalf("响应缺少 tool_use 块: %s", body)
	}
}

// TestResponsesArrayToolArgumentsAreDelivered Responses 路径走
// validateResponseToolCall，同样的 map 解码限制。
func TestResponsesArrayToolArgumentsAreDelivered(t *testing.T) {
	h, _, calls, _ := messagesFixture(t, arrayArgumentsReply)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(
		`{"model":"cn:fixture","stream":true,"input":"lookup","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}}]}`))
	r.Header.Set("Authorization", "Bearer fixture-key")
	h.ServeHTTP(rec, r)
	_ = calls
	body := rec.Body.String()
	if rec.Code != 200 || strings.Contains(body, "response_contract_violation") {
		t.Fatalf("数组参数被拒: status=%d body=%s", rec.Code, body)
	}
	if !strings.Contains(body, "function_call") && !strings.Contains(body, "tool") {
		t.Fatalf("响应缺少工具调用: %s", body)
	}
}

// TestChatArrayToolArgumentsAreDelivered Chat Completions 路径走
// chatContractWriter.ValidateCompletion → responses writer 的同一校验。
func TestChatArrayToolArgumentsAreDelivered(t *testing.T) {
	h, _, calls, _ := messagesFixture(t, arrayArgumentsReply)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(
		`{"model":"cn:fixture","stream":true,"messages":[{"role":"user","content":"lookup"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object","properties":{}}}}]}`))
	r.Header.Set("Authorization", "Bearer fixture-key")
	h.ServeHTTP(rec, r)
	_ = calls
	body := rec.Body.String()
	if rec.Code != 200 || strings.Contains(body, "response_contract_violation") {
		t.Fatalf("数组参数被拒: status=%d body=%s", rec.Code, body)
	}
	if !strings.Contains(body, "tool_calls") {
		t.Fatalf("响应缺少 tool_calls: %s", body)
	}
}

// 注：Gemini 的 functionDeclarations 会走独立的 strict schema 校验，数组参数
// 在那里会被合理拒绝（不是本缺陷）。因此本文件只覆盖 Anthropic / Responses /
// Chat 三条把参数解码进 map 的路径。
//
// 边界：如果工具**声明了 object schema**，数组参数理应被 schema 校验拒绝
// （见 nf_protocol_boundary_test.go 的 "array arguments" 用例）。本文件测的是
// **没有 schema 约束**的工具——那种情况下网关没有任何理由把合法 JSON 数组判死。
// 生产里的 4 条 anthropic 契约违规正是这种：调用方没给 strict schema，上游
// 发来数组，网关却在「已交付正文之后」整轮失败。
