// ═══ 更新日志 ═══
// 2026-12-10：新增。残留的 uncertain 记录会把任务永久钉死：
// runTask 在 Inspect 之后只要看到 uncertain 就无条件返回 StatusUncertain，
// 根本不会走到 Execute。生产账号 07936b1e 就是这样——预检明说「官方签到可用」
// （= 今天还没签，上次提交显然没生效），却每次 2 秒返回「结果未知」。
//
// 修法：Inspect 的权威读回是 ready 时，说明上一次提交没有生效，清掉 uncertain
// 重新执行；只有 blocked/skipped 这类「本轮做不了」才继续保持 uncertain。
package taskengine

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// uncertainFixture 让 Inspect 返回 ready，并记录 Execute 被调用的次数。
type uncertainFixture struct {
	inspectPhase string
	executes     atomic.Int32
}

func (f *uncertainFixture) Definition() Definition {
	return Definition{ProviderID: "synthetic", Key: "reward", PeriodKey: "period", SideEffect: true}
}
func (f *uncertainFixture) Discover(context.Context, Scope) ([]Task, error) {
	return []Task{{Definition: f.Definition(), Target: Target{AccountID: "account"}}}, nil
}
func (f *uncertainFixture) Inspect(context.Context, Task) (Observation, error) {
	return Observation{Phase: f.inspectPhase}, nil
}
func (f *uncertainFixture) Execute(_ context.Context, t Task) (Observation, error) {
	f.executes.Add(1)
	// 第一次提交后拿不到回执：留下 uncertain，模拟生产里的「结果未知」。
	return UnknownAction(t, StageExecute, Observation{Phase: "pending"}), nil
}
func (f *uncertainFixture) Verify(context.Context, Task) (Observation, error) {
	return Observation{Phase: "done"}, nil
}
func (f *uncertainFixture) Claim(context.Context, Task) (Observation, error) {
	return Observation{Phase: "claimable"}, nil
}

func TestStaleUncertainIsClearedWhenInspectSaysReady(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	f := &uncertainFixture{inspectPhase: "ready"}
	e, err := Open(Options{Path: path, PollMin: time.Millisecond, PollMax: time.Millisecond, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err = e.Register("synthetic", f); err != nil {
		t.Fatal(err)
	}
	// 造一条残留的 uncertain 记录：这正是生产里的状态。
	key := taskKey(Task{Definition: f.Definition(), Target: Target{AccountID: "account"}})
	e.mu.Lock()
	if err = e.commit(func(s *persisted) {
		s.Uncertain[key] = StageExecute
		// 必须带时间戳：没有时间戳的旧数据按 fail-closed 处理，永不自愈。
		if s.UncertainAt == nil {
			s.UncertainAt = map[string]time.Time{}
		}
		s.UncertainAt[key] = time.Now().Add(-time.Hour)
	}); err != nil {
		e.mu.Unlock()
		t.Fatal(err)
	}
	e.mu.Unlock()

	r, err := e.Submit(Request{ProviderID: "synthetic", TaskKey: "reward", AccountIDs: []string{"account"}})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, run := range e.Runs() {
			if run.ID == r.ID && run.FinishedAt != nil {
				// 关键断言：Inspect 说 ready，就必须真的执行一次。
				if got := f.executes.Load(); got == 0 {
					t.Fatalf("残留 uncertain 把任务钉死了：Inspect 返回 ready 却没有 Execute（run status=%v）", run.Status)
				}
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("run not finished")
}

func TestUncertainIsKeptWhenInspectSaysBlocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	f := &uncertainFixture{inspectPhase: "blocked"}
	e, err := Open(Options{Path: path, PollMin: time.Millisecond, PollMax: time.Millisecond, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err = e.Register("synthetic", f); err != nil {
		t.Fatal(err)
	}
	key := taskKey(Task{Definition: f.Definition(), Target: Target{AccountID: "account"}})
	e.mu.Lock()
	if err = e.commit(func(s *persisted) {
		s.Uncertain[key] = StageExecute
		// 必须带时间戳：没有时间戳的旧数据按 fail-closed 处理，永不自愈。
		if s.UncertainAt == nil {
			s.UncertainAt = map[string]time.Time{}
		}
		s.UncertainAt[key] = time.Now().Add(-time.Hour)
	}); err != nil {
		e.mu.Unlock()
		t.Fatal(err)
	}
	e.mu.Unlock()

	r, err := e.Submit(Request{ProviderID: "synthetic", TaskKey: "reward", AccountIDs: []string{"account"}})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, run := range e.Runs() {
			if run.ID == r.ID && run.FinishedAt != nil {
				// blocked 表示「本轮做不了」，不能清掉 uncertain——那会让一次
				// 结果未知的写操作被遗忘，下次可能重复提交。
				if got := f.executes.Load(); got != 0 {
					t.Fatalf("blocked 不应触发执行，实际执行了 %d 次", got)
				}
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("run not finished")
}
