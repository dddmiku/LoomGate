'use strict';
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync(__dirname+'/app.js','utf8');
const plan = {id:'plan-a',provider_id:'workbuddy',task_key:'checkin',account_ids:['a','b']};
const run = (id,overrides={}) => ({id,provider_id:'workbuddy',task_key:'checkin',account_ids:['a','b'],status:'failed',started_at:'2026-12-12T02:00:00Z',...overrides});
function history(rows){
  const context={state:{runs:rows},esc:String,shortTime:String,badge:(_,text)=>text};
  vm.createContext(context);
  vm.runInContext(source.slice(source.indexOf('  function planKeyMatches('),source.indexOf('  function paintTaskList('))+'\nthis.latest=planLatestRun;this.cell=planLastRunCell;',context);
  return context;
}
test('unrelated account or schedule success does not replace this plan failure',()=>{
  const h=history([run('other-account',{account_ids:['c'],status:'succeeded'}),run('other-plan',{schedule_id:'plan-b',status:'succeeded'}),run('own',{schedule_id:'plan-a'})]);
  assert.equal(h.latest(plan).id,'own');
  assert.match(h.cell(plan),/data-plan-last-run="failed"/);
});
test('newer manual execution of the same full scope counts regardless of account order',()=>{
  const h=history([run('manual',{account_ids:['b','a'],status:'succeeded'}),run('own',{schedule_id:'plan-a'})]);
  assert.equal(h.latest(plan).id,'manual');
});
test('subset retry is displayed separately and cannot turn whole-plan failure into success',()=>{
  const h=history([run('retry',{schedule_id:'plan-a',account_ids:['a'],status:'succeeded'}),run('whole',{schedule_id:'plan-a'})]);
  assert.equal(h.latest(plan).id,'whole');
  const html=h.cell(plan);
  assert.match(html,/data-plan-last-run="failed"/);
  assert.match(html,/data-plan-partial-run="succeeded"/);
  assert.match(html,/部分范围/);
});
test('only partial history is not labelled a whole-plan success',()=>{
  const h=history([run('subset',{account_ids:['a'],status:'succeeded'})]);
  assert.equal(h.latest(plan),null);
  assert.match(h.cell(plan),/尚无整范围执行/);
  assert.doesNotMatch(h.cell(plan),/data-plan-last-run="succeeded"/);
});
test('superset accounts, stale edited scope and wrong provider do not belong to the plan',()=>{
  const h=history([run('superset',{account_ids:['a','b','c']}),run('edited',{schedule_id:'plan-a',account_ids:['c']}),run('provider',{provider_id:'trae'})]);
  assert.equal(h.latest(plan),null);
  assert.doesNotMatch(h.cell(plan),/data-plan-(?:last|partial)-run/);
});
test('sequence order and module selectors distinguish full work from a subtask',()=>{
  const sequence={...plan,task_key:'pipeline',task_sequence:['travel/','growth/']};
  const h=history([run('subtask',{task_key:'growth/live',status:'succeeded'}),run('reordered',{task_key:'pipeline',task_sequence:['growth/','travel/'],status:'succeeded'}),run('sequence',{task_key:'pipeline',task_sequence:['travel/','growth/']})]);
  assert.equal(h.latest(sequence).id,'sequence');
  assert.match(h.cell(sequence),/部分范围/);
  assert.equal(history([run('one',{task_key:'growth/live'})]).latest({...plan,task_key:'growth/'}),null);
});
test('an explicit account subset is partial for a dynamic all-account plan',()=>{
  const all={...plan,account_ids:[]};
  const h=history([run('retry',{schedule_id:'plan-a',account_ids:['a'],status:'succeeded'}),run('all',{schedule_id:'plan-a',account_ids:[]})]);
  assert.equal(h.latest(all).id,'all');
  assert.match(h.cell(all),/data-plan-partial-run="succeeded"/);
});
