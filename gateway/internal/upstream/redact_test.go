package upstream

import (
	"strings"
	"testing"
)

// RedactUpstreamDetail 只抹掉凭据形态，保留其余原文（错误分类依赖 msg 正文）。
func TestRedactUpstreamDetailMasksCredentials(t *testing.T) {
	cases := []struct{ in, mustHide, mustKeep string }{
		{`{"error":{"message":"bad token Bearer abcdef1234567890"}}`, "abcdef1234567890", "bad token"},
		{`upstream said: sk-proj-ABCDEFGHIJ123456`, "sk-proj-ABCDEFGHIJ123456", "upstream said"},
		{`{"access_token":"tok_verylongsecretvalue","code":12153}`, "tok_verylongsecretvalue", "12153"},
		{`{"refresh_token":"refresh_abcdef123","error":"session dead"}`, "refresh_abcdef123", "session dead"},
	}
	for _, c := range cases {
		got := RedactUpstreamDetail(c.in)
		if strings.Contains(got, c.mustHide) {
			t.Errorf("secret %q leaked: %q", c.mustHide, got)
		}
		if !strings.Contains(got, c.mustKeep) {
			t.Errorf("non-secret %q dropped: %q", c.mustKeep, got)
		}
	}
}

func TestRedactUpstreamDetailLeavesPlainTextAlone(t *testing.T) {
	in := `{"code":11140,"msg":"内容未通过安全审核","requestId":"req_ABC"}`
	if got := RedactUpstreamDetail(in); got != in {
		t.Errorf("plain error body should be unchanged, got %q", got)
	}
	if got := RedactUpstreamDetail(""); got != "" {
		t.Errorf("empty should stay empty, got %q", got)
	}
}
