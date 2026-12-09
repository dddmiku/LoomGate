'use strict';
// 模型目录页已按用户要求整页移除（2026-12-09）。这条测试锁住它不要被加回来：
// 导航里没有入口、路由表里没有 models、也没有指向 #models 的跳转。
// 注意：密钥编辑里的模型选择器仍然需要 /api/models 数据接口，那不是这个页面。
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const html = fs.readFileSync(__dirname + '/index.html', 'utf8');
const source = fs.readFileSync(__dirname + '/app.js', 'utf8');

test('the model directory page is gone from the navigation and router', () => {
  assert.doesNotMatch(html, /href="#models"/, '导航里不应再有模型目录入口');
  const routes = source.slice(source.indexOf('  const routes = {'), source.indexOf('\n', source.indexOf('  const routes = {')));
  assert.doesNotMatch(routes, /models:/, '路由表里不应再有 models');
  const renderers = source.slice(source.indexOf('  const renderers='), source.indexOf('\n', source.indexOf('  const renderers=')));
  assert.doesNotMatch(renderers, /modelPage/, '渲染器不应再挂载模型页');
  assert.doesNotMatch(source, /async function modelPage\(/, '模型页函数应已删除');
});

test('no button still jumps to the removed model page', () => {
  // 服务页与账号页原本各有一个「查看模型/查看目录」按钮，页面删掉后它们会
  // 跳到空白路由，必须一起清掉。
  assert.doesNotMatch(source, /location\.hash='models'/, '不应再有跳转到已删除页面的代码');
  assert.doesNotMatch(source, /button\('provider-models'/, '服务页的「查看模型」按钮应已移除');
  assert.doesNotMatch(source, /button\('account-models'/, '账号页的「查看目录」按钮应已移除');
});

test('the model picker inside key editing still has a data source', () => {
  // 页面删了，但密钥编辑要选模型，这条数据链路必须留着。
  const picker = fs.readFileSync(__dirname + '/model-picker.js', 'utf8');
  assert.match(picker, /api\(force\?'models\/refresh':'models'/, '密钥模型选择器仍需读取 /api/models');
});
