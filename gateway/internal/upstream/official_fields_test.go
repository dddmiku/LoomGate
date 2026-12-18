package upstream

import (
	"encoding/json"
	"testing"

	"workbuddy2api/internal/session"
)

func decodeOfficial(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	return obj
}

func officialTestProfile(global bool) officialProfile {
	return (&Client{Presentation: "desktop"}).officialProfileForRealm(global)
}

func officialTestMeta() ChatMeta {
	return ChatMeta{
		ConversationID:        session.NewUUIDv7Hyphenated(),
		ConversationRequestID: session.NewMessageID(),
	}
}

func TestApplyOfficialChatFieldsFillsMissing(t *testing.T) {
	body := []byte(`{"model":"deepseek-v4.1-flash","reasoning_effort":"high","messages":[{"role":"system","content":"s"},{"role":"user","content":"hi"}],"stream":true}`)
	profile := officialTestProfile(true)
	meta := officialTestMeta()
	out := ApplyOfficialChatFields(body, "", 0, profile, meta)
	obj := decodeOfficial(t, out)

	if v, ok := obj["temperature"].(float64); !ok || v != 1 {
		t.Errorf("temperature = %v want 1", obj["temperature"])
	}
	if obj["verbosity"] != "high" {
		t.Errorf("verbosity = %v want high", obj["verbosity"])
	}
	if obj["reasoning_summary"] != "auto" {
		t.Errorf("reasoning_summary = %v want auto", obj["reasoning_summary"])
	}
	if obj["cache_retention"] != "long" {
		t.Errorf("cache_retention = %v want long", obj["cache_retention"])
	}
	for _, key := range []string{"prompt_cache_key", "metadata", "conversation_id", "conversationId", "client_metadata"} {
		if _, ok := obj[key]; ok {
			t.Errorf("official chat 不应发送 %s", key)
		}
	}

	ev, ok := obj["extra_vars"].(map[string]any)
	if !ok {
		t.Fatalf("extra_vars 类型 = %T", obj["extra_vars"])
	}
	if ev["initiator"] != "user" || ev["interactionType"] != "prompt" {
		t.Errorf("尾部 user 的 initiator/interactionType = %v/%v", ev["initiator"], ev["interactionType"])
	}
	hm, ok := ev["harnessMetadata"].(string)
	if !ok {
		t.Fatalf("harnessMetadata 必须是 JSON 字符串，实际 %T", ev["harnessMetadata"])
	}
	var harness map[string]any
	if err := json.Unmarshal([]byte(hm), &harness); err != nil {
		t.Fatalf("harnessMetadata 不是合法 JSON: %v", err)
	}
	if harness["schemaVersion"] != float64(1) || harness["harnessVersion"] != profile.CLIVersion ||
		harness["stepIndex"] != float64(0) || harness["contextWindowId"] == "" {
		t.Errorf("harnessMetadata = %v", harness)
	}
	if agent, _ := harness["agent"].(map[string]any); agent["depth"] != float64(0) {
		t.Errorf("harnessMetadata.agent = %v", harness["agent"])
	}

	ge, ok := ev["growthEvent"].(string)
	if !ok {
		t.Fatalf("growthEvent 必须是 string，实际 %T", ev["growthEvent"])
	}
	var arr []map[string]any
	if err := json.Unmarshal([]byte(ge), &arr); err != nil {
		t.Fatalf("growthEvent 不是可解析的 JSON 数组字符串: %v (%q)", err, ge)
	}
	if len(arr) != 1 || arr[0]["eventCode"] != "chat_request_send" || arr[0]["id"] != meta.ConversationID {
		t.Errorf("growthEvent 内容 = %v", arr)
	}
	extra := arr[0]["extra"].(map[string]any)
	if extra["requestModelId"] != "deepseek-v4.1-flash" || extra["mode"] != "craft" {
		t.Errorf("growthEvent.extra = %v", extra)
	}

	// 当前 user 消息带 agent / conversationRequestId，且与头族使用同一个 ID。
	messages := obj["messages"].([]any)
	user := messages[1].(map[string]any)
	if user["agent"] != "cli" || user["conversationRequestId"] != meta.ConversationRequestID {
		t.Errorf("user message identity = %v/%v", user["agent"], user["conversationRequestId"])
	}
}

// App 形态对齐 Magpie WorkBuddy 插件：不注入 CLI 抓包专有字段，global 只补
// extra_vars.growthEvent + initiator，CN 不碰 extra_vars。
func TestApplyOfficialChatFieldsAppCompat(t *testing.T) {
	body := []byte(`{"model":"deepseek-v4.1-flash","reasoning_effort":"high","messages":[{"role":"system","content":"s"},{"role":"user","content":"hi"}],"stream":true}`)
	meta := officialTestMeta()
	global := (&Client{}).officialProfileForRealm(true)
	out := ApplyOfficialChatFields(body, "", 0, global, meta)
	obj := decodeOfficial(t, out)
	for _, key := range []string{"temperature", "verbosity", "reasoning_summary", "cache_retention"} {
		if _, ok := obj[key]; ok {
			t.Errorf("App 形态不应补 CLI 字段 %s", key)
		}
	}
	ev, ok := obj["extra_vars"].(map[string]any)
	if !ok {
		t.Fatalf("global App 形态缺少 extra_vars")
	}
	if _, ok := ev["harnessMetadata"]; ok {
		t.Error("App 形态不应发送 harnessMetadata")
	}
	if _, ok := ev["growthEvent"].(string); !ok {
		t.Errorf("global App 形态应补 growthEvent, got %T", ev["growthEvent"])
	}
	if ev["initiator"] != "user" {
		t.Errorf("global App 形态 initiator = %v want user", ev["initiator"])
	}
	msgs := obj["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)
	if _, ok := last["agent"]; ok {
		t.Error("App 形态不应补消息级 agent")
	}
	if _, ok := last["conversationRequestId"]; ok {
		t.Error("App 形态不应补消息级 conversationRequestId")
	}

	cn := (&Client{}).officialProfileForRealm(false)
	cnOut := decodeOfficial(t, ApplyOfficialChatFields(body, "", 0, cn, meta))
	if _, ok := cnOut["extra_vars"]; ok {
		t.Error("CN App 形态不应新增 extra_vars")
	}
}

func TestApplyOfficialChatFieldsKeepsExplicitTopLevelValues(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"temperature":0,"reasoning_effort":"low",` +
		`"verbosity":"low","cache_retention":"short","extra_vars":{"initiator":"system","growthEvent":"stale"}}`)
	profile := officialTestProfile(true)
	meta := officialTestMeta()
	out := ApplyOfficialChatFields(body, "", 0, profile, meta)
	obj := decodeOfficial(t, out)

	if v, ok := obj["temperature"].(float64); !ok || v != 0 {
		t.Errorf("显式 temperature=0 被覆盖成 %v", obj["temperature"])
	}
	if obj["verbosity"] != "low" {
		t.Errorf("显式 verbosity 被覆盖成 %v", obj["verbosity"])
	}
	if obj["cache_retention"] != "short" {
		t.Errorf("显式 cache_retention 被覆盖成 %v", obj["cache_retention"])
	}
	// extra_vars 是重建对象：旧的半成品 initiator/growthEvent 不得保留。
	ev := obj["extra_vars"].(map[string]any)
	if ev["initiator"] != "user" || ev["growthEvent"] == "stale" {
		t.Errorf("extra_vars 未按官方对象重建: %v", ev)
	}
	if _, ok := ev["harnessMetadata"]; !ok {
		t.Error("extra_vars 缺 harnessMetadata")
	}
}

func TestApplyOfficialChatFieldsIdempotent(t *testing.T) {
	body := []byte(`{"model":"m","reasoning_effort":"high","messages":[{"role":"user","content":"hi"}]}`)
	profile := officialTestProfile(true)
	meta := officialTestMeta()
	first := ApplyOfficialChatFields(body, "", 0, profile, meta)
	second := ApplyOfficialChatFields(first, "", 0, profile, meta)
	if string(first) != string(second) {
		t.Fatal("二次调用产生了改动（不幂等）")
	}
}

func TestApplyOfficialChatFieldsBadBody(t *testing.T) {
	profile := officialTestProfile(true)
	meta := officialTestMeta()
	for _, bad := range [][]byte{nil, {}, []byte("not json"), []byte("[]")} {
		out := ApplyOfficialChatFields(bad, "", 0, profile, meta)
		if string(out) != string(bad) {
			t.Errorf("坏 body 被改坏: %q -> %q", bad, out)
		}
	}
}

func TestApplyOfficialChatFieldsStandaloneHasNoHostGrowthEvent(t *testing.T) {
	body := []byte(`{"model":"m","reasoning_effort":"high","messages":[{"role":"user","content":"hi"}]}`)
	p := officialTestProfile(false)
	p.Standalone = true
	p.GrowthEvent = false
	obj := decodeOfficial(t, ApplyOfficialChatFields(body, "", 0, p, officialTestMeta()))
	ev := obj["extra_vars"].(map[string]any)
	if _, ok := ev["growthEvent"]; ok {
		t.Error("独立 CLI 形态不应带桌面宿主的 growthEvent")
	}
	if ev["initiator"] != "user" {
		t.Error("尾部 user 仍应带 initiator")
	}
}

func TestDisplayModelName(t *testing.T) {
	cases := map[string]string{
		"deepseek-v4.1-flash": "DeepSeek-V4.1-Flash",
		"glm-5.2":             "GLM-5.2",
		"hy3":                 "HY3",
		"":                    "",
	}
	for in, want := range cases {
		if got := displayModelName(in); got != want {
			t.Errorf("displayModelName(%q) = %q want %q", in, got, want)
		}
	}
}

// TestRandomUUIDv4Shape 形态必须是 8-4-4-4-12 且版本位为 4。
func TestRandomUUIDv4Shape(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		id := randomUUIDv4()
		if len(id) != 36 {
			t.Fatalf("长度 = %d want 36: %q", len(id), id)
		}
		if id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
			t.Fatalf("分隔位置不对: %q", id)
		}
		if id[14] != '4' {
			t.Fatalf("版本位 = %c want 4: %q", id[14], id)
		}
		if seen[id] {
			t.Fatalf("重复 ID: %q", id)
		}
		seen[id] = true
	}
}

// TestOfficialFieldsInOutboundPipeline 端到端：prepareBody 之后官方字段在，
// 非官方的 prompt_cache_key 被移除。
func TestOfficialFieldsInOutboundPipeline(t *testing.T) {
	c := New()
	c.Presentation = "cli"
	body := []byte(`{"model":"deepseek-v4.1-flash","reasoning_effort":"high","messages":[{"role":"user","content":"hi"}],"stream":true,"prompt_cache_key":"client-key"}`)
	out := c.prepareBody(body, "cn", "uid-12345678", "conv-1")
	obj := decodeOfficial(t, out)
	for _, key := range []string{"temperature", "verbosity", "reasoning_summary", "cache_retention", "extra_vars"} {
		if _, ok := obj[key]; !ok {
			t.Errorf("出站 body 缺 %s", key)
		}
	}
	if _, ok := obj["prompt_cache_key"]; ok {
		t.Error("prompt_cache_key 仍被发往上游")
	}
	ev := obj["extra_vars"].(map[string]any)
	if _, ok := ev["harnessMetadata"].(string); !ok {
		t.Errorf("harnessMetadata 类型 = %T want string", ev["harnessMetadata"])
	}
}
