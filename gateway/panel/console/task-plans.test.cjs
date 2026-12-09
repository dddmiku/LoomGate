'use strict';
// 任务页契约：行来自随包计划（workbench.schedules），状态列就是定时启用/暂停
// 开关；「上次执行」来自引擎自己记录的运行。任务页**不再**回源探测上游目录，
// 因此没有「账号状态」列，也不会出现「正在读取账号状态」。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync(__dirname + '/app.js', 'utf8');

function seam() {
  const body = source.slice(source.indexOf('  function planKeyMatches('), source.indexOf('  function paintTaskGuard('));
  const context = {};
  vm.createContext(context);
  vm.runInContext(body + '\nthis.planKeyMatches = planKeyMatches;', context);
  return context;
}

test('module plans cover every discovered task under their prefix', () => {
  const ctx = seam();
  assert.equal(ctx.planKeyMatches('growth/', 'growth/accept/daily-1'), true);
  assert.equal(ctx.planKeyMatches('growth/', 'growth/daily-1'), true);
  assert.equal(ctx.planKeyMatches('growth/', 'balance'), false);
  assert.equal(ctx.planKeyMatches('checkin', 'checkin'), true);
  assert.equal(ctx.planKeyMatches('','anything'), true);
  assert.equal(ctx.planKeyMatches('*','anything'), true);
});

test('the task row status cell is a verified switch, not a badge', () => {
  // 状态列必须是 role=switch 的按钮，并由 toggle-schedule 动作写回服务端；
  // 旧版的「已启用」徽标 + 行末「停用」按钮组合已被用户明确要求替换。
  const body = source.slice(source.indexOf('  function paintTaskList('), source.indexOf('  const taskErrors='));
  assert.match(body, /role="switch"/);
  assert.match(body, /aria-checked="\$\{plan\.enabled\?'true':'false'\}"/);
  assert.match(body, /data-action="toggle-schedule"/);
  assert.doesNotMatch(body, /badge\(sched\.enabled/);
});

test('the task page never probes upstream catalogs', () => {
  // 用户明确否定了「账号状态」那一列：它每次进页面都逐个账号回源探测，
  // 慢、经常卡在「正在读取账号状态」，对「定时会不会按时跑」毫无决策价值。
  const start = source.indexOf('  async function tasks(');
  const end = source.indexOf('  function scheduleText(', start);
  assert.ok(start > 0 && end > start);
  const body = source.slice(start, end);
  assert.doesNotMatch(body, /workbench\/catalog/, '任务页不得请求上游目录');
  // 只匹配代码里的字符串字面量：注释里提到这个旧文案是说明原因，不算违规。
  assert.doesNotMatch(body, /'正在读取账号状态'/, '不得再渲染「正在读取账号状态」');
  const paint = source.slice(source.indexOf('  function paintTaskList('), source.indexOf('  const taskErrors='));
  assert.doesNotMatch(paint, /账号状态/, '任务表不再有账号状态列');
  assert.match(paint, /上次执行/, '改为展示引擎记录的上次执行结果');
});

test('running a plan uses the saved scope or the local enabled accounts', () => {
  const body = source.slice(source.indexOf('  function planRunTask('), source.indexOf('  // Renders one run exactly like the old detail dialog'));
  const context = {taskLabel: (p, r, k) => k, Set, Object, Array};
  vm.createContext(context);
  vm.runInContext(body + '\nthis.planRunTask = planRunTask;', context);
  context.state = {taskAccounts: [{id: 'a'}, {id: 'b'}]};
  const task = context.planRunTask({plan: {provider_id: 'workbuddy', task_key: 'checkin'}});
  assert.deepEqual([...task.account_ids], ['a', 'b']);
  assert.equal(task.key, 'checkin');
  assert.equal(context.planRunTask({plan: null}), null);
});

test('a saved plan scope wins over the local account list', () => {
  // 计划自己保存过账号范围时以它为准：本地账号后来新增/停用不能悄悄扩大范围。
  const body = source.slice(source.indexOf('  function planRunTask('), source.indexOf('  // Renders one run exactly like the old detail dialog'));
  const context = {taskLabel: (p, r, k) => k, Set, Object, Array};
  vm.createContext(context);
  vm.runInContext(body + '\nthis.planRunTask = planRunTask;', context);
  context.state = {taskAccounts: [{id: 'other'}]};
  const saved = context.planRunTask({
    plan: {provider_id: 'workbuddy', task_key: 'checkin', account_ids: ['pinned']},
  });
  assert.deepEqual([...saved.account_ids], ['pinned']);
  // 本地没有可用账号时范围为空——空不等于全部，confirmRun 会拒绝发起请求。
  context.state = {taskAccounts: []};
  const empty = context.planRunTask({plan: {provider_id: 'workbuddy', task_key: 'checkin'}});
  assert.deepEqual([...empty.account_ids], []);
});

// 首页必须回到旧版结构：指标卡 + 账号池/积分两块面板。用户明确否定了
// 「需要关注 / 最近执行」那种时间线，因为看不懂也找不到重点。
test('the overview renders legacy-style metric cards and two panels', () => {
  const start = source.indexOf('  async function overview(');
  const end = source.indexOf('  async function services(', start);
  assert.ok(start > 0 && end > start, 'overview must exist');
  const body = source.slice(start, end);
  assert.match(body, /metricCard\(/, 'overview needs metric cards');
  assert.match(body, /账号池/);
  assert.match(body, /积分/);
  assert.doesNotMatch(body, /需要关注/, 'the attention timeline was rejected by the user');
  assert.doesNotMatch(body, /最近执行/, 'the recent-runs timeline was rejected by the user');
});
