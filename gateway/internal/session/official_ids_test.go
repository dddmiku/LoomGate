package session

import (
	"strings"
	"testing"
)

// 2026-12-19 官方 CLI 抓包：session_id=01a28a3e-c886-7c04-b42d-09cf6bd681dd，
// 即带横线的 UUIDv7；旧实现生成的是 UUIDv4，版本位是可被判定的客户端指纹。
func TestConversationIDForKeyIsHyphenatedUUIDv7(t *testing.T) {
	id := ConversationIDForKey("test-scoped-conversation")
	if len(id) != 36 || strings.Count(id, "-") != 4 {
		t.Fatalf("conversation id = %q want hyphenated UUID", id)
	}
	plain := strings.ReplaceAll(id, "-", "")
	if !IsUUIDv7(plain) {
		t.Fatalf("conversation id = %q is not UUIDv7", id)
	}
}
