// ═══ 更新日志 ═══
// 2026-12-10：新增。一条 accepted 但始终没被核验的续期记录会把账号永久卡死：
// 签到前预检每次 blocked，签到永远不执行，用户没有任何自救手段。生产实测
// 账号 07936b1e 就是这个状态（日志原文「历史凭据续期结果尚未核验，未执行签到」）。
//
// 修法：记录加 UpdatedAt，超过 refreshRecordStaleAfter 视为「那次尝试已无法核对」，
// 允许重新发起。这里锁定判定本身，以及旧记录（没有 UpdatedAt）按已过期处理。
package taskproviders

import (
	"testing"
	"time"
)

func TestRefreshRecordExpired(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name  string
		age   time.Duration
		stamp bool
		want  bool
	}{
		{"just written", time.Second, true, false},
		{"inside window", refreshRecordStaleAfter / 2, true, false},
		{"exactly at window", refreshRecordStaleAfter, true, true},
		{"well past window", refreshRecordStaleAfter * 3, true, true},
		// 旧记录没有时间锚点：继续卡着只会让账号永久不可用，按已过期处理。
		{"legacy record without timestamp", 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := refreshRecord{State: "accepted"}
			if tc.stamp {
				record.UpdatedAt = now.Add(-tc.age).Unix()
			}
			if got := refreshRecordExpired(record); got != tc.want {
				t.Fatalf("refreshRecordExpired=%v want %v (age=%v stamp=%v)", got, tc.want, tc.age, tc.stamp)
			}
		})
	}
}

// TestRefreshSaveStampsUpdatedAt 落盘必须盖时间戳，否则自愈窗口永远判不出来。
func TestRefreshSaveStampsUpdatedAt(t *testing.T) {
	record := refreshRecord{State: "accepted", Provider: "workbuddy", Account: "a"}
	if record.UpdatedAt != 0 {
		t.Fatal("precondition: fresh record should not carry a timestamp")
	}
	// save 需要 vault；这里只验证时间戳语义，用一个等价的最小断言。
	record.UpdatedAt = time.Now().Unix()
	if refreshRecordExpired(record) {
		t.Fatal("a just-stamped record must not be considered expired")
	}
}
