'use strict';
// 积分详情页（2026-12-10 按用户要求从旧版加回来）。
// 旧版能力：按到期紧迫度分档（1/3/7/30 天内、30 天后、不会过期），顶部三张卡
// （7 天内到期 / 剩余合计 / 最近一次到期）+ 分档条 + 按域分组的账号表。
// 这条测试锁住：导航入口、路由、渲染器、分档常量、以及「分档缺失时回落标量」。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');
const html = fs.readFileSync(__dirname + '/index.html', 'utf8');
const source = fs.readFileSync(__dirname + '/app.js', 'utf8');
function creditFunctions(){
  const context={number:String};
  vm.createContext(context);
  vm.runInContext(source.slice(source.indexOf('  const EXPIRY_BUCKETS ='),source.indexOf('  async function creditsPage('))+'\nthis.soon=expiringSoon;this.compare=compareCreditRows;',context);
  return context;
}

test('the credits page has a navigation entry and a route', () => {
  assert.match(html, /href="#credits"/, '导航里应有积分详情入口');
  const routes = source.slice(source.indexOf('  const routes = {'), source.indexOf('\n', source.indexOf('  const routes = {')));
  assert.match(routes, /credits:\['CREDITS'/, '路由表里应有 credits');
  const renderers = source.slice(source.indexOf('  const renderers='), source.indexOf('\n', source.indexOf('  const renderers=')));
  assert.match(renderers, /credits:creditsPage/, '渲染器应挂载积分页');
  assert.match(source, /async function creditsPage\(/, '积分页函数应存在');
});

test('expiry buckets match the legacy page', () => {
  // 分档顺序与文案是旧版契约：1 天内 / 3 天内 / 7 天内 / 30 天内 / 30 天后 / 不会过期。
  const block = source.slice(source.indexOf('  const EXPIRY_BUCKETS = ['), source.indexOf('];', source.indexOf('  const EXPIRY_BUCKETS = [')));
  for (const label of ['1 天内', '3 天内', '7 天内', '30 天内', '30 天后', '不会过期']) {
    assert.ok(block.includes(label), `分档应包含「${label}」`);
  }
  for (const key of ['within_1d', 'within_3d', 'within_7d', 'within_30d', 'later', 'unlimited']) {
    assert.ok(block.includes(key), `分档应包含 key ${key}`);
  }
});

test('expiringSoon falls back to the scalar when buckets are missing', () => {
  const c=creditFunctions();
  assert.equal(c.soon({remain:20,expiring:4},7),4);
  assert.equal(c.soon({remain:20,expiring:0},7),0);
  assert.equal(c.soon({remain:20},7),null);
});

test('the credits page groups by realm and sorts by urgency', () => {
  const block = source.slice(source.indexOf('  async function creditsPage('), source.indexOf('  const renderers='));
  assert.match(block, /CREDIT_REALM_ORDER/, '应按域分组');
  const c=creditFunctions(),rows=[{id:'low',credits:{remain:5,expiring:1}},{id:'high',credits:{remain:20,expiring:10}}];
  assert.deepEqual(rows.sort((a,b)=>c.compare(a,b,'expiring')).map(row=>row.id),['high','low']);
  // 只铺确有余额的档位列：全铺出来是一堵灰墙，有数字的那格反而被淹没。
  assert.match(block, /EXPIRY_BUCKETS\.filter\(b => \(total\[b\.key\] \|\| 0\) > 0\)/, '列头应跟随数据');
});

test('the credits page polls while the credit cache is cold', () => {
  // /api/state 的积分缓存是「普通读取立即返回快照」：首次访问返回
  // accounts:[] + creditPending:true。不轮询的话用户第一次点进来永远看到
  // 「暂无积分数据」——这正是 2026-12-10 实测的缺陷。
  const block = source.slice(source.indexOf('  async function creditsPage('), source.indexOf('  const renderers='));
  assert.match(block, /creditPending/, '应识别 creditPending 标记');
  assert.match(block, /scheduleCreditReadback\(/, '冷缓存时应按账号页同一套退避回读');
  assert.match(block, /正在统计积分/, '等待期间应显示进度文案而不是「暂无数据」');
});

test('the credits page asks accountsFor by provider id, not realm', () => {
  // accountsFor 的参数是 provider id（workbuddy/trae/autoclaw）。早期版本误传
  // realm（cn/global/trae），workbuddy 两次都取不到账号，整页空白。
  const block = source.slice(source.indexOf('  async function creditsPage('), source.indexOf('  const renderers='));
  assert.match(block, /\['workbuddy','trae','autoclaw'\]/, '应按 provider id 取数');
  assert.doesNotMatch(block, /CREDIT_REALM_ORDER\.map\(async provider/, '不应把 realm 当 provider 传');
});

test('the balance filter receives row.credits, not the row itself', () => {
  // filter 的回调拿到的是整行。写成 rows.filter(creditHasBalance) 会让
  // credit 形参绑定到行对象，row.remain 恒为 undefined → 所有账号被过滤掉，
  // 页面显示「暂无积分数据」，而网络请求全部 200。2026-12-10 实测缺陷。
  // 断言只看真实调用：`rows.filter(creditHasBalance)` 后面紧跟 `;` 或换行，
  // 不匹配注释里提到它的文字。
  const block = source.slice(source.indexOf('  async function creditsPage('), source.indexOf('  const renderers='));
  assert.doesNotMatch(block, /=\s*rows\.filter\(creditHasBalance\)\s*;/, '不能把整行当 credit 传给 filter');
  assert.match(block, /rows\.filter\(a => creditHasBalance\(a\.credits\)\)/, '必须显式取 row.credits');
});

test('creditHasBalance accepts the real production shape', () => {
  // 生产 /api/state 的 credits.remain 是 JSON 数字；autoclaw 的 remain 可能是 0，
  // 0 也是有效余额（typeof 0 === 'number'），不能被当成「未读取」。
  // 直接对源码求值（函数体只有一行 return），避免切片被截断。
  const start = source.indexOf('  function creditHasBalance(');
  assert.ok(start >= 0, 'creditHasBalance 应存在');
  const body = source.slice(start, source.indexOf('\n  }', start) + 4);
  const fn = eval('(' + body.trim().replace(/^function /, 'function ') + ')');
  assert.equal(fn({remain: 1770}), true);
  assert.equal(fn({remain: 0}), true, '0 是有效余额');
  // 其余只断言 falsy：`credit && ...` 对 null/undefined 返回的是那个值本身，
  // 不是布尔 false，但用于 filter 效果等价。
  assert.ok(!fn({remain: null}));
  assert.ok(!fn({}));
  assert.ok(!fn(null));
  assert.ok(!fn(undefined));
});

test('the credits page has a realm filter, a search box and a sort control', () => {
  // 45 个账号一屏翻不完：必须能先筛后看，而不是一路往下滚。
  const block = source.slice(source.indexOf('  async function creditsPage('), source.indexOf('  const renderers='));
  assert.match(block, /id="credits-realm"/, '应有区域筛选容器');
  assert.match(block, /id="credits-search"/, '应有搜索框');
  assert.match(block, /id="credits-sort"/, '应有排序选择');
  assert.match(block, /state\.creditRealm/, '筛选状态应可切换');
  assert.match(block, /state\.creditQuery/, '搜索状态应可切换');
  assert.match(block, /state\.creditSort/, '排序状态应可切换');
});

test('summary cards stay on the full set while the table is filtered', () => {
  // 三张卡与分档条是「整个账号池」的画像；跟着筛选变会让用户以为总余额
  // 只有当前筛选的那几个号。
  const block = source.slice(source.indexOf('  async function creditsPage('), source.indexOf('  const renderers='));
  const headBlock = block.slice(block.indexOf('const total = {sum:0};'), block.indexOf('const cols = EXPIRY_BUCKETS.filter'));
  assert.ok(headBlock.length > 0, '汇总块应存在');
  assert.match(headBlock, /for\(const a of all\)/, '汇总应遍历全量 all');
  assert.match(block, /const filtered = all\.filter\(/, '表格才做筛选');
});

test('every sort option is implemented', () => {
  const c=creditFunctions();
  const rows=[{id:'a',nickname:'Alpha',credits:{remain:20,expiring:1,expiry:{next_end:'2099-01-03T00:00:00Z'}}},{id:'b',nickname:'Beta',credits:{remain:10,expiring:4,expiry:{next_end:'2099-01-01T00:00:00Z'}}}];
  for(const [sort,expected] of [['remain',['a','b']],['name',['a','b']],['next',['b','a']],['expiring',['b','a']]]){
    assert.deepEqual(rows.slice().sort((a,b)=>c.compare(a,b,sort)).map(row=>row.id),expected,sort);
  }
});
