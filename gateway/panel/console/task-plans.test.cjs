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

test('running a plan uses only the scope the plan saved', async () => {
  const body = source.slice(source.indexOf('  async function planRunTask('), source.indexOf('  // Renders one run exactly like the old detail dialog'));
  const context = {taskLabel: (p, r, k) => k, Set, Object, Array, URLSearchParams};
  vm.createContext(context);
  vm.runInContext(body + '\nthis.planRunTask = planRunTask;', context);
  const task = await context.planRunTask({plan: {provider_id: 'workbuddy', task_key: 'checkin', account_ids: ['a', 'b']}});
  assert.deepEqual([...task.account_ids], ['a', 'b']);
  assert.equal(task.key, 'checkin');
  assert.equal(await context.planRunTask({plan: null}), null);
});

test('a plan without a saved scope resolves accounts from the catalog on demand', async () => {
  // 点「运行」时才解析目录（不是进页面就探测）；只取这条计划覆盖的任务的账号，
  // manual_only 的任务不参与。解析结果就是这次执行的范围。
  const body = source.slice(source.indexOf('  async function planRunTask('), source.indexOf('  // Renders one run exactly like the old detail dialog'));
  const context = {taskLabel: (p, r, k) => k, Set, Object, Array, URLSearchParams,
    planKeyMatches: (pattern, key) => pattern === key || (pattern.endsWith('/') && String(key || '').startsWith(pattern)),
    api: async () => ({tasks: [
      {account_id: 'a', key: 'checkin', manual_only: false},
      {account_id: 'b', key: 'checkin', manual_only: false},
      {account_id: 'c', key: 'checkin', manual_only: true},
      {account_id: 'd', key: 'balance', manual_only: false},
    ]})};
  vm.createContext(context);
  vm.runInContext(body + '\nthis.planRunTask = planRunTask;', context);
  const task = await context.planRunTask({plan: {provider_id: 'workbuddy', task_key: 'checkin'}});
  assert.deepEqual([...task.account_ids].sort(), ['a', 'b']);
});

test('an unread catalog never widens a scope-less run to every account', async () => {
  const body = source.slice(source.indexOf('  async function planRunTask('), source.indexOf('  // Renders one run exactly like the old detail dialog'));
  const context = {taskLabel: (p, r, k) => k, Set, Object, Array, URLSearchParams,
    planKeyMatches: (pattern, key) => pattern === key || (pattern.endsWith('/') && String(key || '').startsWith(pattern)),
    api: async () => { throw Object.assign(new Error('fixture'), {name: 'TypeError'}); }};
  vm.createContext(context);
  vm.runInContext(body + '\nthis.planRunTask = planRunTask;', context);
  const task = await context.planRunTask({plan: {provider_id: 'workbuddy', task_key: 'checkin'}});
  assert.deepEqual([...task.account_ids], [], '目录读不到时必须返回空范围，而不是全部账号');
});

test('CN checkin plan offers only CN accounts without rewriting its saved scope', async () => {
  const start = source.indexOf('  async function openPlanEditor(plan){');
  const body = source.slice(start, source.indexOf('\n  }\n', start) + 5);
  let ui;
  const rows = [{id:'cn',realm:'cn'}, {id:'global',realm:'global'}, {id:'trae',realm:'trae'}];
  const context = {state:{providers:[]}, LoomPlanEditor:{open:async value=>{ui=value;}},
    accountsFor:async()=>rows};
  for(const name of ['esc','options','cleanSchedule','openDialog','closeDialog','toast','api','mutate','verifySchedule','updatePlanRow'])context[name]=()=>{};
  vm.createContext(context);
  vm.runInContext(body+'\nthis.openPlanEditor=openPlanEditor;',context);
  const plan={provider_id:'workbuddy',task_key:'checkin',account_ids:['cn','global'],hours:[8],minute:12};
  await context.openPlanEditor(plan);
  assert.deepEqual((await ui.accountsFor('workbuddy')).map(a=>a.id),['cn']);
  assert.deepEqual(plan.account_ids,['cn','global']);
  await context.openPlanEditor({...plan,task_key:'balance'});
  assert.deepEqual((await ui.accountsFor('workbuddy')).map(a=>a.id),['cn','global','trae']);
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
