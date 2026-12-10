// ═══ 更新日志 ═══
// 2026-12-10：新增。上游把工具参数发成 JSON 数组（而不是对象）时，旧实现用
// map[string]any 接收，数组解进 map 必然失败，于是三条交付路径都把「已经吐出去的
// 正常响应」判成契约违规。客户端看到的是 "Connection lost mid-response"。
//
// 生产证据：requests.jsonl 里 4 条 anthropic_messages 契约违规全部是
// finish_reason=tool_calls 且已产出 150–886 token；本地用 "[1,2,3]" 作参数可在
// Anthropic / Responses / Chat 三条路径 100% 复现。
//
// 契约：工具参数必须是**合法 JSON**（对象或数组），不再是「必须是对象」。
// 空串仍按空对象处理（无参数工具，2026-09-30 已有先例）。
package server

import (
	"encoding/json"
	"strings"
)

// validToolArguments 报告上游发来的工具参数是否是网关愿意转发的形状。
//
// 只要求是合法 JSON 文本。历史上这里要求反序列化成 map[string]any，导致
// 数组形状（模型调用「列表型」工具时很常见）被拒；而 JSON 数组同样是模型
// 合法表达参数的方式，Anthropic 的 input_json_delta 与 OpenAI 的 arguments
// 都是「原样字符串透传」，网关没有理由把数组当非法。
func validToolArguments(arguments string) bool {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" {
		return true // 无参数工具：上游发空串，按空对象处理
	}
	var value any
	if json.Unmarshal([]byte(trimmed), &value) != nil {
		return false
	}
	return value != nil
}
