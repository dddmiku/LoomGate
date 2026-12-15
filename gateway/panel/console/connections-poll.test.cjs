'use strict';
// 连接抽屉的自动轮询窗口与节奏：全部用假时钟驱动，不发起真实请求。
//
// 2026-12-15 用户反馈「WB 授权成功后页面好久才变成功」。生产 flows 记录显示
// 多条流程最后一次轮询都发生在 created_at 后 86–109 秒，而前端 pollUntil 固定为
// 打开弹窗后 90 秒——扫码稍慢就停在一个假的「等待」界面，必须手点刷新才能看到
// 成功。本文件锁定：只要流程还没过期就继续自动检查；流程过期/结束后停止。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');

const FLOW_EXPIRES_MS = 10 * 60 * 1000; // 服务端流程有效期 10 分钟

function harness(apiImpl) {
  const RealDate = Date;
  let clock = RealDate.parse('2026-12-15T10:00:00Z');
  class FakeDate extends RealDate { static now() { return clock; } }
  const timers = new Map();
  let seq = 0;
  const fakeSetTimeout = (fn, delay) => {
    const id = ++seq;
    timers.set(id, {fn, at: clock + Math.max(0, Number(delay) || 0)});
    return id;
  };
  const fakeClearTimeout = (id) => { timers.delete(id); };
  const flush = async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); };
  async function advance(ms) {
    const target = clock + ms;
    for (;;) {
      let next = null;
      for (const [id, t] of timers) {
        if (t.at <= target && (!next || t.at < next.t.at)) next = {id, t};
      }
      if (!next) break;
      timers.delete(next.id);
      clock = Math.max(clock, next.t.at);
      next.t.fn();
      await flush();
    }
    clock = target;
    await flush();
  }
  const elements = new Map();
  function makeEl(id) {
    if (!elements.has(id)) {
      const el = {id, innerHTML: '', textContent: '', hidden: false, disabled: false, value: '', dataset: {},
        handlers: {}, isConnected: true,
        addEventListener() {}, prepend() {}, before() {},
        querySelector: () => makeEl(id + '#q'),
        querySelectorAll: () => [],
        set onclick(fn) { el.handlers.click = fn; }, get onclick() { return el.handlers.click; }};
      elements.set(id, el);
    }
    return elements.get(id);
  }
  const form = makeEl('connection-start');
  const picked = {'[name="provider"]:checked': 'workbuddy', '[name="realm"]:checked': 'global', '[name="method"]:checked': 'qr'};
  const parts = new Map();
  form.querySelector = (sel) => {
    if (picked[sel] !== undefined) return {value: picked[sel]};
    if (!parts.has(sel)) parts.set(sel, makeEl('form:' + sel));
    return parts.get(sel);
  };
  form.querySelectorAll = () => [];
  const dialog = {open: false, className: '', showModal() { this.open = true; }, close() { this.open = false; },
    addEventListener() {}};
  const document = {
    getElementById: (id) => id === 'dialog' ? dialog : id === 'connection-start' ? form : makeEl(id),
    querySelector: (sel) => makeEl(sel),
    querySelectorAll: () => [],
    createElement: (tag) => ({tagName: tag, className: '', textContent: '', dataset: {}, before() {}}),
    body: makeEl('body'),
  };
  const ui = {
    esc: (x) => String(x ?? ''),
    api: apiImpl,
    openDialog(title) { dialog.open = true; ui.title = title; },
    providerName: id => id,
    reload() {},
    accountConnected() {},
  };
  const context = {window: {}, document, sessionStorage: {getItem: () => null, setItem() {}},
    setTimeout: fakeSetTimeout, clearTimeout: fakeClearTimeout,
    queueMicrotask: (fn) => fn(), URL, Date: FakeDate, console, Number, String, Map, Set, Object, Array, JSON, Promise};
  context.window = context;
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(__dirname + '/connections.js', 'utf8'), context);
  context.LoomConnections.init(ui);
  return {ui, context, dialog, advance, now: () => clock, makeEl,
    submit: async () => { await form.onsubmit({preventDefault() {}}); await flush(); }};
}

function makeFlow(createdAt, over = {}) {
  return {
    id: 'flow-1', provider: 'workbuddy', method: 'qr', realm: 'global', input_mode: 'official',
    status: 'waiting_scan', notice: '等待官方授权确认。',
    created_at: new Date(createdAt).toISOString(),
    expires_at: new Date(createdAt + FLOW_EXPIRES_MS).toISOString(),
    next_poll_at: new Date(createdAt + 2000).toISOString(),
    ...over,
  };
}

// drive 用假 API 驱动真实 open()→start()→show()→轮询链路。
function drive({successAt = Infinity} = {}) {
  const createdAt = Date.parse('2026-12-15T10:00:00Z');
  const polls = [];
  const h = harness(async (path) => {
    if (path === 'connections/providers') {
      return {providers: [{id: 'workbuddy', methods: [{id: 'qr', name: '扫码', available: true}]}]};
    }
    if (path === 'connections/start') return {flow: makeFlow(createdAt)};
    if (path === 'connections/step') {
      const at = h.now() - createdAt;
      polls.push(at);
      if (at >= FLOW_EXPIRES_MS) {
        return {flow: makeFlow(createdAt, {status: 'expired', notice: '授权流程已过期。'})};
      }
      if (at >= successAt) {
        return {flow: makeFlow(createdAt, {status: 'succeeded', notice: '账号已保存并重新加载。'})};
      }
      return {flow: makeFlow(createdAt, {next_poll_at: new Date(h.now() + 4000).toISOString()})};
    }
    return {};
  });
  return {h, polls, run: async (ms) => {
    await h.context.LoomConnections.open('workbuddy', '', 'qr', 'global');
    await h.submit();
    await h.advance(ms);
    return polls;
  }};
}

test('流程未过期时持续自动检查，超过旧 90s 窗口仍能自动变成功', async () => {
  const {run, polls, h} = drive({successAt: 150000});
  await run(200000);
  assert.ok(polls.some(t => t > 95000), `90s 后仍应继续自动检查，实际轮询时刻(ms): ${polls.join(',')}`);
  assert.ok(polls.some(t => t >= 150000), `扫码成功后应自动发现，实际轮询时刻(ms): ${polls.join(',')}`);
  assert.match(h.makeEl('connection-progress').textContent, /等待官方状态/);
});

test('流程过期后停止自动检查', async () => {
  const {run, polls} = drive();
  await run(FLOW_EXPIRES_MS + 120000);
  const last = polls[polls.length - 1] ?? -1;
  assert.ok(last >= FLOW_EXPIRES_MS - 15000, `过期前应一直检查到临近截止，最后一次在 ${last}ms`);
  assert.ok(last < FLOW_EXPIRES_MS + 15000, `过期后不应继续轮询，最后一次在 ${last}ms`);
});
