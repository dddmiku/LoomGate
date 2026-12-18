'use strict';
// 密钥有效期回归：新控制台曾经漏掉「有效期」控件——后端 PATCH /keys/{id} 一直支持
// expires_at，但编辑弹窗只有名称/备注/模型/限流，用户因此完全无法修改有效期。
// 这里执行真实的 keyExpiryFields / keyExpiryFromForm / keyEditMatches。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync(__dirname + '/app.js', 'utf8');

function seam() {
  const start = source.indexOf('  function keyLimitsValue(');
  const end = source.indexOf('  async function mutateKey(', start);
  assert.ok(start >= 0 && end > start, 'seam not found');
  const context = {Date, Number, String, Object, JSON, Array, Math, esc: value => String(value ?? '')};
  vm.createContext(context);
  vm.runInContext(source.slice(start, end) + '\nthis.fields=keyExpiryFields;this.fromForm=keyExpiryFromForm;this.matches=keyEditMatches;', context);
  return context;
}

test('编辑弹窗包含有效期选择与自定义时间输入', () => {
  const {fields} = seam();
  const html = fields({expires_at: '2027-03-04T05:06:07Z'});
  assert.match(html, /name="expiry_mode"/);
  assert.match(html, /name="expiry_custom"/);
  assert.match(html, /value="custom" selected/, '已设置有效期的密钥应回填为自定义模式');
});

test('无有效期的密钥默认「无限制」且自定义输入隐藏', () => {
  const {fields} = seam();
  const html = fields(null);
  assert.match(html, /value="none" selected/);
  assert.match(html, /data-expiry-custom hidden/);
});

test('自定义时间转成 RFC3339，且拒绝过去时间', () => {
  const {fromForm} = seam();
  const future = new Date(Date.now() + 86400000);
  const pad = n => String(n).padStart(2, '0');
  const local = `${future.getFullYear()}-${pad(future.getMonth() + 1)}-${pad(future.getDate())}T${pad(future.getHours())}:${pad(future.getMinutes())}`;
  const ok = fromForm(new Map([['expiry_mode', 'custom'], ['expiry_custom', local]]), null);
  assert.ok(!ok.error, ok.error);
  assert.equal(new Date(ok.value).getTime() > Date.now(), true);

  const past = '2001-01-01T00:00';
  const bad = fromForm(new Map([['expiry_mode', 'custom'], ['expiry_custom', past]]), null);
  assert.match(bad.error, /晚于当前时间/);
});

test('未改动已设置的有效期时返回 unchanged，不把字段发出去', () => {
  const {fromForm} = seam();
  const preset = '2027-03-04T13:06';
  const result = fromForm(new Map([['expiry_mode', 'custom'], ['expiry_custom', preset]]), {expires_at: '2027-03-04T05:06:07Z', preset});
  assert.equal(result.unchanged, true);
});

test('改成无限制返回显式 null', () => {
  const {fromForm} = seam();
  const result = fromForm(new Map([['expiry_mode', 'none']]), {expires_at: '2027-03-04T05:06:07Z', preset: 'x'});
  // vm 里创建的对象原型与当前 realm 不同，不能 deepStrictEqual，按字段比。
  assert.equal(result.unchanged, undefined);
  assert.equal(result.error, undefined);
  assert.equal(result.value, null);
});

test('预设天数按当前时间往后推', () => {
  const {fromForm} = seam();
  const result = fromForm(new Map([['expiry_mode', '7']]), null);
  const days = (new Date(result.value).getTime() - Date.now()) / 86400000;
  assert.ok(days > 6.9 && days < 7.1, String(days));
});

test('读回核对按时间戳比较，能容忍 RFC3339 的纳秒与格式差异', () => {
  const {matches} = seam();
  const base = {id: 'key_1', name: 'n', note: '', models: [], limits: null};
  const saved = {...base, expires_at: '2027-03-04T05:06:07.123456789Z'};
  assert.equal(matches(saved, {...base, expires_at: '2027-03-04T05:06:07.123Z'}), true);
  assert.equal(matches(saved, {...base, expires_at: '2027-03-05T05:06:07Z'}), false);
});

test('请求没带 expires_at 时不做有效期核对', () => {
  const {matches} = seam();
  const base = {id: 'key_1', name: 'n', note: '', models: [], limits: null};
  assert.equal(matches({...base, expires_at: '2027-03-04T05:06:07Z'}, base), true);
});

test('global 回落 CN 开关参与保存后的读回核对', () => {
  const {matches} = seam();
  const base = {id: 'key_1', name: 'n', note: '', models: [], limits: null};
  assert.equal(matches({...base, global_fallback_to_cn: true}, {...base, global_fallback_to_cn: true}), true);
  assert.equal(matches({...base, global_fallback_to_cn: false}, {...base, global_fallback_to_cn: true}), false);
  assert.equal(matches(base, base), true);
});
