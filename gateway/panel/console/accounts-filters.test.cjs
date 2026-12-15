'use strict';
// 账号页（用户 2026-12-15 明确要求）：
//   - 可用 / 不可用筛选；
//   - 按「解除限流时间」排序：没限流的最前，有限流的按最早解除时间升序；
//   - 删除账号（现在只有停用）；
//   - 「当前服务积分」不把已停用账号的查询失败算成「未知 / 失败」，与首页口径对齐。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync(__dirname + '/app.js', 'utf8');

function helperSeam() {
  const body = source.slice(source.indexOf('  function accountUsable('), source.indexOf('  async function accounts()'));
  const context = {};
  vm.createContext(context);
  vm.runInContext(body + '\nthis.accountUsable = accountUsable; this.accountLimitUntil = accountLimitUntil; this.sortAccountRows = sortAccountRows;', context);
  return context;
}

function creditSeam() {
  const pending = source.slice(source.indexOf('  const creditIsPending'), source.indexOf('  function accountCreditCell('));
  const context = {esc: String, number: String, state: {providers: []}};
  vm.createContext(context);
  vm.runInContext(pending + '\nthis.providerCreditRows = providerCreditRows; this.accountCreditSummary = accountCreditSummary;', context);
  return context;
}

test('usable means enabled, parsable, and healthy in pool; credits and model limits do not change it', () => {
  const c = helperSeam();
  assert.equal(c.accountUsable({enabled: true, parsable: true, pool: {inPool: true, healthy: true, cooling: false, disabled: false}}), true);
  assert.equal(c.accountUsable({enabled: false, parsable: true, pool: {inPool: true, healthy: true}}), false);
  assert.equal(c.accountUsable({enabled: true, parsable: false, pool: {inPool: true, healthy: true}}), false);
  // 池级停用 / 冷却不是可用
  assert.equal(c.accountUsable({enabled: true, parsable: true, pool: {inPool: true, healthy: false, disabled: true}}), false);
  assert.equal(c.accountUsable({enabled: true, parsable: true, pool: {inPool: true, healthy: false, cooling: true}}), false);
  // 积分余额 / 模型限流不影响账号可用性
  assert.equal(c.accountUsable({enabled: true, parsable: true, credits: null, pool: {inPool: true, healthy: true, cooling: false, disabled: false, rateLimitedModels: [{model: 'm', until: '2099-01-01T00:00:00Z'}]}}), true);
  // AutoClaw（account scope）没有 pool 字段：启用即可用
  assert.equal(c.accountUsable({enabled: true}), true);
  assert.equal(c.accountUsable({enabled: false}), false);
});

test('limit-until uses the earliest model limit or account cool-down and ignores 11102 backoff', () => {
  const c = helperSeam();
  assert.equal(c.accountLimitUntil({pool: {}}), null);
  assert.equal(c.accountLimitUntil({pool: null}), null);
  assert.equal(c.accountLimitUntil({pool: {rateLimitedModels: [
    {model: 'a', until: '2026-12-15T22:18:55+08:00', kind: 'rate'},
    {model: 'b', until: '2026-12-15T18:19:57+08:00', kind: 'rate'},
  ]}}), Date.parse('2026-12-15T18:19:57+08:00'));
  // 11102「上游无此模型」是本地退避，不算限流
  assert.equal(c.accountLimitUntil({pool: {rateLimitedModels: [{model: 'gone', until: '2026-12-15T18:00:00+08:00', kind: 'unavailable'}]}}), null);
  // 账号级冷却直到的时间
  assert.equal(c.accountLimitUntil({pool: {cooling: true, until: '2026-12-15T20:00:00+08:00'}}), Date.parse('2026-12-15T20:00:00+08:00'));
  // 0001 零值不参与
  assert.equal(c.accountLimitUntil({pool: {cooling: false, until: '0001-01-01T00:00:00Z'}}), null);
});

test('accounts with no rate limit sort first, then by earliest release time', () => {
  const c = helperSeam();
  const rows = [
    {id: 'late', pool: {rateLimitedModels: [{model: 'm', until: '2026-12-15T22:18:55+08:00', kind: 'rate'}]}},
    {id: 'free-1', pool: {}},
    {id: 'soon', pool: {rateLimitedModels: [{model: 'm', until: '2026-12-15T18:19:57+08:00', kind: 'rate'}]}},
    {id: 'free-2', pool: {rateLimitedModels: [{model: 'gone', kind: 'unavailable'}]}},
    {id: 'mid', pool: {rateLimitedModels: [{model: 'm', until: '2026-12-15T20:30:00+08:00', kind: 'rate'}]}},
  ];
  assert.deepEqual(c.sortAccountRows(rows, 'limit').map(a => a.id), ['free-1', 'free-2', 'soon', 'mid', 'late']);
  // 名称排序仍然可选
  const named = rows.map((a, i) => ({...a, nickname: String.fromCharCode(90 - i)}));
  assert.deepEqual(c.sortAccountRows(named, 'name').map(a => a.id), ['mid', 'free-2', 'soon', 'free-1', 'late']);
});

test('disabled accounts keep their known balance but never count as a failed read', () => {
  const c = creditSeam();
  const rows = [
    {id: 'ok', realm: 'cn', enabled: true, parsable: true, pool: {inPool: true, healthy: true}, credits: {ok: true, remain: 100, expiring: 0}},
    {id: 'dead', realm: 'cn', enabled: true, parsable: true, pool: {inPool: true, healthy: false, disabled: true}, credits: {ok: false, error: 'upstream 401', expiring: 0}},
    {id: 'off', realm: 'global', enabled: false, parsable: true, pool: {inPool: false}, credits: {ok: false, error: 'upstream 401', expiring: 0}},
    {id: 'paid', realm: 'global', enabled: true, parsable: true, pool: {inPool: true, healthy: false, disabled: true}, credits: {ok: true, remain: 130, expiring: 0}},
  ];
  const html = c.accountCreditSummary(rows, false);
  // 4 个账号都参与口径：已读取 2 个（含停用但余额已知的那个），2 个停用未查询，0 失败。
  assert.match(html, /2\/4 个账号已读取 · 2 个已停用未查询/);
  assert.doesNotMatch(html, /· \d+ 失败/);
  assert.match(html, /<span>未知 \/ 失败<\/span><b>0<\/b>/);
  assert.match(html, /230/);
});

test('overview provider credit rows use the same skipped-disabled accounting', () => {
  const c = creditSeam();
  const st = {accounts: [
    {uid: 'a', realm: 'cn', disabled: false, credits: {ok: true, remain: 50, expiring: 0}},
    {uid: 'b', realm: 'cn', disabled: false, pool: {disabled: true}, credits: {ok: false, error: '401', expiring: 0}},
  ]};
  const rows = c.providerCreditRows(st);
  const wb = rows.find(r => r.id === 'workbuddy');
  // 停用账号仍在分母里，但失败的读取单独记成「已停用未查询」，不算失败。
  assert.equal(wb.accounts, 2);
  assert.equal(wb.ok, 1);
  assert.equal(wb.failed, 0);
  assert.equal(wb.skipped, 1);
  assert.equal(wb.unknown, 0);
});

test('the accounts toolbar exposes the usable filter and the limit-release sort', () => {
  assert.match(source, /id="account-usable" class="realm-filter" role="group" aria-label="按可用性筛选"/);
  assert.match(source, /<select id="account-sort"><option value="limit">解除限流时间<\/option><option value="name">昵称<\/option><\/select>/);
  // 筛选与排序改变后都只重画当前页，不重新请求。
  assert.match(source, /state\.accountUsable=t\.dataset\.usableChoice;draw\(\);/);
  assert.match(source, /sortSelect\.onchange=e=>\{state\.accountSort=e\.target\.value;draw\(\);\}/);
});

test('delete asks for confirmation and posts the account uid', async () => {
  const branch = source.slice(source.indexOf("    if(name==='delete-account'){"), source.indexOf("    if(name==='model-refresh')"));
  const calls = [];
  let dialog = '';
  let submitted = null;
  const form = {set onsubmit(fn) {submitted = fn;}};
  const context = {
    state: {accountRows: [{id: 'a1b2c3d4', enabled: true}], version: 1},
    esc: String,
    button: (action, label) => `<button data-action="${action}">${label}</button>`,
    openDialog: (title, html) => { dialog = html; },
    closeDialog() {},
    toast() {},
    async reload() { calls.push('reload'); },
    mutate(key, path, body, after) { calls.push([key, path, body]); return after({ok: true, message: '已删除'}); },
    $: () => form,
  };
  vm.createContext(context);
  vm.runInContext('async function run(element,index){const name=element.dataset.action;\n'+branch+'\n}', context);
  await context.run({dataset: {action: 'delete-account', provider: 'workbuddy', index: '0'}}, 0);
  assert.match(dialog, /我确认要删除这个账号/);
  assert.match(dialog, /auths-trash/);
  assert.ok(submitted);
  await submitted({preventDefault() {}});
  assert.deepEqual(JSON.parse(JSON.stringify(calls[0])), ['account-delete', 'account/delete', {uid: 'a1b2c3d4'}]);
  // 删除成功后刷新页面，让行与汇总一起更新
  assert.equal(calls.at(-1), 'reload');
});

test('delete only shows for file-backed providers, never for account-scoped catalogs', () => {
  // account-scoped 的服务（如 AutoClaw/Doubao）没有 /api/account/delete 这条文件层接口。
  assert.match(source, /const deletable=state\.providers\.find\(p=>p\.id===selected\)\?\.catalog_scope!=='account';/);
  assert.match(source, /\$\{deletable\?button\('delete-account','删除'/);
});
