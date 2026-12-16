'use strict';
// 请求记录行的展开/收起是原地重绘，不走整页刷新。收起时如果对
// `open && node` 的结果调用 querySelector，会得到 TypeError，点击处理器把它
// 吞成一条「操作未完成，请刷新状态后重试」的提示。锁定这条回归。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');

const source = fs.readFileSync(__dirname + '/app.js', 'utf8');

function harness(openInitially) {
  const start = source.indexOf('  function toggleRequestRow(');
  const end = source.indexOf('  // /api/update ', start);
  assert.ok(start >= 0 && end > start, 'toggleRequestRow not found');

  const state = {requestRows: [{request_id: 'req_1'}], logOpen: new Set(openInitially ? ['req_1'] : [])};
  const reads = [];
  const detailQueries = [];

  function node(tag) {
    return {
      tag, children: [], nextElementSibling: null,
      classList: {contains: () => false},
      querySelector(selector) { detailQueries.push(selector); return null; },
      after() {}, replaceWith() {},
    };
  }
  const current = node('tr');
  const document = {
    querySelector(selector) {
      assert.match(selector, /^tr\[data-request-row="0"\]$/);
      return current;
    },
    createElement() {
      const tbody = node('tbody');
      Object.defineProperty(tbody, 'innerHTML', {
        set(html) {
          // requestRow 在展开时输出两行（主行 + 明细行），收起时只有一行。
          tbody.children = [...html.matchAll(/<tr/g)].map(() => node('tr'));
        },
      });
      return tbody;
    },
  };

  const sandbox = {
    state, document,
    requestRow: (_r, _i, open) => (open ? '<tr></tr><tr></tr>' : '<tr></tr>'),
    loadRequestAttemptDetails: (_node, id) => { reads.push(id); },
  };
  const toggleRequestRow = vm.runInNewContext(
    source.slice(start, end) + '\ntoggleRequestRow', sandbox);
  return {toggleRequestRow, state, reads, detailQueries};
}

test('collapsing a request row does not throw or touch a detail node', () => {
  const h = harness(true);
  assert.doesNotThrow(() => h.toggleRequestRow(0));
  assert.equal(h.state.logOpen.has('req_1'), false);
  assert.deepEqual(h.reads, []);
  assert.deepEqual(h.detailQueries, [], ' collapsed row has no detail node to read');
});

test('expanding a request row only reads the attempt detail when the panel asks for it', () => {
  const h = harness(false);
  assert.doesNotThrow(() => h.toggleRequestRow(0));
  assert.equal(h.state.logOpen.has('req_1'), true);
  assert.equal(h.detailQueries.length >= 1, true);
});

test('expand then collapse leaves no request marked open and never fetches detail', () => {
  const h = harness(false);
  h.toggleRequestRow(0);
  h.toggleRequestRow(0);
  assert.equal(h.state.logOpen.has('req_1'), false);
  assert.deepEqual(h.reads, []);
});
