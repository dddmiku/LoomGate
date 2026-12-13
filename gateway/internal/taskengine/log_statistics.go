package taskengine

import (
	"fmt"
	"sort"
	"strings"
)

// TaskLogStatistics counts accounts, not HTTP calls or successful stage rows.
// Verified means this operation was confirmed; it is not a promise that a
// larger upstream workflow or reward has completed.
type TaskLogStatistics struct {
	Accounts  int `json:"accounts"`
	Verified  int `json:"verified"`
	Failed    int `json:"failed"`
	Manual    int `json:"manual"`
	Uncertain int `json:"uncertain"`
	// UncertainAccounts 是结果未知的账号 ID（按首次出现顺序去重）。
	// 日志要能直接回答「是哪个号」，而不是只给一个计数。
	UncertainAccounts []string           `json:"uncertain_accounts,omitempty"`
	Skipped           int                `json:"skipped"`
	Canceled          int                `json:"canceled"`
	Running           int                `json:"running"`
	Waiting           int                `json:"waiting"`
	Paused            int                `json:"migration_paused,omitempty"`
	NoRecords         int                `json:"no_records"`
	Unclassified      int                `json:"unclassified"`
	ScopeKnown        bool               `json:"scope_known"`
	RejectedAccounts  int                `json:"rejected_accounts"`
	UpstreamCodes     []TaskLogCodeCount `json:"upstream_codes"`
}

type TaskLogCodeCount struct {
	Code     int `json:"code"`
	Accounts int `json:"accounts"`
}

type logAccountKind int

const (
	logSkipped logAccountKind = iota
	logVerified
	logNoRecords
	logWaiting
	logRunning
	logPaused
	logUnclassified
	logCanceled
	logManual
	logFailed
	logUncertain
)

func logResultKind(status Status) logAccountKind {
	switch status {
	case StatusSucceeded:
		return logVerified
	case StatusFailed:
		return logFailed
	case StatusManual:
		return logManual
	case StatusUncertain:
		return logUncertain
	case StatusSkipped:
		return logSkipped
	case StatusCanceled:
		return logCanceled
	default:
		return logUnclassified
	}
}

func taskLogStatistics(r Run) TaskLogStatistics {
	return taskLogStatisticsWithPending(r, nil)
}

func taskLogStatisticsWithPending(r Run, pending map[string]logAccountKind) TaskLogStatistics {
	type accountState struct {
		kind    logAccountKind
		hasKind bool
	}
	accounts := map[string]*accountState{}
	ensure := func(id string) *accountState {
		if id == "" {
			return nil
		}
		if accounts[id] == nil {
			accounts[id] = &accountState{}
		}
		return accounts[id]
	}
	mark := func(id string, kind logAccountKind) {
		a := ensure(id)
		if a != nil && (!a.hasKind || kind > a.kind) {
			a.kind, a.hasKind = kind, true
		}
	}
	for _, id := range r.AccountIDs {
		ensure(id)
	}
	// Multiple periods/tasks may be recorded for one account. Preserve the
	// most serious unresolved result; each account contributes to one bucket.
	recorded := map[string]bool{}
	resolved := map[string]bool{}
	for _, result := range r.TaskResults {
		key := result.AccountID + "\x00" + result.TaskKey
		recorded[key] = true
		if result.Status == StatusSucceeded || result.Status == StatusSkipped {
			resolved[key] = true
		}
		// 本周期此前已完成（AlreadyDone）的跳过要算成功：目标状态已达成，
		// 只是这次没有重复执行。真正的「条件不满足」仍计入无需执行。
		if result.Status == StatusSkipped && result.AlreadyDone {
			mark(result.AccountID, logVerified)
			continue
		}
		mark(result.AccountID, logResultKind(result.Status))
	}
	observe := func(account, task string) {
		if account == "" || recorded[account+"\x00"+task] {
			return
		}
		kind := logUnclassified
		if r.Status == StatusRunning {
			kind = logRunning
		}
		if r.Status == StatusQueued {
			kind = logWaiting
		}
		if r.Status == StatusMigrationPaused {
			kind = logPaused
		}
		mark(account, kind)
	}
	for _, step := range r.Steps {
		observe(step.AccountID, step.TaskKey)
	}
	for _, line := range r.Output {
		observe(line.AccountID, line.TaskKey)
	}
	for _, issue := range r.DiscoveryIssues {
		mark(issue.AccountID, logFailed)
	}
	for account, kind := range pending {
		mark(account, kind)
	}
	stats := TaskLogStatistics{ScopeKnown: len(r.AccountIDs) > 0, UpstreamCodes: []TaskLogCodeCount{}}
	// 账号按 ID 排序遍历：map 迭代顺序随机，日志里的账号列表必须稳定可复现，
	// 否则同一份记录每次打开顺序都不一样（用户核对时容易看漏）。
	accountIDs := make([]string, 0, len(accounts))
	for id := range accounts {
		accountIDs = append(accountIDs, id)
	}
	sort.Strings(accountIDs)
	for _, accountID := range accountIDs {
		account := accounts[accountID]
		if !account.hasKind {
			account.kind = logUnclassified
			if r.Status == StatusRunning || r.Status == StatusQueued {
				account.kind = logWaiting
			} else if r.Status == StatusMigrationPaused {
				account.kind = logPaused
			} else if r.TaskResultTracking {
				account.kind = logNoRecords
			}
		}
		stats.Accounts++
		switch account.kind {
		case logVerified:
			stats.Verified++
		case logFailed:
			stats.Failed++
		case logManual:
			stats.Manual++
		case logUncertain:
			stats.Uncertain++
			stats.UncertainAccounts = append(stats.UncertainAccounts, accountID)
		case logSkipped:
			stats.Skipped++
		case logCanceled:
			stats.Canceled++
		case logRunning:
			stats.Running++
		case logWaiting:
			stats.Waiting++
		case logPaused:
			stats.Paused++
		case logNoRecords:
			stats.NoRecords++
		default:
			stats.Unclassified++
		}
	}
	// Refusal reasons are an additional breakdown, never an extra account in
	// the total. Ignore a previous refusal if this task was later confirmed.
	lastAction := map[string]Step{}
	for _, step := range r.Steps {
		if step.AccountID != "" && (step.Stage == StageExecute || step.Stage == StageClaim) && step.ActionOutcome != "" {
			lastAction[step.AccountID+"\x00"+step.TaskKey] = step
		}
	}
	rejected := map[string]bool{}
	codes := map[int]map[string]bool{}
	for key, step := range lastAction {
		if step.ActionOutcome != "rejected" || resolved[key] {
			continue
		}
		rejected[step.AccountID] = true
		if step.UpstreamCode != nil {
			code := *step.UpstreamCode
			if codes[code] == nil {
				codes[code] = map[string]bool{}
			}
			codes[code][step.AccountID] = true
		}
	}
	stats.RejectedAccounts = len(rejected)
	for code, ids := range codes {
		stats.UpstreamCodes = append(stats.UpstreamCodes, TaskLogCodeCount{Code: code, Accounts: len(ids)})
	}
	sort.Slice(stats.UpstreamCodes, func(i, j int) bool { return stats.UpstreamCodes[i].Code < stats.UpstreamCodes[j].Code })
	return stats
}

func (s TaskLogStatistics) lines() []string {
	scope := "账号"
	if !s.ScopeKnown {
		scope = "已记录账号"
	}
	// 输出用业务语言，不用引擎内部阶段名。用户要的是「成功几个、失败几个」：
	//   - Verified  = 成功（本操作已被官方确认；签到场景里"今日已签到"也算成功，
	//                 因为目标状态已经达成，不必也不该再提交一次）
	//   - Failed    = 失败
	//   - Manual    = 需要人工（官方明确要求人去完成）
	//   - Uncertain = 结果未知（提交后没拿到确定回执，不能当成成功或失败）
	//   - Skipped   = 本次不需要执行（条件不满足，非失败也非成功）
	line := fmt.Sprintf("本轮统计：%s %d｜成功 %d｜失败 %d", scope, s.Accounts, s.Verified, s.Failed)
	if s.Manual > 0 {
		line += fmt.Sprintf("｜需要人工 %d", s.Manual)
	}
	if s.Uncertain > 0 {
		line += fmt.Sprintf("｜结果未知 %d", s.Uncertain)
	}
	if s.Skipped > 0 {
		line += fmt.Sprintf("｜无需执行 %d", s.Skipped)
	}
	for _, extra := range []struct {
		label string
		count int
	}{{"进行中", s.Running}, {"待执行", s.Waiting}, {"迁移暂停", s.Paused}, {"取消", s.Canceled}, {"无记录", s.NoRecords}, {"记录不足", s.Unclassified}} {
		if extra.count > 0 {
			line += fmt.Sprintf("｜%s %d", extra.label, extra.count)
		}
	}
	lines := []string{line}
	if s.RejectedAccounts > 0 {
		reason := fmt.Sprintf("其中官方明确拒绝：%d 个账号", s.RejectedAccounts)
		details := []string{}
		for _, item := range s.UpstreamCodes[:min(len(s.UpstreamCodes), 6)] {
			details = append(details, fmt.Sprintf("%d × %d", item.Code, item.Accounts))
		}
		if len(s.UpstreamCodes) > 6 {
			details = append(details, "其余业务码见明细")
		}
		if len(details) > 0 {
			reason += "（" + strings.Join(details, "、") + "）"
		}
		lines = append(lines, reason)
	}
	if s.Uncertain > 0 {
		// 2026-12-10：原来只有一句抽象的「结果未知表示提交后没有拿到确定的官方回执」，
		// 用户看完仍然不知道「是哪个号」。现在把账号点名列出来，并把下一步说清楚。
		line := "以下账号的提交没有拿到官方确定回执，需要你打开官方 App 核对一次：" + strings.Join(s.UncertainAccounts, "、")
		lines = append(lines, line)
		lines = append(lines, "核对方法：看官方页面今天是否已完成。已完成就不用再跑；没完成可以手动再运行一次这个任务（引擎不会自动重试，避免重复提交）。")
	}
	if s.Unclassified > 0 {
		lines = append(lines, "部分记录缺少逐项最终结果，未从步骤成功或日志文字反推账号成功。")
	}
	if s.NoRecords > 0 {
		lines = append(lines, "无记录表示尚无该账号结果，不代表成功，也不能据此确认没有执行过。")
	}
	if !s.ScopeKnown {
		lines = append(lines, "当前为全部账号范围，统计只包含本轮已记录的账号；不代表整个账号池。")
	}
	return lines
}

// Read only the saved cursor. A partially verified account must not look fully
// verified between tasks or stages while it still has accepted work to finish.
func taskLogPendingAccounts(r Run, work runWork, key string) map[string]logAccountKind {
	pending := map[string]logAccountKind{}
	if r.Status != StatusRunning && r.Status != StatusQueued && r.Status != StatusMigrationPaused {
		return pending
	}
	mark := func(account string, kind logAccountKind) {
		if r.Status == StatusMigrationPaused {
			kind = logPaused
		}
		if account != "" && kind > pending[account] {
			pending[account] = kind
		}
	}
	if len(r.TaskSequence) > 0 && key == r.TaskKey {
		for i, account := range work.SequenceAccounts {
			if work.SequenceDone[account] {
				continue
			}
			kind := logWaiting
			if i == work.SequenceAccount || work.SequenceHolds[account].Tasks != nil {
				kind = logRunning
			}
			mark(account, kind)
		}
		return pending
	}
	for i := work.Next; i < len(work.Tasks); i++ {
		task := work.Tasks[i]
		if key != r.TaskKey && !TaskKeyMatches(key, task.Key) {
			continue
		}
		kind := logWaiting
		if i == work.Next {
			kind = logRunning
		}
		mark(task.AccountID, kind)
	}
	return pending
}
