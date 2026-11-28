package taskproviders

import (
	"context"
	"errors"
	"time"

	"workbuddy2api/internal/accountvault"
	"workbuddy2api/internal/providers/autoclaw"
	"workbuddy2api/internal/taskengine"
)

const AutoClawWeeklyKey = "weekly-credits"

type AutoClawWeeklyAPI interface {
	WeeklyCredits(context.Context, string, string) (autoclaw.WeeklyReceipt, error)
	ActivateWeekly(context.Context, string, string) error
}

type AutoClawWeekly struct {
	Vault  *accountvault.Vault
	Client AutoClawWeeklyAPI
	Now    func() time.Time
}

func AutoClawWeeklySchedule() taskengine.Schedule {
	return taskengine.Schedule{ID: "autoclaw-weekly-credits", ProviderID: "autoclaw", TaskKey: AutoClawWeeklyKey, Hours: []int{0}, Minute: 5, Weekdays: []int{1}, Timezone: "Asia/Shanghai", AccountIDs: []string{}, OncePerDay: true}
}

func (a *AutoClawWeekly) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}
func (a *AutoClawWeekly) resolve(public string) (string, error) {
	rows, err := a.Vault.List()
	if err != nil {
		return "", err
	}
	source := autoclaw.Source{Vault: a.Vault}
	for _, row := range rows {
		if row.Provider == "autoclaw" && row.Enabled && source.PublicAccountID(row.ID) == public {
			return row.ID, nil
		}
	}
	return "", errors.New("autoclaw_account_unavailable")
}
func (a *AutoClawWeekly) Discover(ctx context.Context, scope taskengine.Scope) ([]taskengine.Task, error) {
	if a.Vault == nil || a.Client == nil {
		return nil, errors.New("autoclaw_activity_unavailable")
	}
	rows, err := a.Vault.List()
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, id := range scope.AccountIDs {
		wanted[id] = true
	}
	out := []taskengine.Task{}
	source := autoclaw.Source{Vault: a.Vault}
	for _, row := range rows {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if row.Provider != "autoclaw" || !row.Enabled {
			continue
		}
		id := source.PublicAccountID(row.ID)
		if len(wanted) > 0 && !wanted[id] {
			continue
		}
		// OncePerDay is the engine's persisted PeriodKey gate. Here its
		// provider-supplied business period is a whole Shanghai week.
		out = append(out, taskengine.Task{Definition: taskengine.Definition{Key: AutoClawWeeklyKey, ProviderID: "autoclaw", Name: "每周活跃积分", Description: "每周按账号去重，触发官方正常活跃流程，并以本周奖励账本核验到账。", Stages: []taskengine.Stage{taskengine.StageInspect, taskengine.StageExecute, taskengine.StageVerify}, OncePerDay: true, PeriodKey: autoclaw.ActivityWeek(a.now()), SideEffect: true, MaxAttempts: 1}, Target: taskengine.Target{AccountID: id}})
	}
	return out, nil
}
func (a *AutoClawWeekly) DiscoverCatalog(ctx context.Context, s taskengine.Scope, key string) (taskengine.Catalog, error) {
	if !taskengine.TaskKeyMatches(key, AutoClawWeeklyKey) {
		return taskengine.Catalog{Tasks: []taskengine.Task{}, Issues: []taskengine.DiscoveryIssue{}}, nil
	}
	rows, err := a.Discover(ctx, s)
	return taskengine.Catalog{Tasks: rows, Issues: []taskengine.DiscoveryIssue{}}, err
}
func (a *AutoClawWeekly) Inspect(ctx context.Context, t taskengine.Task) (taskengine.Observation, error) {
	id, err := a.resolve(t.AccountID)
	if err != nil {
		return taskengine.Observation{Phase: "blocked"}, err
	}
	r, err := a.Client.WeeklyCredits(ctx, id, t.PeriodKey)
	if err != nil {
		var failure *autoclaw.ActivityError
		if !t.PendingVerification && t.PeriodKey == autoclaw.ActivityWeek(a.now()) && errors.As(err, &failure) && failure.Kind == "authentication_required" {
			return taskengine.Observation{Phase: "ready", Summary: "读取账本需要续期；执行阶段先续期并核验，未核验前不提交活跃请求。"}, nil
		}
		return taskengine.Observation{Phase: "blocked", Summary: "官方周积分账本尚未读取成功，本次不提交。"}, err
	}
	if r.Found {
		return taskengine.Observation{Phase: "done", Current: r.Amount, Summary: r.Summary()}, nil
	}
	if t.PeriodKey != autoclaw.ActivityWeek(a.now()) {
		return taskengine.Observation{Phase: "manual", Summary: "旧周期未找到到账记录，需人工核验；不补发旧周期请求。"}, nil
	}
	return taskengine.Observation{Phase: "ready", Summary: "本周尚未发现活跃奖励到账记录。"}, nil
}
func (a *AutoClawWeekly) Execute(ctx context.Context, t taskengine.Task) (taskengine.Observation, error) {
	o, err := a.Inspect(ctx, t)
	if err != nil || o.Phase != "ready" {
		return taskengine.NotSubmitted(t, taskengine.StageExecute, o), err
	}
	id, err := a.resolve(t.AccountID)
	if err != nil {
		return taskengine.NotSubmitted(t, taskengine.StageExecute, o), err
	}
	_ = taskengine.Output(ctx, "正在触发本周正常活跃流程，结果以官方账本为准。")
	err = a.Client.ActivateWeekly(ctx, id, t.PeriodKey)
	if err != nil {
		var e *autoclaw.ActivityError
		if errors.As(err, &e) && e.Kind == "authentication_required" {
			return taskengine.Rejected(t, taskengine.StageExecute, e.Code, taskengine.Observation{Phase: "manual", Summary: "活动身份会话不可用，请重新登录此 AutoClaw 账号。"}), err
		}
		if errors.As(err, &e) && !e.Submitted {
			return taskengine.NotSubmitted(t, taskengine.StageExecute, taskengine.Observation{Phase: "blocked"}), err
		}
		return taskengine.UnknownAction(t, taskengine.StageExecute, taskengine.Observation{Phase: "pending", Summary: "本次结果未确认，保留核验状态，不自动重复提交。"}), err
	}
	return taskengine.Accepted(t, taskengine.StageExecute, taskengine.Observation{Phase: "pending", Summary: "活跃接口已确认，正在核验本周奖励账本。"}), nil
}
func (a *AutoClawWeekly) Claim(_ context.Context, t taskengine.Task) (taskengine.Observation, error) {
	return taskengine.NotSubmitted(t, taskengine.StageClaim, taskengine.Observation{Phase: "manual"}), nil
}
func (a *AutoClawWeekly) Verify(ctx context.Context, t taskengine.Task) (taskengine.Observation, error) {
	o, err := a.Inspect(ctx, t)
	if err == nil && o.Phase == "ready" {
		o.Phase = "pending"
		o.Summary = "尚未查到本周奖励到账，不把接口成功当成积分已发放。"
	}
	return o, err
}
