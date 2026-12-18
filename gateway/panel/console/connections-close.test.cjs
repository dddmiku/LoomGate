'use strict';
// 关闭登录弹窗 / 页面卸载必须释放服务端 in-progress 流程；重新开始遇到
// authentication_busy 时应恢复并展示现有流程，而不是只报错（2026-12-19 线上：
// 关闭扫码弹窗后，workbuddy/global 流程停在 waiting_scan，10 分钟内无法再登录）。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');

function harness(apiImpl) {
  const elements = new Map();
  const dialogHandlers = {};
  const windowHandlers = {};
  const fetchCalls = [];
  function makeEl(id) {
    if (!elements.has(id)) {
      const el = {id, innerHTML: '', textContent: '', hidden: false, disabled: false, value: '', dataset: {},
        handlers: {}, isConnected: true, open: false,
        addEventListener() {}, prepend() {}, before() {},
        querySelector: () => makeEl(id + '#q'),
        querySelectorAll: () => [],
        showModal() { this.open = true; }, close() { this.open = false; },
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
    addEventListener(type, fn) { dialogHandlers[type] = fn; }};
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
  const fetch = async (url, opts) => { fetchCalls.push([url, JSON.parse(opts.body)]); return {}; };
  const context = {window: {}, document, sessionStorage: {getItem: () => null, setItem() {}},
    setTimeout: () => 1, clearTimeout() {}, fetch,
    queueMicrotask: (fn) => fn(), URL, Date, console, Number, String, Map, Set, Object, Array, JSON, Promise};
  context.window = context;
  context.window.addEventListener = (type, fn) => { windowHandlers[type] = fn; };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(__dirname + '/connections.js', 'utf8'), context);
  context.LoomConnections.init(ui);
  const flush = async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); };
  return {ui, context, dialog, form, dialogHandlers, windowHandlers, fetchCalls,
    submit: async () => { await form.onsubmit({preventDefault() {}}); await flush(); }};
}

function makeFlow(over = {}) {
  return {id: 'flow-1', provider: 'workbuddy', method: 'qr', realm: 'global', input_mode: 'official',
    status: 'waiting_scan', notice: '等待官方授权确认。', expires_at: new Date(Date.now() + 600000).toISOString(),
    next_poll_at: new Date(Date.now() + 2000).toISOString(), ...over};
}

function drive() {
  const h = harness(async (path) => {
    if (path === 'connections/providers') return {providers: [{id: 'workbuddy', methods: [{id: 'qr', name: '扫码', available: true}]}]};
    if (path === 'connections/start') return {flow: makeFlow()};
    return {};
  });
  return {h, run: async () => { await h.context.LoomConnections.open('workbuddy', '', 'qr', 'global'); await h.submit(); }};
}

test('关闭登录弹窗会向服务端取消仍在进行的流程', async () => {
  const {h, run} = drive();
  await run();
  h.dialogHandlers.close();
  assert.equal(h.fetchCalls.length, 1);
  assert.equal(h.fetchCalls[0][0], 'api/connections/step');
  assert.deepEqual(h.fetchCalls[0][1], {id: 'flow-1', action: 'cancel', input: {}});
});

test('页面卸载时用 keepalive 取消仍在进行的流程', async () => {
  const {h, run} = drive();
  await run();
  h.windowHandlers.pagehide();
  assert.equal(h.fetchCalls.length, 1);
  assert.equal(h.fetchCalls[0][1].action, 'cancel');
});

test('开始请求返回前弹窗已关闭时，补发取消避免流程泄漏', async () => {
  const h = harness(async (path) => {
    if (path === 'connections/providers') return {providers: [{id: 'workbuddy', methods: [{id: 'qr', name: '扫码', available: true}]}]};
    if (path === 'connections/start') return {flow: makeFlow()};
    return {};
  });
  await h.context.LoomConnections.open('workbuddy', '', 'qr', 'global');
  h.form.isConnected = false;
  await h.submit();
  assert.equal(h.fetchCalls.length, 1);
  assert.deepEqual(h.fetchCalls[0][1], {id: 'flow-1', action: 'cancel', input: {}});
});

test('开始遇到 authentication_busy 时恢复并展示现有流程', async () => {
  class Busy extends Error { constructor() { super('该服务还有一个登录窗口未结束'); this.status = 409; this.code = 'authentication_busy'; } }
  const h = harness(async (path) => {
    if (path === 'connections/providers') return {providers: [{id: 'workbuddy', methods: [{id: 'qr', name: '扫码', available: true}]}]};
    if (path === 'connections/start') throw new Busy();
    if (path === 'connections/flows') return {flows: [makeFlow()]};
    return {};
  });
  await h.context.LoomConnections.open('workbuddy', '', 'qr', 'global');
  await h.submit();
  assert.match(h.ui.title, /等待扫码/);
  assert.equal(h.dialog.open, true);
});
