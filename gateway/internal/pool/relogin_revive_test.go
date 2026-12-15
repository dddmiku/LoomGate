package pool

import (
	"path/filepath"
	"testing"

	"workbuddy2api/internal/auth"
)

// reloginAuth 构造「重登后」的完整凭据；base 决定旧凭证，access 决定新凭证。
func reloginAuth(uid, access string) *auth.Auth {
	return &auth.Auth{UID: uid, AccessToken: access, RefreshToken: "rt-" + access, Domain: "www.codebuddy.cn"}
}

// TestReloginRevivesDisabledAccount 重登换入不同凭据 → 解除池级停用（12153）。
func TestReloginRevivesDisabledAccount(t *testing.T) {
	p := New("")
	p.Add(reloginAuth("u1", "old-at"))
	p.Disable("u1", sessionDeadReason)
	if st, _ := p.Status("u1"); !st.Disabled {
		t.Fatal("precondition: 应已禁用")
	}
	p.Add(reloginAuth("u1", "new-at"))
	st, ok := p.Status("u1")
	if !ok {
		t.Fatal("no status")
	}
	if st.Disabled {
		t.Fatalf("重登后应解除停用: %+v", st)
	}
	if st.Reason != "" {
		t.Errorf("reason=%q want 空", st.Reason)
	}
	if got := p.Pick(""); got == nil || got.UID != "u1" {
		t.Fatalf("重登后账号应回到池子, got %+v", got)
	}
}

// TestReloginClearsFaultCounters 重登同时清零连续失败计数，避免刚复活就因旧计数再次停用。
func TestReloginClearsFaultCounters(t *testing.T) {
	p := New("")
	p.Add(reloginAuth("u1", "old-at"))
	p.NoteSessionDead("u1")
	p.NoteSessionDead("u1")
	p.Disable("u1", sessionDeadReason)
	p.mu.Lock()
	e := p.byUID["u1"]
	e.accountFaultFails, e.reviewFails = 1, 2
	p.mu.Unlock()

	p.Add(reloginAuth("u1", "new-at"))
	p.mu.RLock()
	defer p.mu.RUnlock()
	e = p.byUID["u1"]
	if e.sessionDeadFails != 0 || e.accountFaultFails != 0 || e.reviewFails != 0 {
		t.Fatalf("重登后计数应清零: sessionDead=%d accountFault=%d review=%d",
			e.sessionDeadFails, e.accountFaultFails, e.reviewFails)
	}
}

// TestReloginReviveClearsSessionAndAccountFault 12153 与 11140 账号级故障都在重登时
// 解除：旧凭据已经失效/被上游拒绝，新凭据是另一个可用性前提。
func TestReloginReviveClearsSessionAndAccountFault(t *testing.T) {
	for _, reason := range []string{sessionDeadReason, accountFaultReason} {
		p := New("")
		p.Add(reloginAuth("u1", "old-at"))
		p.Disable("u1", reason)
		p.Add(reloginAuth("u1", "new-at"))
		if st, _ := p.Status("u1"); st.Disabled {
			t.Errorf("reason=%q 重登后仍 disabled", reason)
		}
	}
}

// TestReloginReviveKeepsReviewDisabled 内容审核标记**不**在重登时解除：该号的令牌
// 本来就是好的，重登不证明上游标记已解除（与 keepalive 跳过同类号的判断同源）。
// 它仍走显式 /accounts/revive；否则会形成「重登 → 立刻再被拒 → 再停用」的循环。
func TestReloginReviveKeepsReviewDisabled(t *testing.T) {
	p := New("")
	p.Add(reloginAuth("u1", "old-at"))
	p.Disable("u1", reviewFailReason)
	p.Add(reloginAuth("u1", "new-at"))
	st, ok := p.Status("u1")
	if !ok {
		t.Fatal("no status")
	}
	if !st.Disabled || st.Reason != reviewFailReason {
		t.Fatalf("review 停用不应被重登解除: %+v", st)
	}
}

// TestReloginReviveNeedsDifferentCredentials 同凭据重载（保活刷新落盘后 reload、
// 同一文件再次扫描）不得解除停用，否则停用状态会被普通 reload 抹掉。
func TestReloginReviveNeedsDifferentCredentials(t *testing.T) {
	p := New("")
	p.Add(reloginAuth("u1", "same-at"))
	p.Disable("u1", sessionDeadReason)
	p.Add(reloginAuth("u1", "same-at"))
	if st, _ := p.Status("u1"); !st.Disabled {
		t.Fatalf("同凭据重载不应解除停用: %+v", st)
	}
}

// TestReloginReviveRequiresKnownOldCredential 启动路径：state.json 恢复的停用条目
// 带 placeholder 凭证（空 token），随后 SyncToDir 换入真实凭证——这不是重登，
// 落盘的停用必须保留，否则每次重启都会把全部停用账号放回池子。
func TestReloginReviveRequiresKnownOldCredential(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "state.json")
	p := New(fp)
	p.Add(reloginAuth("u1", "some-at"))
	p.Disable("u1", sessionDeadReason)
	p.Flush()

	p2 := New(fp)
	if st, _ := p2.Status("u1"); !st.Disabled {
		t.Fatal("precondition: 重启应恢复停用")
	}
	// 模拟 main.go 的启动顺序：load() 之后立即 SyncToDir 注入真实凭证。
	p2.SyncToDir([]*auth.Auth{reloginAuth("u1", "some-at")})
	if st, _ := p2.Status("u1"); !st.Disabled {
		t.Fatalf("启动扫描不应把落盘停用清掉: %+v", st)
	}
}

// TestReloginRevivePersists 重登解禁必须落盘，重启后不回退。
func TestReloginRevivePersists(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "state.json")
	p := New(fp)
	p.Add(reloginAuth("u1", "old-at"))
	p.Disable("u1", sessionDeadReason)
	p.SyncToDir([]*auth.Auth{reloginAuth("u1", "new-at")})
	p.Flush()

	p2 := New(fp)
	p2.SyncToDir([]*auth.Auth{reloginAuth("u1", "new-at")})
	st, ok := p2.Status("u1")
	if !ok || st.Disabled || st.Reason != "" {
		t.Fatalf("重登解禁应持久化（disabled=%v reason=%q ok=%v）", st.Disabled, st.Reason, ok)
	}
}

// TestReloginReviveFromSyncToDir SyncToDir 是面板 reload 的实际入口，必须同样解除停用。
func TestReloginReviveFromSyncToDir(t *testing.T) {
	p := New("")
	p.Add(reloginAuth("u1", "old-at"))
	p.Disable("u1", sessionDeadReason)
	p.SyncToDir([]*auth.Auth{reloginAuth("u1", "new-at")})
	if st, _ := p.Status("u1"); st.Disabled {
		t.Fatalf("SyncToDir 换入新凭据应解除停用: %+v", st)
	}
}

// TestReloginReviveOnlySoThatWaitersWake 名额等待者被唤醒：解除停用会减少不可用账号数，
// 等待名额的请求必须立即重判而不是干等到 deadline。
func TestReloginReviveBroadcastsSlotFreed(t *testing.T) {
	p := New("")
	p.Add(reloginAuth("u1", "old-at"))
	p.Disable("u1", sessionDeadReason)
	ch := p.SlotFreed()
	p.Add(reloginAuth("u1", "new-at"))
	select {
	case <-ch:
	default:
		t.Fatal("重登解除停用后应广播名额释放，唤醒等待中的请求")
	}
}
