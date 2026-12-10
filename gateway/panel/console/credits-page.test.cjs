'use strict';
// 积分详情页（2026-12-10 按用户要求从旧版加回来）。
// 旧版能力：按到期紧迫度分档（1/3/7/30 天内、30 天后、不会过期），顶部三张卡
// （7 天内到期 / 剩余合计 / 最近一次到期）+ 分档条 + 按域分组的账号表。
// 这条测试锁住：导航入口、路由、渲染器、分档常量、以及「分档缺失时回落标量」。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const html = fs.readFileSync(__dirname + '/index.html', 'utf8');
const source = fs.readFileSync(__dirname + '/app.js', 'utf8');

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
  // 旧数据/旧网关只给 credits.expiring 标量。硬走分档会把「有积分要作废」显示成 0，
  // 这正是旧版注释里写明的回落理由。
  const block = source.slice(source.indexOf('  function expiringSoon('), source.indexOf('\n  function creditHasBalance('));
  assert.match(block, /typeof credit\.expiring === 'number'/, '分档缺失时应回落到 credits.expiring 标量');
  assert.match(block, /hasBucket/, '应优先判断分档是否真的非零');
});

test('the credits page groups by realm and sorts by urgency', () => {
  const block = source.slice(source.indexOf('  async function creditsPage('), source.indexOf('  const renderers='));
  assert.match(block, /CREDIT_REALM_ORDER/, '应按域分组');
  assert.match(block, /expiringSoon\(y\.credits, 7\) - expiringSoon\(x\.credits, 7\)/, '应按 7 天内到期降序');
  // 只铺确有余额的档位列：全铺出来是一堵灰墙，有数字的那格反而被淹没。
  assert.match(block, /EXPIRY_BUCKETS\.filter\(b => \(total\[b\.key\] \|\| 0\) > 0\)/, '列头应跟随数据');
});
