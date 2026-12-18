'use strict';
(() => {
  const $ = (selector, root = document) => root.querySelector(selector);
  const esc = value => String(value ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  const date = value => value && !String(value).startsWith('0001-') ? new Date(typeof value === 'number' ? value * 1000 : value).toLocaleString('zh-CN', {hour12:false}) : '—';
  // Go 的 time.Time 零值会序列化成 0001-01-01；只有可解析的时间才是
  // 真实构建、发布或检查时间，不能把零值/Invalid Date展示给运维。
  const validUpdateTime = value => {
    if(typeof value !== 'string' || !value.trim() || value.startsWith('0001-')) return false;
    const parsed = Date.parse(value);
    return Number.isFinite(parsed);
  };
  // 旧版任务日志的顶栏口径：「最近一次 11-09 22:26」，不带年份与秒。
  const shortTime = value => {
    if(!value||String(value).startsWith('0001-')) return '—';
    const d = new Date(typeof value === 'number' ? value * 1000 : value);
    if(isNaN(d.getTime())) return '—';
    const p = n => String(n).padStart(2,'0');
    return `${p(d.getMonth()+1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
  };
  const number = value => typeof value === 'number' ? value.toLocaleString('zh-CN') : '—';
  const token = value => window.LoomGateTokens.html(value);
  const state = {route:'', version:0, controller:null, providers:null, models:[], catalogs:[], search:'', capability:'', taskProvider:'', tasks:[], taskAccounts:[], usageRange:null, taskCache:null, schedules:[], runs:[], keys:[], pending:new Set(), poll:null, taskLogGeneration:0};
  // Task names are a display convenience, not state: remember the last names the
  // server actually returned so a page refresh on 执行计划/执行记录 still shows
  // "每日签到" instead of a raw task key or "已保存的任务". Bounded and best-effort.
  const taskNameKey='loomgate.taskNames',taskNameLimit=600;
  function loadTaskNames(){const map=new Map();try{const raw=JSON.parse(localStorage.getItem(taskNameKey)||'{}');if(raw&&typeof raw==='object')for(const [k,v] of Object.entries(raw))if(typeof k==='string'&&typeof v==='string'&&v)map.set(k,v);}catch{}return map;}
  function saveTaskNames(map){try{const out={};let n=0;for(const [k,v] of map){if(n++>=taskNameLimit)break;out[k]=v;}localStorage.setItem(taskNameKey,JSON.stringify(out));}catch{}}
  state.taskNames=loadTaskNames();
  function taskLabel(provider,realm,key){
    if(!key)return '全部任务';
    // This stable task key always means WorkBuddy CN, including old saved plans.
    if(provider==='workbuddy'&&key==='checkin')return 'cn每日签到';
    // 迁移计划用「模块/」前缀表达「该模块当前的全部任务」。没有它时计划页会显示成「全部任务」——那会把「成长中心这条流水线」误读成「所有服务的所有任务」，执行范围被描述得比真实的大得多。
    if(key.endsWith('/')){
      const module=key.slice(0,-1),names=state.taskNames;
      const byModule=names?.get(provider+'\u0000'+(realm||'')+'\u0000'+module)||names?.get(provider+'\u0000\u0000'+module)||state.tasks.find(t=>t.provider_id===provider&&(t.key===module||t.key.startsWith(key)))?.name;
      const moduleNames={growth:'成长任务',travel:'Buddy 旅行',redeem:'连登奖励兑换',makeup:'日历补登'};
      return (byModule||moduleNames[module]||module)+'（全部任务）';
    }
    if(key==='*')return '全部任务';
    const sequenceLabels={'growth-sequence':'成长中心有序流水线','checkin-balance-sequence':'签到与余额刷新'};
    const sequenceName=sequenceLabels[key];
    if(sequenceName)return sequenceName;
    const names=state.taskNames,rk=realm||'';
    const known=names?.get(provider+'\u0000'+rk+'\u0000'+key)||names?.get(provider+'\u0000\u0000'+key)||state.tasks.find(t=>t.provider_id===provider&&t.key===key)?.name;
    if(known)return known;
    const legacy={checkin:'每日签到',balance:'余额刷新',travel:'Buddy 旅行',keepalive:'账号会话保活',growth:'成长任务',redemption:'连登奖励兑换',redeem:'连登奖励兑换',makeup:'日历补登',resources:'成长资源状态',compensation:'补偿领取',lottery:'盲盒抽奖',buddy_box:'Buddy 盲盒'};
    return legacy[key]||key;
  }
  const routes = {overview:['','工作台','先处理需要关注的事项。'], providers:['CONNECTIONS','服务接入','按服务查看已接入账号与真实可用能力。'], accounts:['IDENTITIES','账号','集中查看启用状态、积分与最近模型活动。'], credits:['CREDITS','积分详情','按到期紧迫度查看余额，找出即将作废的积分。'], tasks:['AUTOMATION','任务','按分区查看任务、定时与运行状态。'], runs:['ACTIVITY','执行记录','查看每次派发、执行与服务端复核的结果。'], usage:['OBSERVABILITY','用量','查看网关累计请求与上游报告的用量。'], logs:['REQUEST HISTORY','请求记录','按请求查看模型、状态和耗时，不展示消息内容。'], keys:['API KEYS','API 密钥','用于调用模型接口的密钥；与面板登录账号无关。'], migration:['MIGRATION','迁移','只读核对迁移标记与工具状态；导入需离线确认。'], settings:['PREFERENCES','工作区设置','管理显示偏好、会话与迁移准备。']};
  const labels = {ready:'目录已同步',stale:'旧缓存',unavailable:'暂不可用',disabled:'已停用',queued:'等待执行',running:'执行中',migration_paused:'迁移暂停',succeeded:'已核验完成',failed:'失败',canceled:'已取消',skipped:'已跳过',manual_action:'需要人工',discover:'发现',inspect:'检查',execute:'执行',claim:'领取',verify:'复核'};
  const errorLabels = {login_required:'登录已失效，请在对应服务重新登录。',doubao_no_account:'尚未添加豆包账号，请导入 Cookie。',doubao_session_invalid:'豆包 Cookie 无效或已过期，请重新导入。',doubao_empty_answer:'上游返回了空回答，请重试。',access_token_expired:'访问令牌已过期，请重新导入 AutoClaw 凭证。',autoclaw_no_account:'尚未添加 AutoClaw 账号。',autoclaw_session_invalid:'AutoClaw 凭证无效，请重新导入。',autoclaw_empty_answer:'上游返回了空回答，请重试。',accounts_unavailable:'账号存储读取失败，请检查服务状态。',catalog_timeout:'目录读取超时，请稍后重试。',migration_timeout:'迁移预检超时：旧工作区可能过大或磁盘较慢，未写入任何文件；可改为在命令行离线执行预检。',catalog_failed:'目录读取失败，请稍后重试。',catalog_unavailable:'上游目录暂不可用。',account_not_found:'账号已不存在，请刷新账号列表。',schedule_not_saved:'计划未保存，请检查时间、时区和任务范围。',run_rejected:'执行请求未被接受，可能已有任务正在运行。',authentication_busy:'该服务还有一个登录窗口未结束，请先完成或取消它，再添加下一个账号。',authentication_request_invalid:'登录请求无效，请重新选择服务与登录方式。',authentication_not_found:'该登录流程已不存在，请重新发起。',authentication_storage_unavailable:'登录状态存储不可用，请检查服务状态。',operation_unconfirmed:'操作结果未确认，请核验官方界面后取消或重新接入。',account_save_failed:'账号保存失败，请检查服务状态。',provider_vault_unavailable:'账号库不可用，登录结果未能保存。',unauthorized:'管理会话已过期，请重新登录。'};
  Object.assign(errorLabels,{desktop_cleanup_uncertain:'客户端清理状态未确认，请检查官方客户端后再试。',desktop_ownership_lost:'本次连接的归属已变化，请重新连接官方客户端。',desktop_submission_uncertain:'请求可能已提交，请先核对官方服务状态，避免重复提交。',composer_not_empty:'官方客户端有未发送内容，请先保留或处理草稿。',desktop_model_unavailable:'当前账号的实时目录中没有此模型，请刷新目录。',desktop_native_tools_unsupported:'该请求需要官方任务运行时，但当前选择或任务上下文不匹配，未发送。',provider_output_budget_unsupported:'官方签名请求没有可兑现的输出 token 上限，本次未发送。',provider_system_instructions_unsupported:'官方签名构造器没有可验证的系统指令字段，本次未发送。'});
  const badge = (value, text) => `<span class="badge ${['failed','unavailable'].includes(value)?'bad':['stale','manual_action'].includes(value)?'warn':['disabled','skipped','canceled'].includes(value)?'neutral':''}" data-status="${esc(value)}">${esc(text || labels[value] || value)}</span>`;
  const button = (action, text, extra = '', cls = '') => `<button data-action="${action}" class="${cls}" ${extra}>${text}</button>`;
  const empty = (title, detail = '') => `<div class="empty"><span class="empty-icon" aria-hidden="true">◇</span><h3>${esc(title)}</h3><p>${esc(detail)}</p></div>`;
  const notice = (text, kind='') => `<div class="notice ${kind}" role="status">${esc(text)}</div>`;
  const options = (rows, value) => rows.map(([id,name]) => `<option value="${esc(id)}" ${id===value?'selected':''}>${esc(name)}</option>`).join('');
  const providerName = id => state.providers?.find(p=>p.id===id)?.name || id;
  const creditIsPending=c=>Boolean(c?.pending||c?.error_code==='credit_pending');
  // 已停用的账号本来就不参与服务：它查不到余额不是「未知/失败」，而是「已停用未查询」。
  // 停用有两种来源：文件层 .disabled（enabled=false / disabled=true）与池级 disabled。
  // 已经读到的余额照常计入（和首页同一份口径），只是不再把「没查到」记成失败。
  const creditSkipLabel=a=>a.enabled===false||a.disabled===true?'已停用':a.pool?.disabled===true?'池内不可用':'';
  const creditSkipped=a=>Boolean(creditSkipLabel(a));
  // 旧版快照只有错误码。仅临期查询失败时，仍可统计钱包余额（包括 0）。
  function currentCredit(c){
    if(!c||c.stale||creditIsPending(c))return null;
    if(c.error_code==='autoclaw_expiring_unavailable')return {remain:c.remain};
    if(c.error_code||c.error||c.ok===false)return null;
    return c;
  }
  const creditAmount=(amount,complete)=>typeof amount==='number'?`${complete?'':'≥ '}${number(amount)}`:'未知';
  function providerCreditRows(st){
    const rows=[];
    const legacy=[['workbuddy','WorkBuddy'],['trae','Trae']];
    for(const [id,label] of legacy){
      const accounts=(st?.accounts||[]).filter(a=>{const provider=String(a.provider||'').toLowerCase();if((provider&&provider!==id)||/doubao/i.test(a.domain||''))return false;return id==='trae'?(a.realm==='trae'||/trae/i.test(a.domain||'')):(a.realm==='cn'||a.realm==='global'||(!a.realm&&!/trae/i.test(a.domain||'')));});
      if(!accounts.length) continue;
      let remain=0,expiring=0,ok=0,expiringOK=0,failed=0,skipped=0;
      for(const a of accounts){
        const c=currentCredit(a.credits);
        if(!c){if(creditSkipped(a))skipped++;else if(a.credits&&!creditIsPending(a.credits))failed++;continue;}
        if(!Number.isFinite(c.remain))continue;
        remain+=c.remain;ok++;
        if(Number.isFinite(c.expiring)){expiring+=c.expiring;expiringOK++;}
      }
      rows.push({id,label,remain:ok?remain:null,expiring:expiringOK?expiring:null,accounts:accounts.length,ok,failed,skipped,unknown:Math.max(0,accounts.length-ok-failed-skipped),complete:ok===accounts.length,expiringComplete:expiringOK===accounts.length});
    }
    for(const p of (state.providers||[])){
      if(p.id!=='autoclaw') continue;
      const c=p.credit_totals||{};
      const accounts=c.accounts??p.accounts?.total??0,ok=c.ok??0,failed=c.failed??0;
      rows.push({id:p.id,label:p.name||'AutoClaw',remain:c.remain??null,expiring:c.expiring??null,accounts,ok,unknown:Math.max(0,accounts-ok-failed),failed,complete:ok===accounts,expiringComplete:c.complete===true&&typeof c.expiring==='number'});
    }
    return rows;
  }
  function providerCreditPanel(rows,pendingLegacy=false,pendingAuto=false){
    if(!rows.length)return `<div class="ov-empty">${pendingLegacy||pendingAuto?'查询中':'暂无积分数据'}</div>`;
    return `<div class="provider-credit-list">${rows.map(c=>{
      const pending=c.id==='autoclaw'?pendingAuto:pendingLegacy;
      return `<div class="ov-realm provider-credit" data-credit-provider="${esc(c.id)}"><span>${esc(c.label)}<small>${c.ok}/${c.accounts} 个账号已读取${c.skipped?` · ${c.skipped} 个已停用未查询`:''}${c.failed?` · ${c.failed} 失败`:''}${c.unknown?` · ${c.unknown} ${pending?'查询中':'未知'}`:''}</small></span><b>余额 ${creditAmount(c.remain,c.complete)} <em>· 临期 ${creditAmount(c.expiring,c.expiringComplete)}</em></b></div>`;
    }).join('')}</div>`;
  }
  function scheduleCreditReadback(isCurrent,read,paint){
    // 普通快照读回，指数退避；只回读明确在途的余额，最多 7 次，不走 refresh=1。
    const delays=[1000,2000,4000,8000,15000,30000,60000];
    const next=i=>{
      state.creditTimer=setTimeout(async()=>{
        if(!isCurrent())return;
        let result;
        try{result=await read();}catch{if(isCurrent())paint(null,false);return;}
        if(!isCurrent())return;
        const more=paint(result,i+1<delays.length);
        if(more&&i+1<delays.length)next(i+1);
      },delays[i]);
    };
    next(0);
  }
  function accountCreditSummary(rows,querying=true){
    if(!rows.length) return '';
    let remain=0,expiring=0,ok=0,expiringKnown=0,pending=0,failed=0,unknown=0,skipped=0;
    for(const a of rows){
      const c=currentCredit(a.credits);
      if(Number.isFinite(c?.remain)){ok++;remain+=c.remain;if(Number.isFinite(c.expiring)){expiringKnown++;expiring+=c.expiring;}}
      else if(creditSkipped(a)) skipped++;
      else if(creditIsPending(a.credits)&&querying) pending++;
      else if(creditIsPending(a.credits)) unknown++;
      else if(a.credits&&!c) failed++;
      else unknown++;
    }
    const partial=ok<rows.length;
    const balance=ok?`${partial?'≥ ':''}${number(remain)}`:'—';
    const expiringText=expiringKnown?`${expiringKnown<rows.length?'≥ ':''}${number(expiring)}`:'—';
    const expiringUnknown=ok-expiringKnown;
    const status=skipped||failed||pending||unknown||expiringUnknown?`${ok}/${rows.length} 个账号已读取${skipped?` · ${skipped} 个已停用未查询`:''}${failed?` · ${failed} 失败`:''}${pending?` · ${pending} 查询中`:''}${unknown?` · ${unknown} 未知`:''}${expiringUnknown?` · ${expiringUnknown} 个临期额未返回`:''}`:'全部账号已读取';
    return `<section class="ov-panel account-credit-summary"><div class="ov-ph"><h2>当前服务积分</h2><span>${esc(status)}</span></div><div class="ov-cells"><div><span>总余额${partial?'（已知下限）':''}</span><b>${balance}</b></div><div><span>即将过期${expiringKnown<rows.length?'（已知下限）':''}</span><b class="${expiring?'warn':''}">${expiringText}</b></div><div><span>已读取账号</span><b>${ok} / ${rows.length}</b></div><div><span>未知 / 失败</span><b>${unknown+pending+failed+expiringUnknown}</b></div></div></section>`;
  }
  function accountCreditCell(credit,querying,skipped=''){
    const current=currentCredit(credit);
    // 已停用的账号不在服务里：没有余额快照时说明它没被查询，而不是显示成「读取失败」。
    if(skipped&&!current)return `<span class="muted">${esc(skipped)}，未查询</span>`;
    const hasBalance=Number.isFinite(current?.remain);
    if(!current&&Number.isFinite(credit?.remain)){
      const status=creditIsPending(credit)?(querying?'查询中':'未读取'):'刷新失败';
      return `<span>${number(credit.remain)}</span><p class="muted">${status}，显示上次余额</p>`;
    }
    let amount='未读取';
    if(hasBalance)amount=number(credit.remain);
    else if(creditIsPending(credit)){if(querying)amount='查询中';}
    else if(credit?.error_code==='upstream_not_reported')amount='上游未返回';
    else if(credit?.error_code||credit?.error||credit?.ok===false)amount='读取失败';
    const expiryText=current?.expiring_text||(typeof current?.expiry==='string'&&current.expiry?(current.fetched_at?current.expiry:date(current.expiry)):null);
    const expiry=Number.isFinite(current?.expiring)?current.expiring>0?`<p class="credit-expiring" data-expiring="${esc(current.expiring)}">其中 ${number(current.expiring)} 即将过期${expiryText?' · '+esc(expiryText):''}</p>`:'':hasBalance?'<p class="muted">临期积分未知</p>':'';
    return `<span class="${hasBalance?'':'muted'}">${amount}</span>${expiry}`;
  }
  function providerFilter(id, value) {
    return `<div class="provider-filter"><span id="${id}-label" class="filter-label">服务</span><div id="${id}" class="provider-choices" role="group" aria-labelledby="${id}-label">${(state.providers||[]).map(p=>`<button type="button" data-provider-choice="${esc(p.id)}" aria-pressed="${p.id===value}">${esc(p.name)}</button>`).join('')}</div></div>`;
  }
  function bindProviderFilter(id, change) {
    $('#'+id).onclick=async e=>{
      const target=e.target.closest('[data-provider-choice]');if(!target||target.getAttribute('aria-pressed')==='true')return;
      const value=target.dataset.providerChoice;
      change(value);
      const refresh=reload(),generation=state.version;
      await refresh;
      if(generation===state.version)[...document.querySelectorAll('#'+id+' button')].find(b=>b.dataset.providerChoice===value)?.focus({preventScroll:true});
    };
  }
  const accountIcon='<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="8" r="3.5"/><path d="M5 21v-2a7 7 0 0 1 14 0v2"/></svg>';
  const accountScope = id => `<button type="button" id="${id}" class="account-scope" aria-haspopup="dialog" disabled>${accountIcon}<span><small>账号范围</small><strong>正在读取账号…</strong></span></button>`;
  function bindAccountScope(id, rows, value, allLabel, change) {
    const trigger=$('#'+id),label=(value?rows.find(a=>a.id===value)?.nickname||value:allLabel);
    trigger.disabled=false;trigger.setAttribute('aria-label','账号范围：'+label+'，更改');
    trigger.innerHTML=`${accountIcon}<span><small>账号范围</small><strong>${esc(label)}</strong></span><span class="scope-change">更改 <span aria-hidden="true">›</span></span>`;
    trigger.onclick=()=>{
      const route=state.route;
      const choice=(key,title,detail)=>`<button type="button" class="account-choice" data-account-choice="${esc(key)}" aria-pressed="${key===value}"><span class="choice-mark" aria-hidden="true">${key===value?'✓':''}</span><span><strong>${esc(title)}</strong><small>${esc(detail)}</small></span></button>`;
      openDialog('选择账号范围',`<p class="scope-description">${esc(providerName(state.taskProvider))} · 选择账号后立即应用</p><label class="scope-search">搜索账号<input id="scope-search" type="search" autocomplete="off" placeholder="输入账号标识" autofocus></label><div id="scope-all">${choice('',allLabel,`${rows.length} 个账号`)}</div><div class="scope-results"><p id="scope-count" class="small muted" role="status" aria-live="polite"></p><div id="scope-accounts" class="account-choices"></div></div><div class="scope-footer">${button('close','取消','','quiet')}</div>`,'account-dialog');
      const draw=()=>{
        const query=$('#scope-search').value.trim().toLowerCase(),filtered=rows.filter(a=>(a.id+' '+(a.nickname||'')+' '+(a.mobile||'')+' '+(a.enterpriseId||'')).toLowerCase().includes(query));
        $('#scope-count').textContent=`${query?'匹配':'可选'} ${filtered.length} 个账号`;
        $('#scope-accounts').innerHTML=filtered.length?filtered.map(a=>choice(a.id,a.nickname||a.id,a.id+' · '+(a.enabled?(a.realm==='global'?'国际区 · 已启用':a.realm==='cn'?'国内区 · 已启用':'已启用'):'已停用 · 可查看目录状态'))).join(''):empty(query?'没有匹配的账号':'暂无可选账号',query?'试试其他账号标识，或清空搜索。':'接入并启用账号后，可在这里切换范围。');
      };
      const select=async e=>{
        const target=e.target.closest('[data-account-choice]');if(!target)return;
        const next=target.dataset.accountChoice;closeDialog();
        if(next!==value){try{await change(next);}catch(err){if(err.name!=='AbortError')toast(err instanceof APIError?err.message:'账号范围未能读取，请重试。');}}
        if(state.route===route)$('#'+id)?.focus({preventScroll:true});
      };
      $('#scope-all').onclick=select;$('#scope-accounts').onclick=select;$('#scope-search').oninput=draw;draw();$('#scope-search').focus();
    };
  }
  function toast(text) { $('#toast').textContent = text; $('#toast').hidden = false; clearTimeout(toast.timer); toast.timer = setTimeout(()=>$('#toast').hidden=true,6000); }
  function heading(actions='') { const r=routes[state.route]; return `<div class="page-heading"><div><h1>${r[1]}</h1><p>${r[2]}</p></div><div class="actions">${actions}</div></div>`; }
  function table(headers, rows) { return `<div class="table-wrap"><table class="responsive"><thead><tr>${headers.map(x=>`<th>${esc(x)}</th>`).join('')}</tr></thead><tbody>${rows.map(row=>`<tr>${row.map((cell,i)=>`<td data-label="${esc(headers[i])}"><div>${cell}</div></td>`).join('')}</tr>`).join('')}</tbody></table></div>`; }
  class APIError extends Error { constructor(code,status,detail='') { super(detail || errorLabels[code] || (status===403?'没有执行此操作的权限，请重新登录。':status===429?'请求过于频繁，请稍后重试。':'请求未完成，请检查服务状态后重试。')); this.code=code; this.status=status; } }
  function requestTimeout(path){return path==='connections/start'||path==='connections/step'?40000:path==='migration/preflight'?120000:path==='credit'?125000:path==='update/check'?65000:18000;}
  function timeoutErrorCode(path){return path==='migration/preflight'?'migration_timeout':'catalog_timeout';}
  async function api(path, {body, signal=state.controller?.signal, allowNotOK=false} = {}) {
    const controller=new AbortController(), abort=()=>controller.abort();
    if(signal?.aborted) controller.abort(); else signal?.addEventListener('abort',abort,{once:true});
    // 迁移预检在服务端有 120s 的时间预算（要遍历并摘要整个旧工作区），
    // 客户端 18s 就掐断会让慢盘上的正常预检变成失败；超时文案也必须区分，
    // 否则用户看到的是「目录读取超时」——那是模型目录，不是迁移。
    const timer=setTimeout(()=>controller.abort(),requestTimeout(path));
    try {
      const response=await fetch('api/'+path,{method:body===undefined?'GET':'POST',credentials:'same-origin',cache:'no-store',signal:controller.signal,headers:body===undefined?{}:{'Content-Type':'application/json','X-Admin-Request':'1'},body:body===undefined?undefined:JSON.stringify(body)});
      const data=await response.json();
      if(response.status===401)state.usageSnapshot=null;
      if(!response.ok || data.ok===false && !allowNotOK) throw new APIError(data.error || data.error_code || 'request_failed',response.status,typeof data.message==='string'?data.message:'');
      $('#sync-time').textContent='同步于 '+new Date().toLocaleTimeString('zh-CN',{hour12:false});
      return data;
    } catch(e) { if(e.name==='AbortError' && !signal?.aborted) throw new APIError(timeoutErrorCode(path),408); throw e; }
    finally { clearTimeout(timer); signal?.removeEventListener('abort',abort); }
  }
  async function providers(refresh=false) {
    const walletSnapshotDue=(state.route==='overview'||state.route==='providers')&&Date.now()-(state.providerCreditReadAt||0)>=60_000;
    if(refresh||!state.providers||state.providersDirty||walletSnapshotDue){
      const generation=state.version;
      const data=await api('workbench/providers');
      if(generation!==state.version)return;
      if(!Array.isArray(data.providers))throw new APIError('request_failed',502);
      state.providers=data.providers;state.providersDirty=false;state.providerCreditReadAt=Date.now();
    }
    return state.providers;
  }
  // One bounded read loop per page. Hidden tabs stop traffic; resuming catches
  // up immediately. No overlapping reads, background mutations or UI spinners.
  function createReadMonitor({path,apply,isCurrent,status=()=>{},interval=3000,immediate=true}) {
    let timer=null,controller=null,busy=false,stopped=false,paused=false,failures=0,revision='',catchUp=false;
    const active=()=>!stopped&&!paused&&!document.hidden&&isCurrent();
    const schedule=delay=>{clearTimeout(timer);if(active())timer=setTimeout(tick,delay);};
    const stop=()=>{stopped=true;clearTimeout(timer);controller?.abort();document.removeEventListener('visibilitychange',visibility);window.removeEventListener('focus',focus);};
    async function tick(){
      if(!active()||busy)return;busy=true;catchUp=false;controller=new AbortController();
      try{
        const base=typeof path==='function'?path():path;
        const query=base+(revision?(base.includes('?')?'&':'?')+'revision='+encodeURIComponent(revision):'');
        const data=await api(query,{signal:controller.signal});
        if(!active())return;
        if(data.not_modified===true&&(!revision||data.revision!==revision))throw new Error('snapshot_revision_mismatch');
        if(data.not_modified!==true)await apply(data);
        if(!active())return;
        revision=typeof data.revision==='string'&&/^[0-9a-f]{64}$/.test(data.revision)?data.revision:'';failures=0;status('live');
      }catch(e){
        if(!active()||e.name==='AbortError')return;
        if(e.status===401||e.status===403){status('unauthorized');stop();return;}
        failures++;status('retrying');
      }finally{busy=false;controller=null;schedule(catchUp?0:Math.min(60000,interval*2**Math.min(failures,5)));}
    }
    function soon(){catchUp=true;schedule(0);}
    function visibility(){clearTimeout(timer);if(document.hidden){controller?.abort();status('hidden');}else if(!paused){soon();}}
    function focus(){soon();}
    document.addEventListener('visibilitychange',visibility);window.addEventListener('focus',focus);
    schedule(immediate?0:interval);
    return {stop,refresh(){revision='';soon();},setPaused(value){paused=!!value;clearTimeout(timer);if(paused){catchUp=false;controller?.abort();status('paused');}else soon();}};
  }
  // 服务端 /api/state 的 AuthSummary 带了三项旧版账号信息，控制台曾把它们整体
  // 丢掉：parsable（凭证文件能否解析）、mobile（Trae 掩码手机号）、
  // enterpriseId（WorkBuddy 企业租户）。丢掉 parsable 的后果最重——损坏或旧格式
  // 的账号文件和「已启用但还没被池加载」在界面上完全一样，用户看不出为什么这个号
  // 从不工作。这里原样保留，并在渲染时单独说明。
  function authSummaryRow(a) {
    return {id:a.uid,nickname:a.nickname||'',enabled:!a.disabled,expires_at:a.expiresAt,realm:a.realm,
      pool:a.pool||null,credits:a.credits||null,mobile:a.mobile||'',enterpriseId:a.enterpriseId||'',
      parsable:a.parsable!==false};
  }
  function credentialWarning(a) {
    if(a.parsable!==false) return '';
    return '账号文件存在但无法解析，网关不会加载它；请重新登录，或核对旧版凭证格式后再启用。';
  }
  async function accountsFor(provider,options,onSnapshot) {
    const p=state.providers.find(p=>p.id===provider);
    if(p?.catalog_scope==='account') return (await api('workbench/accounts',options)).accounts.filter(a=>a.provider===provider).map(a=>({id:a.id,nickname:a.nickname||'',mobile:a.mobile||'',botId:a.bot_id||'',verifiedAt:a.verified_at||null,enabled:a.enabled,expires_at:a.expires_at,revision:a.revision,credits:a.credits||null}));
    const data=await api('state',options);
    onSnapshot?.(data);
    return (data.accounts || []).map(a=>({...a,realm:a.realm||(/trae/i.test(a.domain||'')?'trae':/workbuddy\.ai/i.test(a.domain||'')?'global':'cn')})).filter(a=>provider==='trae'?a.realm==='trae':a.realm==='cn'||a.realm==='global').map(a=>{
      const row=authSummaryRow(a),c=row.credits;
      if(data.creditPending&&typeof c?.remain!=='number'&&!c?.error&&c?.ok!==false)row.credits={...c,pending:true};
      return row;
    });
  }
  function fail(e) {
    if(e.name==='AbortError')return;
    const view=$('#view'),loading=view.querySelector('[data-route-loading]');if(loading)loading.remove();
    const content=view.querySelector('[data-view-content]');if(content){content.inert=false;content.removeAttribute('aria-hidden');}
    const root=content||view,headingNode=root.querySelector('.page-heading');
    const message=notice(e instanceof APIError?e.message:'无法连接工作区，请检查网络或服务状态。','error')+button('reload','重新读取');
    if(headingNode){let box=root.querySelector('[data-route-error]');if(!box){box=document.createElement('div');box.dataset.routeError='1';headingNode.after(box);}box.innerHTML=message;}
    else root.insertAdjacentHTML('afterbegin',heading()+message);
    view.dataset.loadState='failed';
  }
  function openDialog(title, html, style='') { state.taskLogGeneration++; $('#dialog').className=style; delete $('#dialog').dataset.taskLog; $('#dialog-title').textContent=title; $('#dialog-body').innerHTML=html; if(!$('#dialog').open) $('#dialog').showModal(); }
  function closeDialog() { state.taskLogGeneration++; $('#dialog').close();$('#dialog').className='';delete $('#dialog').dataset.taskLog;$('#dialog-body').replaceChildren(); }
  function ownsDialog(node) {return Boolean(node?.isConnected&&$('#dialog').open&&$('#dialog-body').contains(node));}
  async function readDialog(title,load,render){
    openDialog(title,`<div data-dialog-read><p role="status">正在读取…</p><div class="actions">${button('close','取消')}</div></div>`);
    const marker=$('[data-dialog-read]'),generation=state.version,owner=state.taskLogGeneration;
    const current=()=>generation===state.version&&owner===state.taskLogGeneration&&ownsDialog(marker);
    try{
      const data=await load();
      if(current())render(data);
    }catch(e){
      if(!current()||e.name==='AbortError')return;
      marker.innerHTML=notice(e instanceof APIError?e.message:'读取失败，请关闭后重新打开。','error')+button('close','关闭');
    }
  }
  async function mutate(key,path,body,after,sourceControl,{allowNotOK=false,isCurrent=()=>true,quiet=false}={}) {
    if(state.pending.has(key))return;
    state.pending.add(key);
    const dialog=$('#dialog'), owner=state.taskLogGeneration;
    const formMessage=dialog.open&&!sourceControl?$('#form-message',dialog):null;
    const controls=dialog.open?[...dialog.querySelectorAll('button[type=submit]:not(:disabled)')]:[];
    controls.forEach(control=>control.disabled=true);
    sourceControl?.setAttribute('aria-busy','true');
    try{
      const data=await api(path,{body,signal:null,allowNotOK});
      await after(data);
    }catch(e){
      if(!isCurrent())return;
      if(quiet)return;
      const rejected=e instanceof APIError&&e.status<500&&e.status!==408;
      if(key==='run'&&rejected)sessionStorage.removeItem('loomgate.unconfirmedRun');
      if(key==='run')paintTaskGuard();
      const message=rejected?e.message:'请求结果尚未确认，请先核对服务端状态，避免重复提交。';
      if(formMessage?.isConnected&&dialog.open&&owner===state.taskLogGeneration){formMessage.textContent=message;formMessage.hidden=false;}
      else toast(message);
    }finally{
      state.pending.delete(key);
      controls.forEach(control=>control.disabled=false);
      sourceControl?.removeAttribute('aria-busy');
    }
  }
  function begin() { state.readMonitor?.stop();state.readMonitor=null;state.controller?.abort(); clearTimeout(state.poll); clearTimeout(state.creditTimer); state.controller=new AbortController(); state.version++; return state.version; }
  function showRouteLoading() {
    const view=$('#view'),old=view.querySelector('[data-view-content]');
    if(old){old.inert=true;old.setAttribute('aria-hidden','true');}
    let loading=view.querySelector('[data-route-loading]');
    if(!loading){loading=document.createElement('div');loading.dataset.routeLoading='1';loading.className='loading';loading.innerHTML='<p>正在读取工作区…</p><div class="progress"></div>';view.append(loading);}
    loading.hidden=false;
  }
  function finishRouteRender(generation){
    if(generation!==state.version)return;
    const view=$('#view'),loading=view.querySelector('[data-route-loading]');if(loading)loading.remove();
    const content=view.querySelector('[data-view-content]');if(content){content.inert=false;content.removeAttribute('aria-hidden');}
    view.dataset.loadState='ready';
  }
  async function navigate() {
    const route=location.hash.slice(1).split('?')[0] || 'overview';
    state.route=Object.hasOwn(routes,route)?route:'overview';
    state.usageSnapshot=null;
    const generation=begin();closeDialog();closeNavigation();
    document.querySelectorAll('#navigation a').forEach(a=>{if(a.hash==='#'+state.route)a.setAttribute('aria-current','page');else a.removeAttribute('aria-current');});
    document.title=routes[state.route][1]+' · LoomGate';
    $('#current-page').textContent=routes[state.route][1];
    $('#view').innerHTML=`<div data-view-content></div>`;
    showRouteLoading();
    await renderCurrent(generation);
  }

  // 首页按旧版结构：一排指标卡 + 「账号池 / 积分」两块面板。
  // 不列「需要关注 / 最近执行」那种时间线——运维打开面板第一眼要看的是
  // 「多少个号可用、还剩多少积分、有没有冷却或停用」，而不是一串任务标题。
  const num = v => typeof v === 'number' ? v : (typeof v === 'string' && v.trim() !== '' && !isNaN(Number(v)) ? Number(v) : null);
  function metricCard(label, value, unit, sub, tone = '') {
    return `<div class="ov-metric"><div class="ov-k">${esc(label)}</div>` +
      `<div class="ov-v"><b>${esc(value)}</b>${unit ? `<small>${esc(unit)}</small>` : ''}</div>` +
      (sub ? `<div class="ov-s ${tone}">${esc(sub)}</div>` : '') + '</div>';
  }
  // 分域明细：cn / global / trae 固定顺序，只显示后端确实给了的域。
  function realmRows(totals, render) {
    const order = [['cn', '国内区'], ['global', '国际区'], ['trae', 'Trae']];
    const rows = order.filter(([id]) => totals && totals[id] !== undefined)
      .map(([id, name]) => render(id, name, totals[id]));
    return rows.length ? `<div class="ov-realms">${rows.join('')}</div>` : '';
  }
  async function overview() {
    const generation=state.version;
    const [work, snap] = await Promise.allSettled([api('workbench'), api('state')]);
    if(generation!==state.version)return;
    const schedules = work.status === 'fulfilled' ? (work.value.schedules || []) : [];
    const rows = work.status === 'fulfilled' ? (work.value.runs || []) : [];
    state.runs = rows;
    let st = snap.status === 'fulfilled' ? snap.value : null;
    // 池数据缺失时不能显示成 0/0「全部可用」——那读起来像一切正常，实际是还不知道。
    const pool = st && st.pool ? st.pool : {};
    const totalActive = state.providers.reduce((n, p) => n + (p.accounts.total || 0), 0);
    const enabledActive = state.providers.reduce((n, p) => n + (p.accounts.enabled || 0), 0);
    const total = num(pool.total), healthy = num(pool.healthy);
    const cooling = num(pool.cooling) || 0, disabled = num(pool.disabled) || 0;
    const exhausted = num(pool.creditsExhausted) || 0;
    const poolSub = total === null ? (st ? '正在读取…' : '未读取')
      : total === 0 ? '池中没有账号'
      : healthy === total ? '全部可用'
      : `${healthy} / ${total} 可用`;
    const poolTone = total === null ? '' : (total > 0 && healthy === total ? 'ok' : (healthy ? 'warn' : 'bad'));
    const running = rows.filter(r => r.status === 'running' || r.status === 'queued').length;
    const enabledPlans = schedules.filter(s => s.enabled).length;
    const pendingAutoClaw=()=>state.providers.some(p=>p.id==='autoclaw'&&p.accounts?.total>0&&!p.error_code&&p.credit_totals?.unknown>0);
    let pendingLegacy=Boolean(st?.creditPending),pendingAuto=pendingAutoClaw();
    const creditRows=()=>providerCreditRows(st);
    const creditMetric=()=>metricCard('积分服务',String(creditRows().filter(r=>r.accounts>0).length),'','按供应商列示');
    const paused = rows.filter(r => r.status === 'migration_paused').length;
    const metrics = [
      metricCard('已启用账号', String(enabledActive), `/ ${totalActive}`, state.providers.length ? `${state.providers.length} 个服务` : ''),
      metricCard('账号池', total === null ? '—' : String(healthy === null ? 0 : healthy), total === null ? '' : `/ ${total}`, poolSub, poolTone),
      `<div id="overview-credit-metric">${creditMetric()}</div>`,
      metricCard('启用计划', String(enabledPlans), `/ ${schedules.length}`, running ? `${running} 个正在执行` : ''),
    ].join('');
    const poolPanel = total === null
      ? `<div class="ov-empty">${st ? '正在读取账号池…' : '未读取到账号池状态'}</div>`
      : `<div class="ov-big"><span>${healthy === null ? 0 : healthy}</span><small>/ ${total} 健康</small></div>
         <div class="ov-bar"><i class="a" style="width:${total ? Math.round((healthy || 0) / total * 100) : 0}%"></i></div>
         <div class="ov-cells">
           <div><span>池内总数</span><b>${total}</b></div>
           <div><span>熔断中</span><b class="${cooling ? 'warn' : ''}">${cooling}</b></div>
           <div><span>已停用</span><b class="${disabled ? 'bad' : ''}">${disabled}</b></div>
           <div><span>余额不足</span><b class="${exhausted ? 'warn' : ''}">${exhausted}</b></div>
         </div>
         ${realmRows(pool.realmTotals, (id, name, v) => {
           const t = num(v.total), h = num(v.healthy);
           return `<div class="ov-realm"><span>${esc(name)}</span><b>${h === null ? '—' : h}${t === null ? '' : ` / ${t}`}</b></div>`;
         })}`;
    const notes = [];
    if (st && st.pendingRestart) notes.push(notice('有账号变更尚未生效，重启网关后生效。', 'warn'));
    $('#view').innerHTML = heading(button('reload', '刷新状态', '', 'quiet')) +
      notes.join('') + `<div data-workspace-overview><div class="ov-metrics">${metrics}</div>` +
      (paused ? notice(`有 ${paused} 个迁移暂停的任务，原进度已保留，不会自动继续执行。`) : '') +
      `<div class="ov-pairs">
         <section class="ov-panel"><div class="ov-ph"><h2>账号池</h2><span>按区域</span></div>${poolPanel}</section>
         <section class="ov-panel"><div class="ov-ph"><h2>积分</h2><span>按供应商</span></div><div id="overview-provider-credits">${providerCreditPanel(creditRows(),pendingLegacy,pendingAuto)}</div></section>
       </div>` +
      `<div class="ov-links"><a href="#tasks">任务与定时 →</a><a href="#accounts">账号管理 →</a><a href="#logs">请求记录 →</a></div></div>`;
    if(pendingLegacy||pendingAuto)scheduleCreditReadback(()=>generation===state.version&&state.route==='overview',
      ()=>Promise.allSettled([pendingLegacy?api('state'):null,pendingAuto?providers(true):null]),(result,canRetry)=>{
        const [legacy,auto]=result||[];
        if(legacy?.status==='fulfilled'&&legacy.value)st=legacy.value;
        pendingLegacy=canRetry&&legacy?.status==='fulfilled'&&Boolean(legacy.value?.creditPending);
        pendingAuto=canRetry&&auto?.status==='fulfilled'&&pendingAutoClaw();
        $('#overview-credit-metric').innerHTML=creditMetric();
        $('#overview-provider-credits').innerHTML=providerCreditPanel(creditRows(),pendingLegacy,pendingAuto);
        return pendingLegacy||pendingAuto;
      });
  }
  async function services() {
    const credits=new Map(providerCreditRows(null).map(row=>[row.id,row]));
    $('#view').innerHTML=heading(button('reload','同步服务','','quiet'))+`<div class="service-list">${state.providers.map(p=>{
      const c=credits.get(p.id);
      const credit=c?.accounts?`<div class="provider-credit-inline"><b>${creditAmount(c.remain,c.complete)}</b><span>余额 · 临期 ${creditAmount(c.expiring,c.expiringComplete)}</span><small>${c.ok}/${c.accounts} 个账号已读取${c.skipped?` · ${c.skipped} 个已停用未查询`:''}${c.unknown?` · ${c.unknown} 未知`:''}${c.failed?` · ${c.failed} 失败`:''}</small></div>`:'';
      return `<article class="service-entry" data-provider="${esc(p.id)}"><div><h2>${esc(p.name)}</h2><p>${p.catalog_scope==='account'?'目录随账号变化':'服务级模型目录'}</p></div><div><dl><div><dt>已连接账号</dt><dd>${p.accounts.total}</dd></div><div><dt>已启用</dt><dd>${p.accounts.enabled}</dd></div></dl>${credit}<p>${p.inference_available?'消息推理已接入。请求仍受账号余额和上游可用性限制。':'模型目录可读取；此服务的消息转发尚未接通。'}</p>${p.error_code?notice(errorLabels[p.error_code]||'服务状态读取失败','error'):''}</div><div class="actions">${button('provider-accounts','查看账号',`data-provider="${esc(p.id)}"`,'quiet')}</div></article>`;
    }).join('')}</div>`;
  }

  function installViewContent(markup){
    const content=document.createElement('div');
    content.dataset.viewContent='1';content.innerHTML=markup;
    $('#view').replaceChildren(content);
    return content;
  }

  function accountStatus(a){
    const pool=a.pool;
    let status=badge(a.enabled?'ready':'disabled',a.enabled?'已启用':'已停用');
    if(a.parsable===false)status=badge('failed','凭证无法解析')+`<p>${esc(credentialWarning(a))}</p>`;
    else if(a.enabled&&pool){
      if(pool.disabled)status=badge('failed','池内不可用')+`<p>${esc(pool.disabledReason||'需核对账号状态')}</p>`;
      else if(pool.cooling)status=badge('stale','账号级限流')+`<p>${esc(pool.reason||'等待恢复')}${pool.until?' · '+esc(date(pool.until)):''}</p>`;
      else if(pool.inPool)status=badge('ready','可用');
      else status=badge('manual_action','未加载');
    }
    return status+limitNotices(pool);
  }
  // 「可用」只看账号本身能不能被池子选中：文件启用、凭证可解析、池内健康。
  // 积分余额与模型级限流是「这个号此刻能调哪些模型」，不让账号从可用变为不可用
  // （Changelog v3.11.1 口径）——但模型级限流会参与「解除限流时间」排序。
  function accountUsable(a){
    return a.enabled!==false&&a.parsable!==false&&(!a.pool||Boolean(a.pool.inPool&&!a.pool.cooling&&!a.pool.disabled));
  }
  // 限流解除时间：账号级冷却的 until 与模型级限流台账里最早的 until（kind=unavailable
  // 的 11102「上游无此模型」是本地退避，不是限流，不参与排序）。
  function accountLimitUntil(a){
    const pool=a.pool;if(!pool)return null;
    const stamps=[];
    const add=v=>{
      if(v===null||v===undefined)return;
      let t;if(typeof v==='number')t=v;else{const s=String(v);if(!s||s.startsWith('0001-'))return;t=Date.parse(s);}
      if(Number.isFinite(t)&&t>0)stamps.push(t);
    };
    if(pool.cooling)add(pool.until);
    for(const m of pool.rateLimitedModels||[]){if(m.kind==='unavailable')continue;add(m.until??m.resetAt);}
    if(!stamps.length&&pool.cooling){const n=Number(pool.coolRemaining);if(Number.isFinite(n)&&n>0)stamps.push(Date.now()+n*1000);}
    return stamps.length?Math.min(...stamps):null;
  }
  // 没限流的排最前；有限流的按最早解除时间升序（越早恢复越靠前），同时间保持原顺序。
  function sortAccountRows(rows,sort='limit'){
    if(sort==='name')return rows.slice().sort((x,y)=>String(x.nickname||x.id).localeCompare(String(y.nickname||y.id),'zh-CN'));
    return rows.map((row,index)=>({row,index,until:accountLimitUntil(row)})).sort((x,y)=>{
      if(x.until===null||y.until===null)return x.until===y.until?x.index-y.index:(x.until===null?-1:1);
      return x.until-y.until||x.index-y.index;
    }).map(item=>item.row);
  }
  async function accounts() {
    const selected=state.accountProvider || state.providers[0]?.id || '';
    state.accountProvider=selected;
    const generation=state.version;
    state.accountActivity=new Map();state.accountActivityStatus='loading';state.accountActivityPartial=false;
    const showsCredits=['workbuddy','trae','autoclaw'].includes(selected);
    installViewContent(heading((showsCredits?button('credit-refresh','刷新积分','','quiet'):'')+button('connect-account','添加账号','','primary'))+
      `<div class="context-bar scope-toolbar">${providerFilter('account-provider',selected)}<label class="search"><span class="sr-only">搜索昵称或账号标识</span><input id="account-search" placeholder="搜索昵称或账号标识"></label><div id="account-realm" class="realm-filter" role="group" aria-label="区域筛选"></div><div id="account-usable" class="realm-filter" role="group" aria-label="按可用性筛选"></div><label class="account-sort">排序<select id="account-sort"><option value="limit">解除限流时间</option><option value="name">昵称</option></select></label></div><div id="account-credit-summary"></div><div id="account-list" class="loading">正在读取账号…</div>`);
    bindProviderFilter('account-provider',value=>{state.accountProvider=value;state.accountRealm='';state.accountUsable='';});
    let snapshot;
    const rows=await accountsFor(selected,undefined,data=>{snapshot=data;});if(generation!==state.version)return;
    const pending=()=>selected==='autoclaw'?rows.some(a=>creditIsPending(a.credits)):Boolean(snapshot?.creditPending);
    let querying=showsCredits&&pending();
    const summary=$('#account-credit-summary');
    const drawCreditSummary=()=>{summary.innerHTML=accountCreditSummary(rows,querying);};
    state.accountRows=rows;if(showsCredits)drawCreditSummary();
    // 区域筛选只在 WorkBuddy（有 CN/Global 两个独立站点）显示；Trae 与 AutoClaw 各自
    // 只有一个域，出现 CN/Global 只会误导。
    const realmBar=$('#account-realm');
    const drawRealms=()=>{
      if(selected!=='workbuddy'){realmBar.innerHTML='';realmBar.hidden=true;return;}
      realmBar.hidden=false;
      const counts={cn:rows.filter(a=>a.realm==='cn').length,global:rows.filter(a=>a.realm==='global').length};
      realmBar.innerHTML=[['','全区域',rows.length],['cn','CN',counts.cn],['global','Global',counts.global]]
        .map(([id,label,n])=>`<button type="button" data-realm-choice="${id}" aria-pressed="${(state.accountRealm||'')===id}">${label}<small>${n}</small></button>`).join('');
      realmBar.onclick=e=>{
        const t=e.target.closest('[data-realm-choice]');if(!t||t.getAttribute('aria-pressed')==='true')return;
        state.accountRealm=t.dataset.realmChoice;drawRealms();draw();
      };
    };
    const usableBar=$('#account-usable');
    const drawUsable=()=>{
      const realm=selected==='workbuddy'?(state.accountRealm||''):'';
      const scope=rows.filter(a=>!realm||a.realm===realm);
      const usable=scope.filter(accountUsable).length;
      usableBar.innerHTML=[['','全部',scope.length],['usable','可用',usable],['unusable','不可用',scope.length-usable]]
        .map(([id,label,n])=>`<button type="button" data-usable-choice="${id}" aria-pressed="${(state.accountUsable||'')===id}">${label}<small>${n}</small></button>`).join('');
      usableBar.onclick=e=>{
        const t=e.target.closest('[data-usable-choice]');if(!t||t.getAttribute('aria-pressed')==='true')return;
        state.accountUsable=t.dataset.usableChoice;draw();
      };
    };
    const draw=()=>{
      if(generation!==state.version)return;
      const query=$('#account-search').value.toLowerCase();
      const realm=selected==='workbuddy'?(state.accountRealm||''):'';
      const usable=state.accountUsable||'';
      drawUsable();
      const list=sortAccountRows(rows.filter(a=>(!realm||a.realm===realm)&&(!usable||(accountUsable(a)===(usable==='usable')))&&(a.id+' '+(a.nickname||'')+' '+(a.mobile||'')+' '+(a.enterpriseId||'')).toLowerCase().includes(query)),state.accountSort||'limit');
      const deletable=state.providers.find(p=>p.id===selected)?.catalog_scope!=='account';
      $('#account-list').className='account-directory';
      $('#account-list').innerHTML=list.length?table(['账号','状态与限流','积分与过期','活动时间','操作'],list.map(a=>{
        const credit=a.credits;
        const status=`<div data-account-status>${accountStatus(a)}</div>`;
        const balance=showsCredits?`<div data-credit-account="${esc(a.id)}">${accountCreditCell(credit,querying,creditSkipLabel(a))}</div>`:'<span class="muted">—</span>';
        return [`<strong class="account-name">${esc(a.nickname||a.mobile||'未提供昵称')}</strong>${a.nickname&&a.mobile?`<p class="account-mobile">${esc(a.mobile)}</p>`:''}<p>${esc({cn:'WorkBuddy 国内版',global:'WorkBuddy 国际版',trae:'Trae'}[a.realm]||providerName(selected))}</p><details class="account-id"><summary>账号标识</summary><code>${esc(a.id)}</code>${a.enterpriseId?`<p class="muted small">企业：<code>${esc(a.enterpriseId)}</code></p>`:''}${a.botId?`<p class="muted small">官方 Bot：<code>${esc(a.botId)}</code></p>`:''}${a.verifiedAt?`<p class="muted small">核验于 ${esc(date(a.verifiedAt))}</p>`:''}</details>`,status,balance,accountActivityCell(a),`<div class="actions">${button('toggle-account',a.enabled?'停用':'启用',`data-provider="${esc(selected)}" data-index="${rows.indexOf(a)}"`,'compact')}${button('reconnect-account','重新登录',`data-provider="${esc(selected)}" data-account="${esc(a.id)}" data-realm="${esc(a.realm||'')}"`,'quiet compact')}${deletable?button('delete-account','删除',`data-provider="${esc(selected)}" data-index="${rows.indexOf(a)}"`,'quiet compact'):''}</div>`];
      })):empty(query?'没有匹配的账号':usable?'当前筛选下没有账号':realm?'该区域下没有账号':'尚未接入账号',query?'试试其他昵称或账号标识。':(usable?'可切换可用性筛选查看全部账号。':(realm?'可切换区域查看全部账号。':'接入账号后在这里查看状态、限流与积分过期。')));
    };
    drawRealms();draw();
    const paintActivity=()=>{
      document.querySelectorAll('[data-account-activity]').forEach(cell=>{
        const html=accountActivityHtml(state.accountActivity.get(cell.dataset.accountActivity),state.accountActivityStatus,state.accountActivityPartial);
        if(cell.dataset.activityHtml!==html){cell.innerHTML=html;cell.dataset.activityHtml=html;}
      });
    };
    state.readMonitor=createReadMonitor({path:'requests/accounts?provider='+encodeURIComponent(selected),interval:5000,
      isCurrent:()=>generation===state.version&&state.route==='accounts'&&state.accountProvider===selected,
      apply:data=>{if(!Array.isArray(data.items))throw new APIError('request_failed',503);state.accountActivity=new Map(data.items.map(row=>[row.account_id,row]));state.accountActivityPartial=!!data.partial;state.accountActivityStatus='live';paintActivity();},
      status:value=>{state.accountActivityStatus=value;paintActivity();}});
    $('#account-search').addEventListener('input',draw);
    const sortSelect=$('#account-sort');
    if(sortSelect){
      sortSelect.value=state.accountSort||'limit';
      sortSelect.onchange=e=>{state.accountSort=e.target.value;draw();};
    }
    if(querying)scheduleCreditReadback(()=>generation===state.version&&state.route==='accounts'&&state.accountProvider===selected,
      async()=>{let nextSnapshot;const nextRows=await accountsFor(selected,undefined,data=>{nextSnapshot=data;});return {nextRows,nextSnapshot};},(result,canRetry)=>{
        if(result){
          snapshot=result.nextSnapshot;
          const credits=new Map(result.nextRows.map(a=>[a.id,a.credits]));
          for(const a of rows)if(credits.has(a.id))a.credits=credits.get(a.id);
        }
        querying=Boolean(result)&&canRetry&&pending();
        drawCreditSummary();
        const byID=new Map(rows.map(a=>[a.id,a.credits]));
        $('#account-list').querySelectorAll('[data-credit-account]').forEach(cell=>{const row=rows.find(a=>a.id===cell.dataset.creditAccount);cell.innerHTML=accountCreditCell(byID.get(cell.dataset.creditAccount),querying,row?creditSkipLabel(row):'');});
        return querying;
      });
  }
  // 模型限流与积分过期必须常显、用高亮色，不能折叠进 details 或只有 hover 才
  // 能看到——用户明确要求「看到了，还在，不要自动隐藏」「还是用高亮色显示」。
  function accountActivityCell(a){
    return '<div data-account-activity="'+esc(a.id)+'">'+accountActivityHtml(state.accountActivity?.get(a.id),state.accountActivityStatus,state.accountActivityPartial)+'</div>';
  }
  function accountActivityHtml(row,status,partial=false){
    if(!row)return '<p class="small muted">'+(status==='loading'?'正在读取模型活动…':status==='unauthorized'?'活动读取需要重新登录':status==='retrying'?'活动暂不可读，稍后自动恢复':partial?'留存记录不完整，暂无可归属活动':'留存记录内暂无模型调用')+'</p>';
    const finished=typeof row.last_finished_at==='string'&&!row.last_finished_at.startsWith('0001-')&&Number.isFinite(Date.parse(row.last_finished_at));
    const activityTime=finished?row.last_finished_at:row.last_started_at,activityLabel=finished?'最近完成':'最近发起（结束未记录）';
    const labels={success:'成功',error:'失败',canceled:'已取消',rejected:'已拒绝'};
    // 紧凑排版（2026-12-15 用户反馈「太占位置」）：原来整列平铺 7–8 行，
    // 每行账号被撑到 ~166px。现在压成 4 行——
    //   1) 最近完成 时间 · 徽章 状态 · HTTP 码
    //   2) 模型
    //   3) 24h 尝试统计（一行内联）
    //   4) 错误码 + 整次请求结果 + 「查看最近请求」
    // 「仅留存记录，不含余额查询」收进 title；记录不完整 / 重连 / 登录失效这类
    // 告警仍必须可见（放第 4 行尾部，必要时换行也能接受）。
    const overall=row.last_request_status&&row.last_request_status!==row.last_status?'整次请求'+esc(labels[row.last_request_status]||'未确认'):'';
    const warnings=[partial?'记录不完整':'',status==='retrying'?'显示上次快照，稍后重连':'',status==='unauthorized'?'登录已失效':''].filter(Boolean);
    const hint='仅留存记录，不含余额查询'+(warnings.length?' · '+warnings.join(' · '):'');
    return '<div class="account-activity" title="'+esc(hint)+'">'
      +'<p class="activity-time">'+activityLabel+' <time>'+esc(date(activityTime))+'</time> · '+badge(statusTone(row.last_status),labels[row.last_status]||'未确认')+(row.last_http_status?' <span class="muted">HTTP '+esc(row.last_http_status)+'</span>':'')+'</p>'
      +'<p class="activity-model"><code class="small">'+esc(row.last_model||'未记录模型')+'</code></p>'
      +'<p class="small activity-stats">近 24h '+number(row.attempts_24h)+' 次上游尝试 · 成功 '+number(row.success_24h)+' · 失败 '+number(row.error_24h)+' · 取消 '+number(row.canceled_24h)+'</p>'
      +'<p class="activity-foot">'+(row.last_error_code||overall?'<span class="small muted">'+[row.last_error_code?esc(row.last_error_code):'',overall].filter(Boolean).join(' · ')+'</span>':'')+(row.last_request_id?button('account-last-request','查看最近请求','data-request-id="'+esc(row.last_request_id)+'"','quiet compact'):'')+(warnings.length?'<span class="small muted">'+esc(warnings.join(' · '))+'</span>':'')+'</p>'
      +'</div>';
  }
  function limitNotices(pool){
    if(!pool?.rateLimitedModels?.length)return '';
    return `<div class="limit-list">${pool.rateLimitedModels.map(m=>{
      const unavailable=m.kind==='unavailable';
      const when=m.resetAt||m.until;
      const label=unavailable?'上游已无此模型':when?'解除 '+esc(date(when)):'等待上游恢复时间';
      return `<p class="model-limit ${unavailable?'unavailable':''}" data-model-limit="${esc(m.model)}"><span class="limit-model">模型限流 ${esc(m.model)}</span><span class="limit-when">${label}</span>${m.reason?`<span class="limit-reason" title="${esc(m.reason)}">${esc(limitShortReason(m.reason))}</span>`:''}</p>`;
    }).join('')}</div>`;
  }
  function limitShortReason(reason){
    if(!reason)return '';
    if(reason.includes('6004'))return '6004';
    if(reason.includes('429'))return '429';
    if(reason.includes('11102'))return '11102';
    return '';
  }

  // One page for automation, in the shape of a cron panel. Rows come from the
  // plans the build ships with (workbench.schedules), not from whatever the
  // upstream catalog happened to return this minute: a task must stay visible
  // and switchable even when discovery is down. The 状态 cell is the schedule
  // switch itself, so pausing a task is one click and one verified write.
  async function tasks() {
    // 默认选中真正的任务服务：workbench/providers 的排列里 workbuddy/trae 是
    // 服务级目录，autoclaw/doubao 没有随包计划。取第一个「有随包计划」的服务，
    // 否则会默认落在一个永远空表的服务上。
    state.taskProvider=state.taskProvider||state.providers[0]?.id||'';
    const generation=state.version;
    installViewContent(heading(button('reload','刷新','','quiet'))+
      `<div class="context-bar scope-toolbar">${providerFilter('task-provider',state.taskProvider)}</div><div id="task-list" class="loading">正在读取任务…</div><div id="task-guard"></div>`);
    bindProviderFilter('task-provider',value=>{state.taskProviderPicked=true;state.taskProvider=value;});
    // 两个读取都只碰本地状态：计划与开关来自服务端保存的 task-engine.json，
    // 账号列表来自本地账号库。任务页不再逐个账号回源探测上游目录——那一步
    // 慢、经常卡在「正在读取账号状态」，而且对「这条定时会不会按时跑」没有
    // 任何决策价值。要看真实执行结果，看每行的「上次执行」和「日志」。
    let accounts=[],work={schedules:[],runs:[]},workFailed=false;
    const [a,w]=await Promise.allSettled([accountsFor(state.taskProvider),api('workbench')]);
    if(generation!==state.version)return;
    if(a.status==='fulfilled')accounts=a.value;
    if(w.status==='fulfilled')work=w.value||work;
    else if(w.reason?.name!=='AbortError')workFailed=true;
    // 选中的服务没有随包计划时（例如误停在 autoclaw），自动落到第一个有计划的服务，
    // 但只在操作员没有手动切过服务时这么做。
    if(!state.taskProviderPicked&&!workFailed&&!(work.schedules||[]).some(s=>s.provider_id===state.taskProvider)){
      const fallback=(work.schedules||[])[0]?.provider_id;
      if(fallback){state.taskProvider=fallback;await tasks();return;}
    }
    state.schedules=(work.schedules||[]).filter(s=>s.provider_id===state.taskProvider);
    state.runs=work.runs||[];
    state.taskAccounts=accounts.filter(a=>a.enabled);
    paintTaskList(workFailed);
  }
  function scheduleText(s){
    if(!s)return '';
    return (s.weekdays?.length?'每周'+s.weekdays.map(d=>'日一二三四五六'[d]).join('、')+' ':'')+(s.hours||[]).map(h=>String(h).padStart(2,'0')+':'+String(s.minute||0).padStart(2,'0')).join('、');
  }
  // 计划的 task_key 可能是模块前缀（"growth/"），也可能是通配 "*"。执行记录里的
  // task_key 是具体任务，所以「这条计划最近跑过什么」必须按前缀匹配。
  function planKeyMatches(pattern,key){
    if(!pattern||pattern==='*')return true;
    if(pattern===key)return true;
    return pattern.endsWith('/')&&String(key||'').startsWith(pattern);
  }
  function paintTaskGuard(){
    const guard=$('#task-guard');if(!guard)return;
    guard.innerHTML=sessionStorage.getItem('loomgate.unconfirmedRun')?notice('上次执行请求结果未确认。请核对执行时间、服务和账号；不要直接重复提交。','warn')+button('review-submission','核对后解除提交保护'):'';
  }
  // 手动运行可归入相同工作与账号范围；其他计划的执行不借用。
  // 子账号/子任务的重试只证明部分范围，独立展示，绝不覆盖整范围结果。
  function planRunCoverage(plan,run){
    if(run.provider_id!==plan.provider_id||run.schedule_id&&run.schedule_id!==plan.id)return '';
    const selectors=value=>value.task_sequence?.length?value.task_sequence:[value.task_key||'*'];
    const wanted=selectors(plan),actual=selectors(run);
    const sameWork=wanted.length===actual.length&&wanted.every((key,i)=>key===actual[i]);
    if(!sameWork){
      if(!actual.every(key=>wanted.some(pattern=>planKeyMatches(pattern,key))))return '';
      // 相同流水线调换顺序也不是这条计划的执行。
      if(wanted.length===actual.length&&wanted.every(key=>actual.includes(key)))return '';
    }
    const accounts=new Set(plan.account_ids||[]),ran=new Set(run.account_ids||[]);
    if(accounts.size&&(!ran.size||[...ran].some(id=>!accounts.has(id))))return '';
    const sameAccounts=accounts.size===ran.size&&[...accounts].every(id=>ran.has(id));
    return sameWork&&sameAccounts?'full':'partial';
  }
  function planLatestRun(plan){
    return (state.runs||[]).find(run=>planRunCoverage(plan,run)==='full')||null;
  }
  // 上次执行结果：任务页唯一保留的「状态」信息。它来自引擎自己记录的运行，
  // 不需要任何上游请求，因此永远有确定答案（要么有一条记录，要么明说没有）。
  // 状态词单独一套：labels 是给「目录/连接」用的（succeeded 读作「已核验完成」），
  // 放在执行记录里会被读成「核验了什么」，这里按运行语义重新措辞。
  const runStatusText={queued:'排队中',running:'执行中',migration_paused:'迁移暂停',succeeded:'成功',failed:'失败',canceled:'已取消',skipped:'已跳过'};
  function planLastRunCell(plan){
    const run=planLatestRun(plan);
    const rows=state.runs||[],before=run?rows.slice(0,rows.indexOf(run)):rows;
    const partial=before.find(item=>planRunCoverage(plan,item)==='partial');
    const render=(item,part=false)=>{
      const when=shortTime(item.finished_at||item.started_at);
      const text=runStatusText[item.status]||item.status||'未知';
      const tone=item.status==='succeeded'?'ready':item.status==='failed'?'failed':item.status==='running'?'ready':'neutral';
      return `<span ${part?'data-plan-partial-run':'data-plan-last-run'}="${esc(item.status||'')}">${part?'<p class="small muted">最近部分范围执行</p>':''}${badge(tone,text)}<p class="small muted">${esc(when)}</p></span>`;
    };
    return (run?render(run):`<span class="small muted">${partial?'尚无整范围执行':'尚未执行'}</span>`)+(partial?render(partial,true):'');
  }
  function paintTaskList(workFailed=false){
    const list=$('#task-list');
    if(!list)return;
    paintTaskGuard();
    list.classList.remove('loading');
    if(workFailed){list.innerHTML=notice('任务计划本次未能从服务读取。任务表与开关都来自服务端保存的计划，不会凭空生成，也不会在读取失败时显示成「没有任务」。','warn')+button('reload','重新读取');
      return;
    }
    if(!state.schedules.length){
      list.innerHTML=empty('当前没有可管理的任务','任务与定时随版本发布；请确认已选择有随包计划的服务。');
      return;
    }
    const sections=new Map();
    for(const plan of state.schedules){
      const label=providerName(plan.provider_id);
      if(!sections.has(label))sections.set(label,[]);
      sections.get(label).push(plan);
    }
    const rows=[];
    state.planRows=[];
    for(const [label,plans] of sections){
      const totalAccounts=state.taskAccounts.length;
      rows.push(`<tr class="task-section"><th colspan="5">${esc(label)}<span class="small muted"> · ${plans.length} 项任务 · ${totalAccounts} 个已启用账号</span></th></tr>`);
      for(const plan of plans){
        const name=taskLabel(plan.provider_id,'',plan.task_key);
        const idx=state.planRows.length;
        state.planRows.push({plan});
        const disabled=!plan.enabled;
        rows.push(`<tr data-plan-row="${esc(plan.id)}" data-task="${esc(plan.task_key)}" class="${disabled?'plan-paused':''}">
          <td class="log-expander" data-label=""><button type="button" data-action="task-log" data-plan-index="${idx}" aria-expanded="false" aria-label="展开最近执行日志">▸</button></td>
          <td data-label="任务"><strong>${esc(name)}</strong><p class="small muted"><span data-plan-frequency>${plan.weekdays?.length?'每周':plan.once_per_day?'每日':'按计划'}</span></p></td>
          <td data-label="上次执行" data-plan-history>${planLastRunCell(plan)}</td>
          <td data-label="定时" data-plan-timing><strong>${esc(scheduleText(plan))}</strong><p class="small muted">${esc(plan.timezone||'')}</p></td>
          <td data-label="状态"><button type="button" class="switch ${plan.enabled?'on':''}" role="switch" aria-checked="${plan.enabled?'true':'false'}" aria-label="${esc(name)}定时${plan.enabled?'已启用':'已暂停'}" data-action="toggle-schedule" data-index="${state.schedules.indexOf(plan)}" data-lock><span class="switch-track" aria-hidden="true"><span class="switch-thumb"></span></span><span class="switch-text">${plan.enabled?'已启用':'已暂停'}</span></button></td>
          <td data-label="操作"><div class="actions">${button('run-plan','运行',`data-plan-index="${idx}"`,'compact')}${button('edit-plan-time','定时',`data-plan-index="${idx}"`,'quiet compact')}${button('task-log','日志',`data-plan-index="${idx}"`,'quiet compact')}</div></td>
        </tr>`);
      }
    }
    // 任务页只列任务与计划。执行历史在「执行记录」页；任务输出日志在每行的「日志」里。
    list.innerHTML=`<div class="task-table-wrap"><table class="task-table"><thead><tr><th></th><th>任务</th><th>上次执行</th><th>定时</th><th>状态</th><th>操作</th></tr></thead><tbody>${rows.join('')}</tbody></table></div>`;
  }
  const taskErrors={provider_rejected:'官方服务拒绝了此操作',upstream_gateway_rejected:'上游网关入口拒绝访问',operation_unconfirmed:'操作未确认，本次记为失败',account_identity_changed:'账号或绑定发生变化',authentication_required:'需要重新登录',task_expired:'任务标识已过期',operation_not_eligible:'当前尚不满足操作条件',provider_busy:'官方客户端正忙',upstream_failed:'上游操作未成功'};
  // 「日志」显示任务自己的输出（旧版行为）：最近一次运行的文本行，而不是
  // 结构化步骤表。每个任务把日志写在 data/task-logs/<key>.json，服务端读回
  // 最近一次执行的行；任务正在跑时继续刷新。
  async function openPlanLog(planRow){
    if(!planRow)return;
    const provider=planRow.plan?planRow.plan.provider_id:planRow.groups[0]?.provider_id;
    const key=planRow.plan?planRow.plan.task_key:planRow.groups[0]?.key;
    if(!key){toast('这个条目没有可读取的任务日志。');return;}
    // 与旧版一致：标题「任务日志 · <任务名>」，副标题只写「运行中…」或
    // 「最近一次 MM-DD HH:MM」；正文是一整块等宽、可滚动的文本。
    openDialog(`任务日志 · ${taskLabel(provider,'',key)}`,
      `<div class="task-log-dialog"><div class="task-log-head"><span class="task-log-status" role="status" aria-live="polite"></span><button type="button" data-action="task-log-refresh" class="quiet compact" aria-label="刷新日志">刷新</button></div><pre class="task-log-output" id="task-log-body" role="log" tabindex="0">加载中…</pre></div>`);
    $('#dialog').dataset.taskLog='1';
    const generation=state.taskLogGeneration;
    let timer=null,lastSig='',running=false,requestSequence=0;
    const currentDialogOpen=()=>state.taskLogGeneration===generation&&document.getElementById('dialog')?.open===true&&document.getElementById('dialog')?.dataset.taskLog==='1';
    const statusText=data=>data.running?'运行中…':(data.endedAt?'最近一次 '+shortTime(data.endedAt):'');
    const load=async()=>{
      if(!currentDialogOpen())return;
      const request=++requestSequence,isLatest=()=>currentDialogOpen()&&request===requestSequence;
      clearTimeout(timer);
      try{
        const data=await api('task/log?key='+encodeURIComponent(key)+'&provider='+encodeURIComponent(provider),{signal:null});
        if(!isLatest())return;
        running=!!data.running;
        const lines=Array.isArray(data.lines)?data.lines:[];
        const status=$('#dialog-body .task-log-status');
        if(status)status.textContent=statusText(data);
        // 比较完整输出，保留未变文本的选区和滚动；不能仅比较行数和末行。
        const sig=lines.length?lines.join("\n"):(data.message||'这个任务还没有运行记录。点「运行」后，输出会出现在这里。');
        if(sig!==lastSig){
          lastSig=sig;
          const body=$('#task-log-body');
          if(body){
            const atBottom=body.scrollTop+body.clientHeight>=body.scrollHeight-24;
            body.textContent=sig;
            if(atBottom)body.scrollTop=body.scrollHeight;
          }
        }
      }catch(e){
        if(!isLatest())return;
        running=false;lastSig='';
        const body=$('#task-log-body');
        if(body)body.textContent='拉取失败：'+(e instanceof APIError?e.message:'任务日志读取失败。');
      }
      // 只有最新读取拥有刷新定时器，旧请求不能重新启动旧状态的轮询。
      if(isLatest())timer=setTimeout(()=>load(),running?2000:5000);
    };
    $('#dialog-body [data-action=task-log-refresh]').onclick=()=>load();
    await load();
  }

  // 一条计划「运行」时作用在哪些账号上：
  //   1. 计划自己保存了账号范围 → 就用它（操作员显式选择过，绝不被目录改写）；
  //   2. 否则按需解析一次目录里**这条计划覆盖的**任务，取它可见的账号。
  //      只在点「运行」时发生，不是进页面就探测——任务页本身仍然零上游请求。
  //   3. 解析不到 → 空数组。空绝不等于全部：引擎会把空范围解释成「该服务
  //      全部已启用账号」，那正是要拒绝的「看不见就不知道会动谁」。
  async function planRunTask(planRow){
    if(!planRow)return null;
    const plan=planRow.plan;
    const provider=plan?.provider_id;
    const key=plan?.task_key;
    if(!provider||!key)return null;
    const savedScope=Array.isArray(plan.account_ids)?plan.account_ids.filter(Boolean):[];
    const sequence=Array.isArray(plan.task_sequence)?plan.task_sequence:[];
    let accountIDs=savedScope;
    if(!accountIDs.length){
      try{
        const data=await api('workbench/catalog?'+new URLSearchParams({provider}));
        const selectors=sequence.length?sequence:[key];
        const ids=new Set();
        for(const t of data.tasks||[]){
          if(t.manual_only)continue;
          if(selectors.some(selector=>planKeyMatches(selector,t.key)))ids.add(t.account_id);
        }
        accountIDs=[...ids].filter(Boolean);
      }catch(e){if(e.name==='AbortError')return null;accountIDs=[];}
    }
    return {provider_id:provider,key,name:taskLabel(provider,'',key),account_ids:accountIDs,...(sequence.length?{task_sequence:[...sequence]}:{})};
  }
  // Renders one run exactly like the old detail dialog: a run picker at the top
  // when there is more than one, then the full step table.
  function showTaskRunDetail(runs,index){
    const r=runs[index];
    if(!r)return;
    const picker=runs.length>1?`<label>执行批次<select id="task-log-run">${runs.map((x,i)=>`<option value="${i}" ${i===index?'selected':''}>${esc(date(x.started_at))} · ${esc(labels[x.status]||x.status)}</option>`).join('')}</select></label>`:'';
    const steps=r.steps||[];
    $('#dialog-body').innerHTML=`<div class="form run-detail-dialog">
      ${picker}
      <dl class="detail-specs">
        <div><dt>任务</dt><dd>${esc(taskLabel(r.provider_id,'',r.task_key))}</dd></div>
        <div><dt>服务</dt><dd>${esc(providerName(r.provider_id))}</dd></div>
        <div><dt>账号范围</dt><dd>${esc((r.account_ids||[]).join('、')||'全部已启用账号')}</dd></div>
        <div><dt>状态</dt><dd>${badge(r.status)}</dd></div>
        <div><dt>开始时间</dt><dd>${esc(date(r.started_at))}</dd></div>
        <div><dt>执行标识</dt><dd><code>${esc(r.id)}</code></dd></div>
      </dl>
      ${runDiscoveryIssues(r.discovery_issues)}
      <h3 class="section-gap">执行步骤</h3>
      ${steps.length?(()=>{const columns=runStepColumns(steps),withTask=columns.length===4;return table(columns,steps.map(s=>runStepCells(s,withTask)));})():empty('尚无执行步骤','任务可能仍在等待派发。')}
      <div class="actions"><button data-action="close" class="primary">关闭</button></div>
    </div>`;
    $('#dialog-body [data-action=close]').onclick=closeDialog;
    const select=document.getElementById('task-log-run');
    if(select)select.onchange=e=>showTaskRunDetail(runs,Number(e.target.value));
  }

  function confirmRun(task,sourceControl) {
    // 组级执行传 account_ids（数组），单条任务传 account_id。必须优先用数组，
    // 否则组级执行会退化成「全部已启用账号」——执行范围被放大（本轮实测缺陷）。
    const explicit=Array.isArray(task?.account_ids)?task.account_ids.filter(Boolean):task?.account_id?[task.account_id]:[];
    const scope=explicit;
    const req={provider_id:task?.provider_id || state.taskProvider,task_key:task?.key || '*',account_ids:scope};
    if(Array.isArray(task?.task_sequence)&&task.task_sequence.length)req.task_sequence=[...task.task_sequence];
    // 空范围不发起请求：计划没有保存账号范围时，引擎会把空数组解释成「该服务
    // 全部已启用账号」。那等于把一次看不见的执行放大到整个账号池——宁可拒绝，
    // 让操作员先去「定时」里把范围显式设好。
    if(!scope.length){toast('这条计划还没有设置执行账号范围。请点「定时」把账号范围设好后再运行，避免把范围放大到全部账号。');return;}
    // 2026-12-10：去掉「确认执行范围」弹窗。点运行就是运行——范围已经由计划的
    // 账号选择明确表达，再弹一次只增加点击。真正需要保护的是「范围被放大」，
    // 那条已在上面拦掉。执行结果仍然可追溯（日志 + 执行详情）。
    if(sessionStorage.getItem('loomgate.unconfirmedRun')) {toast('上次执行请求结果未确认。请到任务列表核对后继续，避免重复操作。');location.hash='tasks';return;}
    if(state.pending.has('run'))return;
    sessionStorage.setItem('loomgate.unconfirmedRun','1');
    mutate('run','workbench/run',req,async data=>{
      if(!data.run?.id)throw new APIError('request_failed',502);
      sessionStorage.removeItem('loomgate.unconfirmedRun');
      state.runs=[data.run,...(state.runs||[]).filter(run=>run.id!==data.run.id)];
      if(sourceControl){sourceControl.dataset.accepted='true';sourceControl.setAttribute('aria-label','已进入执行队列');sourceControl.textContent='已排队';}
      paintTaskGuard();
      toast('已进入执行队列，进度可在对应任务的「日志」中查看。');
    },sourceControl);
  }

  async function openPlanEditor(plan){
    await LoomPlanEditor.open({
      existing: plan, providers: state.providers, esc, options, cleanSchedule,
      openDialog, closeDialog, toast, api,
      accountsFor: async provider=>{
        const rows=await accountsFor(provider);
        return plan?.provider_id==='workbuddy'&&plan.task_key==='checkin'?rows.filter(a=>a.realm==='cn'):rows;
      },
      mutate, verifySchedule,
      after: updatePlanRow,
    });
  }

  // legacy_enabled 是「旧配置原本是否启用」的审计事实。编辑/停启用计划时
  // 必须原样带回，否则一次改时间就会把迁移来源抹掉（rename/badge 也随之消失）。
  function cleanSchedule(s) {return {id:s.id,provider_id:s.provider_id,task_key:s.task_key,...(Array.isArray(s.task_sequence)&&s.task_sequence.length?{task_sequence:s.task_sequence}:{}),account_ids:s.account_ids || [],...(s.weekdays?.length?{weekdays:s.weekdays}:{}),hours:s.hours,minute:s.minute,timezone:s.timezone,enabled:s.enabled,once_per_day:s.once_per_day,legacy_enabled:s.legacy_enabled};}
  async function verifySchedule(schedule){
    const generation=state.version;
    const data=await api('workbench',{signal:null});
    const saved=(data.schedules||[]).find(item=>item.id===schedule.id);
    if(!saved||JSON.stringify(cleanSchedule(saved))!==JSON.stringify(cleanSchedule(schedule)))throw new APIError('request_failed',502);
    if(generation===state.version&&state.taskProvider===saved.provider_id&&$('#task-list')){
      if(Array.isArray(data.runs))state.runs=data.runs;
    }
    return saved;
  }

  function updateScheduleRow(schedule){
    const row=document.querySelector(`tr[data-plan-row="${CSS.escape(String(schedule.id))}"]`);
    if(!row)return;
    row.classList.toggle('plan-paused',!schedule.enabled);
    const timing=row.querySelector('[data-plan-timing]');
    if(timing){$('strong',timing).textContent=scheduleText(schedule);$('p',timing).textContent=schedule.timezone||'';}
    const frequency=row.querySelector('[data-plan-frequency]');
    if(frequency)frequency.textContent=schedule.weekdays?.length?'每周':schedule.once_per_day?'每日':'按计划';
    const history=row.querySelector('[data-plan-history]');
    if(history)history.innerHTML=planLastRunCell(schedule);
    const toggle=row.querySelector('[data-action="toggle-schedule"]');
    if(toggle){
      toggle.classList.toggle('on',!!schedule.enabled);
      toggle.setAttribute('aria-checked',schedule.enabled?'true':'false');
      toggle.setAttribute('aria-label',`${taskLabel(schedule.provider_id,'',schedule.task_key)}定时${schedule.enabled?'已启用':'已暂停'}`);
      const text=toggle.querySelector('.switch-text');if(text)text.textContent=schedule.enabled?'已启用':'已暂停';
    }
  }

  // A schedule toggle is a row mutation, not a route reload. Keep the catalog,
  // account states, scroll position and keyboard focus owned by the current page.
  async function toggleSchedule(index,control){
    const current=state.schedules[index];if(!current)return;
    const next={...cleanSchedule(current),enabled:!current.enabled};
    await mutate('schedule','workbench/schedule',next,async()=>{
      const saved=await verifySchedule(next);
      updatePlanRow(saved);
      toast(next.enabled?'计划已启用。':'计划已停用。');
    },control);
  }

  // A plan editor saves its single plan and the caller can update only that row.
  function updatePlanRow(plan){
    state.schedules=state.schedules.map(s=>s.id===plan.id?plan:s);
    for(const row of state.planRows||[])if(row.plan?.id===plan.id)row.plan=plan;
    updateScheduleRow(plan);
  }

  // 一条计划可以用模块前缀覆盖多个真实任务（迁移来的 growth/ 会展开成
  // growth/accept/<码> 与 growth/<码>）。这时执行详情的步骤表必须带上「任务」列，
  // 否则运维只看到「执行/检查 + 账号 + 成功」，分不清哪一步属于哪个任务，
  // 失败时也不知道该去官方界面核对哪一项。只覆盖一个任务时不加列，避免噪音。
  function runStepColumns(steps) {
    const keys = new Set((steps || []).map(s => s && s.task_key).filter(Boolean));
    return keys.size > 1 ? ['任务','阶段','账号','结果'] : ['阶段','账号','结果'];
  }
  function runStepCells(step, withTask) {
    const note = step.summary ? `<p class="small run-summary">${esc(step.summary)}</p>` : '';
    const reason = step.error_code ? `<p class="small muted">${esc(taskErrors[step.error_code] || '操作未完成')}${Number.isInteger(step.upstream_code) ? '（业务码 ' + step.upstream_code + '）' : ''}</p>` : '';
    const base = [esc(labels[step.stage] || step.stage), `<code>${esc(step.account_id)}</code>`, `${badge(step.status)}${reason}${note}`];
    return withTask ? [`<code>${esc(step.task_key || '—')}</code>`, ...base] : base;
  }
  const discoveryIssueLabels = {module_discovery_failed:'模块状态读取失败（原因未归类）',upstream_unavailable:'上游服务暂时不可用，稍后会自动重试',upstream_rate_limited:'上游正在限流，稍后会自动重试',authentication_required:'账号登录已失效，需要重新登录',account_unavailable:'账号当前不可用（额度或授权受限）',module_not_offered:'该账号没有这项能力',buddy_unrecognized:'官方 Buddy 档案无法识别，未做任何操作',travel_state_unrecognized:'官方旅行状态无法识别，本次未操作',travel_directory_unrecognized:'官方旅行地点目录无法识别',makeup_state_unrecognized:'官方补登状态无法识别，本次未操作',redemption_directory_unrecognized:'官方兑换档位目录无法识别',redemption_state_unrecognized:'官方兑换档位状态无法识别',streak_unrecognized:'官方连登记录无法识别',desktop_activity_unavailable:'官方客户端任务目录不可用',desktop_identity_mismatch:'官方客户端账号身份不匹配',desktop_login_required:'官方客户端需要登录'};
  function runDiscoveryIssues(issues) {
    if (!issues?.length) return '';
    return `<section class="section-gap"><h4>任务发现问题</h4>${table(['账号','模块','原因'],issues.map(issue=>[`<code>${esc(issue.account_id)}</code>`,`<code>${esc(issue.module_id)}</code>`,esc(discoveryIssueLabels[issue.error_code] || '任务目录读取失败')]))}</section>`;
  }
  function runTimeline(rows) {return `<ol class="event-list">${rows.map(r=>`<li><time>${esc(date(r.started_at))}</time><div><h3>${esc(taskLabel(r.provider_id,'',r.task_key))}</h3><p>${esc(providerName(r.provider_id))} · ${esc(labels[r.stage] || '等待派发')}</p></div>${badge(r.status)}</li>`).join('')}</ol>`;}
  async function runs() {
    const data=await api('workbench');state.runs=data.runs || [];
    $('#view').innerHTML=heading(button('reload','刷新记录','','quiet'))+(sessionStorage.getItem('loomgate.unconfirmedRun')?notice('有一次执行提交结果未确认。请核对执行时间、服务和账号；不要直接重复提交。','warn')+button('review-submission','核对后解除提交保护'):'')+`<div id="run-poll" class="muted small" role="status"></div>`+(state.runs.length?`<ol class="execution-journal">${state.runs.map((r,i)=>`<li data-run-id="${esc(r.id)}"><time>${esc(date(r.started_at))}</time><div class="journal-content"><h3>${esc(taskLabel(r.provider_id,'',r.task_key))}</h3><p>${esc(providerName(r.provider_id))}，${esc(r.account_ids?.join('、')||'全部已启用账号')}</p><p>${esc(labels[r.stage]||'等待派发')}${r.discovery_issues?.length?'，'+r.discovery_issues.length+' 项发现失败':''}</p><code>${esc(r.id)}</code></div><div>${badge(r.status)}<div class="actions">${button('run-detail','详情',`data-index="${i}"`,'quiet')}${['queued','running'].includes(r.status)?button('cancel-run','取消',`data-index="${i}" data-lock`,'quiet danger'):''}</div></div></li>`).join('')}</ol>`:empty('还没有执行记录','执行请求会先进入队列；完成结果在此显示。'));
    if(state.runs.some(r=>['queued','running'].includes(r.status))) {
      if(!state.pollStarted)state.pollStarted=Date.now();
      if(Date.now()-state.pollStarted<90000){$('#run-poll').textContent='正在同步执行状态；离开页面将停止同步。';const v=state.version;state.poll=setTimeout(()=>{if(v===state.version)runs().catch(fail);},Math.min(8000,1000+Math.floor((Date.now()-state.pollStarted)/8000)*1000));}
      else $('#run-poll').textContent='自动同步已达到 90 秒上限。任务仍在服务端运行，可点击刷新继续查看。';
    } else state.pollStarted=0;
  }
  // Usage follows the shape of a metering dashboard: a date range, KPI tiles, and
  // breakdowns by model and caller. The range is the only time control — the list
  // of individual days is not useful at a glance and is not shown.
  function usageDays(data){return (data.days||[]).slice();}
  function usageSum(days){
    const out={requests:0,failed_requests:0,unreported_requests:0,prompt_tokens:0,completion_tokens:0,cached_tokens:0,total_tokens:0,credit:0};
    for(const d of days){
      const t=d.totals||{};
      for(const k of Object.keys(out))if(typeof t[k]==='number')out[k]+=t[k];
    }
    return out;
  }
  function usageInRange(days,from,to){
    if(!from&&!to)return days;
    return days.filter(d=>(!from||d.day>=from)&&(!to||d.day<=to));
  }
  // 账本按服务端本地日历日归桶，快捷日期也使用本地日历，避免凌晨仍选到 UTC 的前一天。
  function usageDayKey(value){
    const p=n=>String(n).padStart(2,'0');
    return `${value.getFullYear()}-${p(value.getMonth()+1)}-${p(value.getDate())}`;
  }
  async function usage() {
    const generation=state.version;
    state.usageSnapshot=null;
    const data=await api('usage');
    if(generation!==state.version||state.route!=='usage'||!navigator.onLine)return;
    if(!data.totals)throw new APIError('request_failed',503);
    state.usageSnapshot=data;
    state.usageReadAt=new Date().toISOString();
    drawUsage(data);
  }
  function filterUsage(){
    if(state.route!=='usage')return;
    if(!navigator.onLine)state.usageSnapshot=null;
    if(!state.usageSnapshot){toast(navigator.onLine?'正在读取或数据已失效，请刷新用量后再筛选。':'当前离线，请恢复连接并刷新用量。');return;}
    drawUsage(state.usageSnapshot);
  }
  function drawUsage(data) {
    const totals=data.totals;
    const allDays=usageDays(data);
    const today=usageDayKey(new Date());
    const cutoff=n=>{const day=new Date();day.setDate(day.getDate()-(n-1));return usageDayKey(day);};
    state.usageRange=state.usageRange||{from:'',to:''};
    const range=state.usageRange;
    const scoped=usageInRange(allDays,range.from,range.to);
    const hasRange=!!(range.from||range.to);
    const scopedTotals=hasRange?usageSum(scoped):totals;
    const rangeLabel=(()=>{
      if(!range.from&&!range.to)return '全部时间';
      if(range.from===today&&range.to===today)return '今天';
      if(range.from===cutoff(7)&&range.to===today)return '近 7 天';
      if(range.from===cutoff(30)&&range.to===today)return '近 30 天';
      if(range.from===range.to)return range.from;
      if(!range.from)return '截至 '+range.to;
      if(!range.to)return range.from+' 起';
      return range.from+' 至 '+range.to;
    })();
    // Per-model figures come from the scoped day buckets when a range is active;
    // the all-time totals are used only when no range is selected.
    // 每张卡片使用同一范围。旧账本缺少按日维度时不能拿历史总量替代；
    // 有日总量但缺模型桶时保留调用方数据，并明确提示模型拆分不完整。
    const keys=hasRange?(data.keys||[]).map(key=>({...key,
      totals:usageSum(usageInRange(key.days||[],range.from,range.to)),
      models:usageInRange(key.day_models||[],range.from,range.to).flatMap(day=>day.models||[]),
    })).filter(key=>key.totals.requests>0):(data.keys||[]);
    const byModel=new Map();
    for(const key of keys){
      for(const m of (key.models||[])){
        const row=byModel.get(m.model)||{requests:0,prompt:0,completion:0,cached:0,credit:0};
        row.requests+=m.totals.requests||0;
        row.prompt+=m.totals.prompt_tokens||0;
        row.completion+=m.totals.completion_tokens||0;
        row.cached+=m.totals.cached_tokens||0;
        row.credit+=m.totals.credit||0;
        byModel.set(m.model,row);
      }
    }
    const models=[...byModel.entries()].sort((a,b)=>(b[1].prompt+b[1].completion)-(a[1].prompt+a[1].completion));
    const modelRequests=models.reduce((n,entry)=>n+entry[1].requests,0);
    const callerRequests=keys.reduce((n,key)=>n+(key.totals?.requests||0),0);
    const modelCoverage=hasRange&&modelRequests<scopedTotals.requests?notice('部分历史记录缺少按日模型明细，模型统计仅包含已有记录。','warn'):'';
    const callerCoverage=hasRange&&callerRequests<scopedTotals.requests?notice('部分历史记录缺少按日调用方明细，调用方统计仅包含已有记录。','warn'):'';
    const pct=(n,total)=>total>0?Math.round(n/total*1000)/10:0;
    const palette=['#4f7df3','#3bb273','#e8a33d','#c85fd0','#38a4c9','#9b8cf0','#e0644f'];
    const segments=models.slice(0,6).map((e,i)=>({value:e[1].prompt+e[1].completion,color:palette[i%palette.length]}));
    const rest=models.slice(6).reduce((n,e)=>n+e[1].prompt+e[1].completion,0);
    if(rest>0)segments.push({value:rest,color:palette[6]});
    const donut=(rows)=>{
      const total=rows.reduce((n,s)=>n+s.value,0);
      if(!total)return 'var(--line) 0 100%';
      let offset=0;
      return 'conic-gradient('+rows.map(s=>{const start=offset;offset+=s.value/total*100;return `${s.color} ${start}% ${offset}%`;}).join(',')+')';
    };
    const modelTotal=segments.reduce((n,s)=>n+s.value,0);
    const tile=(label,value,detail,tag='')=>`<article class="usage-tile"><span>${esc(label)}</span><strong ${tag}>${value}</strong>${detail?`<p>${detail}</p>`:''}</article>`;
    const quick=(label,from,to,active)=>`<button type="button" data-action="usage-range" data-from="${from}" data-to="${to}" class="${active?'active':''}">${esc(label)}</button>`;

    $('#view').innerHTML=heading(button('reload','刷新用量','','quiet'))+
      `<div class="usage-filter">
        <div class="usage-quick">${quick('全部', '', '', !range.from&&!range.to)}${quick('今天', today, today, range.from===today&&range.to===today)}${quick('近 7 天', cutoff(7), today, range.from===cutoff(7)&&range.to===today)}${quick('近 30 天', cutoff(30), today, range.from===cutoff(30)&&range.to===today)}</div>
        <label>从<input type="date" id="usage-from" value="${esc(range.from)}" max="${today}"></label>
        <label>到<input type="date" id="usage-to" value="${esc(range.to)}" max="${today}"></label>
        <button type="button" data-action="usage-apply">查询</button>
        <button type="button" data-action="usage-reset" class="quiet">重置</button>
        <span class="small muted">当前：${esc(rangeLabel)} · ${number(scopedTotals.requests)} 次请求</span>
      </div>`+
      `<div class="usage-tiles">
        ${tile('总请求',number(scopedTotals.requests),`${number(scopedTotals.failed_requests||0)} 次失败 · ${number(scopedTotals.unreported_requests||0)} 次未报告用量`,'data-total-requests')}
        ${tile('总 Token',token(scopedTotals.total_tokens),`输入 ${token(scopedTotals.prompt_tokens)} / 输出 ${token(scopedTotals.completion_tokens)}${scopedTotals.cached_tokens?` / 缓存 ${token(scopedTotals.cached_tokens)}`:''}`)}
        ${tile('已报告消耗',number(scopedTotals.credit),'只累计上游明确报告的数值')}
        ${tile('调用方',number(keys.length),'按 API 密钥统计')}
      </div>`+
      `<div class="usage-grid">
        <section class="usage-card">
          <div class="usage-card-head"><h2>模型分布</h2><span class="small muted">按 Token</span></div>
          ${modelCoverage}
          ${segments.length?`<div class="donut-wrap"><div class="donut" style="background:${donut(segments)}"></div><table class="donut-legend"><thead><tr><th>模型</th><th>Token</th><th>占比</th></tr></thead><tbody>${models.slice(0,8).map((e,i)=>`<tr><td><span class="dot" style="background:${palette[i%palette.length]}"></span><code>${esc(e[0])}</code></td><td>${token(e[1].prompt+e[1].completion)}</td><td>${pct(e[1].prompt+e[1].completion,modelTotal)}%</td></tr>`).join('')}</tbody></table></div>`:empty('暂无模型用量','网关收到实际模型调用后写入。')}
        </section>
        <section class="usage-card">
          <div class="usage-card-head"><h2>调用方</h2><span class="small muted">按 Token</span></div>
          ${callerCoverage}
          ${keys.length?table(['调用方','请求','Token'],[...keys].sort((a,b)=>(b.totals?.total_tokens||0)-(a.totals?.total_tokens||0)).slice(0,10).map(k=>[esc(k.name||k.masked_key||k.key_id||'未命名'),number(k.totals?.requests||0),token(k.totals?.total_tokens)])):empty('暂无调用方用量','按 API 密钥统计。')}
        </section>
      </div>`+
      `<section class="usage-card">
        <div class="usage-card-head"><h2>按模型明细</h2><span class="small muted">${esc(rangeLabel)}</span></div>
        ${modelCoverage}
        ${models.length?table(['模型','请求','输入','输出','缓存','消耗'],[...models].map(e=>[`<code>${esc(e[0])}</code>`,number(e[1].requests),token(e[1].prompt),token(e[1].completion),token(e[1].cached),number(e[1].credit)])):empty('暂无明细','')}
      </section>`+
      notice(`账本开始于 ${date(data.since)}。缺失数据不会按零消耗推断。本页读取于 ${date(state.usageReadAt)}；刷新用量可读取最新记录。`,'');
  }

  // The request log follows the shape operators know from other gateways: one
  // wide table with every column visible, and an inline expander on the left of
  // each row. Opening a row reveals the detail in place — nothing navigates away.
  const protocolNames={chat_completions:'Chat Completions',responses:'Responses',anthropic_messages:'Anthropic Messages',gemini_generate_content:'Gemini'};
  const protocolName=value=>protocolNames[value]||value||'—';
  const statusTone=value=>['success','ok'].includes(value)?'ready':['rejected','failed','error'].includes(value)?'failed':'manual_action';
  function tokensCell(r){
    const input=r.input_tokens==null?'—':token(r.input_tokens);
    const output=r.output_tokens==null?'—':token(r.output_tokens);
    return `<span class="tok">↓ ${input}</span> <span class="tok">↑ ${output}</span>`;
  }
  function requestRow(r,i,open){
    const tone=statusTone(r.status);
    const tps=requestTokenRate(r);
    // The log records one cached-token figure; Anthropic splits it into write and
    // read tiers, which this ledger does not separate. Showing one number is
    // honest; inventing a second would not be.
    const hit=r.cached_tokens!=null?token(r.cached_tokens):'—';
    return `<tr class="log-row" data-request-row="${i}">
      <td class="log-expander"><button type="button" data-action="request-expand" data-index="${i}" aria-expanded="${open?'true':'false'}" aria-label="展开日志详情">${open?'▾':'▸'}</button></td>
      <td><time>${esc(date(r.started_at))}</time></td>
      <td><code>${esc(r.key_name||r.key_id||'—')}</code></td>
      <td><span class="small">${esc(protocolName(r.protocol))}</span></td>
      <td><strong>${esc(r.model||'—')}</strong></td>
      <td>${requestTimingHtml(r)}</td>
      <td>${r.input_tokens==null?'—':token(r.input_tokens)}</td>
      <td>${hit}</td>
      <td>${r.output_tokens==null?'—':token(r.output_tokens)}</td>
      <td>${tps==null?'—':tps+' tok/s'}</td>
      <td>${badge(tone,r.status||'未知')}${r.error_code?`<p class="small muted">${esc(r.error_code)}</p>`:''}</td>
      <td>${requestCredit(r)}</td>
      <td><code class="small">${esc(r.request_id||'—')}</code></td>
    </tr>`+(open?`<tr class="log-detail-row"><td colspan="13">${requestDetailHtml(r)}</td></tr>`:'');
  }
  function requestCredit(r, detail=false){
    const missing=r.missing_credit_attempts||0;
    if(r.credit==null){
      if(r.upstream_started===false)return '<span class="muted">未调用上游</span>';
      return '<span class="muted" title="上游未上报扣费；这不是零，也未按 token 估算">'+(detail?'上游未上报扣费（不是零，未估算）':'上游未上报')+'</span>';
    }
    const value=esc(r.credit);
    if(!missing)return value;
    return `${value} <span class="small muted" title="仅累计有报告的尝试，不是本次请求的总花费">${detail?`已知小计 · ${number(missing)} 次未上报`:'部分上报'}</span>`;
  }
  function requestAttemptCredits(record){
    const attempts=Array.isArray(record?.attempts)?record.attempts:[];
    if(!attempts.length)return '逐次花费未保留';
    const rows=attempts.map(a=>`<li>第 ${esc(a.number)} 次：${a.credit==null?'上游未上报':esc(a.credit)}</li>`).join('');
    return `<ul class="request-credit-attempts">${rows}</ul>${record.attempts_truncated?'<p class="small muted">部分尝试没有留存明细</p>':''}`;
  }
  function requestAttemptAccounts(record){
    if(record?.upstream_started===false)return '未调用上游';
    const attempts=Array.isArray(record?.attempts)?record.attempts:[];
    if(!attempts.length)return '账号信息未保留';
    // Only IDs from actual upstream attempts, already projected by the detail
    // API. Never substitute the current default, pool choice or caller key.
    const rows=attempts.map(a=>`<li>第 ${esc(a.number)} 次：${a.account_id?`<code>${esc(a.account_id)}</code>`:'账号信息未保留'}</li>`).join('');
    const partial=record.attempts_truncated||record.attempt_count>attempts.length;
    return `<ul class="request-account-attempts">${rows}</ul>${partial?'<p class="small muted">部分尝试没有留存账号明细</p>':''}`;
  }
  async function loadRequestAttemptDetails(node,requestID,generation){
    if(node.dataset.detailReadStarted===requestID)return;node.dataset.detailReadStarted=requestID;
    const isCurrent=()=>generation===state.version&&state.route==='logs'&&node.isConnected&&node.dataset.requestDetail===requestID&&node.dataset.detailReadStarted===requestID;
    const accounts=node.querySelector('[data-request-attempt-account]'),credits=node.querySelector('[data-request-attempt-credit]');
    try{
      const {record}=await api('requests/'+encodeURIComponent(requestID));
      if(!isCurrent())return;
      if(record?.request_id!==requestID)throw new Error('request_detail_mismatch');
      if(accounts)accounts.innerHTML=requestAttemptAccounts(record);
      if(credits)credits.innerHTML=requestAttemptCredits(record);
    }catch{if(isCurrent()){if(accounts)accounts.textContent='账号信息暂不可读';if(credits)credits.textContent='逐次花费暂不可读';}}
  }
  // The list and expanded panel use the same summary; partial charges remain partial.
  function requestDetailHtml(r){
    const k=(name,value)=>`<div><dt>${esc(name)}</dt><dd>${value??'—'}</dd></div>`;
    return `<div class="log-detail" data-request-detail="${esc(r.request_id||'')}">
      <dl class="log-specs">
        ${k('请求标识',`<code>${esc(r.request_id||'—')}</code>`)}
        ${k('协议',`<code>${esc(protocolName(r.protocol))}</code>`)}
        ${k('模型',`<code>${esc(r.model||'—')}</code>`)}
        ${k('状态',badge(statusTone(r.status),r.status||'未知')+(r.http_status?' · HTTP '+esc(r.http_status):''))}
        ${k('错误码',r.error_code?`<code>${esc(r.error_code)}</code>`:'—')}
        ${k('调用密钥',esc(r.key_name||r.key_id||'—'))}
        ${k('使用账号',r.upstream_started===false?'未调用上游':r.request_id?'<div data-request-attempt-account title="公开账号标识，可在账号页核对；重试按真实尝试逐次列出" class="muted">正在读取…</div>':'账号信息未保留')}
        ${k('流式',r.stream?'是':'否')}
        ${k('开始时间',esc(date(r.started_at)))}
        ${k('结束时间',r.finished_at?esc(date(r.finished_at)):'—')}
        ${k('总耗时',r.duration_ms!=null?number(r.duration_ms)+' ms':'—')}
        ${k('排队',r.queue_ms!=null?number(r.queue_ms)+' ms':'—')}
        ${k('首字节',r.ttfb_ms!=null?number(r.ttfb_ms)+' ms':'—')}
        ${k('结束原因',esc(r.finish_reason||'—'))}
        ${k('上游已启动',r.upstream_started?'是':'否')}
        ${k('尝试次数',number(r.attempt_count))}
        ${k('决策次数',number(r.decision_count))}
        ${k('花费观测',requestCredit(r,true))}
        ${r.upstream_started&&r.attempt_count>0&&r.request_id?k('逐次花费','<div data-request-attempt-credit class="muted">正在读取…</div>'):''}
      </dl>
      <p class="small muted">展开只显示请求元数据；消息内容与凭据不在留存量中。</p>
    </div>`;
  }
  function requestLogPath(){const q=new URLSearchParams({limit:'30',offset:String(state.logOffset||0)});if(state.logRequestID)q.set('request_id',state.logRequestID);return 'requests?'+q;}
  function requestDuration(ms){if(typeof ms!=='number'||!Number.isFinite(ms)||ms<0)return '—';return ms<1000?Math.round(ms)+'ms':Number((ms/1000).toFixed(2))+'s';}
  function requestTokenRate(row){const duration=row.duration_ms,first=row.ttfb_ms;if(!Number.isFinite(row.output_tokens)||row.output_tokens<0||!Number.isFinite(duration)||!Number.isFinite(first)||first<0||!(duration>first))return null;return Math.round(row.output_tokens/((duration-first)/1000)*10)/10;}
  function requestTimingHtml(r){return '<span title="首个有效响应帧：'+esc(r.ttfb_ms==null?'未观测':r.ttfb_ms+' ms')+'；全程：'+esc(r.duration_ms)+' ms">'+requestDuration(r.ttfb_ms)+' / '+requestDuration(r.duration_ms)+'</span>';}
  function requestTableMarkup(rows){
    const head=['','时间','调用方','协议','模型','TTFB / total','输入','缓存命中','输出','tok/s','状态','花费','请求 ID'];
    return rows.length?'<div class="log-table-wrap"><table class="log-table"><thead><tr>'+head.map(h=>'<th'+(h==='TTFB / total'?' title="首包：上游有效数据帧；全程：请求结束，包含排队和下游收尾。"':'')+'>'+esc(h)+'</th>').join('')+'</tr></thead><tbody>'+rows.map((r,i)=>requestRow(r,i,state.logOpen.has(r.request_id))).join('')+'</tbody></table></div>':empty('暂无请求记录','记录会根据真实请求生成，不包括模型目录读取。');
  }
  async function logs() {
    const generation=state.version,path=requestLogPath(),data=await api(path);if(generation!==state.version)return;
    const rows=data.items||data.requests||data.rows;if(!Array.isArray(rows))throw new APIError('request_failed',503);
    state.requestRows=rows;state.logOpen=new Set([...(state.logOpen||[])].filter(id=>rows.some(row=>row.request_id===id)));state.logPending=null;state.logTotal=data.total;
    $('#view').innerHTML=heading(button('reload','刷新记录','','quiet'))+
      '<div class="live-records-bar"><span id="records-live-status" class="small muted" role="status" aria-live="polite">自动同步已开启</span><div class="actions"><button type="button" data-action="logs-show-new" id="records-new" class="quiet compact" hidden></button>'+(state.logRequestID?button('logs-all','返回全部记录','','quiet compact'):'')+button('logs-pause',state.logsPaused?'继续更新':'暂停更新','','quiet compact')+'</div></div>'+
      '<div id="records-content">'+requestTableMarkup(rows)+'</div>'+
      '<div class="pagination"><span id="records-total">共 '+number(data.total)+' 条</span><div class="actions">'+button('logs-prev','上一页',!state.logOffset?'disabled':'')+button('logs-next','下一页',(state.logOffset||0)+30>=data.total?'disabled':'')+'</div></div>';
    state.readMonitor=createReadMonitor({path,immediate:false,isCurrent:()=>generation===state.version&&state.route==='logs',apply:refreshRequestRows,status:paintRecordsStatus});
    if(state.logsPaused)state.readMonitor.setPaused(true);loadOpenRequestCredits();
  }
  function paintRecordsStatus(status='live'){
    const node=$('#records-live-status');if(!node)return;
    const texts={live:'自动同步已开启',paused:'已暂停自动同步',hidden:'页面隐藏，已暂停同步',retrying:'连接暂不可用，正在退避重连',unauthorized:'登录已失效，已停止自动同步'};
    node.textContent=texts[status]||texts.live;
    const b=$('#records-new');if(b){b.hidden=!state.logPending;b.textContent=state.logPending?'有新记录，点击查看':'';}
  }
  function refreshRequestRows(data,force=false){
    const rows=data.items||data.requests||data.rows;if(!Array.isArray(rows))throw new APIError('request_failed',503);
    const old=state.requestRows||[],oldIDs=new Set(old.map(row=>row.request_id)),newIDs=new Set(rows.map(row=>row.request_id));
    const hasNew=rows.some(row=>!oldIDs.has(row.request_id));
    const losesOpen=[...(state.logOpen||[])].some(id=>oldIDs.has(id)&&!newIDs.has(id));
    if(!force&&((state.logOffset||0)>0||window.scrollY>160||window.getSelection()?.type==='Range'||$('#dialog')?.open||losesOpen)){
      if(hasNew||losesOpen||data.total!==state.logTotal){state.logPending=data;paintRecordsStatus();}return;
    }
    if(JSON.stringify(old)===JSON.stringify(rows)&&state.logTotal===data.total)return;
    const tbody=$('.log-table tbody');
    if(!tbody){$('#records-content').innerHTML=requestTableMarkup(rows);}
    else{
      const pairs=new Map();for(const node of tbody.querySelectorAll('.log-row')){const detail=node.nextElementSibling;pairs.set(old[Number(node.dataset.requestRow)]?.request_id,{node,detail:detail?.classList.contains('log-detail-row')?detail:null});}
      const focused=document.activeElement,fragment=document.createDocumentFragment();
      rows.forEach((r,i)=>{
        let pair=pairs.get(r.request_id);
        if(!pair){const body=document.createElement('tbody');body.innerHTML=requestRow(r,i,state.logOpen.has(r.request_id));pair={node:body.firstElementChild,detail:body.children[1]||null};}
        pair.node.dataset.requestRow=String(i);const b=pair.node.querySelector('[data-action=request-expand]');if(b)b.dataset.index=String(i);
        fragment.append(pair.node);if(pair.detail&&state.logOpen.has(r.request_id))fragment.append(pair.detail);
      });
      tbody.replaceChildren(fragment);if(focused?.isConnected)focused.focus({preventScroll:true});
    }
    state.requestRows=rows;state.logTotal=data.total;state.logPending=null;
    $('#records-total').textContent='共 '+number(data.total)+' 条';
    $('[data-action=logs-next]').disabled=(state.logOffset||0)+30>=data.total;paintRecordsStatus();loadOpenRequestCredits();
  }
  function loadOpenRequestCredits(){
    for(const [i,r] of (state.requestRows||[]).entries())if(state.logOpen?.has(r.request_id)){
      const row=document.querySelector('tr[data-request-row="'+i+'"]'),node=row?.nextElementSibling?.querySelector('[data-request-detail]');
      if(node?.querySelector('[data-request-attempt-account],[data-request-attempt-credit]'))void loadRequestAttemptDetails(node,r.request_id,state.version);
    }
  }

  // Toggle one row in place. Re-rendering the single row keeps scroll position and
  // avoids refetching the page for what is already in the DOM.
  function toggleRequestRow(index){
    const rows=state.requestRows||[],r=rows[index];
    if(!r)return;
    state.logOpen=state.logOpen||new Set();
    const open=!state.logOpen.has(r.request_id);
    if(open)state.logOpen.add(r.request_id);else state.logOpen.delete(r.request_id);
    const current=document.querySelector(`tr[data-request-row="${index}"]`);
    if(!current)return;
    const next=document.createElement('tbody');
    next.innerHTML=requestRow(r,index,open);
    const nodes=[...next.children];
    const detailRow=current.nextElementSibling;
    if(detailRow?.classList.contains('log-detail-row'))detailRow.remove();
    if(open)nodes[1]&&current.after(nodes[1]);
    current.replaceWith(nodes[0]);
    // 收起时 open=false，`open&&node` 得到的是 false 而不是 null；对 false 调用
    // detail?.querySelector 仍会抛 TypeError，点击处理器把它变成一条误导性的
    // 「操作未完成」提示。这里显式收敛成 null，展开/收起都只处理真实节点。
    const detail=open&&nodes[1]?nodes[1].querySelector('[data-request-detail]'):null;
    if(detail?.querySelector('[data-request-attempt-account],[data-request-attempt-credit]'))void loadRequestAttemptDetails(detail,r.request_id,state.version);
  }

  // /api/update 的信封有五种真实形态，控制台必须逐一说实话：
  //   ok=false                      → 未启用（带服务端原因）
  //   enabled=true + unavailable_reason → 不可用（私有仓库/可见性未确认）
  //   state=failed                  → 失败 + last_error
  //   update_ready                  → 可升级
  //   checked_at 非空且无更新         → 已是最新；否则未检查
  // 曾经除「enabled」外一律显示「待独立验收」，把失败与不可用都说成可交接。
  const updateStateLabels = {idle:'空闲',checking:'检查中',downloading:'下载中',handover:'自动切换中',restarting:'自动重连中',failed:'失败'};
  const updateBusy=status=>['checking','downloading','handover','restarting'].includes(status?.state);
  const updateTransitioning=status=>updateBusy(status)||status?.restart_required===true;
  function updateView(update) {
    const empty = {unread:true,canCheck:true,canApply:false,badge:'manual_action',badgeText:'状态未读取',detail:'',lines:[]};
    if(!update) return empty;
    const status = update.status || {};
    const lines = [];
    const current = (status.current && status.current !== 'unknown') ? status.current : '未知';
    lines.push('当前版本：' + current + (status.commit && status.commit !== 'unknown' ? ' · ' + String(status.commit).slice(0, 7) : ''));
    if(status.repo) lines.push('发布仓库：' + status.repo + (status.visibility ? ' · ' + ({public:'公开',private:'私有',unknown:'未确认'}[status.visibility] || status.visibility) : ''));
    if(status.latest_tag) lines.push('远端最新：' + status.latest_tag);
    if(status.restart_required === true && status.staged_version) lines.push('待启用版本：' + status.staged_version);
    if(status.target_version)lines.push('更新目标：'+status.target_version);
    if(status.asset_name) lines.push('更新包：' + status.asset_name + (status.asset_size ? ' · ' + Math.round(status.asset_size / 1048576 * 10) / 10 + ' MB' : ''));
    if(validUpdateTime(status.built_at))lines.push('构建时间：'+date(status.built_at));
    if(validUpdateTime(status.deployed_at))lines.push('部署时间：'+date(status.deployed_at));
    if(validUpdateTime(status.latest_at))lines.push('远端发布时间：'+date(status.latest_at));
    const checked=validUpdateTime(status.checked_at);
    if(checked)lines.push('上次成功检查：'+date(status.checked_at));
    if(Number.isFinite(status.downloaded_bytes)&&status.downloaded_bytes>=0&&status.state==='downloading'){
      const mb=value=>Math.round(value/1048576*100)/100;
      lines.push('已下载：'+mb(status.downloaded_bytes)+(Number.isFinite(status.asset_size)&&status.asset_size>0?' / '+mb(status.asset_size):'')+' MB');
    }
    lines.push(status.signature_verification === true ? '签名校验：已启用（内置发布公钥）' : '签名校验：未内置发布公钥（构建不验签）');
    if(status.state === 'failed' && status.last_error) lines.push('失败原因：' + status.last_error);
    const base = {unread:false,lines,detail:'',canCheck:true,canApply:false};
    if(update.ok === false&&status.enabled!==true) return {...base,canCheck:false,badge:'disabled',badgeText:'未启用',detail:typeof update.message === 'string' && update.message ? update.message : '当前构建未启用热更新。'};
    if(status.enabled !== true) return {...base,canCheck:false,badge:'disabled',badgeText:'已关闭',detail:status.unavailable_reason || '热更新已在配置中关闭（config update.enabled=false）。'};
    // A visibility probe result is not the feature switch: re-check it, but
    // never offer Apply while visibility or update discovery is unconfirmed.
    if(status.unavailable_reason) return {...base,canCheck:!updateBusy(status),badge:'unavailable',badgeText:'不可用',detail:status.unavailable_reason};
    if(status.state === 'failed'||update.ok===false) return {...base,canCheck:!updateBusy(status),badge:'failed',badgeText:'失败',detail:status.last_error || update.message || '上次更新失败，可重新检查。'};
    if(updateBusy(status)) return {...base,canCheck:false,badge:'ready',badgeText:updateStateLabels[status.state],detail:status.auto_restart===true?'更新正在进行，程序将自动切换并回读运行版本；连接短暂中断时会自动重连，下载完成不等于已更新。':'更新正在进行，正在回读运行状态；连接短暂中断时会自动重连，下载完成不等于已更新。'};
    if(status.restart_required === true) return {...base,canCheck:false,badge:'manual_action',badgeText:status.auto_restart===true?'自动切换中':'尚未切换',detail:status.auto_restart===true?'更新包已校验，程序正在自动切换并核验运行版本。':'更新包已准备好，当前版本仍在运行；服务尚未完成切换，将继续读取真实运行状态。'};
    if(status.update_ready === true){
      const canApply=status.state==='idle'&&status.signature_verification===true&&typeof status.repo==='string'&&status.repo.trim()!==''&&
        typeof status.asset_name==='string'&&status.asset_name!==''&&typeof status.latest_tag==='string'&&/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(status.latest_tag);
      return {...base,canApply,badge:'ready',badgeText:'可升级',detail:canApply?'检测到更新；点击「更新」后自动下载、验签、切换并确认运行版本。':'检测到更新，但本构建缺少验签能力或完整目标信息；此界面不会应用未核验的更新。'};
    }
    if(checked) return {...base,badge:'ready',badgeText:'已是最新',detail:'已读取远端发布，没有比当前构建更新的版本。'};
    return {...base,badge:'manual_action',badgeText:'未检查',detail:'尚未读取远端发布；点击「检查更新」后再确认是否有新版本。'};
  }
  const updateIntentKey='loomgate.unconfirmedUpdate';
  let updateFrontendReloadPending=false;
  function reloadUpdatedFrontend(status){
    if(updateFrontendReloadPending||typeof status.repo!=='string'||!status.repo||typeof status.current!=='string'||!status.current)return;
    const key='loomgate.frontendReload',marker=JSON.stringify({repo:status.repo,tag:status.current,commit:status.commit||''});
    // Persist one bounded marker before navigating, so an uncleared intent cannot reload forever.
    try{
      if(sessionStorage.getItem(key)===marker)return;
      sessionStorage.setItem(key,marker);
      if(sessionStorage.getItem(key)!==marker)return;
    }catch{return;}
    updateFrontendReloadPending=true;
    setTimeout(()=>window.location.reload(),0);
  }
  function readUpdateIntent(){
    if(state.updateIntent)return state.updateIntent;
    try{
      const raw=sessionStorage.getItem(updateIntentKey);if(!raw)return null;
      const intent=JSON.parse(raw);
      if(typeof intent?.tag==='string'&&typeof intent?.repo==='string'&&intent.tag&&intent.repo){
        return JSON.stringify(intent)===state.clearedUpdateIntent?null:intent;
      }
      sessionStorage.removeItem(updateIntentKey);
    }catch{try{sessionStorage.removeItem(updateIntentKey);}catch{}}
    return null;
  }
  function saveUpdateIntent(intent){
    state.updateIntent=intent;
    try{sessionStorage.setItem(updateIntentKey,JSON.stringify(intent));}catch{}
  }
  function clearUpdateIntent(intent){
    const current=readUpdateIntent();
    if(current&&(current.tag!==intent.tag||current.repo!==intent.repo))return false;
    state.clearedUpdateIntent=JSON.stringify(current||intent);state.updateIntent=null;
    try{sessionStorage.removeItem(updateIntentKey);}catch{}
    return true;
  }
  function updateActionNotice(card,text,kind='warn'){
    const node=$('[data-update-action-status]',card);if(!node)return;
    node.textContent=text;node.hidden=!text;node.className='notice '+kind;
  }
  function updateRunningTarget(status,intent){
    return Boolean(intent&&status.repo===intent.repo&&status.current===intent.tag&&status.state!=='failed'&&!updateTransitioning(status)&&
      (status.ready===undefined||status.ready===true)&&(status.healthy===undefined||status.healthy===true));
  }
  function paintUpdateCard(card,update,error='') {
    if(!card?.isConnected)return;
    if(update?.status)card._updateSnapshot=update;
    const info=updateView(update),status=update?.status||{};
    let intent=readUpdateIntent(),completed=false;
    if(intent&&update?.ok===true&&updateRunningTarget(status,intent)){
      completed=clearUpdateIntent(intent);if(completed){intent=null;card._updateCompleted={repo:status.repo,tag:status.current};reloadUpdatedFrontend(status);}
    }else if(intent&&update?.ok===true&&!updateTransitioning(status)&&
      (status.state==='failed'||status.state==='idle'&&(status.current!==intent.tag||status.repo!==intent.repo)&&!(Number.isFinite(intent.started_at)&&Date.now()-intent.started_at>=0&&Date.now()-intent.started_at<15000))){
      clearUpdateIntent(intent);intent=null;card._updateCompleted=null;
    }
    $('.update-notice',card).innerHTML=info.unread?notice('更新状态读取失败：'+(error||'服务未返回状态')+'。','error'):notice(info.detail,info.badge==='ready'?'':'warn');
    $('.update-facts',card).innerHTML=info.lines.map(line=>{const p=line.indexOf('：');return `<div><dt>${esc(p>0?line.slice(0,p):'状态')}</dt><dd>${esc(p>0?line.slice(p+1):line)}</dd></div>`;}).join('');
    $('.update-facts',card).hidden=!info.lines.length;
    const checking=$('[data-action="update-check"]',card),applying=$('[data-action="update-apply"]',card);
    const pending=state.pending.has('runtime-update')||state.pending.has('update-check');
    checking.hidden=false;applying.hidden=!info.canApply||Boolean(intent)||pending;
    checking.disabled=pending||(!info.canCheck&&!intent&&!updateTransitioning(status));applying.disabled=pending;
    $('.update-badge',card).innerHTML=badge(info.badge,info.badgeText);
    if(completed||updateRunningTarget(status,card._updateCompleted))updateActionNotice(card,'运行版本已核验：'+status.current+'。此处是当前进程读回，不是部署时间记录。','');
    else if(intent||updateTransitioning(status))updateActionNotice(card,'更新正在进行，正在自动核验运行版本；短暂断连会自动重连。不会重复提交更新。','');
    else updateActionNotice(card,'');
  }
  async function readUpdateStatus(card,generation,polls=600,deadline=Date.now()+20*60*1000){
    if(!card)return;
    clearTimeout(state.poll);
    card._updateReadSequence=(card._updateReadSequence||0)+1;
    const request=card._updateReadSequence;
    const current=()=>generation===state.version&&request===card._updateReadSequence&&card?.isConnected&&$('#setting-update')===card;
    if(!current())return;
    const retry=()=>{if(polls>0&&Date.now()<deadline&&current()){state.poll=setTimeout(()=>readUpdateStatus(card,generation,polls-1,deadline),2000);return true;}return false;};
    try{
      const snapshot=await api('update',{signal:null,allowNotOK:true});
      if(!current())return;
      paintUpdateCard(card,snapshot);
      if((readUpdateIntent()||updateTransitioning(snapshot.status))&&!retry())updateActionNotice(card,'暂未核验到目标运行版本，可再次点击「检查更新」继续核验；未重复提交更新。');
    }catch(e){
      if(!current())return;
      const waiting=Boolean(readUpdateIntent())||updateTransitioning(card._updateSnapshot?.status);
      if(waiting)updateActionNotice(card,retry()?'更新服务暂时断开，正在自动重连并核验运行版本；不会重新提交。':'暂未核验到目标运行版本，可再次点击「检查更新」继续核验；未重复提交更新。');
      else paintUpdateCard(card,undefined,e instanceof APIError?e.message:'状态读取失败；未重复提交更新。');
    }
  }
  function updateTarget(status){return JSON.stringify([status.repo,status.current,status.commit,status.latest_tag,status.asset_name]);}
  async function applyRuntimeUpdate(){
    if(state.pending.has('runtime-update')||state.pending.has('update-check'))return;
    const card=$('#setting-update'),generation=state.version,target=card?._updateSnapshot?.status;
    const current=()=>generation===state.version&&card?.isConnected&&$('#setting-update')===card;
    if(!current())return;
    state.pending.add('runtime-update');
    $('[data-action="update-apply"]',card).disabled=true;
    let attempted=false,intent=null;
    try{
      const fresh=await api('update',{signal:null,allowNotOK:true});
      if(!current())return;
      paintUpdateCard(card,fresh);
      if(readUpdateIntent()||updateTransitioning(fresh.status)){await readUpdateStatus(card,generation);return;}
      if(!updateView(fresh).canApply||!target||updateTarget(fresh.status)!==updateTarget(target))throw new APIError('request_failed',409,'更新目标或运行构建已变化，已刷新状态；请重新点击更新。未提交更新。');
      intent={tag:fresh.status.latest_tag,repo:fresh.status.repo,started_at:Date.now()};saveUpdateIntent(intent);attempted=true;paintUpdateCard(card,fresh);
      updateActionNotice(card,'正在提交更新，随后将自动切换并核验运行版本。','');
      const data=await api('update/apply',{body:{tag:intent.tag},signal:null,allowNotOK:true});
      if(data.ok===false){clearUpdateIntent(intent);throw new APIError('request_failed',409,typeof data.message==='string'?data.message:'服务端拒绝了更新请求。');}
      if(data.ok!==true)throw new APIError('request_failed',502);
      if(current())await readUpdateStatus(card,generation);
    }catch(e){
      const rejected=e instanceof APIError&&e.status>=400&&e.status<500&&e.status!==408;
      if(attempted&&rejected)clearUpdateIntent(intent);
      if(current()){
        if(attempted)await readUpdateStatus(card,generation);
        if(!attempted||rejected)updateActionNotice(card,e instanceof APIError?e.message:'更新未提交，请重试。');
        else if(readUpdateIntent())updateActionNotice(card,'更新连接暂时中断，正在自动回读运行状态；不会重复提交。');
      }
    }finally{
      state.pending.delete('runtime-update');
      if(current()){
        $('[data-action="update-apply"]',card).disabled=false;
        $('[data-action="update-check"]',card).disabled=false;
      }
    }
  }
  // 进入设置页时若「迁移与更新」卡片仍显示「未检查」，就自动读取一次远端发布；
  // 手动「检查更新」按钮保留，用于失败后重试或在已有结果时主动复查。
  function updateNeedsAutoCheck(update){
    if(!update||update.ok===false)return false;
    const status=update.status||{},view=updateView(update);
    if(view.badgeText==='未检查')return true;
    // 新实例刚启动时仓库可见性探测还在后台进行：页面会先显示「不可用」，
    // 但此时既没有远端结果、也没有失败记录，重进设置页应自动确认一次。
    return view.badge==='unavailable'&&status.visibility==='unknown'&&status.state==='idle'&&!validUpdateTime(status.checked_at);
  }
  async function checkUpdateNow(card,generation,{control=null,manual=true}={}){
    if(state.pending.has('update-check'))return;
    if(generation!==state.version||state.route!=='settings'||!card?.isConnected||$('#setting-update')!==card)return;
    // 已有更新任务或本地未确认的更新意图时只回读，不重复提交检查。
    if(state.pending.has('runtime-update')||readUpdateIntent()||updateTransitioning(card._updateSnapshot?.status)){
      if(manual)await readUpdateStatus(card,generation);
      return;
    }
    const applying=$('[data-action="update-apply"]',card);
    if(applying)applying.hidden=true;
    const checking=$('[data-action="update-check"]',card);
    if(control)control.disabled=true;else if(checking)checking.disabled=true;
    if(!manual)updateActionNotice(card,'正在自动检查更新，稍候显示结果…','');
    let received=null;
    try{await mutate('update-check','update/check',{},async data=>{
      if(!card?.isConnected||generation!==state.version)return;
      if(!data.status&&data.ok!==false)throw new APIError('request_failed',502);
      received=data;
      if(card?.isConnected)paintUpdateCard(card,data);
      if(data.ok===false){
        if(manual)throw new APIError('request_failed',400,typeof data.message==='string'?data.message:'更新检查失败。');
        return;
      }
      if(manual)toast('已检查更新。');
    },control,{allowNotOK:true,quiet:!manual,isCurrent:()=>card?.isConnected&&generation===state.version});}
    finally{
      const active=$('#setting-update');
      if(active?.isConnected&&state.route==='settings'){
        if(active===card&&generation===state.version){
          if(received)paintUpdateCard(card,received);
          else{
            paintUpdateCard(card,card._updateSnapshot);
            if(!manual&&updateNeedsAutoCheck(card._updateSnapshot))updateActionNotice(card,'自动检查更新未完成；可点击「检查更新」重试。');
          }
        }
        else await readUpdateStatus(active,state.version);
      }
    }
  }
  function paintLoopSetting(card,stopOnly,error='') {
    const known=typeof stopOnly==='boolean', control=$('[data-action="loop-toggle"]',card);
    $('h3',card).textContent=!known?'状态未读取':stopOnly?'命中即停止':'命中后自动重发';
    $('.setting-detail',card).textContent=known?'作用于后续请求；已开始的请求沿用原设置。':('重复推理保护读取失败：'+(error||'服务未返回状态')+'。');
    control.hidden=!known;
    control.dataset.stopOnly=String(stopOnly);
    control.textContent=stopOnly?'改为自动重发':'改为命中即停';
  }
  function validLANConfig(lan){return Boolean(lan&&typeof lan.enabled==='boolean'&&typeof lan.listen==='string'&&typeof lan.allow_cidrs==='string');}
  function lanConfigDetail(lan){return `已保存监听配置：${esc(lan.listen||'未声明')}${lan.allow_cidrs?'，允许 '+esc(lan.allow_cidrs):''}${lan.has_key?'':'；尚未创建调用密钥'}<br>此处不核验当前进程的实际监听；修改监听地址需要重启服务后生效。`;}
  function updateLANCard(card,lan){
    if(!card?.isConnected)return;
    $('[data-lan-title]',card).textContent=lan.enabled?'配置已启用':'配置为仅本机';
    $('[data-lan-config]',card).innerHTML=lanConfigDetail(lan);
    const control=$('[data-action=lan-settings]',card);if(control)control.textContent=lan.enabled?'调整':'启用';
  }
  async function lanSettingsDialog(control){
    return readDialog('读取局域网配置',()=>api('state'),snapshot=>{
      const lan=snapshot?.lan;
      if(!validLANConfig(lan))throw new APIError('request_failed',502,'局域网配置尚未读回，未打开保存表单。');
      openDialog('局域网访问',`<form id="lan-form" class="form"><p class="muted">这里修改的是配置文件中的监听地址与允许网段；实际监听与进程重启状态不由此表单推断。</p><label class="check"><input type="checkbox" name="enabled" ${lan.enabled?'checked':''}>启用局域网访问</label><label>已保存监听地址<input name="listen" value="${esc(lan.listen||'')}" readonly aria-readonly="true"></label><label>允许网段<input name="allow_cidrs" value="${esc(lan.allow_cidrs||'')}" placeholder="例如 192.0.2.0/24"></label><p id="form-message" class="notice error" hidden></p><div class="actions">${button('close','取消')}<button type="submit" class="primary">保存</button></div></form>`);
      const form=$('#lan-form'),card=$('#setting-lan'),generation=state.version;
      form.onsubmit=e=>{
        e.preventDefault();
        const fields=new FormData(form),enabled=fields.get('enabled')==='on';
        const want={enabled,allow_cidrs:enabled?String(fields.get('allow_cidrs')||'').trim():''};
        mutate('lan','lan',want,async data=>{
          const saved=(await api('state',{signal:null}))?.lan;
          if(!validLANConfig(saved)||saved.enabled!==want.enabled||saved.allow_cidrs!==want.allow_cidrs)throw new APIError('request_failed',502,'配置保存后的读回不匹配。');
          if(generation===state.version)updateLANCard(card,saved);
          if(ownsDialog(form)){closeDialog();if(control?.isConnected)control.focus({preventScroll:true});}
          toast((data.message||'局域网配置已保存。')+' 已核验保存值；不据此推断实际监听。');
        });
      };
    });
  }
  function validBodyLimit(data){return data?.ok===true&&Number.isInteger(data.configured_mb)&&data.configured_mb>0&&Number.isInteger(data.effective_mb)&&data.effective_mb>0&&(data.environment_mb===null||Number.isInteger(data.environment_mb)&&data.environment_mb>0);}
  function paintBodyLimit(card,data,error=''){
    if(!card?.isConnected)return;
    const known=validBodyLimit(data),control=$('[data-action=body-limit-settings]',card);
    $('[data-body-limit-title]',card).textContent=known?`当前生效 ${data.effective_mb} MB`:'生效上限未读取';
    $('[data-body-limit-detail]',card).textContent=!known?(error||'未读取到有效状态，请刷新重试。'):`已保存 ${data.configured_mb} MB。`+(data.environment_mb!==null?`环境变量 WB2A_MAX_BODY_MB 覆盖为 ${data.environment_mb} MB；请修改启动环境并重启网关。`:data.configured_mb!==data.effective_mb?'保存值与当前生效值不同，请打开设置核对并重新应用。':'保存后立即作用于后续请求，无需重启。');
    control.hidden=!known;control.disabled=known&&data.environment_mb!==null;
  }
  async function bodyLimitDialog(control){
    return readDialog('读取请求体上限',()=>api('settings/body-limit'),data=>{
      if(!validBodyLimit(data))throw new APIError('request_failed',502,'请求体上限未读回，未打开保存表单。');
      const locked=data.environment_mb!==null;
      openDialog('请求体上限',`<form id="body-limit-form" class="form"><p>当前生效 ${data.effective_mb} MB · 已保存 ${data.configured_mb} MB</p><p class="muted">推荐 32 MB。可设 1–256 MB 整数；1 MB 按 1,048,576 字节计算。保存后影响新请求，正在处理的请求沿用原上限。反向代理仍有独立的大小限制。</p>${locked?notice('环境变量 WB2A_MAX_BODY_MB 覆盖了此设置，请修改启动环境并重启网关。','warn'):''}<label>请求体上限（MB）<input name="max_body_mb" type="number" min="1" max="256" step="1" required value="${data.configured_mb}" ${locked?'disabled':''}></label><p id="form-message" class="notice error" role="status" hidden></p><div class="actions">${button('close','取消')}<button type="button" data-body-limit-recommend ${locked?'disabled':''}>填入推荐值 32 MB</button><button type="submit" class="primary" ${locked?'disabled':''}>保存并生效</button></div></form>`);
      const form=$('#body-limit-form'),input=$('[name=max_body_mb]',form),card=$('#setting-body-limit'),generation=state.version;
      $('[data-body-limit-recommend]',form).onclick=()=>{input.value='32';};
      form.onsubmit=async event=>{
        event.preventDefault();
        const want=Number(input.value),key='body-limit';
        if(locked||state.pending.has(key)||!Number.isInteger(want)||want<1||want>256)return;
        state.pending.add(key);
        const submit=$('[type=submit]',form),message=$('#form-message',form);
        submit.disabled=true;message.hidden=true;
        try{
          const receipt=await api('settings/body-limit',{body:{max_body_mb:want},signal:null});
          if(receipt.saved!==true||receipt.applied!==true||receipt.effective_mb!==want)throw new APIError('request_failed',502,'保存或生效结果未确认，请刷新核对。');
          const saved=await api('settings/body-limit',{signal:null});
          if(generation===state.version)paintBodyLimit(card,saved);
          if(!validBodyLimit(saved)||saved.configured_mb!==want||saved.effective_mb!==want||saved.environment_mb!==null)throw new APIError('request_failed',502,'保存后的配置与实际生效值未匹配，请刷新核对。');
          if(ownsDialog(form)){closeDialog();if(control?.isConnected)control.focus({preventScroll:true});toast(`请求体上限已保存并核验生效：${want} MB。`);}
        }catch(error){
          if(ownsDialog(form)){message.textContent=error instanceof APIError?error.message:'保存结果未确认，请刷新核对后再操作。';message.hidden=false;}
          try{const actual=await api('settings/body-limit',{signal:null});if(generation===state.version)paintBodyLimit(card,actual);}catch{if(generation===state.version)paintBodyLimit(card,null,'当前生效值未确认，请刷新核对。');}
        }finally{state.pending.delete(key);submit.disabled=locked;}
      };
    });
  }
  async function settings() {
    const generation=state.version;
    const [session,snapshot,loop,update,bodyLimit]=await Promise.allSettled([
      api('session'), api('state'), api('features/reasoning-loop'), api('update',{allowNotOK:true}),
      api('settings/body-limit'),
    ]);
    if(generation!==state.version)return;
    if(session.status==='rejected')throw session.reason;
    state.sessionUsername=session.value.username||'';
    const lan=validLANConfig(snapshot.value?.lan)?snapshot.value.lan:null;
    const lanTitle=!lan?'状态未读取':lan.enabled?'配置已启用':'配置为仅本机';
    const lanDetail=!lan?notice('局域网状态读取失败：'+(snapshot.reason?.message||'服务未返回状态')+'。','error'):lanConfigDetail(lan);
    installViewContent(heading()+`<div class="split">
      <section class="panel"><div class="panel-title"><h2>显示与会话</h2></div>
        <div class="settings-line"><div><h3>界面主题</h3><p>在此浏览器保存偏好。</p></div>${button('theme','切换主题')}</div>
        <div class="settings-line" data-session-status><div><h3>当前会话</h3><p>有效期至 <span data-session-expiry>${esc(date(session.value.expiresAt))}</span></p></div>${badge('ready','已登录')}</div>
        <div class="settings-line" data-account-security><div><h3>管理账号安全</h3><p>修改密码后其他设备需重新登录。</p></div>${button('password','修改密码')}</div>
      </section>
      <section class="panel" id="setting-lan"><div class="panel-title"><h2>局域网访问</h2></div>
        <div class="settings-line"><div><h3 data-lan-title>${lanTitle}</h3><div data-lan-config>${lanDetail}</div></div>${lan?button('lan-settings',lan.enabled?'调整':'启用','','quiet'):''}</div>
      </section>
      <section class="panel" id="setting-loop"><div class="panel-title"><h2>重复推理保护</h2></div>
        <div class="settings-line"><div><h3></h3><p class="setting-detail"></p></div>${button('loop-toggle','改为命中即停','hidden','quiet')}</div>
      </section>
      <section class="panel" id="setting-body-limit"><div class="panel-title"><h2>请求体上限</h2></div>
        <div class="settings-line"><div><h3 data-body-limit-title></h3><p data-body-limit-detail></p></div>${button('body-limit-settings','调整','hidden','quiet')}</div>
      </section>
      <section class="panel" id="setting-update"><div class="panel-title"><h2>迁移与更新</h2></div>
        <div class="update-notice"></div><dl class="detail-specs update-facts" hidden></dl><p data-update-action-status class="notice warn" role="status" hidden></p>
        <div class="section-gap actions">${button('update-check','检查更新','','quiet')}${button('update-apply','更新','hidden','primary')}<span class="update-badge"></span></div>
      </section>
    </div>`);
    paintLoopSetting($('#setting-loop'),loop.value?.stop_only,loop.reason?.message);
    paintBodyLimit($('#setting-body-limit'),bodyLimit.value,bodyLimit.reason?.message);
    const updateCard=$('#setting-update');
    paintUpdateCard(updateCard,update.value,update.reason?.message);
    if(readUpdateIntent()||updateTransitioning(update.value?.status))state.poll=setTimeout(()=>readUpdateStatus(updateCard,generation),1000);
    else if(updateNeedsAutoCheck(update.value))void checkUpdateNow(updateCard,generation,{manual:false});
  }
  // 0 在服务端是「不限」的显式语义（keylimit：>0 才生效）。直接打印
  // "0/分 · 并发 0" 会被读成「一个请求都不放行」，与真实行为相反。
  function limitSummary(limits){
    if(!limits)return '未配置（沿用服务默认）';
    const parts=[];
    if(Number(limits.requests_per_minute)>0)parts.push('每分钟 '+limits.requests_per_minute+' 次');
    if(Number(limits.max_concurrent)>0)parts.push('并发 '+limits.max_concurrent);
    if(Number(limits.queue_timeout_seconds)>0)parts.push('排队 '+limits.queue_timeout_seconds+'s');
    return parts.length?parts.join(' · '):'不限流（每次都可立即执行）';
  }
  function keyModelsText(models){return (models||[]).length?(models.slice(0,3).join(', '))+(models.length>3?' 等 '+models.length+' 个':''):'不限模型';}
  function keyList(data){
    if(!Array.isArray(data?.keys))throw new APIError('request_failed',502,'密钥列表读回无效。');
    return data.keys;
  }
  function keyLimitsValue(limits){return ['requests_per_minute','max_concurrent','queue_timeout_seconds'].map(name=>limits?.[name]??0);}
  // 有效期的比较统一走毫秒时间戳：服务端回的是 Go 的 RFC3339（可能带纳秒、固定 UTC），
  // 表单产出的是 toISOString()，字符串直接比会永远不相等，保存后的读回核验就会误报。
  function keyExpiryValue(value){
    if(value===null||value===undefined||value==='')return null;
    const when=new Date(value);
    return Number.isFinite(when.getTime())?when.getTime():null;
  }
  // expiryToLocalInput 把服务端时间转成 <input type=datetime-local> 需要的
  // 「本地时间、无时区后缀」格式；直接塞 ISO 会因为带 Z 而显示空白。
  function expiryToLocalInput(value){
    const when=new Date(value);
    if(!Number.isFinite(when.getTime()))return '';
    const pad=n=>String(n).padStart(2,'0');
    return `${when.getFullYear()}-${pad(when.getMonth()+1)}-${pad(when.getDate())}T${pad(when.getHours())}:${pad(when.getMinutes())}`;
  }
  // keyExpiryFields 生成「有效期」两个控件。preset 是编辑既有密钥时回填的自定义值，
  // 留空表示无限制——与密钥库的默认语义一致。
  function keyExpiryFields(key){
    const preset=key&&key.expires_at?expiryToLocalInput(key.expires_at):'';
    const mode=preset?'custom':'none';
    return `<label>有效期<select name="expiry_mode" data-expiry-mode>`+
      ['none','7','30','90','365','custom'].map(value=>`<option value="${value}"${value===mode?' selected':''}>${value==='none'?'无限制':value==='custom'?'自定义时间…':value==='365'?'1 年后到期':value+' 天后到期'}</option>`).join('')+
      `</select></label><label data-expiry-custom${preset?'':' hidden'}>到期时间<input name="expiry_custom" type="datetime-local" value="${esc(preset)}"></label>`;
  }
  function keyFallbackField(checked){
    return `<fieldset><legend>global 回落 CN</legend><label><input type="checkbox" name="global_fallback_to_cn" id="keyGlobalFallback"${checked?' checked':''}> global 全部限流时回落同名 CN 模型</label><p class="small muted">仅当此密钥的 global: 请求在对应模型上、所有 global 号都被限流时，改用同名 CN 模型继续；存在其他不可用原因（熔断、在途占满）时不回落。</p></fieldset>`;
  }
  // keyExpiryFromForm 把表单读成 expires_at 值。
  // keep 存在且用户没动过自定义时间时返回 unchanged——编辑请求就不带这个字段，
  // 服务端保持原值。否则「改个备注」也会把已过期的密钥判成非法有效期，
  // 或者把带秒的到期时间静默截断到分钟。
  function keyExpiryFromForm(fields,keep){
    const mode=String(fields.get('expiry_mode')||'none');
    if(mode==='none')return keep&&!keep.expires_at?{unchanged:true}:{value:null};
    if(mode==='custom'){
      const raw=String(fields.get('expiry_custom')||'');
      if(!raw)return {error:'请选择到期时间，或把有效期改为「无限制」'};
      if(keep&&keep.expires_at&&raw===keep.preset)return {unchanged:true};
      const when=new Date(raw);
      if(!Number.isFinite(when.getTime()))return {error:'到期时间格式不正确'};
      if(when.getTime()<=Date.now())return {error:'到期时间需要晚于当前时间'};
      if(when.getTime()>Date.now()+10*365*24*3600*1000)return {error:'有效期不能超过 10 年'};
      return {value:when.toISOString()};
    }
    const days=Number(mode);
    if(!Number.isFinite(days)||days<=0)return {error:'请选择有效期'};
    return {value:new Date(Date.now()+days*86400000).toISOString()};
  }
  // 编辑弹窗打开后接线：选择「自定义」才显示时间输入框。
  function wireKeyExpiry(form){
    const mode=form.querySelector('[data-expiry-mode]'),field=form.querySelector('[data-expiry-custom]');
    if(!mode||!field)return;
    mode.addEventListener('change',()=>{field.hidden=mode.value!=='custom';if(mode.value==='custom')field.querySelector('input')?.focus();});
  }
  function keyEditMatches(saved,want){
    const models=saved?.models??[];
    // expires_at 只在本次真的提交了该字段时才核对：编辑备注/限流时请求里没有它，
    // 服务端保持原值，这时拿「未提交」去比必然不相等，会把正常保存误报成不一致。
    const expiryMatches=!Object.prototype.hasOwnProperty.call(want,'expires_at')||
      keyExpiryValue(saved?.expires_at)===keyExpiryValue(want.expires_at);
    const fallbackMatches=!Object.prototype.hasOwnProperty.call(want,'global_fallback_to_cn')||
      Boolean(saved?.global_fallback_to_cn)===Boolean(want.global_fallback_to_cn);
    return Boolean(saved&&saved.id===want.id&&saved.name===want.name&&(saved.note||'')===want.note&&Array.isArray(models)&&
      JSON.stringify([...models].sort())===JSON.stringify([...want.models].sort())&&
      JSON.stringify(keyLimitsValue(saved.limits))===JSON.stringify(keyLimitsValue(want.limits))&&
      expiryMatches&&fallbackMatches);
  }
  async function mutateKey(id,path,body,after,control){
    const key='key-write:'+id;
    if(state.pending.has(key)){toast('这把密钥还有一项操作尚未核验，请先等待其结果。');return;}
    await mutate(key,path,body,after,control);
  }
  function keyRow(id){return [...document.querySelectorAll('[data-key-row]')].find(node=>node.dataset.keyRow===id)?.closest('tr');}
  function updateKeyRow(saved){
    const row=keyRow(saved.id);
    if(!row)return;
    const text=(node,value)=>{if(node&&node.textContent!==value)node.textContent=value;};
    text(row.querySelector('[data-key-row] strong'),saved.name||'未命名');
    text(row.querySelector('[data-key-row] p'),saved.note||'');
    text(row.cells[1]?.querySelector('code'),saved.masked_key||'');
    text(row.cells[1]?.querySelector('p'),keyModelsText(saved.models));
    text(row.querySelector('[data-key-limits]'),limitSummary(saved.limits));
    text(row.querySelector('[data-key-expiry]'),keyExpiryText(saved));
    const fallback=row.querySelector('[data-key-fallback]');
    if(fallback){
      const on=saved.global_fallback_to_cn===true;
      fallback.textContent=on?'CN 回落：开':'CN 回落：关';
      if(fallback.dataset.action==='key-fallback')fallback.dataset.fallback=on?'1':'0';
    }
    const status=row.querySelector('[data-key-enabled]'),toggle=row.querySelector('[data-action=key-toggle]');
    if(toggle?.dataset.enabled!==(saved.enabled?'1':'0')){
      if(status)status.innerHTML=badge(saved.enabled?'ready':'disabled',saved.enabled?'启用':'停用');
      if(toggle){toggle.dataset.enabled=saved.enabled?'1':'0';toggle.textContent=saved.enabled?'停用':'启用';}
    }
  }
  const keyColumns=['名称','密钥','状态','有效期','限流','累计 Token','操作'];
  function keyExpiryText(k){return k.expires_at?date(k.expires_at):'无限制';}
  function keyCells(k,live=null){
    const liveText=live?`${number(live.requests)} 次/分窗口 · 进行 ${number(live.active)} · 排队 ${number(live.queued)}`:'实时快照未读取';
    const tokens=k.total_tokens===undefined?'—':token(k.total_tokens);
    return [`<span data-key-row="${esc(k.id)}"><strong>${esc(k.name||'未命名')}</strong><p class="small muted">${esc(k.note||'')}</p></span>`,`<code>${esc(k.masked_key||'')}</code><p class="small muted">${esc(keyModelsText(k.models))}</p>`, `<span data-key-enabled>${badge(k.enabled?'ready':'disabled',k.enabled?'启用':'停用')}</span><p class="small muted"><button type="button" class="quiet compact" data-action="key-fallback" data-key-fallback data-id="${esc(k.id)}" data-fallback="${k.global_fallback_to_cn===true?'1':'0'}">${k.global_fallback_to_cn===true?'CN 回落：开':'CN 回落：关'}</button></p>`,`<span data-key-expiry>${esc(keyExpiryText(k))}</span>`,`<span data-key-limits>${esc(limitSummary(k.limits))}</span><p class="small muted">${esc(liveText)}</p>`,tokens,button('key-edit','编辑',`data-id="${esc(k.id)}"`,'quiet')+button('key-toggle',k.enabled?'停用':'启用',`data-id="${esc(k.id)}" data-enabled="${k.enabled?'1':'0'}"`,'quiet')+button('key-copy','显示密钥',`data-id="${esc(k.id)}"`,'quiet')+button('key-delete','删除',`data-id="${esc(k.id)}"`,'quiet danger')];
  }
  function insertKeyRow(saved){
    const list=$('#key-list');if(!list)return;
    if(keyRow(saved.id)){updateKeyRow(saved);return;}
    const html=table(keyColumns,[keyCells(saved)]),body=$('tbody',list);
    if(!body){list.innerHTML=html;return;}
    const template=document.createElement('template');template.innerHTML=html;
    body.append($('tbody tr',template.content));
  }
  async function keyPage() {
    const generation=state.version;
    const data=await api('keys');
    if(!Array.isArray(data.keys))throw new APIError('request_failed',502);
    if(generation!==state.version)return;
    state.keys=data.keys.slice();
    let limits={};
    try{const live=await api('key-limits');if(generation!==state.version)return;if(live?.ok===true&&live.keys&&typeof live.keys==='object')limits=live.keys;}catch(e){if(e.name!=='AbortError')limits={};}
    if(generation!==state.version)return;
    const rows=data.keys.map(k=>keyCells(k,limits[k.id]||null));
    // The endpoint is the single thing every caller has to copy correctly, so it
    // is shown once at the top of the page instead of being buried in docs.
    const base=location.origin+'/v1';
    installViewContent(heading(button('key-new','创建密钥','','primary')+button('reload','刷新','','quiet'))+
      `<section class="endpoint-card">
        <h2>接入地址</h2>
        <p>把客户端的基础地址设为下面这一项；协议路径由客户端自己追加。支持 OpenAI、Anthropic Messages、OpenAI Responses 与 Gemini 四种协议。</p>
        <div class="endpoint-row"><code id="endpoint-base">${esc(base)}</code><button type="button" data-action="copy-endpoint" data-value="${esc(base)}">复制</button></div>
        <dl class="endpoint-paths">
          <div><dt>OpenAI / Chat Completions</dt><dd><code>${esc(base)}/chat/completions</code></dd></div>
          <div><dt>OpenAI Responses</dt><dd><code>${esc(base)}/responses</code></dd></div>
          <div><dt>Anthropic Messages</dt><dd><code>${esc(base)}/messages</code></dd></div>
          <div><dt>Gemini</dt><dd><code>${esc(base)}/beta/models/&lt;模型&gt;:generateContent</code></dd></div>
        </dl>
        <p class="small muted">鉴权用下面任意一把密钥作为 Bearer token；模型名形如 <code>autoclaw:glm-5.3-flash</code> 或 <code>doubao:deepseek-v4-flash</code>，可在「模型目录」里查看。</p>
      </section>`+
      `<div id="key-list">${rows.length?table(keyColumns,rows):empty('还没有 API 密钥','创建第一把密钥后才能通过 OpenAI / Anthropic / Gemini 兼容接口调用网关。')}</div>`+
      notice('密钥明文只在创建或「显示密钥」时返回一次；列表只显示掩码。停用会立即生效，删除不可恢复。','warn'));
  }
  async function keyEditDialog(id) {
    return readDialog('读取密钥配置',()=>api('keys'),data=>{
    const key=keyList(data).find(k=>k.id===id);
    if(!key)throw new APIError('request_failed',404,'密钥已不存在，请刷新列表。');
    const limits=key.limits||{};
    openDialog('编辑密钥',`<form id="key-form" class="form"><p class="muted">密钥 <code>${esc(key.masked_key||'')}</code> 的明文不会再显示。留空模型表示不限；模型目录和倍率按服务端当前可见目录读取。</p><label>名称<input name="name" value="${esc(key.name||'')}" required maxlength="80"></label><label>备注<input name="note" value="${esc(key.note||'')}" maxlength="200"></label><input type="hidden" name="models"><section class="key-model-picker-section"><h3>绑定模型</h3><div data-model-picker></div></section><fieldset><legend>有效期</legend>${keyExpiryFields(key)}</fieldset><fieldset><legend>限流</legend><label>每分钟请求数（0 不限）<input name="requests_per_minute" type="number" min="0" max="60000" value="${esc(limits.requests_per_minute??0)}"></label><label>并发上限（0 不限）<input name="max_concurrent" type="number" min="0" max="256" value="${esc(limits.max_concurrent??0)}"></label><label>排队秒数（0 不排队）<input name="queue_timeout_seconds" type="number" min="0" max="30" value="${esc(limits.queue_timeout_seconds??0)}"></label></fieldset>${keyFallbackField(key.global_fallback_to_cn===true)}<p id="form-message" class="notice error" hidden></p><div class="actions">${button('close','取消')}<button type="submit" class="primary">保存并核对</button></div></form>`);
    const form=$('#key-form'),picker=LoomModelPicker.mount(form,{api,esc,selected:key.models||[],providers:state.providers||[]});
    wireKeyExpiry(form);
    form.onsubmit=e=>{
      e.preventDefault();
      const fields=new FormData(form),body={id:key.id,name:String(fields.get('name')||'').trim(),note:String(fields.get('note')||'').trim(),models:picker.values(),global_fallback_to_cn:fields.get('global_fallback_to_cn')==='on'};
      const rpm=Number(fields.get('requests_per_minute')||0),conc=Number(fields.get('max_concurrent')||0),queue=Number(fields.get('queue_timeout_seconds')||0);
      body.limits=(rpm||conc||queue)?{requests_per_minute:rpm,max_concurrent:conc,queue_timeout_seconds:queue}:null;
      // 只把「用户真的改了」的有效期发出去：没动就不带字段，服务端保持原值。
      const expiry=keyExpiryFromForm(fields,{expires_at:key.expires_at,preset:key.expires_at?expiryToLocalInput(key.expires_at):''});
      if(expiry.error){const message=$('#form-message',form);message.textContent=expiry.error;message.hidden=false;return;}
      if(!expiry.unchanged)body.expires_at=expiry.value;
      const generation=state.version;
      mutateKey(key.id,'keys/update',body,async()=>{
        const saved=keyList(await api('keys',{signal:null})).find(k=>k.id===key.id);
        if(!keyEditMatches(saved,body))throw new APIError('request_failed',502,'保存后读回与提交不一致。');
        if(generation===state.version){state.keys=state.keys.map(k=>k.id===key.id?saved:k);updateKeyRow(saved);}
        if(ownsDialog(form))closeDialog();
        toast('密钥已更新，并逐项核验备注、模型和限流。');
      });
    };
    });
  }
  async function keyNewDialog() {
    openDialog('创建 API 密钥',`<form id="key-form" class="form"><p class="muted">模型绑定使用服务端当前客户端目录及其真实倍率。留空表示不限模型。</p><label>名称<input name="name" required maxlength="80" autofocus></label><label>备注<input name="note" maxlength="200"></label><input type="hidden" name="models"><section class="key-model-picker-section"><h3>绑定模型</h3><div data-model-picker></div></section><fieldset><legend>有效期</legend>${keyExpiryFields(null)}</fieldset><fieldset><legend>限流</legend><label>每分钟请求数（0 不限）<input name="requests_per_minute" type="number" min="0" max="60000" value="0"></label><label>并发上限（0 不限）<input name="max_concurrent" type="number" min="0" max="256" value="0"></label><label>排队秒数（0 不排队）<input name="queue_timeout_seconds" type="number" min="0" max="30" value="0"></label></fieldset>${keyFallbackField(false)}<p id="form-message" class="notice error" hidden></p><div class="actions">${button('close','取消')}<button type="submit" class="primary">创建</button></div></form>`);
    const form=$('#key-form'),picker=LoomModelPicker.mount(form,{api,esc,selected:[],providers:state.providers||[]}),generation=state.version;
    wireKeyExpiry(form);
    form.onsubmit=e=>{e.preventDefault();const f=new FormData(form);const body={name:String(f.get('name')||'').trim(),note:String(f.get('note')||'').trim(),models:picker.values(),global_fallback_to_cn:f.get('global_fallback_to_cn')==='on'};const rpm=Number(f.get('requests_per_minute')||0),conc=Number(f.get('max_concurrent')||0),queue=Number(f.get('queue_timeout_seconds')||0);if(rpm||conc||queue)body.limits={requests_per_minute:rpm,max_concurrent:conc,queue_timeout_seconds:queue};
      const expiry=keyExpiryFromForm(f,null);
      if(expiry.error){const message=$('#form-message',form);message.textContent=expiry.error;message.hidden=false;return;}
      // 创建时始终显式带上 expires_at（null = 无限制），让服务端语义明确。
      body.expires_at=expiry.unchanged?null:expiry.value;
      mutate('key-new','keys',body,async data=>{
        if(typeof data.key!=='string'||!data.key)throw new APIError('request_failed',502,'服务端没有返回完整密钥。');
        // Deliver the one-time result before any readback that could fail or outlive its form.
        const result=document.createElement('section');result.className='panel';result.dataset.keyCreatedResult='1';
        result.innerHTML=`<p>密钥「${esc(body.name)}」已返回创建回执。请立即复制保存；此结果不会存入浏览器存储。</p><label>密钥<textarea readonly rows="3"></textarea></label><p data-key-sync data-state="reading" class="small muted" role="status">正在核对新密钥的列表记录…</p><div class="actions"><button type="button" class="quiet">我已保存</button></div>`;
        result.querySelector('textarea').value=data.key;
        const inDialog=ownsDialog(form),sync=$('[data-key-sync]',result);
        if(inDialog){
          $('#dialog-body').replaceChildren(result);
          result.querySelector('button').onclick=()=>{if(ownsDialog(result))closeDialog();};
        }else{
          // A late success still belongs to its submitter, never to a newer draft.
          $('#view').append(result);
          result.querySelector('button').onclick=()=>result.remove();
        }
        toast(inDialog?'密钥已返回，请立即保存；列表正在核验。':'上一笔密钥已返回，结果保留在页面下方；当前表单未改变。');
        try{
          const id=data.entry?.id;
          if(typeof id!=='string'||!id||!keyEditMatches(data.entry,{...body,id}))throw new APIError('request_failed',502);
          const saved=keyList(await api('keys',{signal:null})).find(k=>k.id===id);
          if(!keyEditMatches(saved,{...body,id}))throw new APIError('request_failed',502);
          if(generation===state.version&&state.route==='keys'){
            state.keys=[...state.keys.filter(k=>k.id!==id),saved];
            insertKeyRow(saved);
          }
          if(result.isConnected){sync.dataset.state='verified';sync.textContent='新密钥已按返回标识核对名称、备注、模型和限流。';}
        }catch{
          if(result.isConnected){sync.dataset.state='unconfirmed';sync.className='notice warn';sync.textContent='创建已返回密钥，但列表记录尚未核对匹配。请先保存此结果，再刷新列表核对；不要重复创建。';}
        }
      });};
  }
  async function migration() {
    const generation=state.version;
    let data={},unavailable='';
    try{data=await api('migration',{allowNotOK:true});}catch(e){if(e.name!=='AbortError')unavailable=e.message||'迁移状态未读取';}
    if(generation!==state.version)return;
    const marker=data.marker||null;
    const toolAvailable=data.tool?.available===true;
    $('#view').innerHTML=heading(button('migration-check','重新读取','','quiet'))+
      (unavailable?notice('迁移状态读取失败：'+unavailable+'。界面不会把它当作未迁移或已迁移。','error'):'')+
      (marker?`<section class="panel"><div class="panel-title"><div><h2>当前工作区迁移标记</h2></div>${badge('ready','已迁移')}</div>${table(['项目','值'],[['标记版本',esc(marker.format??'—')],['文件数量',number(marker.file_count)],['清单摘要',`<code>${esc(marker.inventory_sha256||'未记录')}</code>`],['源配置摘要',`<code>${esc(marker.source_config_sha256||'未记录')}</code>`],['目标绑定',`<code>${esc(marker.destination_binding||'未记录')}</code>`]])}${notice('标记只说明本工作区由离线复制产生；它不证明旧生产已经切换。','warn')}</section>`:
        (unavailable?'':`<section class="panel"><div class="panel-title"><div><h2>当前工作区</h2></div>${badge('manual_action','未发现迁移标记')}</div><p>当前数据目录没有迁移标记。新部署通常不需要迁移；从旧版切换请先做离线预检、复制和回滚演练。</p></section>`))+
      `<section class="panel"><div class="panel-title"><div><h2>离线迁移工具</h2></div>${toolAvailable?badge('ready','可用'):badge('disabled','未随此包提供')}</div><p>${esc(data.tool?.message||'迁移在离线状态下完成；不会在网关运行中覆盖当前库。')}</p>`+(toolAvailable?`<p class="muted">离线执行顺序：先预检，再加 --apply --offline-confirmed；回滚也要求离线确认。</p><pre class="code">python -I -X utf8 tools/migration/migrate.py copy --source &lt;旧工作区&gt; --destination &lt;新工作区&gt;
python -I -X utf8 tools/migration/migrate.py copy --source &lt;旧工作区&gt; --destination &lt;新工作区&gt; --apply --offline-confirmed
python -I -X utf8 tools/migration/migrate.py rollback --destination &lt;新工作区&gt; --offline-confirmed</pre>`:'')+`</section>`+
      (toolAvailable?`<section class="panel"><div class="panel-title"><div><h2>本机只读预检</h2></div>${badge('ready','dry-run')}</div><p>选择一个明确的旧工作区与一个尚不存在的新目录。预检只读源目录并报告数量与摘要，不创建目标目录、不输出账号或密钥。</p><form id="migration-preflight-form" class="form"><label>旧工作区（绝对路径）<input name="source" required maxlength="4096" autocomplete="off" spellcheck="false" placeholder="例如 D:/old-workbuddy"></label><label>新目录（绝对路径，必须不存在）<input name="destination" required maxlength="4096" autocomplete="off" spellcheck="false" placeholder="例如 D:/LoomGate-data-new"></label><p id="migration-preflight-message" class="notice" role="status" hidden></p><div class="actions"><button type="submit" class="primary">运行只读预检</button></div></form></section>`:'')+
      `<section class="panel"><div class="panel-title"><div><h2>边界</h2></div></div><ul class="muted"><li>只复制配置、账号、密钥、用量、计划和 unknown 状态；旧运行文件与诊断目录显式排除并计数。</li><li>导入的计划全部为停用，自动派发关闭，需在新工作区显式启用。</li><li>迁移不提供任意文件浏览或下载，也不输出密钥明文。</li></ul></section>`;
    const preflightForm=$('#migration-preflight-form');
    if(preflightForm){
      preflightForm.onsubmit=e=>{
        e.preventDefault();
        const form=new FormData(preflightForm);
        const message=$('#migration-preflight-message');
        const submit=preflightForm.querySelector('button[type=submit]');
        message.hidden=false;message.className='notice';message.textContent='正在执行只读预检…';submit.disabled=true;
        api('migration/preflight',{body:{source:String(form.get('source')||'').trim(),destination:String(form.get('destination')||'').trim()},signal:null})
          .then(result=>{
            const r=result.report||{};
            const counts=Object.entries(r.categories||{}).map(([k,v])=>`${k} ${v.files} 个文件`).join('，');
            message.className='notice';
            message.dataset.preflight='passed';message.textContent=`预检通过：${r.file_count??0} 个文件，${counts||'无持久化文件'}。未创建目标目录。实际复制必须在离线确认后执行。`;
            if(preflightForm.isConnected)submit.disabled=false;
          })
          .catch(err=>{
            if(!preflightForm.isConnected)return;
            message.className='notice error';
            message.textContent=err instanceof APIError?err.message:'预检结果未确认，请检查路径后重试。';
            submit.disabled=false;
          });
      };
    }
  }
  function passwordDialog() {
    openDialog('修改管理账号',`<form id="password-form" class="form"><label>当前密码<input name="current" type="password" autocomplete="current-password" required></label><label>用户名<input name="username" value="${esc(state.sessionUsername||'')}" autocomplete="username" required pattern="[A-Za-z0-9_.-]{3,32}"></label><label>新密码<input name="password" type="password" autocomplete="new-password" minlength="8" required></label><label>再次输入新密码<input name="confirm" type="password" autocomplete="new-password" required></label><p id="form-message" class="notice error" hidden></p><div class="actions">${button('close','取消')}<button type="submit" class="primary">保存</button></div></form>`);
    const form=$('#password-form');
    form.onsubmit=e=>{
      e.preventDefault();
      const body=Object.fromEntries(new FormData(form));
      if(body.password!==body.confirm){const message=$('#form-message',form);message.textContent='两次新密码不一致。';message.hidden=false;return;}
      const generation=state.version;
      mutate('password','auth/password',body,async data=>{
        if(data.username!==body.username||!Number.isFinite(data.expiresAt)||data.expiresAt<=0)throw new APIError('request_failed',502);
        const session=await api('session',{signal:null});
        if(session.username!==body.username||!Number.isFinite(session.expiresAt)||session.expiresAt<=0)throw new APIError('request_failed',502,'管理账号已返回保存回执，但新会话读回未匹配。');
        for(const name of ['current','password','confirm'])form.elements[name].value='';
        if(generation===state.version){
          state.sessionUsername=session.username;
          const expiry=$('[data-session-expiry]');if(expiry)expiry.textContent=date(session.expiresAt);
          const info=$('[data-account-security] p');if(info)info.textContent='管理账号已更新，新会话已核验；其他设备需重新登录。';
        }
        if(ownsDialog(form))closeDialog();
        toast('管理账号已更新，新会话已从服务端核验。');
      });
    };
  }
  document.addEventListener('keydown',e=>{const row=e.target.closest('.selection-row');if(!row||!['ArrowDown','ArrowUp','Home','End'].includes(e.key))return;const rows=[...row.closest('[role=listbox]').querySelectorAll('.selection-row')],i=rows.indexOf(row),next=e.key==='Home'?0:e.key==='End'?rows.length-1:Math.max(0,Math.min(rows.length-1,i+(e.key==='ArrowDown'?1:-1)));e.preventDefault();rows[next].focus();});
  // ── 积分详情页 ────────────────────────────────────────────────────────
  // 移植自旧版 panel/src/credits.css 对应的页面：按到期紧迫度把余额分档
  // （1/3/7/30 天内、30 天后、不会过期），顶部三张卡 + 分档条 + 按域分组的账号表。
  // 为什么值得单开一页：总览只给一个「临期」合计，看不到「哪天、哪个号、多少分
  // 要作废」——那正是决定先跑哪个号的信息。
  const EXPIRY_BUCKETS = [
    {key:'within_1d', label:'1 天内', cls:'e'},
    {key:'within_3d', label:'3 天内', cls:'e'},
    {key:'within_7d', label:'7 天内', cls:'w'},
    {key:'within_30d', label:'30 天内', cls:'a'},
    {key:'later', label:'30 天后', cls:''},
    {key:'unlimited', label:'不会过期', cls:'ok'},
  ];
  // 分组顺序：workbuddy 的 cn/global 在前（积分分档只在这两个域有），
  // 然后是 trae 与 autoclaw（各自单域）。未知分组会兜底追加到末尾。
  const CREDIT_REALM_ORDER = ['cn', 'global', 'trae', 'autoclaw'];
  const CREDIT_REALM_NAME = {cn:'国内区', global:'国际区', trae:'Trae', autoclaw:'AutoClaw'};

  // 分档的零值与缺失值分开保存。只有各档都返回且覆盖余额，才可断言无到期积分。
  function expiryOf(credit){
    const e = credit?.expiry && typeof credit.expiry==='object' ? credit.expiry : {};
    const out = {sum:0, complete:false, next_end:''};
    for(const b of EXPIRY_BUCKETS){
      const v = typeof e[b.key]==='number'&&Number.isFinite(e[b.key])&&e[b.key]>=0?e[b.key]:null;
      out[b.key] = v;
      if(v!==null)out.sum += v;
    }
    out.complete=EXPIRY_BUCKETS.every(b=>out[b.key]!==null)&&(!creditHasBalance(credit)||out.sum===credit.remain);
    if(typeof e.next_end==='string'&&!e.next_end.startsWith('0001-')&&Number.isFinite(Date.parse(e.next_end)))out.next_end=e.next_end;
    out.noExpiry=out.complete&&out.sum===out.unlimited;
    return out;
  }

  // expiringSoon 返回「N 天内」的累计临期积分（含更紧迫档位，不含不会过期的）。
  // 优先用分档；分档缺失时回落到 credits.expiring 标量——旧数据/旧网关只给标量，
  // 硬走分档会把「有积分要作废」显示成 0。
  function expiringSoon(credit, days){
    if(!credit) return null;
    const e = expiryOf(credit);
    if(e.complete){
      let sum = 0;
      for(const b of EXPIRY_BUCKETS){
        if(b.key === 'later' || b.key === 'unlimited') continue;
        if(parseInt(b.label,10)<=days)sum+=e[b.key];
      }
      return sum;
    }
    return typeof credit.expiring === 'number'&&Number.isFinite(credit.expiring)&&credit.expiring>=0?credit.expiring:null;
  }

  function creditHasBalance(credit){
    return credit && typeof credit.remain === 'number' && Number.isFinite(credit.remain);
  }

  function creditExpirySummary(rows){
    const out={soon:0,soonKnown:0,soonUnknown:0,nextEnd:'',nextUnknown:0};
    for(const a of rows){
      const soon=expiringSoon(a.credits,7),e=expiryOf(a.credits);
      if(soon===null)out.soonUnknown++;else{out.soon+=soon;out.soonKnown++;}
      if(e.next_end){if(!out.nextEnd||Date.parse(e.next_end)<Date.parse(out.nextEnd))out.nextEnd=e.next_end;}
      else if(!e.noExpiry)out.nextUnknown++;
    }
    return out;
  }
  function creditSoonText(summary,incomplete=false){
    if(!summary.soonKnown||((incomplete||summary.soonUnknown)&&summary.soon===0))return '未知';
    return `${summary.soonUnknown||incomplete?'≥ ':''}${number(summary.soon)}`;
  }
  function compareCreditRows(x,y,sort){
    if(sort==='name')return String(x.nickname||x.id).localeCompare(String(y.nickname||y.id),'zh-CN');
    if(sort==='remain'){
      const a=creditHasBalance(x.credits)?x.credits.remain:null,b=creditHasBalance(y.credits)?y.credits.remain:null;
      return a===null?(b===null?0:-1):b===null?1:b-a;
    }
    if(sort==='next'){
      const a=expiryOf(x.credits),b=expiryOf(y.credits);
      const rank=e=>e.next_end?1:e.noExpiry?2:0;
      return rank(a)-rank(b)||(a.next_end&&b.next_end?Date.parse(a.next_end)-Date.parse(b.next_end):0);
    }
    const a=expiringSoon(x.credits,7),b=expiringSoon(y.credits,7);
    return a===null?(b===null?0:-1):b===null?1:b-a;
  }

  async function creditsPage(){
    const generation = state.version;
    installViewContent(heading(button('credit-refresh','刷新积分','','quiet')) +
      `<div id="credits-head" class="exp-hd"></div><div id="credits-bars" class="exp-bars"></div>` +
      // 45 个账号一屏翻不完：给域筛选 + 搜索 + 排序。默认按「7 天内到期」降序，
      // 因为这一页的目的就是找「哪个号的分要先作废」。
      `<div class="context-bar credits-toolbar">` +
        `<div id="credits-realm" class="realm-filter" role="group" aria-label="按区域筛选"></div>` +
        `<label class="search"><span class="sr-only">搜索昵称或账号标识</span><input id="credits-search" placeholder="搜索昵称或账号标识"></label>` +
        `<label class="credits-sort">排序<select id="credits-sort"><option value="expiring">7 天内到期</option><option value="remain">剩余积分</option><option value="next">最近到期</option><option value="name">昵称</option></select></label>` +
      `</div>` +
      `<div id="credits-list" class="loading">正在读取积分…</div>`);
    const head = $('#credits-head'), bars = $('#credits-bars'), list = $('#credits-list');
    // 回读只更新数据区；筛选控件、输入值和焦点由当前页面持有。
    let allRows = [], waiting = false, readbackEnded = false;
    // 三域一起取：这一页的目的就是横向比较「哪个域的积分要浪费了」。
    // 注意 accountsFor 的参数是 **provider id**（workbuddy/trae/autoclaw），不是
    // realm（cn/global/trae）。早期版本误传 realm，导致 workbuddy 的 cn 与 global
    // 两次都取不到账号，整页显示「暂无积分数据」。
    //
    // 另一条同样致命：/api/state 的积分缓存是「普通读取立即返回快照」——首次
    // 访问（缓存冷）返回的是 accounts:[] + creditPending:true，必须像账号页那样
    // 轮询补取。否则用户第一次点进来永远看到「暂无积分数据」。
    const sources = ['workbuddy','trae','autoclaw'];
    let failed = [], incomplete = false;
    const load = async () => {
      const results = await Promise.allSettled(sources.map(async provider => {
        let cold = false;
        const rows = await accountsFor(provider, undefined, data => { cold=Boolean(data?.creditPending); });
        return {pending:cold||rows.some(a=>creditIsPending(a.credits)),
          rows:rows.map(a=>{
            const credits=currentCredit(a.credits);
            return {...a,provider,realm:a.realm||provider,credits,
              previousCredits:credits?null:a.credits,pending:creditIsPending(a.credits)};
          })};
      }));
      const failures = [], rows = [];
      let pending = false;
      for(const [index,result] of results.entries()){
        if(result.status==='fulfilled'){
          rows.push(...result.value.rows);
          pending ||= result.value.pending;
          continue;
        }
        const provider=sources[index];
        failures.push(providerName(provider));
        // 回读失败时保留账号行与筛选。旧余额仅供对照，不计入本次合计。
        if(result.reason?.status===401||result.reason?.status===403)continue;
        for(const row of allRows.filter(a=>a.provider===provider)){
          rows.push({...row,previousCredits:row.credits||row.previousCredits,credits:null,pending:false});
        }
      }
      return {rows,pending,failures};
    };
    // 域筛选：只显示当前数据里真的有的域，避免出现点了没结果的空按钮。
    // 「全部」永远在第一位，计数用全量而不是筛选后的子集。
    const drawRealmFilter = () => {
      const bar = $('#credits-realm');
      if(!bar) return;
      const counts = {};
      for(const a of allRows) counts[a.realm] = (counts[a.realm] || 0) + 1;
      const realms = CREDIT_REALM_ORDER.filter(r => counts[r] > 0);
      for(const r of Object.keys(counts)) if(!realms.includes(r)) realms.push(r);
      bar.innerHTML = [['', '全部', allRows.length], ...realms.map(r => [r, CREDIT_REALM_NAME[r] || r, counts[r]])]
        .map(([id, label, n]) => `<button type="button" data-credit-realm="${esc(id)}" aria-pressed="${(state.creditRealm || '') === id}">${esc(label)}<small>${n}</small></button>`).join('');
      bar.onclick = e => {
        const t = e.target.closest('[data-credit-realm]');
        if(!t || t.getAttribute('aria-pressed') === 'true') return;
        state.creditRealm = t.dataset.creditRealm;
        draw(allRows, waiting);
      };
    };
    const draw = (rows, queryingNow) => {
      if(generation !== state.version) return;
      waiting=Boolean(queryingNow);
      allRows=rows;
      const all=rows,knownBalances=rows.filter(a => creditHasBalance(a.credits));
      const failureText=failed.length?`${failed.join('、')} 读取失败`:'';
      if(!all.length){
        head.innerHTML = ''; bars.innerHTML = ''; drawRealmFilter();
        list.innerHTML = (failureText?notice(failureText+'，请刷新重试。','warn'):'') + (waiting
          ? '<div class="loading">正在统计积分…首次查询约需几秒，完成后自动刷新。</div>'
          : readbackEnded ? empty('积分信息未读全','自动回读已结束，请刷新重试。')
          : failed.length ? '' : empty('暂无积分数据','账号积分需要先接入并启用账号；首次查询约需几秒。'));
        return;
      }
      // 顶部三张卡与分档条始终按**全量**统计：它们是「整个账号池」的画像，
      // 跟着筛选变会让用户以为总余额只有当前筛选的那几个号。
      const total = {sum:0};
      let remain = 0;
      for(const a of all){
        const e = expiryOf(a.credits);
        for(const b of EXPIRY_BUCKETS) total[b.key] = (total[b.key] || 0) + (e[b.key]??0);
        total.sum += e.sum;
        if(creditHasBalance(a.credits))remain+=a.credits.remain;
      }
      const summary=creditExpirySummary(all),soon7=summary.soon,nextEnd=summary.nextEnd;
      const pendingCount=all.filter(a=>a.pending).length;
      const partialBalance=incomplete||knownBalances.length<all.length;
      const balanceText=knownBalances.length?`${partialBalance?'≥ ':''}${number(remain)}`:'未知';
      const balanceStatus=[`${knownBalances.length}/${all.length} 个账号取到`,failureText,
        waiting?`${pendingCount||'余额'} 查询中`:readbackEnded?'自动回读已结束，请刷新重试':''].filter(Boolean).join(' · ');
      const pctSoon = remain ? Math.round(soon7 / remain * 100) : 0;
      const soonGap=summary.soonUnknown?`${summary.soonUnknown} 个账号到期额未知`:incomplete?'部分服务到期额未知':'';
      const nextGap=summary.nextUnknown?`${summary.nextUnknown} 个账号到期时间未知`:incomplete?'部分服务到期时间未知':'';
      const soonNote=soonGap ? soonGap+(summary.soonKnown&&soon7>0?'，显示已知下限':'')
        : soon7===0?'暂无即将作废的积分':partialBalance?'到期即作废':`占剩余 ${pctSoon}%，到期即作废`;
      head.innerHTML =
        `<div class="metric"><div class="k">7 天内到期</div><div class="v"><b>${creditSoonText(summary,incomplete)}</b><small>积分</small></div>` +
        `<div class="s ${soon7 > 0||soonGap ? 'warn' : ''}">${esc(soonNote)}</div></div>` +
        `<div class="metric"><div class="k">剩余合计</div><div class="v"><b>${balanceText}</b><small>积分</small></div>` +
        `<div class="s">${esc(balanceStatus)}</div></div>` +
        `<div class="metric"><div class="k">${nextGap?'已知最近到期':'最近一次到期'}</div><div class="v"><b>${nextEnd ? date(nextEnd).replace(/\s.*$/, '') : nextGap?'未知':'—'}</b></div>` +
        `<div class="s">${nextGap || (nextEnd ? date(nextEnd) : '无到期积分')}</div></div>`;
      // 分档条：把余额按紧迫度铺开，一眼看出「多少要作废」。
      // 上游目前多数账号只给 remain 标量、不给 expiry 分档；那种情况下六档全 0，
      // 这里就整块不渲染——比画六条 0% 的空条更有用。
      const barHTML = EXPIRY_BUCKETS.map(b => {
        const v = total[b.key] || 0;
        if(!v) return '';
        const pct = remain ? v / remain * 100 : 0;
        const partial=partialBalance||all.some(a=>expiryOf(a.credits)[b.key]===null);
        return `<div class="exp-bar ${b.cls}"><div class="exp-bar-h"><span>${esc(b.label)}</span><b>${partial?'≥ ':''}${number(v)}</b></div>` +
          `<div class="exp-bar-t"><i style="width:${Math.max(1, Math.round(pct))}%"></i></div>` +
          `<div class="exp-bar-s">${partial?'部分账号已知':pct.toFixed(pct < 10 ? 1 : 0)+'%'}</div></div>`;
      }).join('');
      bars.innerHTML = barHTML;
      drawRealmFilter();
      // 只保留本次确有余额的档位列——全铺出来是一堵灰墙，有数字的那格反而被淹没。
      const cols = EXPIRY_BUCKETS.filter(b => (total[b.key] || 0) > 0);
      // 筛选与排序只作用于账号表。
      const realm = state.creditRealm || '';
      const query = (state.creditQuery || '').toLowerCase();
      const filtered = all.filter(a =>
        (!realm || a.realm === realm) &&
        (!query || (a.id + ' ' + (a.nickname || '') + ' ' + (a.mobile || '')).toLowerCase().includes(query)));
      const sort = state.creditSort || 'expiring';
      const sorted = filtered.slice().sort((x,y)=>compareCreditRows(x,y,sort));
      const rows2 = sorted;
      const groups = CREDIT_REALM_ORDER.filter(r => rows2.some(a => a.realm === r));
      for(const r of new Set(rows2.map(a => a.realm))) if(!groups.includes(r)) groups.push(r);
      const header = `<tr><th>账号</th><th class="r">剩余</th><th>7 天内到期</th>${cols.map(b => `<th class="r">${esc(b.label)}</th>`).join('')}<th>最近到期</th></tr>`;
      const body = groups.map(realm => {
        const mine = rows2.filter(a => a.realm === realm);
        if(!mine.length) return '';
        const part=creditExpirySummary(mine);
        const groupRow = `<tr class="group"><td colspan="${4 + cols.length}">${esc(CREDIT_REALM_NAME[realm] || realm)}` +
          `<span class="small muted"> · ${mine.length} 个账号 · 7 天内到期 ${creditSoonText(part)}${part.soonUnknown?` · ${part.soonUnknown} 个账号到期额未知`:''}</span></td></tr>`;
        return groupRow + mine.map(a => {
          const e = expiryOf(a.credits);
          const cells = cols.map(b => `<td class="r">${e[b.key]===null?'未知':number(e[b.key])}</td>`).join('');
          const soon=expiringSoon(a.credits,7);
          const missing=a.pending&&waiting?'查询中':'未知';
          const balance=creditHasBalance(a.credits)?number(a.credits.remain):creditHasBalance(a.previousCredits)
            ?`${missing}（上次快照 ${number(a.previousCredits.remain)}）`:missing;
          return `<tr data-credit-row="${esc(a.id)}"><td><strong>${esc(a.nickname || a.id)}</strong><p class="small muted">${esc(a.id.slice(0, 8))}</p></td>` +
            `<td class="r"><strong>${balance}</strong></td><td>7 天内到期 ${soon===null?'未知':number(soon)}</td>${cells}` +
            `<td class="small">${e.next_end ? date(e.next_end) : e.noExpiry?'无到期积分':'到期时间未知'}</td></tr>`;
        }).join('');
      }).join('');
      list.innerHTML = `${['expiring','next'].includes(sort)?'<p class="small muted">每个区域内，未知到期信息优先列出，待核对后再安排使用。</p>':''}<div class="table-wrap"><table><thead>${header}</thead><tbody>${body}</tbody></table></div>`;
    };
    const search = $('#credits-search');
    if(search){
      search.value = state.creditQuery || '';
      search.oninput = e => { state.creditQuery = e.target.value; draw(allRows, waiting); };
    }
    const sortSelect = $('#credits-sort');
    if(sortSelect){
      sortSelect.value = state.creditSort || 'expiring';
      sortSelect.onchange = e => { state.creditSort = e.target.value; draw(allRows, waiting); };
    }
    // 未返回任何账号的冷快照也会影响全量判断。停止轮询不等于数据已完整。
    const paintSnapshot = (result,canRetry,initial=false) => {
      failed=result?.failures||sources.map(providerName);
      const more=Boolean(result?.pending)&&canRetry;
      incomplete=failed.length>0||Boolean(result?.pending);
      readbackEnded=!initial&&!more&&incomplete;
      draw(result?result.rows:allRows,more);
      return more;
    };
    const first = await load();
    if(generation !== state.version) return;
    if(!paintSnapshot(first,true,true))return;
    // 缓存冷：按账号页同一套退避回读，最多 7 次。只做普通快照读，不走 refresh=1
    // （那会让每次轮询都打一次上游）。
    scheduleCreditReadback(
      () => generation === state.version && state.route === 'credits',
      load, paintSnapshot);
  }

  const renderers={overview,providers:services,accounts,credits:creditsPage,tasks,schedules:tasks,runs:tasks,usage,logs,keys:keyPage,migration,settings};
  async function renderCurrent(generation,refreshProviders=false,showLoading=true){
    const render=renderers[state.route];
    if(showLoading)showRouteLoading();
    try{
      await providers(refreshProviders);
      if(generation!==state.version)return;
      await render();
      finishRouteRender(generation);
    }catch(e){if(generation===state.version)fail(e);}
  }
  async function reload(refreshProviders=false) {
    state.pollStarted=0;
    await renderCurrent(begin(),refreshProviders,false);
  }
  async function action(element) {
    const name=element.dataset.action;
    // 组详情里的行内动作用 data-task-index 指回扁平任务数组；
    const index=element.dataset.taskIndex!==undefined?Number(element.dataset.taskIndex):Number(element.dataset.index);
    if(name==='task-back'){const kind='task';$('#'+kind+'-browser').classList.remove('detail-open');$('#'+kind+'-browser [aria-selected=true]')?.focus();return;}
    if(name==='close'){closeDialog();return;}
    if(name==='credit-refresh'){
      if(element.disabled)return;
      element.disabled=true;
      try{
        const data=await api('credit',{body:{},signal:null});
        if(data?.credit?.error)toast('积分刷新失败：'+data.credit.error);
        else toast('积分已刷新。');
        await reload();
      }catch(e){toast(e instanceof APIError?e.message:'积分刷新失败，请稍后重试。');}
      finally{if(element.isConnected)element.disabled=false;}
      return;
    }
    if(name==='reload'){await reload(['providers','overview'].includes(state.route));return;}
    if(name==='theme'){toggleTheme();return;}
    if(name==='provider-accounts'){state.accountProvider=element.dataset.provider;location.hash='accounts';return;}
    if(name==='connect-account'||name==='reconnect-account'){
      const provider=element.dataset.provider||state.accountProvider;
      // Cookie-authenticated providers have no login flow: they take a pasted
      // session cookie instead. AutoClaw takes a phone number in its SMS flow.
      if(provider==='autoclaw'){await LoomConnections.open('autoclaw',element.dataset.account||'','','');return;}
      await LoomConnections.open(provider,element.dataset.account||'','',element.dataset.realm||'');
      return;
    }
    if(name==='toggle-account'){
      const a=state.accountRows[index],provider=element.dataset.provider,generation=state.version;
      if(!a)return;
      const row=element.closest('tr'),accountID=a.id,targetEnabled=!a.enabled,revision=a.revision;
      const modern=state.providers.find(p=>p.id===provider)?.catalog_scope==='account';
      openDialog(targetEnabled?'启用账号':'停用账号',`<form id="account-toggle-form" class="form"><p>账号 <code>${esc(accountID)}</code></p><p class="muted">${targetEnabled?'启用后该账号可再次用于目录读取和任务。':'停用后不再用于后续目录请求与任务。正在进行的操作仍需单独核验。'}</p><p id="form-message" class="notice error" hidden></p><div class="actions">${button('close','返回')}<button type="submit" class="primary">确认${targetEnabled?'启用':'停用'}</button></div></form>`);
      const form=$('#account-toggle-form');
      form.onsubmit=e=>{
        e.preventDefault();
        mutate('account-toggle',modern?'workbench/account/toggle':'account/toggle',modern?{id:accountID,enabled:targetEnabled,revision}:{uid:accountID,disabled:!targetEnabled},async()=>{
          const updated=(await accountsFor(provider,{signal:null})).find(x=>x.id===accountID);
          if(!updated||updated.enabled!==targetEnabled)throw new APIError('request_failed',502);
          state.providersDirty=true;
          if(generation===state.version){
            Object.assign(a,updated);
            const control=$(`#account-list [data-action="toggle-account"][data-index="${index}"]`);
            const status=control?.closest('tr').querySelector('[data-account-status]');
            if(status)status.innerHTML=accountStatus(a);
            if(control)control.textContent=a.enabled?'停用':'启用';
          }
          if(form.isConnected&&$('#dialog').open){closeDialog();if(row?.isConnected)element.focus({preventScroll:true});}
          toast('账号状态已从服务端核验。');
        });
      };return;
    }
    if(name==='delete-account'){
      const a=state.accountRows[index],provider=element.dataset.provider,generation=state.version;
      if(!a)return;
      const accountID=a.id;
      // 删除是文件层的「移入回收目录」，不是把文件销毁：回收件在 auths-trash 里，
      // 需要时还能手动恢复，所以按这个事实给用户确认，而不是写成「不可恢复」。
      openDialog('删除账号',`<form id="account-delete-form" class="form"><p>账号 <code>${esc(accountID)}</code></p><p class="muted">删除后该账号立即从账号池移除，不再参与目录读取与任务。凭据文件会移入回收目录（auths-trash），可在服务器上手动恢复。</p><label class="check"><input type="checkbox" required>我确认要删除这个账号</label><p id="form-message" class="notice error" hidden></p><div class="actions">${button('close','返回')}<button type="submit" class="primary">确认删除</button></div></form>`);
      const form=$('#account-delete-form');
      form.onsubmit=e=>{
        e.preventDefault();
        mutate('account-delete','account/delete',{uid:accountID},async data=>{
          state.providersDirty=true;
          closeDialog();
          toast(typeof data?.message==='string'&&data.message?data.message:'账号已删除，并移入回收目录。');
          if(generation===state.version)await reload();
        });
      };return;
    }
    if(name==='model-refresh'){toast('模型目录页已移除；密钥编辑里的模型选择器仍会读取实时目录。');return;}
    if(name==='connection-help'){openDialog('账号接入状态',notice('账号状态来自真实后端。WorkBuddy 支持扫码/短信登录与重新连接；AutoClaw 是纯 HTTP 模型调用，只需导入一次凭证即可，不创建任何会话、不依赖客户端。只有在服务确认需要人工操作时才会发起对应流程。','')+'<p class="muted">登录流程需要真实扫码或验证码时，界面会显示明确步骤；不会在后台静默重试已成功的操作。</p>');return;}
    if(name==='open-runs'){location.hash='tasks';return;}
    if(name==='task-log'){await openPlanLog(state.planRows?.[Number(element.dataset.planIndex)]);return;}
    if(name==='run-plan'){
      const row=state.planRows?.[Number(element.dataset.planIndex)];
      if(element.dataset.accepted==='true')return;
      // 计划没存账号范围时才按需解析一次目录；解析期间禁用按钮，避免连点。
      element.disabled=true;
      let task=null;
      try{task=await planRunTask(row);}finally{element.disabled=false;}
      if(!task){toast('这条计划缺少服务或任务标识，无法确定执行范围。');return;}
      confirmRun(task,element);return;
    }
    if(name==='edit-plan-time'){const row=state.planRows?.[Number(element.dataset.planIndex)];if(row)await openPlanEditor(row.plan);return;}
    if(name==='review-submission'){openDialog('核对未确认的提交',`<form id="review-form" class="form"><p>请先检查任务日志和官方服务状态。解除保护不会重试或取消原请求。</p><label class="check"><input type="checkbox" required>我已核对上次提交，确认不会重复执行已有操作</label><div class="actions">${button('close','返回')}<button type="submit">解除提交保护</button></div></form>`);$('#review-form').onsubmit=e=>{e.preventDefault();sessionStorage.removeItem('loomgate.unconfirmedRun');closeDialog();paintTaskGuard();};return;}
    if(name==='toggle-schedule'){await toggleSchedule(index,element);return;}
    if(name==='cancel-run'){const r=state.runs[index];await mutate('cancel-'+r.id,'workbench/cancel',{id:r.id},async data=>{toast(data.cancel_requested?'已发送取消请求，等待服务端确认。':'任务已结束或无法取消，请查看最新状态。');await reload();});return;}
    if(name==='run-detail'){const r=state.runs[index];openDialog('执行详情',`<h3>${esc(taskLabel(r.provider_id,'',r.task_key))}</h3><p class="muted">${esc(providerName(r.provider_id))} · ${esc(r.account_ids?.join('、')||'全部已启用账号')}</p><p class="small muted"><code>${esc(r.id)}</code></p><div class="section-gap">${badge(r.status)}</div>${runDiscoveryIssues(r.discovery_issues)}<div class="section-gap">${r.steps?.length?(()=>{const columns=runStepColumns(r.steps),withTask=columns.length===4;return table(columns,r.steps.map(s=>runStepCells(s,withTask)));})():empty('尚无执行步骤','任务可能仍在等待派发。')}</div>`);return;}
    if(name==='copy-endpoint'){const value=element.dataset.value||'';try{await navigator.clipboard.writeText(value);toast('接入地址已复制。');}catch{const box=document.getElementById('endpoint-base');if(box){const range=document.createRange();range.selectNodeContents(box);const sel=window.getSelection();sel.removeAllRanges();sel.addRange(range);}toast('已选中地址，请按 Ctrl+C 复制。');}return;}
    if(name==='logs-prev' || name==='logs-next'){state.logOffset=Math.max(0,(state.logOffset || 0)+(name==='logs-next'?30:-30));await reload();return;}
    if(name==='request-expand'){toggleRequestRow(index);return;}
    if(name==='logs-pause'){state.logsPaused=!state.logsPaused;state.readMonitor?.setPaused(state.logsPaused);element.textContent=state.logsPaused?'继续更新':'暂停更新';return;}
    if(name==='logs-show-new'){state.logOffset=0;window.scrollTo({top:0,behavior:'smooth'});await reload();return;}
    if(name==='logs-all'){state.logRequestID='';state.logOffset=0;await reload();return;}
    if(name==='account-last-request'){state.logRequestID=element.dataset.requestId;state.logOffset=0;state.logOpen=new Set([state.logRequestID]);location.hash='logs';return;}
    if(name==='usage-range'){state.usageRange={from:element.dataset.from||'',to:element.dataset.to||''};filterUsage();return;}
    if(name==='usage-apply'){const from=document.getElementById('usage-from')?.value||'',to=document.getElementById('usage-to')?.value||'';if(from&&to&&from>to){toast('起始日期不能晚于结束日期。');return;}state.usageRange={from,to};filterUsage();return;}
    if(name==='usage-reset'){state.usageRange={from:'',to:''};filterUsage();return;}
    if(name==='lan-settings'){await lanSettingsDialog(element);return;}
    if(name==='body-limit-settings'){await bodyLimitDialog(element);return;}
    if(name==='loop-toggle'){
      const card=element.closest('#setting-loop');
      const want=element.dataset.stopOnly!=='true';
      await mutate('loop','features/reasoning-loop',{stop_only:want},async()=>{
        const saved=await api('features/reasoning-loop',{signal:null});
        if(saved?.stop_only!==want)throw new APIError('request_failed',502);
        if(card?.isConnected)paintLoopSetting(card,saved.stop_only);
        toast('重复推理保护已从服务端核验。');
      },element);return;
    }
    if(name==='update-apply'){await applyRuntimeUpdate();return;}
    if(name==='update-check'){await checkUpdateNow(element.closest('#setting-update'),state.version,{control:element,manual:true});return;}
    if(name==='key-new'){await keyNewDialog();return;}
    if(name==='key-edit'){await keyEditDialog(element.dataset.id);return;}
    if(name==='key-copy'){
      const id=element.dataset.id;
      openDialog('显示密钥',`<div data-key-reveal><p role="status">正在读取密钥；关闭或打开其他窗口后不会显示迟到的结果。</p><p id="form-message" class="notice error" hidden></p><div class="actions">${button('close','取消')}</div></div>`);
      const owner=$('[data-key-reveal]');
      await mutate('key-copy:'+id,'keys/copy',{id},async data=>{
        if(!ownsDialog(owner))return;
        if(!data.key)throw new APIError('request_failed',502,'服务端没有返回密钥。');
        openDialog('显示密钥',`<p>此密钥只在此刻显示。关闭后可再次点击「显示密钥」。</p><label>密钥<textarea readonly rows="3"></textarea></label><div class="actions">${button('close','关闭')}</div>`);
        $('#dialog-body textarea').value=String(data.key);
      });return;
    }
    if(name==='key-toggle'){
      const id=element.dataset.id,want=element.dataset.enabled!=='1';
      const rows=[...document.querySelectorAll('[data-key-row]')],row=rows.find(candidate=>candidate.dataset.keyRow===id)?.closest('tr'),focused=document.activeElement===element;
      await mutateKey(id,'keys/update',{id,enabled:want},async()=>{
        const saved=keyList(await api('keys',{signal:null})).find(key=>key.id===id);
        if(!saved||saved.enabled!==want)throw new APIError('request_failed',502);
        state.keys=state.keys.map(key=>key.id===id?saved:key);
        if(row?.isConnected){
          row.querySelector('[data-key-enabled]').innerHTML=badge(saved.enabled?'ready':'disabled',saved.enabled?'启用':'停用');
          const toggle=row.querySelector('[data-action="key-toggle"]');
          if(toggle){toggle.dataset.enabled=saved.enabled?'1':'0';toggle.textContent=saved.enabled?'停用':'启用';}
        }
        if(focused&&element.isConnected)element.focus({preventScroll:true});
        toast(want?'密钥已启用。':'密钥已停用。');
      });return;
    }
    if(name==='key-fallback'){
      const id=element.dataset.id,want=element.dataset.fallback!=='1';
      const row=element.closest('tr'),focused=document.activeElement===element;
      await mutateKey(id,'keys/update',{id,global_fallback_to_cn:want},async()=>{
        const saved=keyList(await api('keys',{signal:null})).find(key=>key.id===id);
        if(!saved||(saved.global_fallback_to_cn===true)!==want)throw new APIError('request_failed',502);
        state.keys=state.keys.map(key=>key.id===id?saved:key);
        if(row?.isConnected){
          const toggle=row.querySelector('[data-action="key-fallback"]');
          if(toggle){toggle.dataset.fallback=saved.global_fallback_to_cn===true?'1':'0';toggle.textContent=saved.global_fallback_to_cn===true?'CN 回落：开':'CN 回落：关';}
        }
        if(focused&&element.isConnected)element.focus({preventScroll:true});
        toast(want?'已开启 global 回落 CN。':'已关闭 global 回落 CN。');
      },element);return;
    }
    if(name==='key-delete'){
      const id=element.dataset.id,row=keyRow(id),generation=state.version;
      openDialog('删除 API 密钥',`<form id="key-delete-form" class="form"><p>删除后使用该密钥的客户端会立即收到鉴权失败，且不可恢复。</p><label class="check"><input type="checkbox" required>我确认要删除这把密钥</label><p id="form-message" class="notice error" hidden></p><div class="actions">${button('close','取消')}<button type="submit" class="danger">删除</button></div></form>`);
      const form=$('#key-delete-form');
      form.onsubmit=e=>{
        e.preventDefault();
        mutateKey(id,'keys/delete',{id},async()=>{
          if(keyList(await api('keys',{signal:null})).some(k=>k.id===id))throw new APIError('request_failed',502);
          if(generation===state.version){
            state.keys=state.keys.filter(k=>k.id!==id);
            if(row?.isConnected)row.remove();
            const list=$('#key-list');
            if(list&&!state.keys.length)list.innerHTML=empty('还没有 API 密钥','创建密钥后才能调用模型；接入地址保持不变。');
          }
          if(ownsDialog(form)){closeDialog();$('#view [data-action=key-new]')?.focus({preventScroll:true});}
          toast('密钥已删除，并从服务端读回。');
        });
      };return;
    }
    if(name==='migration-check'){await reload();return;}
    if(name==='password')passwordDialog();
  }
  const wideNavigation=window.matchMedia('(min-width:901px)');
  // CSS can blur a newly hidden link before the media-query event arrives.
  let sidebarHadFocus=false;
  document.addEventListener('focusin',e=>{sidebarHadFocus=$('#sidebar').contains(e.target);});
  function closeNavigation(restoreFocus=false){
    const sidebar=$('#sidebar'),wasOpen=document.body.classList.contains('navigation-open');
    document.body.classList.remove('navigation-open');$('#navigation-toggle').setAttribute('aria-expanded','false');
    sidebar.removeAttribute('role');sidebar.removeAttribute('aria-modal');
    for(const selector of ['#main','footer','.masthead','#connection'])$(selector).inert=false;
    if(restoreFocus&&wasOpen)$('#navigation-toggle').focus({preventScroll:true});
  }
  $('#navigation-toggle').onclick=()=>{
    if(wideNavigation.matches)return;
    if(document.body.classList.contains('navigation-open')){closeNavigation(true);return;}
    document.body.classList.add('navigation-open');$('#navigation-toggle').setAttribute('aria-expanded','true');
    $('#sidebar').setAttribute('role','dialog');$('#sidebar').setAttribute('aria-modal','true');
    for(const selector of ['#main','footer','.masthead','#connection'])$(selector).inert=true;
    ($('#navigation a[aria-current=page]')||$('#navigation-close')).focus();
  };
  $('#navigation-close').onclick=$('#navigation-backdrop').onclick=()=>closeNavigation(true);
  wideNavigation.addEventListener('change',()=>{
    const focused=document.activeElement,inside=$('#sidebar').contains(focused)||sidebarHadFocus;
    closeNavigation();
    if(!wideNavigation.matches&&inside)$('#navigation-toggle').focus({preventScroll:true});
    else if(wideNavigation.matches&&focused===$('#navigation-close'))$('#navigation a[aria-current=page]')?.focus();
  });
  $('#sidebar').addEventListener('click',e=>{if(e.target.closest('a')){closeNavigation();$('#main').focus({preventScroll:true});}});
  document.addEventListener('keydown',e=>{
    if(!document.body.classList.contains('navigation-open'))return;
    if(e.key==='Escape'){e.preventDefault();closeNavigation(true);}
    if(e.key==='Tab'){
      const controls=[...$('#sidebar').querySelectorAll('a[href],button:not(:disabled)')].filter(x=>x.getClientRects().length),first=controls[0],last=controls.at(-1);
      if(e.shiftKey&&document.activeElement===first){e.preventDefault();last.focus();}
      else if(!e.shiftKey&&document.activeElement===last){e.preventDefault();first.focus();}
    }
  });
  function themeLabel(){$('#theme-label').textContent=document.documentElement.dataset.theme==='dark'?'浅色模式':'深色模式';}
  function toggleTheme(){const theme=document.documentElement.dataset.theme==='dark'?'light':'dark';document.documentElement.dataset.theme=theme;themeLabel();try{localStorage.setItem('loomgate.theme',theme);}catch{}}
  try{document.documentElement.dataset.theme=localStorage.getItem('loomgate.theme') || 'light';}catch{}
  themeLabel();
  $('#dialog').addEventListener('keydown',e=>{
    if(!$('#dialog').classList.contains('account-dialog'))return;
    if(e.key==='Escape'){e.preventDefault();e.stopPropagation();closeDialog();}
    if(e.key==='Tab'){
      const controls=[...$('#dialog').querySelectorAll('button:not(:disabled),input:not(:disabled)')].filter(x=>x.getClientRects().length),first=controls[0],last=controls.at(-1);
      if(e.shiftKey&&document.activeElement===first){e.preventDefault();last?.focus();}
      else if(!e.shiftKey&&document.activeElement===last){e.preventDefault();first?.focus();}
    }
  });
  $('#theme').onclick=toggleTheme;$('#dialog-close').onclick=closeDialog;$('#dialog').addEventListener('cancel',e=>{e.preventDefault();closeDialog();});
  // 未确认提交的保护条渲染在任务页上；对话框关闭时若保护仍在，刷新任务页让
  // 用户能看到「核对后解除」。重复关闭不会重复提交任何东西。
  $('#dialog').addEventListener('close',()=>{if(['tasks','schedules','runs'].includes(state.route))paintTaskGuard();});
  document.addEventListener('click',e=>{const target=e.target.closest('[data-action]');if(target && !target.disabled)action(target).catch(err=>{if(err.name!=='AbortError')toast(err instanceof APIError?err.message:'操作未完成，请刷新状态后重试。');});});
  $('#logout').onclick=()=>{state.usageSnapshot=null;return mutate('logout','auth/logout',{},async()=>location.replace('login'));};
  const network=()=>{if(!navigator.onLine)state.usageSnapshot=null;$('#connection').hidden=navigator.onLine;$('#connection').textContent='当前网络离线。页面中的数据可能已过期，恢复连接后请刷新。';};window.addEventListener('offline',network);window.addEventListener('online',network);network();
  LoomConnections.init({api,esc,openDialog,toast,reload,providerName,dialogRevision:()=>state.taskLogGeneration,accountConnected:f=>{state.accountProvider=f.provider;state.providersDirty=true;}});
  window.addEventListener('hashchange',navigate);window.addEventListener('pagehide',()=>{state.usageSnapshot=null;state.controller?.abort();clearTimeout(state.poll);LoomConnections.stop();});navigate();
})();
