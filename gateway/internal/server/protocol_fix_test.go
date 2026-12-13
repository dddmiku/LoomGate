package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workbuddy2api/internal/accountvault"
	"workbuddy2api/internal/inference"
	"workbuddy2api/internal/providers/autoclaw"
	"workbuddy2api/internal/requestlog"
	"workbuddy2api/internal/usage"
)

// Exercise the production provider, its SSE decoder and the public handler.
// Every outbound request terminates at the injected transport, without dialing.
func protocolFixProvider(t *testing.T, frames string) (*Handler, *usage.Store, *requestlog.Store, *int) {
	t.Helper()
	root := t.TempDir()
	vault, err := accountvault.Open(filepath.Join(root, "vault"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vault.Close() })
	profile, _ := json.Marshal(map[string]any{"accessToken": "synthetic-protocol-fixture"})
	if _, err := vault.Put(accountvault.Account{ID: "autoclaw-protocol-fixture", Provider: "autoclaw", Enabled: true}, profile, 0); err != nil {
		t.Fatal(err)
	}
	ledger, err := usage.Open(filepath.Join(root, "usage.json"), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })
	history, err := requestlog.Open(filepath.Join(root, "requests.jsonl"), requestlog.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = history.Close() })
	calls := 0
	provider := &autoclaw.Provider{Vault: vault, Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/autoclaw-proxy/proxy/autoclaw/chat/completions" {
			return nil, fmt.Errorf("unexpected fixture operation")
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(frames)), Request: r}, nil
	})}}
	h := NewHandler(Config{Pool: testPoolWith(), APIKey: "fixture-key", Usage: ledger, Requests: history, Inference: map[string]inference.Provider{"autoclaw": provider}})
	t.Cleanup(func() { _ = h.cfg.KeyLimits.Close() })
	return h, ledger, history, &calls
}

func protocolFixRequest(t *testing.T, h *Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer fixture-key")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func protocolFixToolRequest(protocol string, stream, strict bool, choice string) (string, map[string]any) {
	model := autoclaw.Models[0].ID
	schema := map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "integer"}}}
	tools := []any{}
	for _, name := range []string{"lookup", "other"} {
		switch protocol {
		case "responses":
			tools = append(tools, map[string]any{"type": "function", "name": name, "parameters": schema, "strict": strict})
		case "messages":
			tools = append(tools, map[string]any{"name": name, "input_schema": schema, "strict": strict})
		case "gemini":
			tools = append(tools, map[string]any{"name": name, "parametersJsonSchema": schema})
		default:
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": name, "parameters": schema, "strict": strict}})
		}
	}
	body := map[string]any{"model": model, "stream": stream, "tools": tools}
	var selected any = choice
	if choice == "named" {
		selected = map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}}
	}
	switch protocol {
	case "responses":
		body["input"] = "fixture request"
		if choice == "named" {
			selected = map[string]any{"type": "function", "name": "lookup"}
		}
	case "messages":
		body["messages"] = []any{map[string]any{"role": "user", "content": "fixture request"}}
		body["max_tokens"] = 64
		selected = map[string]any{"type": choice}
		if choice == "named" {
			selected = map[string]any{"type": "tool", "name": "lookup"}
		}
	case "gemini":
		calling := map[string]any{"mode": strings.ToUpper(choice)}
		if choice == "named" {
			calling = map[string]any{"mode": "ANY", "allowedFunctionNames": []string{"lookup"}}
		}
		body = map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "fixture request"}}}}, "tools": []any{map[string]any{"functionDeclarations": tools}}, "toolConfig": map[string]any{"functionCallingConfig": calling}}
		action := "generateContent"
		if stream {
			action = "streamGenerateContent?alt=sse"
		}
		return "/v1beta/models/" + model + ":" + action, body
	default:
		body["messages"] = []any{map[string]any{"role": "user", "content": "fixture request"}}
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	body["tool_choice"] = selected
	path := "/v1/" + protocol
	if protocol == "chat" {
		path = "/v1/chat/completions"
	}
	return path, body
}

func protocolFixFrames(name, args, finish string) string {
	delta := map[string]any{"content": "PROTOCOL_FIXTURE_TEXT"}
	if name != "" {
		delta["tool_calls"] = []any{map[string]any{"index": 0, "id": "fixture-call", "type": "function", "function": map[string]any{"name": name, "arguments": args}}}
	}
	raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}, "usage": map[string]any{"prompt_tokens": 7, "completion_tokens": 2, "prompt_tokens_details": map[string]any{"cached_tokens": 3}}})
	return "data: " + string(raw) + "\n\ndata: [DONE]\n\n"
}

func protocolFixUsage(t *testing.T, protocol, body string, stream bool) map[string]any {
	t.Helper()
	var result map[string]any
	read := func(raw string) {
		var value map[string]any
		if json.Unmarshal([]byte(raw), &value) != nil {
			return
		}
		if response, ok := value["response"].(map[string]any); ok {
			value = response
		}
		key := "usage"
		if protocol == "gemini" {
			key = "usageMetadata"
		}
		if reported, ok := value[key].(map[string]any); ok {
			result = reported
		}
	}
	if stream {
		for _, line := range strings.Split(body, "\n") {
			if strings.HasPrefix(line, "data: ") {
				read(strings.TrimPrefix(line, "data: "))
			}
		}
	} else {
		read(body)
	}
	if result == nil {
		t.Fatal("response lost measured usage")
	}
	return result
}

func TestProtocolFixProviderToolContractAndUsage(t *testing.T) {
	cases := []struct {
		name, choice, tool, args, finish string
		strict, failed, delivered        bool
	}{
		{"none", "none", "lookup", `{}`, "tool_calls", false, true, false},
		{"named-other", "named", "other", `{}`, "tool_calls", false, true, false},
		{"undeclared", "auto", "missing", `{}`, "tool_calls", false, true, false},
		{"strict-arguments", "auto", "lookup", `{"n":"wrong"}`, "tool_calls", true, true, false},
		{"invalid-json", "auto", "lookup", `{`, "tool_calls", false, true, false},
		{"named-valid", "named", "lookup", `{"n":1}`, "tool_calls", true, false, true},
		{"empty-arguments", "auto", "lookup", ``, "stop", false, false, true},
		{"length", "auto", "lookup", `{"n":`, "length", false, false, false},
		{"filtered", "auto", "lookup", `{}`, "content_filter", false, false, false},
	}
	for _, protocol := range []string{"chat", "responses", "messages", "gemini"} {
		for _, stream := range []bool{false, true} {
			for _, tc := range cases {
				t.Run(fmt.Sprintf("%s/stream=%v/%s", protocol, stream, tc.name), func(t *testing.T) {
					h, ledger, history, calls := protocolFixProvider(t, protocolFixFrames(tc.tool, tc.args, tc.finish))
					path, body := protocolFixToolRequest(protocol, stream, tc.strict, tc.choice)
					w := protocolFixRequest(t, h, path, body)
					if *calls != 1 {
						t.Fatalf("upstream calls=%d want=1", *calls)
					}
					if got := strings.Contains(w.Body.String(), `"fixture-call"`); got != tc.delivered {
						t.Fatalf("tool delivered=%v want=%v: %s", got, tc.delivered, w.Body.String())
					}
					if tc.failed {
						if !strings.Contains(w.Body.String(), `"error"`) || (!stream && w.Code != http.StatusBadGateway) {
							t.Fatalf("contract failure lost: status=%d body=%s", w.Code, w.Body.String())
						}
					} else {
						if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "violation") {
							t.Fatalf("valid/incomplete outcome failed: status=%d body=%s", w.Code, w.Body.String())
						}
						u := protocolFixUsage(t, protocol, w.Body.String(), stream)
						input, output, cached := intOf(u["prompt_tokens"]), intOf(u["completion_tokens"]), 0
						details, _ := u["prompt_tokens_details"].(map[string]any)
						cached = intOf(details["cached_tokens"])
						switch protocol {
						case "responses":
							input, output = intOf(u["input_tokens"]), intOf(u["output_tokens"])
							details, _ = u["input_tokens_details"].(map[string]any)
							cached = intOf(details["cached_tokens"])
						case "messages":
							cached = intOf(u["cache_read_input_tokens"])
							input, output = intOf(u["input_tokens"])+cached, intOf(u["output_tokens"])
						case "gemini":
							input, output, cached = intOf(u["promptTokenCount"]), intOf(u["candidatesTokenCount"]), intOf(u["cachedContentTokenCount"])
						}
						if input != 7 || output != 2 || cached != 3 {
							t.Fatalf("wire usage changed: input=%d output=%d cached=%d", input, output, cached)
						}
					}
					failed := int64(0)
					if tc.failed {
						failed = 1
					}
					totals := ledger.Snapshot().Totals
					if totals.Requests != 1 || totals.FailedRequests != failed || totals.PromptTokens != 7 || totals.CompletionTokens != 2 || totals.CachedTokens != 3 {
						t.Fatalf("accounting changed: requests=%d failed=%d input=%d output=%d cached=%d", totals.Requests, totals.FailedRequests, totals.PromptTokens, totals.CompletionTokens, totals.CachedTokens)
					}
					page, err := history.List(requestlog.Query{})
					if err != nil || page.Total != 1 {
						t.Fatal("request history missing")
					}
					record, err := history.Get(page.Items[0].RequestID)
					if err != nil || len(record.Attempts) != 1 {
						t.Fatal("attempt history missing")
					}
					if tc.failed && (record.Status == requestlog.StatusSuccess || record.Attempts[0].Status == requestlog.StatusSuccess) {
						t.Fatal("contract failure recorded as success")
					}
				})
			}
		}
	}
}
