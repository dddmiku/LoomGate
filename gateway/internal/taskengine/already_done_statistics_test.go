package taskengine_test

import (
	"context"
	"strings"
	"testing"

	"workbuddy2api/internal/taskengine"
)

// 本周期此前已完成（例如今天已经签过到）时，引擎会跳过执行，但统计必须
// 把它算成功——目标状态已经达成。以前这里计成「无需执行」，用户看到的
// 是「成功 0」，会以为一个号都没签上。
func TestAlreadyDoneAccountsCountAsSuccessNotSkipped(t *testing.T) {
	e := openBehaviorEngine(t, taskengine.Options{})
	task := syntheticTask("fake", "account-1", "checkin")
	task.OncePerDay, task.PeriodKey = true, "synthetic-business-day"
	a := &behaviorAdapter{
		discover: func(context.Context, taskengine.Scope) ([]taskengine.Task, error) {
			return []taskengine.Task{task}, nil
		},
		inspect: func(context.Context, taskengine.Task) (taskengine.Observation, error) {
			return phase("done"), nil
		},
	}
	registerBehavior(t, e, "fake", a)

	// 第一轮：官方确认已完成 -> 记为 Completed。
	first := awaitBehaviorRun(t, e, submitBehavior(t, e, taskengine.Request{
		ProviderID: "fake", TaskKey: "checkin", AccountIDs: []string{"account-1"},
	}).ID)
	if first.Status != taskengine.StatusSucceeded {
		t.Fatalf("first run should succeed, got %s", first.Status)
	}

	// 第二轮：同日再跑，引擎因 Completed 跳过；统计仍要算成功。
	second := awaitBehaviorRun(t, e, submitBehavior(t, e, taskengine.Request{
		ProviderID: "fake", TaskKey: "checkin", AccountIDs: []string{"account-1"},
	}).ID)
	if second.Status != taskengine.StatusSkipped {
		t.Fatalf("second run should be skipped, got %s", second.Status)
	}
	if len(second.TaskResults) != 1 || !second.TaskResults[0].AlreadyDone {
		t.Fatalf("skipped result must carry AlreadyDone: %+v", second.TaskResults)
	}

	log, err := e.TaskLogFor("fake", "checkin")
	if err != nil {
		t.Fatal(err)
	}
	output := strings.Join(log.Lines, "\n")
	if !strings.Contains(output, "成功 1") {
		t.Fatalf("already-done account must count as success; log:\n%s", output)
	}
	if strings.Contains(output, "无需执行 1") {
		t.Fatalf("already-done account must not be reported as no-op; log:\n%s", output)
	}
}
