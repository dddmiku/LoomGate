'use strict';
// 点击「刷新积分」曾走普通 reload：/api/state 默认返回 60 秒积分缓存，按钮看起来没反应，
// 只有 F5 或缓存过期后才显示真实余额。现在按钮必须调用 POST /api/credit 强制上游查询，
// 等待完成后重新渲染；客户端超时必须覆盖服务端 2 分钟的查询预算。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const source = fs.readFileSync(__dirname + '/app.js', 'utf8');

test('账号页和积分页的「刷新积分」使用独立的强制刷新动作', () => {
  assert.match(source, /button\('credit-refresh','刷新积分'/);
  assert.doesNotMatch(source, /button\('reload','刷新积分'/);
});

test('credit-refresh 调用强制积分接口并重新读取状态', () => {
  assert.match(source, /if\(name==='credit-refresh'\)\{/);
  assert.match(source, /api\('credit',\{body:\{\},signal:null\}\)/);
  assert.match(source, /await reload\(\);/);
});
