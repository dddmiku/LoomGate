'use strict';
const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync(__dirname + '/app.js', 'utf8');

function pendingConsole(work) {
  const elements = new Map(), reads = [], openedLogs = [];
  const $ = selector => {
    if (!elements.has(selector)) elements.set(selector, {innerHTML:'', classList:{remove(){}}});
    return elements.get(selector);
  };
  const state = {version:1, route:'overview', providers:[], runs:[], schedules:[], tasks:[], taskNames:new Map(), taskAccounts:[]};
  const context = {state, $, Date, Map, Set,
    esc:value=>String(value??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c])),
    date:String, shortTime:String, providerName:String, taskLabel:(_,realm,key)=>key==='checkin'?'cn每日签到':key,
    heading:()=>'', button:(action,text,extra='')=>`<button data-action="${action}" ${extra}>${text}</button>`,
    notice:(text,kind='')=>`<div class="notice ${kind}">${text}</div>`,
    badge:(_,text)=>text, empty:String, table:(headers,rows)=>headers.join('|')+rows.map(row=>row.join('|')).join('\n'),
    providerCreditRows:()=>[], providerCreditPanel:()=>'', scheduleCreditReadback(){},
    sessionStorage:{getItem:()=>null}, async api(path){reads.push(path);return path==='workbench'?work:{};},
    async openPlanLog(row){openedLogs.push(row);}
  };
  vm.createContext(context);
  const slice = (from,to) => source.slice(source.indexOf(from),source.indexOf(to,source.indexOf(from)));
  vm.runInContext(slice('  const num =','  async function services(')+'\n'+slice('  function scheduleText(','  const taskErrors=')+'\n'+slice('  async function action(element)','  const wideNavigation=')+'\nthis.overview=overview;this.paint=paintTaskList;this.click=action;',context);
  return {context,state,$,reads,openedLogs};
}
const pending = overrides => ({provider_id:'workbuddy',account_id:'account-a',task_key:'checkin',task_name:'cn每日签到',period_key:'original-day',stage:'execute',uncertain_at:'2026-12-12T01:00:00Z',...overrides});
const history = Array.from({length:71},(_,i)=>({id:'old-'+i,provider_id:'workbuddy',task_key:'checkin',status:'uncertain'}));

test('overview clears the pending warning after confirmation despite 71 historical uncertain runs', async()=>{
  const {context,$}=pendingConsole({runs:history,pending_actions:[],pending_unidentified_count:0});
  await context.overview();
  assert.doesNotMatch($('#view').innerHTML,/71|待复核|次执行结果未确认|data-pending-task/);
});

test('overview groups current tasks by unique accounts and retains each original period and stage in read-only details',async()=>{
  const {context,$,reads,openedLogs}=pendingConsole({runs:history,pending_actions:[pending(),pending({period_key:'older-day',stage:'claim',uncertain_at:''}),pending({account_id:'account-b'})],pending_unidentified_count:0});
  await context.overview();
  const html=$('#view').innerHTML;
  assert.match(html,/cn每日签到[\s\S]*2 个账号待确认/);
  assert.match(html,/3 笔/);
  assert.match(html,/account-a[\s\S]*original-day[\s\S]*执行/);
  assert.match(html,/older-day[\s\S]*领取[\s\S]*时间未记录/);
  assert.match(html,/data-action="pending-log"[\s\S]*查看最近一轮日志/);
  assert.doesNotMatch(html,/71|解除状态|data-action="(?:run|retry)/);
  await context.click({dataset:{action:'pending-log',pendingIndex:'0'}});
  assert.equal(openedLogs.length,1);
  assert.equal(openedLogs[0].plan.provider_id,'workbuddy');
  assert.equal(openedLogs[0].plan.task_key,'checkin');
  assert.equal(openedLogs[0].pendingContext,true);
  assert.deepEqual(reads,['workbench','state']);
});

test('old workbench responses never manufacture a pending count from historical runs',async()=>{
  const {context,$}=pendingConsole({runs:history});
  await context.overview();
  assert.match($('#view').innerHTML,/待确认状态未读取/);
  assert.doesNotMatch($('#view').innerHTML,/71|次执行结果未确认/);
});

test('unknown pending metadata is shown separately without assigning a guessed task or account',async()=>{
  const {context,$}=pendingConsole({pending_actions:[],pending_unidentified_count:2});
  await context.overview();
  assert.match($('#view').innerHTML,/2 笔待确认记录缺少任务或账号信息/);
  assert.doesNotMatch($('#view').innerHTML,/cn每日签到|account-a|data-action="pending-log"/);
});

test('task pending indicator respects sequence and account scope and never historical status',()=>{
  const {context,state,$}=pendingConsole({});
  state.schedules=[{id:'plan-a',provider_id:'workbuddy',task_key:'pipeline',task_sequence:['checkin','growth/'],account_ids:['account-a'],enabled:true}];
  state.runs=history;
  state.pendingActions=[pending({account_id:'account-b'})];
  context.paint();
  assert.doesNotMatch($('#task-list').innerHTML,/等官方回执/);
  state.pendingActions=[pending()];
  context.paint();
  assert.match($('#task-list').innerHTML,/等官方回执/);
  state.pendingActions=[];
  context.paint();
  assert.doesNotMatch($('#task-list').innerHTML,/等官方回执/);
});
