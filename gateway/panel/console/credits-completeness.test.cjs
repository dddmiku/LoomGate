'use strict';
const assert=require('node:assert/strict');
const {test}=require('node:test');
const fs=require('node:fs');
const vm=require('node:vm');
const source=fs.readFileSync(__dirname+'/app.js','utf8');
const buckets=(overrides={})=>({within_1d:0,within_3d:0,within_7d:0,within_30d:0,later:0,unlimited:0,...overrides});
function seam(){
  const context={number:String};
  vm.createContext(context);
  vm.runInContext(source.slice(source.indexOf('  const EXPIRY_BUCKETS ='),source.indexOf('  async function creditsPage('))+'\nthis.soon=expiringSoon;this.expiry=expiryOf;this.summary=creditExpirySummary;this.compare=compareCreditRows;',context);
  return context;
}
test('unknown expiry is not zero; reported zero and complete zero buckets are zero',()=>{
  const c=seam();
  assert.equal(c.soon({remain:120,expiring:null},7),null);
  assert.equal(c.soon({remain:120},7),null);
  assert.equal(c.soon({remain:120,expiring:0},7),0);
  assert.equal(c.soon({remain:0,expiry:buckets()},7),0);
  assert.equal(c.soon({remain:120,expiry:{}},7),null);
});
test('mutually exclusive expiry buckets are accumulated and scalar fallback remains supported',()=>{
  const c=seam();
  assert.equal(c.soon({remain:160,expiry:buckets({within_1d:10,within_3d:20,within_7d:30,unlimited:100})},7),60);
  assert.equal(c.soon({remain:100,expiring:8},7),8);
  assert.equal(c.soon({remain:100,expiry:buckets(),expiring:8},7),8,'empty legacy buckets do not erase a reported scalar');
});
test('partial buckets and zero time preserve uncertainty in amount and next expiry',()=>{
  const c=seam();
  assert.equal(c.soon({remain:100,expiry:{within_1d:5}},7),null);
  const e=c.expiry({remain:100,expiry:{within_1d:5,next_end:'0001-01-01T00:00:00Z'}});
  assert.equal(e.next_end,'');
  assert.equal(e.complete,false);
});
test('summary distinguishes unknown, partial lower bound and a complete zero',()=>{
  const c=seam(),row=credits=>({credits});
  let s=c.summary([row({remain:30}),row({remain:20,expiring:null})]);
  assert.equal(s.soonKnown,0);assert.equal(s.soonUnknown,2);assert.equal(s.nextUnknown,2);
  s=c.summary([row({remain:30}),row({remain:20,expiring:5})]);
  assert.equal(s.soon,5);assert.equal(s.soonKnown,1);assert.equal(s.soonUnknown,1);
  s=c.summary([row({remain:30,expiry:buckets({unlimited:30})})]);
  assert.equal(s.soon,0);assert.equal(s.soonUnknown,0);assert.equal(s.nextUnknown,0);
});
test('unknown expiry sorts for review ahead of known dates and known nonexpiring balances',()=>{
  const c=seam();
  const rows=[{id:'never',credits:{remain:30,expiry:buckets({unlimited:30})}},{id:'soon',credits:{remain:5,expiry:buckets({within_1d:5,next_end:'2099-01-01T00:00:00Z'})}},{id:'unknown',credits:{remain:100}}];
  for(const sort of ['expiring','next'])assert.deepEqual(rows.slice().sort((a,b)=>c.compare(a,b,sort)).map(a=>a.id),['unknown','soon','never']);
});
