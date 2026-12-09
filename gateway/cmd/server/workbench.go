package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"workbuddy2api/internal/accountvault"
	"workbuddy2api/internal/authflow"
	"workbuddy2api/internal/inference"
	"workbuddy2api/internal/pool"
	"workbuddy2api/internal/providercatalog"
	"workbuddy2api/internal/providers/autoclaw"
	"workbuddy2api/internal/providers/doubao"
	"workbuddy2api/internal/taskengine"
	"workbuddy2api/internal/taskproviders"
	"workbuddy2api/internal/upstream"
)

type workbenchRuntime struct {
	engine    *taskengine.Engine
	vault     *accountvault.Vault
	taskVault *accountvault.Vault
	inference map[string]inference.Provider
}

func workbenchInference(w *workbenchRuntime) map[string]inference.Provider {
	if w == nil {
		return nil
	}
	return w.inference
}

func workbenchAuthDrivers(w *workbenchRuntime) map[string]authflow.Driver {
	if w == nil {
		return nil
	}
	// No provider currently ships an in-gateway login driver: WorkBuddy and
	// Trae authenticate through the legacy pool, and AutoClaw accounts are
	// imported from an existing AutoClaw credential blob. Returning an empty
	// map keeps the panel's login buttons honest instead of advertising a flow
	// that cannot succeed.
	return map[string]authflow.Driver{}
}

// The isolated reconstruction runtime mounts this service while the legacy
// scheduler is stopped. Production remains on the released legacy runtime.
// resolveManagedPython returns the absolute interpreter path required by the
// managed bridge. A launcher may inherit a bare "python"/"python3"/"py" name
// from its own environment; that must be resolved here instead of failing
// desktop startup with desktop_configuration_invalid.
func resolveManagedPython(configured string) string {
	configured = strings.TrimSpace(configured)
	if configured != "" {
		if filepath.IsAbs(configured) {
			return configured
		}
		if resolved, err := exec.LookPath(configured); err == nil {
			if absolute, err := filepath.Abs(resolved); err == nil {
				return absolute
			}
		}
		return ""
	}
	python, _ := exec.LookPath("python.exe")
	if python == "" {
		python, _ = exec.LookPath("python3")
	}
	if python == "" {
		python, _ = exec.LookPath("python")
	}
	if absolute, err := filepath.Abs(python); err == nil {
		return absolute
	}
	return ""
}

func openWorkbench(stateDir string, p *pool.Pool, up *upstream.Client, expiring ...time.Duration) (*workbenchRuntime, http.Handler, error) {
	return openWorkbenchFor(stateDir, p, up, runtime.GOOS, expiring...)
}

// openWorkbenchFor keeps an explicit host-platform parameter for callers that
// still pass one. The current provider set is transport-independent and ignores
// it; the parameter only preserves the historical call shape.
func openWorkbenchFor(stateDir string, p *pool.Pool, up *upstream.Client, goos string, expiring ...time.Duration) (*workbenchRuntime, http.Handler, error) {
	_ = goos
	e, err := taskengine.Open(taskengine.Options{Path: filepath.Join(stateDir, "task-engine.json"), AllowTaskTimeout: true})
	if err != nil {
		return nil, nil, err
	}
	taskVault, err := accountvault.Open(filepath.Join(stateDir, "task-provider-state"))
	if err != nil {
		e.Close()
		return nil, nil, err
	}
	keepTaskVault := false
	defer func() {
		if !keepTaskVault {
			taskVault.Close()
		}
	}()
	traeState, err := taskproviders.NewTraeTaskStore(taskVault)
	if err != nil {
		e.Close()
		return nil, nil, err
	}
	for _, id := range []string{"workbuddy", "trae"} {
		var soon time.Duration
		if len(expiring) > 0 {
			soon = expiring[0]
		}
		adapter, adapterErr := taskproviders.NewAccounts(p, up, id, soon, taskproviders.AccountsOptions{TraeStore: traeState, RefreshVault: taskVault, SpendVault: taskVault})
		if adapterErr != nil {
			e.Close()
			return nil, nil, adapterErr
		}
		if err = e.Register(id, adapter); err != nil {
			e.Close()
			return nil, nil, err
		}
	}
	vault, err := accountvault.Open(filepath.Join(stateDir, "provider-accounts"))
	if err != nil {
		e.Close()
		return nil, nil, err
	}
	autoclawProvider := &autoclaw.Provider{Vault: vault}
	if err = e.Register("autoclaw", &taskproviders.AutoClawWeekly{Vault: vault, Client: autoclawProvider}); err != nil {
		vault.Close()
		e.Close()
		return nil, nil, err
	}
	doubaoProvider := &doubao.Provider{Vault: vault}
	workbench := &workbenchRuntime{
		engine:    e,
		vault:     vault,
		taskVault: taskVault,
		inference: map[string]inference.Provider{
			"autoclaw": autoclawProvider,
			"doubao":   doubaoProvider,
		},
	}
	base := e.Handler()
	catalogs := providercatalog.New(providercatalog.Options{
		Accounts: vault,
		Sources: []providercatalog.ProviderSource{
			autoclaw.Source{Vault: vault},
			doubao.Source{Vault: vault},
		},
		LegacyProviders: []providercatalog.Provider{
			{ID: "workbuddy", Name: "WorkBuddy", CatalogScope: "provider", Inference: true, Login: true},
			{ID: "trae", Name: "Trae", CatalogScope: "provider", Inference: true, Login: true},
		},
		LegacyCounts: func() map[string]providercatalog.Count {
			counts := map[string]providercatalog.Count{}
			for _, a := range p.List() {
				id := "workbuddy"
				if a.Realm == "trae" {
					id = "trae"
				} else if a.Realm != "cn" && a.Realm != "global" {
					continue
				}
				count := counts[id]
				count.Total++
				if !a.Disabled {
					count.Enabled++
				}
				counts[id] = count
			}
			return counts
		},
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if catalogs.Route(w, r) {
			return
		}
		base.ServeHTTP(w, r)
	})
	keepTaskVault = true
	return workbench, handler, nil
}

// A new empty workspace uses the task-owned builtin defaults. Legacy settings
// are inherited through openWorkbenchWithConfiguredSchedules before Run starts.
func openWorkbenchWithBuiltinSchedules(stateDir string, p *pool.Pool, up *upstream.Client, expiring ...time.Duration) (*workbenchRuntime, http.Handler, error) {
	return openWorkbenchWithScheduleDefaults(stateDir, p, up, taskproviders.BuiltinSchedules(), expiring...)
}

// Inherit the real legacy switch and hours only for plans with an exact old
// counterpart. ImportDefaultSchedulesOnce preserves all persisted plans and
// deletion tombstones, including an operator's deliberate pause or custom scope.
func openWorkbenchWithConfiguredSchedules(stateDir string, p *pool.Pool, up *upstream.Client, cfg *Config, expiring ...time.Duration) (*workbenchRuntime, http.Handler, error) {
	return openWorkbenchWithScheduleDefaults(stateDir, p, up, configuredWorkbenchSchedules(cfg, p), expiring...)
}

func configuredWorkbenchSchedules(cfg *Config, p *pool.Pool) []taskengine.Schedule {
	plans := taskproviders.BuiltinSchedules()
	inherit := cfg != nil && cfg.LegacyScheduleConfigured
	if cfg != nil && !inherit && p != nil {
		for _, account := range p.List() {
			if account.Realm == "cn" || account.Realm == "global" || account.Realm == "trae" {
				inherit = true
				break
			}
		}
	}
	if !inherit {
		return plans
	}
	type legacySetting struct {
		enabled bool
		hours   []int
	}
	// Keep the canonical old modules separate. New sequences and extra tasks
	// have no independent old switch, so they retain their builtin defaults.
	source := cfg.Schedule
	settings := map[string]legacySetting{
		"legacy-checkin":        {source.CheckinEnabled, source.CheckinHours},
		"legacy-trae-check":     {source.TraeCheckEnabled, source.TraeCheckHours},
		"legacy-travel":         {source.TravelEnabled, source.TravelHours},
		"legacy-growth":         {source.GrowthEnabled, source.GrowthHours},
		"legacy-keepalive":      {source.KeepaliveEnabled, source.KeepaliveHours},
		"legacy-trae-keepalive": {source.KeepaliveEnabled, source.KeepaliveHours},
		"legacy-balance":        {source.BalanceEnabled, source.BalanceHours},
	}
	for i := range plans {
		setting, ok := settings[plans[i].ID]
		if !ok {
			// No source switch was observed for a new task. Do not manufacture
			// a historical "legacy enabled" badge from a shipped constant.
			plans[i].LegacyEnabled = nil
			continue
		}
		plans[i].Enabled = setting.enabled
		// The old scheduler treated its hours as membership, so duplicate
		// entries did not add executions. The new engine requires unique hours.
		plans[i].Hours = make([]int, 0, len(setting.hours))
		seenHours := map[int]bool{}
		for _, hour := range setting.hours {
			if !seenHours[hour] {
				plans[i].Hours = append(plans[i].Hours, hour)
				seenHours[hour] = true
			}
		}
		enabled := setting.enabled
		plans[i].LegacyEnabled = &enabled
	}
	return plans
}

func openWorkbenchWithScheduleDefaults(stateDir string, p *pool.Pool, up *upstream.Client, plans []taskengine.Schedule, expiring ...time.Duration) (*workbenchRuntime, http.Handler, error) {
	workbench, handler, err := openWorkbench(stateDir, p, up, expiring...)
	if err != nil {
		return nil, nil, err
	}
	// generation 决定「这套内置计划是否已补齐过」。升级到 v4 是因为新增了
	// 国际签到（legacy-checkin-global）：已经跑过 v3 的工作区不会再导入，
	// 升级 generation 让它补一次，已存在的计划按 ID 跳过、不受影响。
	count, importErr := workbench.engine.ImportDefaultSchedulesOnce("loomgate-builtin-v4", plans)
	if importErr != nil {
		log.Printf("[task-engine] 内置计划补齐失败（下次启动会重试）：%v", importErr)
	} else if count > 0 {
		log.Printf("[task-engine] 已补齐 %d 条内置计划，已有计划保留，新计划从未来时刻开始", count)
	}
	return workbench, handler, nil
}

func runWorkbench(ctx context.Context, w *workbenchRuntime) error {
	return w.engine.Run(ctx)
}

// Scheduler cancellation is not ownership release: HTTP inference and active
// tasks may still use these vaults. Only the shared drain path closes them.
func closeWorkbench(ctx context.Context, w *workbenchRuntime) error {
	if w == nil {
		return nil
	}
	err := w.engine.Drain(ctx)
	err = errors.Join(err, w.vault.Close())
	if w.taskVault != nil {
		err = errors.Join(err, w.taskVault.Close())
	}
	return err
}
