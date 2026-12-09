'use strict';
const assert=require('node:assert/strict');
const {test}=require('node:test');
const fs=require('node:fs');
const vm=require('node:vm');
const source=fs.readFileSync(__dirname+'/app.js','utf8');
test('weekly plan survives edit and toggle serialization and displays its weekdays',()=>{
 const clean=source.slice(source.indexOf('  function cleanSchedule('),source.indexOf('  async function verifySchedule('));
 const format=source.slice(source.indexOf('  function scheduleText('),source.indexOf('  function paintTaskGuard('));
 const c={};vm.createContext(c);vm.runInContext(clean+format+';this.clean=cleanSchedule;this.format=scheduleText;',c);
 const plan={id:'autoclaw-weekly-credits',provider_id:'autoclaw',task_key:'weekly-credits',weekdays:[1],hours:[0],minute:5,timezone:'Asia/Shanghai',account_ids:['fixture'],enabled:false,once_per_day:true};
 const payload=c.clean(plan);assert.deepEqual([...payload.weekdays],[1]);assert.equal(c.format(payload),'每周一 00:05');
 payload.enabled=true;assert.deepEqual([...c.clean(payload).weekdays],[1]);
 assert.equal(c.format({hours:[9],minute:0}),'09:00');assert.equal(Object.hasOwn(c.clean({hours:[9]}),'weekdays'),false);
});
