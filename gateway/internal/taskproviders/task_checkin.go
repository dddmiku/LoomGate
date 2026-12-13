package taskproviders

// 任务：每日签到（WorkBuddy）
//
// 国内与国际是两个独立任务：官方域名、接口路径和账号池都不同，混在一条
// 计划里既看不出各自签了几个，也没法分开定时。这里按账号 realm 把同一个
// 实现注册成两条任务（checkin / checkin-global），任务列表天然分开。
//
// 已签到（done）表示目标状态已达成，统计为成功且不重复提交。

import (
	"context"
	"errors"
	"strings"
	"time"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/taskengine"
	"workbuddy2api/internal/upstream"
)

// checkinRealm 描述一个可签到的区域。
type checkinRealm struct {
	realm string // auth realm
	key   string // 任务 key
	name  string // 展示名
}

var checkinRealms = []checkinRealm{
	{realm: "cn", key: "checkin", name: "cn每日签到"},
	{realm: "global", key: "checkin-global", name: "每日签到（国际）"},
}

func newCheckinModule(a *Accounts) (Module, error) {
	return newCheckinRealmModule(a, checkinRealms[0])
}

func newCheckinGlobalModule(a *Accounts) (Module, error) {
	return newCheckinRealmModule(a, checkinRealms[1])
}

// newCheckinRealmModule 建一个只服务单个区域的签到模块。
// 两个区域各注册一次，spec.Key 与 definition.Key 必须一致，否则面板按 key
// 分组时会把国际签到并回国内那条。
func newCheckinRealmModule(a *Accounts, r checkinRealm) (Module, error) {
	if a.Provider != "workbuddy" {
		return nil, nil
	}
	return &checkinModule{
		moduleBase: moduleBase{
			spec: ModuleSpec{ID: r.key, Key: r.key, Realms: []string{r.realm}},
			definition: taskengine.Definition{
				Key:         r.key,
				Name:        r.name,
				Description: "仅执行对应区域的 WorkBuddy 账号签到，并读取官方状态复核；已签到记为成功，不重复提交。",
				OncePerDay:  true,
				SideEffect:  true,
				Stages:      []taskengine.Stage{taskengine.StageInspect, taskengine.StageExecute, taskengine.StageVerify},
			},
		},
		up:    a.Upstream,
		realm: r.realm,
		now:   a.options.Now,
	}, nil
}

// 国内签到沿用历史计划 ID，保证既有工作区的开关与时间原样保留。
// 国际签到是新增计划，默认暂停：国际站目前经常没有签到活动（官方直接回
// active=false / 10001「签到活动未开始或已过期」），默认启用只会天天记一条
// 「不可用」。需要时由操作员自己打开。
var checkinPlan = &DefaultPlan{ID: "legacy-checkin", TaskKey: "checkin", Hours: []int{9, 21}, LegacyEnabled: boolValue(true)}
var checkinGlobalPlan = &DefaultPlan{ID: "legacy-checkin-global", TaskKey: "checkin-global", Hours: []int{9, 21}, StartEnabled: false}

type checkinModule struct {
	moduleBase
	up    *upstream.Client
	realm string
	now   func() time.Time
}

func (m *checkinModule) day() string {
	now := time.Now()
	if m.now != nil {
		now = m.now()
	}
	// Keep the same business timezone as the existing daily catalog.
	loc, _ := time.LoadLocation("Asia/Shanghai")
	return now.In(loc).Format("2006-01-02")
}

func (m *checkinModule) currentPeriod(t taskengine.Task) bool {
	// Missing legacy periods cannot be inferred from today's status. Discovery
	// supplies a period for fresh work; pending legacy instances stay unresolved.
	return t.PeriodKey != "" && t.PeriodKey == m.day()
}

func checkinPeriodChanged() taskengine.Observation {
	return taskengine.Observation{Phase: "blocked", Summary: "原签到任务的业务日缺失或已变化，保留原结果待核验；请读取最新任务目录。"}
}

func (m *checkinModule) matches(a *auth.Auth) bool {
	if a == nil || !a.IsWorkBuddy() || a.Realm() != m.realm {
		return false
	}
	// Realm() also reflects the global routing switch. Check the original
	// account identity so disabling that route cannot enroll Global accounts
	// in CN check-in. An international domain must not be routed as CN either.
	original := auth.ResolveRealm(a.RealmStored(), a.Domain)
	return strings.EqualFold(strings.TrimSpace(original), m.realm) &&
		(m.realm != auth.RealmCN || auth.ResolveRealm("", a.Domain) != auth.RealmGlobal)
}

func (m *checkinModule) Discover(ctx context.Context, a *auth.Auth) ([]taskengine.Definition, error) {
	if !m.matches(a) {
		return nil, ctx.Err()
	}
	d := m.definition
	d.PeriodKey = m.day()
	return []taskengine.Definition{d}, ctx.Err()
}

func (m *checkinModule) Inspect(ctx context.Context, a *auth.Auth, t taskengine.Task) (taskengine.Observation, error) {
	// 域名与路径由账号 realm 决定（upstream.checkinStatusPaths /
	// checkinMeterPaths）。模块本身只服务一个区域，跨区账号直接判不可用，
	// 避免把国内号的请求发到国际域名。
	if m.up == nil || !m.matches(a) {
		return taskengine.Observation{}, errors.New("checkin_unavailable")
	}
	if !m.currentPeriod(t) {
		return checkinPeriodChanged(), nil
	}
	phase := "blocked"
	taskProgress(ctx, "正在读取官方签到状态。")
	s, err := m.up.TaskCheckinStatus(ctx, a)
	if err != nil {
		return taskengine.Observation{}, err
	}
	// The read itself may cross midnight. Today's done is not evidence for the
	// captured period, even if the response was requested before midnight.
	if !m.currentPeriod(t) {
		return checkinPeriodChanged(), nil
	}
	if s.Active == nil || *s.Active {
		phase = "ready"
	}
	if s.TodayCheckedIn {
		phase = "done"
	}
	if phase == "done" {
		taskProgress(ctx, "官方确认今日已签到，无需重复提交。")
	} else if phase == "ready" {
		taskProgress(ctx, "官方签到可用，未重复提交。")
	} else {
		// active=false 是常态而不是故障：国际站经常整站没有签到活动。
		// 说清「官方没有活动」比「签到不可用」有用——后者看起来像我们挂了。
		taskProgress(ctx, "官方当前没有可参与的签到活动。")
	}
	// done 在统计里算「成功」（目标状态已达成），文案必须说清是「已签到」——
	// 「跳过」会被读成「没做」或「漏了」，而实际是今天已经签过了。
	return taskengine.Observation{Phase: phase, Summary: map[string]string{
		"done":    "今日已签到，无需重复提交。",
		"ready":   "官方签到可用。",
		"blocked": "官方当前没有可参与的签到活动。",
	}[phase]}, nil
}

func (m *checkinModule) Execute(ctx context.Context, a *auth.Auth, t taskengine.Task) (taskengine.Observation, error) {
	// Recheck under the engine account lock, including externally completed signins.
	s, err := m.Inspect(ctx, a, t)
	if err != nil || s.Phase != "ready" {
		return taskengine.NotSubmitted(t, taskengine.StageExecute, s), err
	}
	taskProgress(ctx, "正在提交一次每日签到请求；最终以官方状态复核为准。")
	if !m.currentPeriod(t) {
		return taskengine.NotSubmitted(t, taskengine.StageExecute, checkinPeriodChanged()), nil
	}
	err = m.up.TaskCheckin(ctx, a)
	if upstream.IsAlreadyCheckin(err) {
		taskProgress(ctx, "官方提示今日已签到，开始只读状态复核。")
		err = nil
	}
	if err != nil {
		taskProgress(ctx, "签到请求未确认，保留待核验；不会自动重试。")
	} else {
		taskProgress(ctx, "签到请求已返回，等待官方签到状态复核。")
	}
	return taskengine.UnknownAction(t, taskengine.StageExecute, taskengine.Observation{Phase: "pending", Summary: "签到请求已发送，等待官方状态复核。"}), err
}

func (m *checkinModule) Verify(ctx context.Context, a *auth.Auth, t taskengine.Task) (taskengine.Observation, error) {
	return m.Inspect(ctx, a, t)
}
