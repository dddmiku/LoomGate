'use strict';
// 进入设置页时，「迁移与更新」卡片若还停在「未检查」就自动读取一次远端发布。
// 这里执行真实的 updateNeedsAutoCheck/checkUpdateNow/paintUpdateCard，确认只对
// 「未检查」态自动提交一次空 body 的 POST，失败时不弹 toast、不清空原状态。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync(__dirname + '/app.js', 'utf8');

function flow() {
  const nodes = new Map(), requests = [], toasts = [], timers = [], storage = new Map();
  const state = {route: 'settings', version: 1, pending: new Set(), taskLogGeneration: 0};
  const card = {isConnected: true};
  function node(selector) {
    if (selector === '#setting-update') return card;
    if (!nodes.has(selector)) nodes.set(selector, {
      hidden: false, disabled: false, textContent: '', innerHTML: '', className: '',
      setAttribute() {}, removeAttribute() {}, classList: {add() {}, remove() {}},
    });
    return nodes.get(selector);
  }
  function $(selector) { return node(selector); }
  const validUpdateTime = value => {
    if (typeof value !== 'string' || !value.trim() || value.startsWith('0001-')) return false;
    return Number.isFinite(Date.parse(value));
  };
  const context = {
    state, $, window: {location: {reload() {}}},
    Date: {now: () => 1_000_000},
    esc: String, date: String, notice: String, badge: (_, label) => label,
    validUpdateTime,
    sessionStorage: {getItem: key => storage.get(key) || null, setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key)},
    setTimeout: (callback, delay) => { timers.push({callback, delay}); return timers.length; },
    clearTimeout() {},
    toast: text => toasts.push(text),
    api: async (path, options) => { requests.push({path, body: options?.body}); return context.snapshot; },
    APIError: class extends Error { constructor(code, status, detail = '') { super(detail || code); this.code = code; this.status = status; } },
  };
  const body = source.slice(source.indexOf('  async function mutate('), source.indexOf('  function begin()')) + '\n' +
    source.slice(source.indexOf('  const updateStateLabels'), source.indexOf('  function paintLoopSetting('));
  vm.createContext(context);
  vm.runInContext(body + ';this.paint=paintUpdateCard;this.check=checkUpdateNow;this.wants=updateNeedsAutoCheck;this.view=updateView;', context);
  return {context, card, nodes, state, requests, toasts, timers};
}

const unchecked = () => ({ok: true, status: {enabled: true, visibility: 'public', state: 'idle', current: 'v1.0.0',
  repo: 'owner/loomgate', signature_verification: true, checked_at: '0001-01-01T00:00:00Z'}});
const checked = () => ({ok: true, status: {enabled: true, visibility: 'public', state: 'idle', current: 'v1.0.0',
  repo: 'owner/loomgate', signature_verification: true, checked_at: '2026-12-16T00:00:00Z'}});
const ready = () => ({ok: true, status: {enabled: true, visibility: 'public', state: 'idle', current: 'v1.0.0',
  repo: 'owner/loomgate', signature_verification: true, checked_at: '2026-12-16T00:00:00Z',
  latest_tag: 'v1.0.2', asset_name: 'runtime.zip', update_ready: true}});

test('only an unchecked, enabled snapshot requests an automatic check', () => {
  const f = flow();
  assert.equal(f.context.wants(unchecked()), true);
  assert.equal(f.context.wants(undefined), false);
  assert.equal(f.context.wants({ok: false, enabled: false, message: 'disabled'}), false);
  assert.equal(f.context.wants({ok: false, message: 'failed', status: unchecked().status}), false);
  assert.equal(f.context.wants(checked()), false);
  assert.equal(f.context.wants(ready()), false);
  for (const status of [
    {enabled: false, state: 'idle'},
    {enabled: true, state: 'failed', last_error: 'fixture'},
    {enabled: true, state: 'idle', unavailable_reason: 'visibility unknown'},
    {enabled: true, state: 'checking'},
    {enabled: true, state: 'downloading'},
    {enabled: true, state: 'handover'},
    {enabled: true, state: 'idle', restart_required: true, staged_version: 'v1.0.2'},
  ]) assert.equal(f.context.wants({ok: true, status}), false, JSON.stringify(status));
});

test('an idle snapshot whose startup repository probe is still unconfirmed requests an automatic check', () => {
  const f = flow();
  const status = {
    enabled: true, visibility: 'unknown',
    unavailable_reason: '尚未确认发布仓库可见性，请稍后重试「检查更新」',
    state: 'idle', repo: 'owner/loomgate', signature_verification: true,
    checked_at: '0001-01-01T00:00:00Z',
  };
  assert.equal(f.context.wants({ok: true, status}), true);
  for (const override of [
    {visibility: 'private'},
    {checked_at: '2026-12-17T00:00:00Z'},
    {state: 'failed'},
    {state: 'handover'},
    {enabled: false},
  ]) assert.equal(f.context.wants({ok: true, status: {...status, ...override}}), false, JSON.stringify(override));
});

test('automatic check posts one empty body and restores the card controls', async () => {
  const f = flow();
  f.context.snapshot = ready();
  await f.context.check(f.card, f.state.version, {manual: false});
  assert.equal(f.requests.length, 1);
  assert.equal(f.requests[0].path, 'update/check');
  assert.deepEqual(JSON.parse(JSON.stringify(f.requests[0].body)), {});
  assert.equal(f.state.pending.size, 0);
  assert.equal(f.nodes.get('[data-action="update-apply"]').hidden, false);
  assert.equal(f.nodes.get('[data-action="update-check"]').disabled, false);
  assert.equal(f.toasts.length, 0);
  assert.match(f.nodes.get('.update-notice').innerHTML, /检测到更新/);
  assert.doesNotMatch(f.nodes.get('.update-notice').innerHTML, /尚未读取远端发布/);
});

test('a pending automatic check is not submitted twice', async () => {
  const f = flow();
  let resolve, calls = 0;
  f.context.api = () => { calls++; return new Promise(done => { resolve = done; }); };
  const first = f.context.check(f.card, f.state.version, {manual: false});
  const second = f.context.check(f.card, f.state.version, {manual: false});
  resolve(ready());
  await Promise.all([first, second]);
  assert.equal(calls, 1);
  assert.equal(f.state.pending.size, 0);
});

test('an ok=false check response is shown as failure without a toast', async () => {
  const f = flow();
  f.context.snapshot = {ok: false, message: 'fixture check failed', status: {...unchecked().status, state: 'failed', last_error: 'fixture check failed', checked_at: '2026-12-16T00:00:00Z'}};
  await f.context.check(f.card, f.state.version, {manual: false});
  assert.equal(f.toasts.length, 0);
  assert.match(f.nodes.get('.update-notice').innerHTML, /fixture check failed/);
  assert.equal(f.nodes.get('[data-action="update-check"]').disabled, false);
  assert.equal(f.context.wants(f.card._updateSnapshot), false);
});

test('a transport failure keeps the unchecked snapshot and offers the manual retry', async () => {
  const f = flow();
  f.context.paint(f.card, unchecked());
  f.context.api = async () => { throw new f.context.APIError('update_timeout', 408); };
  await f.context.check(f.card, f.state.version, {manual: false});
  assert.equal(f.toasts.length, 0);
  assert.equal(f.nodes.get('[data-action="update-check"]').disabled, false);
  assert.equal(f.context.view(f.card._updateSnapshot).badgeText, '未检查');
  assert.match(f.nodes.get('[data-update-action-status]').textContent, /自动检查更新未完成/);
});

test('an in-flight or unconfirmed update job suppresses the automatic check', async () => {
  for (const setup of [
    f => f.state.pending.add('runtime-update'),
    f => f.context.sessionStorage.setItem('loomgate.unconfirmedUpdate', JSON.stringify({repo: 'owner/loomgate', tag: 'v1.0.2'})),
    f => { f.card._updateSnapshot = {ok: true, status: {enabled: true, state: 'handover'}}; },
  ]) {
    const f = flow();
    f.card._updateSnapshot = unchecked();
    setup(f);
    await f.context.check(f.card, f.state.version, {manual: false});
    assert.equal(f.requests.length, 0, 'auto check submitted during another update job');
  }
});
