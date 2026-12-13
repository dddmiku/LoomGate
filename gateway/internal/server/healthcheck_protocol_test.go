package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/jsonutil"
	"workbuddy2api/internal/upstream"
	"workbuddy2api/internal/upstream/trae"
)

// Assemble the public stream, preserving arbitrary JSON tool inputs and numbers.
func protocolFixMessagesContent(t *testing.T, body string) []any {
	t.Helper()
	content := []any{}
	arguments := map[int]string{}
	stopped := 0
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event map[string]any
		if err := jsonutil.Decode([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
			t.Fatal(err)
		}
		index, _ := upstream.UsageCount(event["index"])
		switch event["type"] {
		case "content_block_start":
			if index != len(content) {
				t.Fatal("nonsequential content index")
			}
			content = append(content, event["content_block"])
		case "content_block_delta":
			delta := event["delta"].(map[string]any)
			if delta["type"] == "input_json_delta" {
				arguments[index] += stringField(delta, "partial_json")
			} else if delta["type"] == "text_delta" {
				block := content[index].(map[string]any)
				block["text"] = stringField(block, "text") + stringField(delta, "text")
			}
		case "content_block_stop":
			block := content[index].(map[string]any)
			if block["type"] == "tool_use" {
				var input any
				if err := jsonutil.Decode([]byte(arguments[index]), &input); err != nil {
					t.Fatal(err)
				}
				block["input"] = input
			}
		case "message_stop":
			stopped++
		case "error":
			t.Fatalf("unexpected error event: %s", line)
		}
	}
	if stopped != 1 {
		t.Fatalf("message terminal count=%d", stopped)
	}
	return content
}

func TestProtocolFixMessagesToolInputRoundTrip(t *testing.T) {
	for _, args := range []string{`{}`, `[1,2,3]`, `[9007199254740993,{"nested":[true,"x"]}]`, `[]`, `42`, `false`, `"value"`, `""`} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("args=%s/stream=%v", args, stream), func(t *testing.T) {
				h, outbound, calls, _ := messagesFixture(t, protocolFixFrames("lookup", args, "tool_calls"))
				tools := []any{map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}}
				input := map[string]any{"role": "user", "content": "lookup"}
				first := protocolFixRequest(t, h, "/v1/messages", map[string]any{"model": "cn:fixture", "stream": stream, "max_tokens": 64, "messages": []any{input}, "tools": tools})
				if first.Code != http.StatusOK {
					t.Fatalf("first turn failed: %s", first.Body.String())
				}
				var content any
				if stream {
					content = protocolFixMessagesContent(t, first.Body.String())
				} else {
					var response map[string]any
					if err := jsonutil.Decode(first.Body.Bytes(), &response); err != nil {
						t.Fatal(err)
					}
					content = response["content"]
				}
				second := protocolFixRequest(t, h, "/v1/messages", map[string]any{"model": "cn:fixture", "max_tokens": 64, "tools": tools, "messages": []any{
					input,
					map[string]any{"role": "assistant", "content": content},
					map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "fixture-call", "content": "done"}}},
				}})
				if second.Code != http.StatusOK || *calls != 2 {
					t.Fatalf("tool history failed: status=%d calls=%d body=%s", second.Code, *calls, second.Body.String())
				}
				found := false
				for _, raw := range responseArray((*outbound)["messages"]) {
					message := raw.(map[string]any)
					for _, rawCall := range responseArray(message["tool_calls"]) {
						call := rawCall.(map[string]any)
						function := call["function"].(map[string]any)
						if call["id"] == "fixture-call" {
							found = true
							if function["arguments"] != args {
								t.Fatalf("tool arguments changed: got=%s want=%s", function["arguments"], args)
							}
						}
					}
				}
				if !found {
					t.Fatal("tool history disappeared upstream")
				}
			})
		}
	}
}

func TestProtocolFixMessagesInvalidHistoryStillStopsBeforeUpstream(t *testing.T) {
	for _, mode := range []string{"missing-input", "null-input", "duplicate-call", "unpaired-call"} {
		t.Run(mode, func(t *testing.T) {
			h, _, calls, _ := messagesFixture(t, sseOK)
			call := map[string]any{"type": "tool_use", "id": "one", "name": "lookup", "input": []any{1, 2}}
			blocks := []any{call}
			switch mode {
			case "missing-input":
				delete(call, "input")
			case "null-input":
				call["input"] = nil
			case "duplicate-call":
				blocks = append(blocks, call)
			}
			messages := []any{map[string]any{"role": "assistant", "content": blocks}}
			if mode != "unpaired-call" {
				messages = append(messages, map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "one", "content": "done"}}})
			}
			w := protocolFixRequest(t, h, "/v1/messages", map[string]any{"model": "cn:fixture", "max_tokens": 64, "messages": messages})
			if w.Code != http.StatusBadRequest || *calls != 0 {
				t.Fatalf("invalid history reached upstream: status=%d calls=%d", w.Code, *calls)
			}
		})
	}
}

func TestProtocolFixGeminiTraeRepeatedCallRoundTrip(t *testing.T) {
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}}
	fixture, _ := json.Marshal(map[string]any{"response": `<opencode_tool_call>{"name":"lookup","input":{}}</opencode_tool_call>`})
	source := "event: output\ndata: " + string(fixture) + "\n\nevent: done\ndata: {}\n\n"
	frames := make([]string, 2)
	for i := range frames {
		reader := trae.TranslateStreamWithTools(io.NopCloser(strings.NewReader(source)), "fixture", tools)
		raw, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		frames[i] = string(raw)
	}
	calls := 0
	h := NewHandler(Config{APIKey: "fixture-key", Pool: testPoolWith(&auth.Auth{UID: "protocol-replay", AccessToken: "fixture", ExpiresAt: 9999999999}), Upstream: newFakeUpstream(t, func(string) (int, string, bool) {
		calls++
		if calls <= 2 {
			return http.StatusOK, frames[calls-1], true
		}
		return http.StatusOK, sseOK, true
	})})
	contents := []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "lookup"}}}}
	declarations := []any{map[string]any{"functionDeclarations": []any{map[string]any{"name": "lookup"}}}}
	firstID := ""
	for turn := 1; turn <= 3; turn++ {
		w := protocolFixRequest(t, h, "/v1beta/models/cn:fixture:generateContent", map[string]any{"contents": contents, "tools": declarations})
		if w.Code != http.StatusOK || calls != turn {
			t.Fatalf("turn=%d status=%d upstream_calls=%d body=%s", turn, w.Code, calls, w.Body.String())
		}
		if turn == 3 {
			break
		}
		var response map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		candidate := response["candidates"].([]any)[0].(map[string]any)
		content := candidate["content"].(map[string]any)
		call := content["parts"].([]any)[0].(map[string]any)["functionCall"].(map[string]any)
		id := stringField(call, "id")
		if turn == 1 {
			firstID = id
		} else if id == "" || id != firstID {
			t.Fatal("fixture did not exercise independent turns sharing one tool ID")
		}
		contents = append(contents, content, map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{"id": id, "name": "lookup", "response": map[string]any{"ok": true}}}}})
	}
}

func protocolFixGeminiCall(id, name string) map[string]any {
	call := map[string]any{"name": name, "args": map[string]any{}}
	if id != "" {
		call["id"] = id
	}
	return map[string]any{"functionCall": call}
}

func protocolFixGeminiResult(id, name string) map[string]any {
	result := map[string]any{"name": name, "response": map[string]any{"ok": true}}
	if id != "" {
		result["id"] = id
	}
	return map[string]any{"functionResponse": result}
}

func protocolFixGeminiTurn(role string, parts ...any) map[string]any {
	return map[string]any{"role": role, "parts": parts}
}

func TestProtocolFixGeminiPairsMultipleResultsBeforeIDReuse(t *testing.T) {
	for _, explicitResults := range []bool{false, true} {
		for _, splitResults := range []bool{false, true} {
			t.Run(fmt.Sprintf("explicit=%v/split=%v", explicitResults, splitResults), func(t *testing.T) {
				contents := []any{protocolFixGeminiTurn("user", map[string]any{"text": "lookup"})}
				for turn := 0; turn < 2; turn++ {
					contents = append(contents, protocolFixGeminiTurn("model", protocolFixGeminiCall("one", "lookup"), protocolFixGeminiCall("two", "lookup")))
					first, second := "", ""
					if explicitResults {
						first, second = "two", "one" // results may arrive out of order
					}
					if splitResults {
						contents = append(contents, protocolFixGeminiTurn("user", protocolFixGeminiResult(first, "lookup")), protocolFixGeminiTurn("user", protocolFixGeminiResult(second, "lookup")))
					} else {
						contents = append(contents, protocolFixGeminiTurn("user", protocolFixGeminiResult(first, "lookup"), protocolFixGeminiResult(second, "lookup")))
					}
				}
				messages, err := geminiHistory(contents, nil)
				if err != nil {
					t.Fatal(err)
				}
				pending := map[string]bool{}
				count := 0
				for _, raw := range messages {
					m := raw.(map[string]any)
					for _, rawCall := range responseArray(m["tool_calls"]) {
						pending[stringField(rawCall.(map[string]any), "id")] = true
					}
					if m["role"] == "tool" {
						id := stringField(m, "tool_call_id")
						if !pending[id] {
							t.Fatal("result paired with the wrong turn")
						}
						delete(pending, id)
						count++
					}
				}
				if count != 4 || len(pending) != 0 {
					t.Fatal("tool results were lost")
				}
			})
		}
	}
}

func TestProtocolFixGeminiRejectsAmbiguousIDReuse(t *testing.T) {
	one := protocolFixGeminiCall("one", "lookup")
	two := protocolFixGeminiCall("two", "lookup")
	result := protocolFixGeminiResult("one", "lookup")
	for name, contents := range map[string][]any{
		"same-turn":        {protocolFixGeminiTurn("model", one, one), protocolFixGeminiTurn("user", result)},
		"unpaired":         {protocolFixGeminiTurn("model", one), protocolFixGeminiTurn("model", one), protocolFixGeminiTurn("user", result)},
		"partly-paired":    {protocolFixGeminiTurn("model", one, two), protocolFixGeminiTurn("user", result), protocolFixGeminiTurn("model", one), protocolFixGeminiTurn("user", result, protocolFixGeminiResult("two", "lookup"))},
		"duplicate-result": {protocolFixGeminiTurn("model", one), protocolFixGeminiTurn("user", result, result)},
		"wrong-name":       {protocolFixGeminiTurn("model", one), protocolFixGeminiTurn("user", protocolFixGeminiResult("one", "other"))},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, calls, _ := messagesFixture(t, sseOK)
			w := protocolFixRequest(t, h, "/v1beta/models/cn:fixture:generateContent", map[string]any{"contents": contents})
			if w.Code != http.StatusBadRequest || *calls != 0 {
				t.Fatalf("ambiguous history reached upstream: status=%d calls=%d", w.Code, *calls)
			}
		})
	}
}

func TestProtocolFixGeminiReuseRetainsTotalCallLimit(t *testing.T) {
	contents := []any{}
	for count := 0; count < 1024; count++ {
		contents = append(contents, protocolFixGeminiTurn("model", protocolFixGeminiCall("one", "lookup")), protocolFixGeminiTurn("user", protocolFixGeminiResult("one", "lookup")))
	}
	if _, err := geminiHistory(contents, nil); err != nil {
		t.Fatalf("at-limit paired history failed: %v", err)
	}
	contents = append(contents, protocolFixGeminiTurn("model", protocolFixGeminiCall("one", "lookup")), protocolFixGeminiTurn("user", protocolFixGeminiResult("one", "lookup")))
	if _, err := geminiHistory(contents, nil); err == nil {
		t.Fatal("ID reuse bypassed the total call limit")
	}
}
