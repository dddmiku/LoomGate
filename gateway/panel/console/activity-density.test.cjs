'use strict';
// 账号表「活动时间」列紧凑排版（2026-12-15 用户反馈「太占位置」）。
// 原来整列平铺 7–8 行（时间、状态、整次请求、模型、24h 统计、错误码、查看按钮、
// 免责说明），每行账号撑到 ~166px。现在压成 4 行：时间/状态/HTTP 同排、模型、
// 24h 统计、页脚（错误码/整次请求 + 查看最近请求）；免责说明进 title，告警仍可见。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');

const source = fs.readFileSync(__dirname + '/app.js', 'utf8');

function activitySeam() {
  const body = source.slice(source.indexOf('  function accountActivityHtml('), source.indexOf('  function limitNotices('));
  const context = {
    esc: x => String(x ?? ''),
    number: String,
    date: v => String(v),
    badge: (tone, text) => `<span class="badge" data-status="${tone}">${text}</span>`,
    button: (action, text, extra = '', cls = '') => `<button data-action="${action}" class="${cls}" ${extra}>${text}</button>`,
    statusTone: v => v,
  };
  vm.createContext(context);
  vm.runInContext(body + '\nthis.accountActivityHtml = accountActivityHtml;', context);
  return context;
}

const row = {
  last_finished_at: '2026-12-15T11:42:46Z', last_started_at: '2026-12-15T11:42:40Z',
  last_status: 'error', last_http_status: 429, last_model: 'global:deepseek-v4.1-flash',
  last_error_code: '6004', attempts_24h: 73, success_24h: 72, error_24h: 1, canceled_24h: 0,
  last_request_status: 'success', last_request_id: 'req-1',
};

test('整列压成 4 行，免责说明收进 title', () => {
  const c = activitySeam();
  const html = c.accountActivityHtml(row, 'live', false);
  assert.equal((html.match(/<p /g) || []).length, 4);
  assert.match(html, /title="仅留存记录，不含余额查询"/);
  assert.doesNotMatch(html, /<small class="muted">仅留存记录/);
  assert.doesNotMatch(html, /本次请求整体/);
});

test('时间/状态/HTTP 同排，模型单行，24h 统计单行', () => {
  const c = activitySeam();
  const html = c.accountActivityHtml(row, 'live', false);
  const time = html.slice(html.indexOf('class="activity-time"'), html.indexOf('class="activity-model"'));
  assert.match(time, /最近完成/);
  assert.match(time, /失败/);
  assert.match(time, /HTTP 429/);
  const stats = html.slice(html.indexOf('class="small activity-stats"'), html.indexOf('class="activity-foot"'));
  assert.match(stats, /73 次上游尝试/);
  assert.match(stats, /成功 72/);
  assert.match(stats, /失败 1/);
  assert.match(stats, /取消 0/);
});

test('错误码与「整次请求」及查看按钮在同一页脚行', () => {
  const c = activitySeam();
  const html = c.accountActivityHtml(row, 'live', false);
  const foot = html.slice(html.indexOf('class="activity-foot"'));
  assert.match(foot, /6004/);
  assert.match(foot, /整次请求成功/);
  assert.match(foot, /data-action="account-last-request"/);
  assert.match(foot, /data-request-id="req-1"/);
});

test('告警仍然可见：记录不完整 / 重连 / 登录失效', () => {
  const c = activitySeam();
  assert.match(c.accountActivityHtml(row, 'live', true), /记录不完整/);
  assert.match(c.accountActivityHtml(row, 'live', true), /title="仅留存记录，不含余额查询 · 记录不完整"/);
  assert.match(c.accountActivityHtml(row, 'retrying', false), /显示上次快照，稍后重连/);
  assert.match(c.accountActivityHtml(row, 'unauthorized', false), /登录已失效/);
});

test('没有最近请求时不渲染按钮；未记录模型有占位', () => {
  const c = activitySeam();
  const html = c.accountActivityHtml({...row, last_request_id: '', last_model: '', last_error_code: '', last_request_status: 'error'}, 'live', false);
  assert.doesNotMatch(html, /data-action="account-last-request"/);
  assert.match(html, /未记录模型/);
  // last_request_status 与 last_status 不同才显示「整次请求」
  const same = c.accountActivityHtml({...row, last_request_status: 'error'}, 'live', false);
  assert.doesNotMatch(same, /整次请求/);
});

test('样式表保持紧凑规则（活动列 4 行 + 页脚紧凑按钮）', () => {
  const css = fs.readFileSync(__dirname + '/style.css', 'utf8');
  assert.match(css, /\.account-activity\{line-height:1\.45\}/);
  assert.match(css, /\.account-activity \.activity-foot\{display:flex/);
  assert.match(css, /\.account-activity \.activity-foot button\{padding:4px 6px;min-height:28px/);
});
