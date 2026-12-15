package authflow

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// TestPollBackoffCapsAtFourSeconds 前端按 next_poll_at 定时，轮询间隔直接决定
// 用户看到「授权成功」要等多久。原实现 2s→4s→8s→8s...（Polls 为流程全局累计），
// 8 秒一档意味着扫码确认后最坏等 8 秒才被发现。这里锁定上限 4 秒。
func TestPollBackoffCapsAtFourSeconds(t *testing.T) {
	var polls atomic.Int32
	d := &driverStub{step: func(context.Context, Flow, string, Input) (Result, error) {
		polls.Add(1)
		return Result{Status: "waiting_scan", Secret: []byte(`{"x":1}`)}, nil
	}}
	s, _, _, now := testService(t, d)
	view, err := s.Start(context.Background(), Request{Provider: "synthetic", Method: "qr"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		*now = view.NextPollAt // 推进到允许本次轮询的时刻
		view, err = s.Step(context.Background(), view.ID, "poll", Input{})
		if err != nil {
			t.Fatalf("poll %d: %v", i, err)
		}
		if got := view.NextPollAt.Sub(*now); got > 4*time.Second {
			t.Errorf("poll %d: next poll in %v want <= 4s", i, got)
		}
	}
	if polls.Load() != 5 {
		t.Fatalf("driver poll calls=%d want 5", polls.Load())
	}
}
