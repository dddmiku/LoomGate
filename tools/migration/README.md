# 离线复制迁移

迁移只读取离线导出，在新的独立目录生成副本。源目录保持原样，目标目录必须事先不存在。

```powershell
python -I -B -X utf8 tools/migration/migrate.py copy --source D:/LoomGate-work/offline-export --destination D:/LoomGate-work/migration-copy
python -I -B -X utf8 tools/migration/migrate.py copy --source D:/LoomGate-work/offline-export --destination D:/LoomGate-work/migration-copy --apply --offline-confirmed
```

第一条预检，第二条执行复制。`--offline-confirmed` 表示操作者已准备好停止写入的离线导出；工具不会停止服务。复制仍经过路径和文件类型检查、逐文件摘要核对、整批源清单复查，再提交新目录。

## 任务状态兼容范围

- 源导出没有任务引擎文档时，按旧配置生成 v4 计划，初始计划全部停用。
- 已有 v4 文档时，复制保留任务历史、完成记录、未知操作、pending、回执、attempt、工作游标、计划时间/账号范围、删除标记和导入标记，只将每条计划的 `enabled` 设为 `false`。
- 已有 v1/v2/v3 或未知版本时，预检返回 `task_engine_version_requires_supported_export`，目标及 staging 尚未创建。先通过支持该版本的运行时完成状态升级并重新离线导出。工具不会将未知格式重建为空状态。
- 任务引擎路径依据配置中 `state_file` 的父目录确定，包括自定义状态子目录。
- 源文档、紧凑 UTF-8 副本和首次启动写入暂停快照的文档各有 32 MiB 上限。预检计入 Go 的 JSON 转义增量。副本或首启快照超限会在创建暂存目录前返回 `task_engine_output_too_large`。运行时读取超限文档会返回 `task_store_limit`，原文件留在原位，账本不会被重建。

预检校验已知 v4 外层结构。任务绑定、回执、工作游标等完整业务校验仍由目标运行时完成；报告的 `runtime_validation` 与 `secret_decryption_validation` 保持 `NOT RUN`，复制摘要通过不代表这些运行验收已完成。

## 副本首次启动

复制产物写入顶层 `offline_migration_hold=true`。必须使用实现该字段的新运行时启动副本；旧运行时会忽略未知字段，仅关闭计划不足以阻止已有工作的启动恢复。

新运行时把原有任务和计划记录为独立暂停项，保留账本与工作游标，启动、注册供应商和自动 tick 均不恢复这些暂停项。后续显式启用单条计划或提交新的手动请求，只影响本次选择，不会批量唤醒其他旧工作。恢复某条历史工作需内部调用 `ResumeMigrationRun(runID)`，该入口仅针对一个已保存工作游标；当前没有新增面板恢复按钮或HTTP路由。

工作台和任务日志将已冻结的 `running` / `queued` 记录显示为“迁移暂停”（`migration_paused`），不计入正在执行或等待执行。该值只用于展示，不回写原始运行状态。已经结束的执行仍展示其原结果，待确认事项仍按账本单独核对。

迁移首次及重复只读启动完成原有 v4 语义校验后，仅向原始 JSON 追加暂停快照，保留空容器和未知扩展字段。此无损保证限定于迁移启动和只读验证阶段。显式操作继续使用正常 v4 事务格式，未知扩展字段在后续事务中可能被省略；原暂停快照之外的新任务仍按正常恢复规则更新并落盘。

再次复制一个已迁移的工作区时，新副本移除旧 `offline_migration_pause` 控制快照，保留业务状态并重新设置 hold，让新运行时为本次副本重新建立暂停项。旧副本中已经放行的选择不会自动传播到新副本。

## 密钥库路径

相对路径、源目录内绝对路径和可映射的容器路径，均在映射后的源导出中校验同一份注册表及其原 `enc-key`。源导出内的注册表必须属于实际复制集合；原容器位置是否存在不影响校验依据。缺少原主密钥或库结构异常时，预检直接返回对应错误。

## 回滚

```powershell
python -I -B -X utf8 tools/migration/migrate.py recover --destination D:/LoomGate-work/migration-copy --offline-confirmed
python -I -B -X utf8 tools/migration/migrate.py rollback --destination D:/LoomGate-work/migration-copy --offline-confirmed
```

`recover` 保留中断的 staging 到固定失败槽；`rollback` 核对迁移标记及配置备份后，将新副本移动到固定回滚槽。两者保留数据，不启动进程，不触发生产切换。

## 本地回归

```powershell
python -I -B -X utf8 -m unittest discover -s tools/migration -p 'test_*.py' -v
```

测试仅使用生成的本地状态。临时数据置于外部工作目录，可通过 `LOOMGATE_WORK_ROOT`、`LOOMGATE_TEST_TMP` 指定；Windows 下应使用 D 盘专用目录。Go 引擎还需运行迁移暂停与跨语言复制产物的互操作回归。
