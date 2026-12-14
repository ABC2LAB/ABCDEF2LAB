#!/usr/bin/env node
// Owned Docker/Chrome acceptance. Real UI commands and APIs only; model completion is an explicitly installed fixture.
const fs = require('node:fs');
const path = require('node:path');
const { profileOptionState, selectInstalledProfile, workflowRunWaitMs } = require('./workbench-workflow-profile.cjs');
const { classifyTransport, recordTransportVerdict, startedNewRun } = require('./workbench-workflow-transport.cjs');
const { selectionTargets, selectionClicks, selectionExact, storedSelectionExact, nextPending, decisionBound, receivedChange } = require('./workbench-workflow-manual.cjs');
const [mode, configPath, dnsTokenPath, outputDir] = process.argv.slice(2);
if (!['manual','manual-report','auto','auto-report','recover','design','stop','stop-existing'].includes(mode)) throw new Error('owned_phase_required');
const ui='http://127.0.0.1:18887', cdp='http://127.0.0.1:49439';
const config=JSON.parse(fs.readFileSync(configPath,'utf8'));
if(config.format!=='abc2lab.product-install/v2'||config.local_model?.model!=='owned-synthetic-workflow') throw new Error('synthetic_owned_install_required');
const origin=mode==='auto'?'https://juice-b.test:9443':'https://juice-a.test:9443';
const targetIP=config.target_policy.private_cidrs[0].split('/')[0].split('.').slice(0,3).join('.')+(mode==='auto'?'.22':'.20');
fs.mkdirSync(outputDir,{recursive:true});
let assertions=0,token='',jobID='',taskID='',socket;
const requests=[];
function check(ok,code){if(!ok)throw new Error(code);assertions++;}
const sleep=ms=>new Promise(r=>setTimeout(r,ms));
async function api(route,body,signal){const response=await fetch(ui+route,{method:body===undefined?'GET':'POST',headers:{'Content-Type':'application/json',...(token?{Authorization:'Bearer '+token}:{})},body:body===undefined?undefined:JSON.stringify(body),redirect:'error',signal});if(!response.ok)throw new Error('real_api_status_'+response.status+'_'+route.split('?')[0]);return response.headers.get('content-type')?.includes('application/json')?response.json():response.text();}
async function eventually(read,predicate,code,ms=60000,intervalMs=150){const end=Date.now()+ms;while(Date.now()<end){const value=await read();if(predicate(value)){assertions++;return value;}await sleep(intervalMs);}throw new Error(code);}
(async()=>{
 const login=await api('/api/auth/login',{username:'ABC2LAB',password:config.admin_password});token=login.token;check(!!token,'real_operator_login');
 const pages=await(await fetch(cdp+'/json/list')).json();let page=pages.find(p=>p.type==='page'&&p.url.startsWith(ui));if(!page)page=await(await fetch(cdp+'/json/new?'+encodeURIComponent(ui+'/#new'),{method:'PUT'})).json();
 socket=new WebSocket(page.webSocketDebuggerUrl);await new Promise((resolve,reject)=>{socket.onopen=resolve;socket.onerror=reject;});
 let next=0;const pending=new Map();let dropSelection=false,dropped=false,draftInputObserved=false,draftProfileObserved=false,expectedProfile='';
 function send(method,params={}){return new Promise((resolve,reject)=>{const id=++next;pending.set(id,{resolve,reject});socket.send(JSON.stringify({id,method,params}));});}
 socket.onmessage=async event=>{const m=JSON.parse(event.data);if(m.id){const p=pending.get(m.id);if(!p)return;pending.delete(m.id);if(m.error)p.reject(new Error('cdp_operation_failed'));else p.resolve(m.result);return;}
  if(m.method==='Network.requestWillBeSent'){const r=m.params.request,p=new URL(r.url).pathname;if(p.startsWith('/api/'))requests.push({path:p,method:r.method});if(r.method==='POST'&&p==='/api/diagnoses/v2/drafts'){const v=JSON.parse(r.postData||'{}');draftInputObserved=v.input?.workflow_mode===(mode==='auto'?'ai_auto_v1':'user_approval_v1')&&v.input?.excluded_paths==='/excluded';draftProfileObserved=!!expectedProfile&&v.input?.profile_id===expectedProfile;}if(r.method==='POST'&&/\/drafts\/[^/]+\/start$/.test(p))jobID=p.split('/').at(-2);}
  if(m.method==='Fetch.requestPaused'){const p=m.params;if(dropSelection&&!dropped&&p.request.url.endsWith('/selection')){check(p.responseStatusCode===200,'selection_not_stored_before_response_loss');dropped=true;await send('Fetch.failRequest',{requestId:p.requestId,errorReason:'Aborted'});}else await send('Fetch.continueRequest',{requestId:p.requestId});}
 };
 async function evaluate(expression){const r=await send('Runtime.evaluate',{expression,returnByValue:true,awaitPromise:true,userGesture:true});if(r.exceptionDetails)throw new Error('browser_evaluation_failed');return r.result.value;}
 async function wait(expression,code,ms=30000){return eventually(async()=>{try{return await evaluate(expression);}catch{return false;}},Boolean,code,ms);}
 const visible='section[data-view]:not([hidden])';
 const button=text=>`Array.from(document.querySelectorAll('button,a')).find(b=>b.offsetWidth&&!b.disabled&&b.textContent.trim()===${JSON.stringify(text)})`;
 async function click(text){await wait(`!!(${button(text)})`,'button_unavailable_'+text);await evaluate(`(${button(text)}).click()`);}
 async function fill(selector,value){check(await evaluate(`(()=>{const e=document.querySelector(${JSON.stringify(selector)});if(!e)return false;Object.getOwnPropertyDescriptor(e.tagName==='TEXTAREA'?HTMLTextAreaElement.prototype:HTMLInputElement.prototype,'value').set.call(e,${JSON.stringify(value)});e.dispatchEvent(new Event('input',{bubbles:true}));return true})()`),'input_missing');}
 async function screenshot(name){const r=await send('Page.captureScreenshot',{format:'png',captureBeyondViewport:false});fs.writeFileSync(path.join(outputDir,name+'.png'),Buffer.from(r.data,'base64'));}
 async function navigate(view){await evaluate(`location.hash=${JSON.stringify('#'+view)}`);await wait(`document.querySelector('section[data-view=${view}]:not([hidden])')!==null`,'view_unavailable_'+view);}
 async function waitForReport(code){await wait(`(()=>{const text=document.querySelector('${visible}')?.innerText||'';return text.includes('탐색 · 선택 범위')||text.includes('실제 탐색·선택 범위')})()`,code);}
 // 보고서 화면은 탭을 늦게 그린다. 탭(또는 탭 없는 이전 화면의 보고서 글)이 나타난 뒤에 문서 탭을 고른다(한 번만 보면 그리기 전에 지나친다).
 async function openReport(code){await navigate('report');await wait(`!!document.querySelector('#rtab-doc')||(document.querySelector('${visible}')?.innerText||'').includes('탐색 · 선택 범위')`,code);if(await evaluate("document.querySelector('#rtab-doc')?.getAttribute('aria-selected')==='false'"))await evaluate("document.querySelector('#rtab-doc').click()");await waitForReport(code);}
 // 마감한 회차 카드는 data-url-run, 진행 중인 회차 카드는 data-url-job을 쓴다.
 async function openSavedRun(id){const card=`document.querySelector('button[data-url-run=${JSON.stringify(id)}],button[data-url-job=${JSON.stringify(id)}]')`;await wait(`!!${card}`,'saved_run_not_listed');await evaluate(`${card}.click()`);}
 function hasDownloadedReport(files,taskID){return files.includes('diagnostic-task-'+taskID+'.html')||files.includes('diagnostic-task-'+taskID+'-internal.html');}
 async function stopFromUI(){
  if(await evaluate(`!!(${button('점검 취소')})`)){
   await click('점검 취소');
   await wait("Array.from(document.querySelectorAll('button')).filter(b=>b.offsetWidth&&!b.disabled&&b.textContent.trim()==='점검 취소').length>=2",'stop_confirmation_missing');
   await evaluate("Array.from(document.querySelectorAll('button')).filter(b=>b.offsetWidth&&!b.disabled&&b.textContent.trim()==='점검 취소').at(-1).click()");
  }else await click('점검 중지');
 }
 async function profileSnapshot(){return evaluate(`(()=>{const e=document.querySelector('#luProfile');return e?{exists:true,disabled:e.disabled,value:e.value,options:Array.from(e.options,o=>({value:o.value,disabled:o.disabled}))}:{exists:false}})()`);}
 async function readyInstalledProfile(){
  expectedProfile=await selectInstalledProfile({modelName:config.local_model.model,
   readCatalog:()=>api('/api/diagnoses/v2/catalog',undefined,AbortSignal.timeout(30000)),readSnapshot:profileSnapshot,
   selectOption:id=>evaluate(`(()=>{const e=document.querySelector('#luProfile');if(!e||e.disabled)return false;Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype,'value').set.call(e,${JSON.stringify(id)});e.dispatchEvent(new Event('change',{bubbles:true}));return true})()`)});
  check(!!expectedProfile,'installed_workflow_profile_unresolved');
 }
 async function currentJob(){return(await api('/api/diagnoses/v2/drafts/'+jobID+'/status')).draft;}
 async function flow(){try{return(await api('/api/product/workflows/'+jobID)).workflow;}catch(e){if(e.message.startsWith('real_api_status_409_'))return {initial_completed:false};throw e;}}
 async function transportEvidence(done,final,receivedDelta,connectIP){
  const errors=[];const get=async route=>{try{return await api(route,undefined,AbortSignal.timeout(30000));}catch(e){errors.push({route:route.split('?')[0].replace(/\/e2-flow\/requests\/.+$/,'/e2-flow/requests/{call_ref}/{attempt_id}'),reason:e.message});return undefined;}};
  const base='/api/tasks/'+encodeURIComponent(done.task_id);const policy=await get(base+'/control-policy');const requests=[];let total,cursor='',pages=0,listed=true;
  do{const page=await get(base+'/e2-flow/requests?limit=200'+(cursor===''?'':'&cursor='+cursor));if(!page||!Array.isArray(page.rows)){listed=false;break;}requests.push(...page.rows);total=page.total;cursor=page.next_cursor===undefined?'':String(page.next_cursor);pages++;}while(cursor!==''&&pages<1000);
  const details={};for(const r of requests){const d=await get(base+'/e2-flow/requests/'+encodeURIComponent(r.call_ref)+'/'+encodeURIComponent(r.attempt_id));if(d)details[r.call_ref+'/'+r.attempt_id]=d;}
  const latest=new Map();let after=0,more=true,reads=0,flowRead=true;while(more&&reads<1000){const view=await get(base+'/e2-flow?after='+after);if(!view||!Array.isArray(view.calls)){flowRead=false;break;}for(const call of view.calls)for(const a of call.attempts||[])if(!latest.has(a.attempt_id)||latest.get(a.attempt_id).index<a.index)latest.set(a.attempt_id,{...a,call_ref:call.call_ref});after=view.last_index;more=view.more===true;reads++;}
  const excluded=typeof done.input?.excluded_paths==='string'?done.input.excluded_paths.split('\n').filter(Boolean):undefined;
  const input={mode,origin,connectIP,policy,excluded,snapshot:final,requests:listed?requests:undefined,requestsTotal:total,details,flowAttempts:flowRead&&!more?[...latest.values()]:undefined,receivedDelta};
  return {verdict:classifyTransport(input),evidence:{mode,job:jobID,task:done.task_id,origin,connect_ip:connectIP,run_state:done.state,drain_complete:done.drain_complete,result_ready:done.result_ready,reason_code:done.reason_code,workflow_stage:final?.stage,excluded,control_policy:policy,e2_requests:requests,e2_requests_total:total,e2_details:details,e2_flow_attempts:[...latest.values()],workflow:{reversible_writes:final?.reversible_writes,exploration_status:final?.exploration_status,deep_runs:final?.deep_runs,deep_closed:final?.deep_closed,endpoints:final?.endpoints,events:final?.events},received_delta:receivedDelta,evidence_errors:errors}};
 }
 const modelCalls=async()=>{const r=await fetch('http://127.0.0.1:49482/stats');const v=(await r.json()).model_calls;if(!Number.isInteger(v))throw new Error('model_stats_unavailable');return v;};
 const stats=async()=>{const r=await fetch('http://127.0.0.1:'+(mode.startsWith('auto')?49484:49481)+'/workflow-stats');return(await r.json()).received;};
 await send('Page.enable');await send('Runtime.enable');await send('Network.enable');await send('Browser.setDownloadBehavior',{behavior:'allow',downloadPath:outputDir});await send('Emulation.setDeviceMetricsOverride',{width:1440,height:1000,deviceScaleFactor:1,mobile:false});
 await send('Network.setCacheDisabled',{cacheDisabled:true});await send('Page.navigate',{url:ui+'/#new'});const previousDocument=await evaluate('performance.timeOrigin');await send('Page.reload',{ignoreCache:true});await wait(`performance.timeOrigin!==${previousDocument}&&document.readyState==='complete'`,'document_not_ready');
 await wait("!!document.querySelector('input[autocomplete=current-password]')||!!document.querySelector('section[data-view=new]:not([hidden]) #luProfile')",'login_or_new_view_missing');
 if(await evaluate("!!document.querySelector('input[autocomplete=current-password]')")){await fill('section[data-view=new] input[autocomplete=username]','ABC2LAB');await fill('section[data-view=new] input[autocomplete=current-password]',config.admin_password);await click('로그인');}
 await navigate('new');
 if(mode==='stop-existing'){
  const saved=JSON.parse(fs.readFileSync(path.join(outputDir,'stop-execution.json'),'utf8'));jobID=saved.job;await openSavedRun(jobID);await navigate('live');if(!await evaluate(`!!(${button('점검 취소')})||!!(${button('점검 중지')})`))await navigate('crawl');if(await evaluate(`!!(${button('상태 다시 조회')})`))await click('상태 다시 조회');await stopFromUI();const closed=await eventually(currentJob,j=>['cancelled','failed','unknown'].includes(j.state),'stop_not_closed',90000);check(closed.state==='cancelled'&&closed.drain_complete,'stop_not_drained');check(requests.filter(r=>r.method==='POST'&&r.path==='/api/diagnoses/v2/drafts/'+jobID+'/stop').length===1,'stop_request_not_single');const final=await flow();check(final.stage==='stopped'&&final.deep_runs===0,'stop_started_deep_work');const before=await stats();await sleep(2200);check(JSON.stringify(await stats())===JSON.stringify(before),'stopped_target_received_request');await screenshot('stopped-run');fs.writeFileSync(path.join(outputDir,'stop-facts.json'),JSON.stringify({job:jobID,task:closed.task_id,state:closed.state,drain_complete:closed.drain_complete,stage:final.stage,deep_runs:final.deep_runs,qwen:'NOT_RUN'},null,2));
 }else if(mode==='manual-report'){
  const saved=JSON.parse(fs.readFileSync(path.join(outputDir,'manual-execution.json'),'utf8'));jobID=saved.job;const targetBefore=await stats(),modelBefore=await modelCalls();const done=await currentJob(),final=await flow();taskID=done.task_id;check(!saved.task||saved.task===done.task_id,'saved_manual_task_mismatch');check(done.state==='completed'&&done.drain_complete&&done.result_ready&&final.stage==='completed','saved_manual_run_not_closed');
  const html=await api('/api/report/diagnostic?task='+done.task_id+'&audience=internal');const approvals=Array.from(html.matchAll(/<tr><td>POST<\/td><td>[^<]*<\/td><td>(allowed|denied)<\/td><td>([^<]*)<\/td>/g),m=>({state:m[1],execution:m[2]}));check(approvals.filter(a=>a.state==='allowed').length===1&&approvals.filter(a=>a.state==='denied'&&a.execution==='not_sent').length===1,'saved_manual_approvals_missing');
  await openSavedRun(jobID);await openReport('real_report_missing');await screenshot('manual-report');check(html.includes('소유 Juice Shop 실제 응답 관찰'),'actual_saved_candidate_missing');await click('HTML 보고서');await wait(`document.querySelector('${visible}').innerText.includes('HTML 보고서 파일을 저장했습니다.')`,'browser_HTML_download_missing');await eventually(async()=>fs.readdirSync(outputDir),files=>hasDownloadedReport(files,done.task_id),'download_file_missing');
  const file=path.join(outputDir,'rounds.json');const rounds=fs.existsSync(file)?JSON.parse(fs.readFileSync(file,'utf8')):{};rounds.manual=jobID;fs.writeFileSync(file,JSON.stringify(rounds));fs.writeFileSync(path.join(outputDir,'manual-facts.json'),JSON.stringify({...saved,task:done.task_id,stage:final.stage,counts:final.counts,approvals,qwen:'NOT_RUN'},null,2));check(!startedNewRun(requests),'saved_report_started_new_run');check(JSON.stringify(await stats())===JSON.stringify(targetBefore),'saved_report_target_requests_changed');check(await modelCalls()===modelBefore,'saved_report_model_called');
 }else if(mode==='auto-report'){
  const saved=JSON.parse(fs.readFileSync(path.join(outputDir,'auto-execution.json'),'utf8'));jobID=saved.job;const targetBefore=await stats(),modelBefore=await modelCalls();const done=await currentJob(),final=await flow();taskID=done.task_id;check(!saved.task||saved.task===done.task_id,'saved_auto_task_mismatch');check(done.state==='completed'&&done.drain_complete&&done.result_ready&&final.stage==='completed','saved_auto_run_not_closed');
  await openSavedRun(jobID);
  await openReport('real_report_missing');const html=await api('/api/report/diagnostic?task='+done.task_id+'&audience=internal');check(typeof html==='string'&&html.includes('실제 탐색·선택 기록')&&html.includes('소유 Juice Shop 실제 응답 관찰'),'saved_auto_report_missing');await click('HTML 보고서');await wait(`document.querySelector('${visible}').innerText.includes('HTML 보고서 파일을 저장했습니다.')`,'browser_HTML_download_missing');await eventually(async()=>fs.readdirSync(outputDir),files=>hasDownloadedReport(files,done.task_id),'download_file_missing');await screenshot('auto-report');
  // 저장 회차 재조회는 새 진단을 만들거나 시작하지 않고 대상에 새 요청을 보내지 않는다. 전체 auto 종단 성공을 대신하지 않는다.
  check(!startedNewRun(requests),'saved_report_started_new_run');check(JSON.stringify(await stats())===JSON.stringify(targetBefore),'saved_report_target_requests_changed');check(await modelCalls()===modelBefore,'saved_report_model_called');
 }else if(mode==='recover'){
  const stored=JSON.parse(fs.readFileSync(path.join(outputDir,'rounds.json'),'utf8'));const modelBefore=await modelCalls();const targetsBefore=[await (await fetch('http://127.0.0.1:49481/workflow-stats')).text(),await (await fetch('http://127.0.0.1:49484/workflow-stats')).text()];
  for(const id of Object.values(stored)){jobID=id;const j=await currentJob(),f=await flow();check(j.state==='completed'&&j.result_ready&&f.stage==='completed'&&f.deep_runs>0&&f.deep_closed===f.deep_runs,'restart_result_not_recovered');const html=await api('/api/report/diagnostic?task='+j.task_id+'&audience=internal');check(typeof html==='string'&&html.includes('실제 탐색·선택 기록'),'saved_html_not_recovered');}
  await openSavedRun(jobID);await openReport('browser_saved_report_missing');await screenshot('recovered-report');check(!startedNewRun(requests),'saved_report_started_new_run');check(await modelCalls()===modelBefore,'saved_report_model_called');check(JSON.stringify([await (await fetch('http://127.0.0.1:49481/workflow-stats')).text(),await (await fetch('http://127.0.0.1:49484/workflow-stats')).text()])===JSON.stringify(targetsBefore),'saved_report_target_requests_changed');
 }else if(mode==='design'){
  const mapping=[];for(const view of ['dashboard','new','crawl','scope','live','report']){await navigate(view);await screenshot('desktop-'+view);mapping.push({view,metrics:await evaluate(`(()=>{const v=document.querySelector('section[data-view=${view}]'),r=document.querySelector('aside.rail')||document.querySelector('[class*=rail]');return {scrollWidth:document.documentElement.scrollWidth,viewport:innerWidth,headings:[...v.querySelectorAll('h1,h2')].map(e=>e.textContent).slice(0,20),railWidth:r?.getBoundingClientRect().width}})()`)});}
  await send('Emulation.setDeviceMetricsOverride',{width:1000,height:900,deviceScaleFactor:1,mobile:false});await navigate('scope');await sleep(450);await screenshot('tablet-scope');await send('Emulation.setDeviceMetricsOverride',{width:390,height:844,deviceScaleFactor:1,mobile:true});await navigate('new');await sleep(450);await screenshot('phone-new');check(await evaluate('document.documentElement.scrollWidth<=innerWidth+1'),'phone_horizontal_overflow');fs.writeFileSync(path.join(outputDir,'screen-mapping.json'),JSON.stringify(mapping,null,2));
 }else{
  const receivedBefore=await stats();const initialPOST=receivedBefore['POST /api/Users']||0;
  if(await evaluate("sessionStorage.getItem('abc2lab.urlDiagnosisHandle.v2')!==null")){
   await wait(`sessionStorage.getItem('abc2lab.urlDiagnosisHandle.v2')===null||!!(${button('새로 입력')})||!!(${button('다른 진단 만들기 · 조회 연결 해제')})`,'stored_handle_restore_in_progress');
   if(await evaluate("sessionStorage.getItem('abc2lab.urlDiagnosisHandle.v2')!==null"))
    await click(await evaluate(`!!(${button('새로 입력')})`)?'새로 입력':'다른 진단 만들기 · 조회 연결 해제');
  }
  await wait("document.querySelector('#luUrl')?.disabled===false",'new_input_locked');await readyInstalledProfile();await fill('#luUrl',origin+'/');
  const modeOption=`input[name=nMode][value=${mode==='auto'?'ai_auto_v1':'user_approval_v1'}]`;
  await wait(`!!document.querySelector(${JSON.stringify(modeOption)})&&!document.querySelector(${JSON.stringify(modeOption)}).disabled`,'workflow_mode_unavailable');
  await evaluate(`document.querySelector(${JSON.stringify(modeOption)}).click()`);await fill('#nExcl','/excluded');
  // 12/15: 권한 확인 줄(#targetAttest)은 약관 동의에 늘 있어 대상 상태로 보지 않는다. 등록 안 된 대상은 주소 밑 줄로 알고,
  // '사이트 주소' 줄 오른쪽 끝 [URL 인증]을 누르면 바로 등록한다(전엔 [대상 등록])
  const newText="(document.querySelector('section[data-view=new]')?.innerText??'')";
  const unregistered=`${newText}.includes('아직 인증되지 않은 대상입니다')`;
  const targetReady=`!!document.querySelector('#targetReadonlyPaths')||!!document.querySelector('#targetChallengeName')||${newText}.includes('인증됨')||${unregistered}`;
  await wait(targetReady,'target_state_missing');
  if(await evaluate("!!document.querySelector('#targetReadonlyPaths')")){
   await fill('#targetReadonlyPaths','/');await fill('#targetReadonlyBasis','Owned disposable Juice Shop acceptance. Public GET endpoints are operator reviewed; no logout/reset/payment paths.');
   if(mode==='manual')await evaluate("document.querySelector('#targetReversible').click()");
   await click('대상 등록·소유 확인 준비');await wait("!!document.querySelector('#targetChallengeName')",'DNS_challenge_missing');
  }else if(await evaluate(unregistered)){
   await evaluate("document.querySelector('#targetAttest').checked||document.querySelector('#targetAttest').click()");
   if(mode==='manual')await evaluate("document.querySelector('#targetReversible').click()");
   await click('URL 인증');await wait("!!document.querySelector('#targetChallengeName')",'DNS_challenge_missing');
  }
  if(await evaluate("!!document.querySelector('#targetChallengeName')")){
  const challenge=await evaluate("({name:document.querySelector('#targetChallengeName').textContent,values:[document.querySelector('#targetChallengeValue').textContent]})");
  const dns=await fetch('http://127.0.0.1:49483/control',{method:'POST',headers:{'Content-Type':'application/json','X-Fixture-Control':fs.readFileSync(dnsTokenPath,'utf8').trim()},body:JSON.stringify({...challenge,host:new URL(origin).hostname,ip:targetIP})});check(dns.status===204,'owned_DNS_control_failed');
  await click(await evaluate(`!!(${button('TXT 레코드 확인')})`)?'TXT 레코드 확인':'소유 확인 후 대상 승인');
  await wait("document.querySelector('section[data-view=new]')?.innerText.includes('인증됨')",'target_approval_failed');
  }
  await fill('#luUrl',origin+'/workflow');
  await wait("document.querySelector('section[data-view=new]')?.innerText.includes('인증됨')",'approved_root_scope_not_reused');
  check(((await stats())['POST /api/Users']||0)===initialPOST,'state_change_before_start');await screenshot(mode+'-new');
  check(profileOptionState(await profileSnapshot(),expectedProfile)==='selected','installed_workflow_selection_changed');
  // 12/15: 시작 확인 두 칸 대신 권한 확인 한 줄
  for(const statement of ['이 대상에 모의 점검을 수행할 권한이']){
   check(await evaluate(`(()=>{const e=Array.from(document.querySelectorAll('section[data-view=new] label')).find(l=>l.textContent.includes(${JSON.stringify(statement)}))?.querySelector('input[type=checkbox]');if(!e||e.disabled)return false;if(!e.checked)e.click();return e.checked})()`),'new_scan_confirmation_missing');
  }
  await click('승인 범위 확인');await wait("!!document.querySelector('section[data-view=scope]:not([hidden])')||Array.from(document.querySelectorAll('section[data-view=new]:not([hidden]) button')).some(b=>b.textContent.trim()==='점검 시작')",'prestart_scope_missing');check(draftInputObserved,'workflow_input_not_sent_from_browser');check(draftProfileObserved,'workflow_profile_not_sent_from_browser');
  check(await evaluate("(()=>{const a=Array.from(document.querySelectorAll('section[data-view=new] label')).filter(l=>l.textContent.includes('이 대상에 모의 점검을 수행할 권한이'));return a.length===1&&a.every(l=>l.querySelector('input[type=checkbox]')?.checked)})()"),'start_confirmation_unavailable');
  if(await evaluate("!!document.querySelector('section[data-view=scope]:not([hidden])')")){
   await wait(`Array.from(document.querySelectorAll('${visible} input[type=checkbox]')).some(e=>!e.disabled)`,'start_confirmation_unavailable');await evaluate(`Array.from(document.querySelectorAll('${visible} input[type=checkbox]')).find(e=>!e.disabled).click()`);
  }else{
   check(await evaluate("(()=>{const e=Array.from(document.querySelectorAll('section[data-view=new] label')).find(l=>l.textContent.includes('위 범위로 점검을 시작합니다'))?.querySelector('input[type=checkbox]');if(!e||e.disabled)return false;if(!e.checked)e.click();return e.checked})()"),'start_confirmation_unavailable');
  }
  await wait(`!!(${button('점검 시작')})||!!(${button('진단 시작')})`,'start_button_unavailable');
  await click(await evaluate(`!!(${button('점검 시작')})`)?'점검 시작':'진단 시작');
  await eventually(async()=>jobID,Boolean,'start_receipt_missing');
  const first=await eventually(flow,f=>f.initial_completed||['failed','unknown','stopped'].includes(f.stage),'initial_crawl_not_complete',90000);check(first.initial_completed,'initial_crawl_closed_without_discovery_'+first.stage);check(first.endpoints.some(e=>e.path==='/rest/products/search'&&e.visited),'actual_product_discovery_missing');check(first.endpoints.some(e=>e.path==='/api/Users'&&e.method==='POST'),'form_discovery_missing');check(first.endpoints.some(e=>e.path==='/excluded'&&!e.in_scope&&!e.visited),'exclusion_not_recorded');
  await screenshot(mode+'-crawl');
  if(mode==='stop'){
   check(first.stage==='awaiting_selection'&&first.deep_runs===0,'stop_fixture_not_waiting_selection');fs.writeFileSync(path.join(outputDir,'stop-execution.json'),JSON.stringify({job:jobID}));await navigate('live');if(!await evaluate(`!!(${button('점검 취소')})||!!(${button('점검 중지')})`))await navigate('crawl');if(await evaluate(`!!(${button('상태 다시 조회')})`))await click('상태 다시 조회');await stopFromUI();const closed=await eventually(currentJob,j=>['cancelled','failed','unknown'].includes(j.state),'stop_not_closed',90000);check(closed.state==='cancelled'&&closed.drain_complete,'stop_not_drained');check(requests.filter(r=>r.method==='POST'&&r.path==='/api/diagnoses/v2/drafts/'+jobID+'/stop').length===1,'stop_request_not_single');const saved=await flow();check(saved.stage==='stopped'&&saved.deep_runs===0,'stop_started_deep_work');const before=await stats();await sleep(2200);check(JSON.stringify(await stats())===JSON.stringify(before),'stopped_target_received_request');check(requests.filter(r=>r.method==='POST'&&r.path.endsWith('/stop')).length===1,'duplicate_stop_command');await screenshot('stopped-run');fs.writeFileSync(path.join(outputDir,'stop-facts.json'),JSON.stringify({job:jobID,task:closed.task_id,state:closed.state,drain_complete:closed.drain_complete,stage:saved.stage,deep_runs:saved.deep_runs,stop_posts:1,qwen:'NOT_RUN'},null,2));console.log(JSON.stringify({phase:mode,status:'PASS',assertions,job_id:jobID,qwen:'NOT_RUN'}));socket.close();return;
  }
  if(mode==='manual'){
   check(first.stage==='awaiting_selection'&&first.deep_runs===0,'deep_worker_started_before_selection');check(((await stats())['POST /api/Users']||0)===initialPOST,'POST_reached_target_before_selection');
   // 범위 확인 화면(ScopeSelection): 묶음 카드 알약마다 endpoint id(data-ep)와 '<METHOD> <path> 점검에 포함' 체크박스가 있다. 서버 endpoint와 맞춘
   // 뒤 정확히 두 끝점만 남긴다. 화면은 사전 확인 읽기를 미리 체크하므로 나머지는 끈다. 묶음(상위) 체크박스는 쓰지 않는다.
   await click('범위 확인');const scopeView="section[data-view=scope]:not([hidden])";await wait(`!!document.querySelector('${scopeView} #sTree [data-ep]')&&!!document.querySelector('${scopeView} #sStart')`,'selection_screen_missing');
   const scopeFlow=await flow();const wantedIds=selectionTargets(scopeFlow.endpoints,[['GET','/rest/products/search'],['POST','/api/Users']],scopeFlow.reversible_writes);
   const pillsExpr=`Array.from(document.querySelectorAll('${scopeView} #sTree [data-ep]')).map(d=>{const c=d.querySelector('input[type=checkbox]');return {id:d.getAttribute('data-ep'),label:c?c.getAttribute('aria-label')||'':'',checked:!!c&&c.checked,disabled:!c||c.disabled}})`;
   await wait(`${pillsExpr}.length===${scopeFlow.endpoints.length}`,'selection_pills_incomplete');
   for(const id of selectionClicks(await evaluate(pillsExpr),scopeFlow.endpoints,wantedIds)){const was=(await evaluate(pillsExpr)).find(p=>p.id===id).checked;await evaluate(`document.querySelector('${scopeView} #sTree [data-ep=${JSON.stringify(id)}] input[type=checkbox]').click()`);await wait(`${pillsExpr}.find(p=>p.id===${JSON.stringify(id)})?.checked===${!was}`,'selection_toggle_not_applied');}
   check(selectionExact(await evaluate(pillsExpr),wantedIds),'manual_ui_selection_not_exact');await screenshot('manual-scope');
   dropSelection=true;await send('Fetch.enable',{patterns:[{urlPattern:'*/api/product/workflows/*/selection',requestStage:'Response'}]});await wait(`!!document.querySelector('${scopeView} #sStart')&&!document.querySelector('${scopeView} #sStart').disabled`,'selection_start_unavailable');await evaluate(`document.querySelector('${scopeView} #sStart').click()`);await eventually(async()=>dropped,Boolean,'response_loss_not_exercised');
   // 저장 성공 응답을 버린 뒤 상태 GET으로 확정 선택을 읽는다. 다른 회차·이전 판의 선택이면 id가 맞지 않는다.
   const persisted=await eventually(flow,f=>f.stage==='diagnosing'&&f.endpoints.some(e=>e.selected),'selected_scope_not_persisted');check(storedSelectionExact(persisted.endpoints,wantedIds),'stored_selection_not_exact');await send('Fetch.disable');await navigate('live');
   // 승인 대기 칸은 먼저 온 대기 요청 하나를 펼치고 '실제 attempt'를 보인다. 결정은 그 attempt 줄 안의 버튼으로만 한다.
   const taskOf=(await currentJob()).task_id;const approvalsOf=async()=>(await api('/api/tasks/'+taskOf+'/request-approvals')).approvals||[];const decided=[];
   const rowOf=a=>`Array.from(document.querySelectorAll('${visible} section[aria-labelledby=lDecideH] li')).find(li=>li.innerText.includes(${JSON.stringify(a)}))`;
   const rowButton=(a,label)=>`Array.from((${rowOf(a)})?.querySelectorAll('button')||[]).find(b=>b.textContent.trim()===${JSON.stringify(label)})`;
   const held=async()=>{const rows=await eventually(approvalsOf,r=>r.some(a=>a.state==='pending'&&a.method==='POST'&&a.path==='/api/Users'&&!decided.includes(a.attempt_id)),decided.length?'second_attempt_not_held':'backend_pending_request_missing',30000);return nextPending(rows,decided,'POST','/api/Users');};
   const allowRow=await held();fs.writeFileSync(path.join(outputDir,'pending-projection.json'),JSON.stringify(await api('/api/tasks/'+taskOf+'/request-approvals')));const observedJob=await currentJob();console.log(JSON.stringify({phase:mode,stage:'pending-observed',state:observedJob.state,started:observedJob.started,mode:observedJob.input.workflow_mode,task_id:observedJob.task_id}));
   await wait(`!!(${rowOf(allowRow.attempt_id)})`,'real_pending_request_missing',30000);check(receivedChange(receivedBefore,await stats(),'POST /api/Users')===0,'unapproved_POST_received');
   await click('일시정지');await eventually(flow,f=>f.paused,'pause_not_stored');const before=await stats();await sleep(2200);check(JSON.stringify(await stats())===JSON.stringify(before),'paused_target_requests_changed');
   // 잠김은 버튼이 있고 꺼진 것으로만 본다(버튼이 없는 것을 잠김으로 세지 않는다).
   await wait(`!!(${rowButton(allowRow.attempt_id,'승인하고 보내기')})`,'approval_button_missing_while_paused');check(await evaluate(`(${rowButton(allowRow.attempt_id,'승인하고 보내기')}).disabled&&(${rowButton(allowRow.attempt_id,'거부')}).disabled`),'approval_enabled_while_paused');await screenshot('manual-paused');
   await click('다시 시작');await eventually(flow,f=>!f.paused,'resume_not_stored');check(nextPending(await approvalsOf(),decided,'POST','/api/Users').attempt_id===allowRow.attempt_id,'pending_attempt_changed_after_resume');
   await screenshot('manual-approval');await wait(`!!(${rowButton(allowRow.attempt_id,'승인하고 보내기')})&&!(${rowButton(allowRow.attempt_id,'승인하고 보내기')}).disabled`,'approve_button_not_available');await evaluate(`(${rowButton(allowRow.attempt_id,'승인하고 보내기')}).click()`);decided.push(allowRow.attempt_id);
   await eventually(stats,s=>receivedChange(receivedBefore,s,'POST /api/Users')===1,'allowed_POST_not_received');await eventually(approvalsOf,r=>decisionBound(r,allowRow.attempt_id,'allow')===null,'allowed_attempt_not_sent');
   const denyRow=await held();check(denyRow.attempt_id!==allowRow.attempt_id,'deny_attempt_reused');await wait(`!!(${rowOf(denyRow.attempt_id)})`,'second_attempt_not_visible');
   await wait(`!!(${rowButton(denyRow.attempt_id,'거부')})&&!(${rowButton(denyRow.attempt_id,'거부')}).disabled`,'deny_button_not_available');await evaluate(`(${rowButton(denyRow.attempt_id,'거부')}).click()`);decided.push(denyRow.attempt_id);
   await eventually(approvalsOf,r=>decisionBound(r,denyRow.attempt_id,'deny')===null,'denied_attempt_not_closed_unsent');check(receivedChange(receivedBefore,await stats(),'POST /api/Users')===1,'denied_POST_received');
   fs.writeFileSync(path.join(outputDir,'manual-decisions.json'),JSON.stringify({job:jobID,task:taskOf,selected:wantedIds,allowed:allowRow.attempt_id,denied:denyRow.attempt_id},null,2));
  }
  const done=await eventually(currentJob,j=>['completed','failed','unknown'].includes(j.state),'run_not_closed',workflowRunWaitMs(config),1000);taskID=done.task_id;
  // 마감한 회차의 증거(실제 승인 정책·E② 결정·송신·워크플로 단계·대상 수신)를 판정 전에 저장한다. 실패 판정이어도 기록은 남고, 성공 목록(rounds.json)에는 넣지 않는다.
  const final=await flow();const received=await stats();const receivedDelta=Object.fromEntries(Object.entries(received).map(([key,value])=>[key,value-(receivedBefore[key]||0)]).filter(([,value])=>value!==0));
  const transport=await transportEvidence(done,final,receivedDelta,targetIP);
  recordTransportVerdict({fs,path,outputDir,mode,evidence:transport.evidence,verdict:transport.verdict,execution:{job:jobID,task:done.task_id,run_state:done.state,drain_complete:done.drain_complete,result_ready:done.result_ready,workflow_stage:final.stage,received_delta:receivedDelta,selection_posts:requests.filter(r=>r.method==='POST'&&r.path.endsWith('/selection')).length,selection_response_dropped:dropped}});
  check(done.state==='completed'&&done.drain_complete&&done.result_ready,'run_not_successfully_closed_'+done.state+'_'+done.reason_code);
  check(final.stage==='completed'&&final.deep_runs>0&&final.deep_closed===final.deep_runs,'deep_diagnosis_missing');
  // 응답 유실 뒤에도 심화 Worker는 한 번만 시작한다(선택 재전송·중복 시작 없음).
  if(mode==='manual')check(final.deep_runs===1,'duplicate_deep_start');
  // 대상 수신 계수만으로 위반을 정하지 않는다. 실패 코드는 workbench-workflow-transport.cjs의 FAILURE_CODES다(제외 경로·승인 밖·승인 없는 쓰기·폼 GET 오인·초기 탐색·수동 미선택·E② 결정 불일치·수신 불일치·근거 부족).
  check(transport.verdict.verdict==='pass',transport.verdict.code||'transport_verdict_missing');
  check((receivedDelta['POST /api/Users']||0)===(mode==='manual'?1:0),'denied_or_automatic_write_received');
  await openReport('real_report_missing');await screenshot(mode+'-report');
  const html=await api('/api/report/diagnostic?task='+done.task_id+'&audience=internal');const approvals=Array.from(html.matchAll(/<tr><td>POST<\/td><td>[^<]*<\/td><td>(allowed|denied)<\/td><td>([^<]*)<\/td>/g),m=>({state:m[1],execution:m[2]}));if(mode==='manual')check(approvals.filter(a=>a.state==='allowed').length===1&&approvals.filter(a=>a.state==='denied'&&a.execution==='not_sent').length===1,'stored_decisions_incomplete');check(typeof html==='string'&&html.includes('실제 탐색·선택 기록')&&html.includes('소유 Juice Shop 실제 응답 관찰'),'stored_candidate_or_workflow_missing');await click('HTML 보고서');await wait(`document.querySelector('${visible}').innerText.includes('HTML 보고서 파일을 저장했습니다.')`,'browser_HTML_download_missing');await eventually(async()=>fs.readdirSync(outputDir),files=>hasDownloadedReport(files,done.task_id),'download_file_missing');
  check(requests.filter(r=>r.method==='POST'&&r.path.endsWith('/selection')).length===(mode==='manual'?1:0),'selection_duplicate_send');check(!requests.some(r=>r.method==='POST'&&r.path==='/api/tasks'),'uncontrolled_execution_fallback');
  const file=path.join(outputDir,'rounds.json');const rounds=fs.existsSync(file)?JSON.parse(fs.readFileSync(file,'utf8')):{};rounds[mode]=jobID;fs.writeFileSync(file,JSON.stringify(rounds));fs.writeFileSync(path.join(outputDir,mode+'-facts.json'),JSON.stringify({job:jobID,task:done.task_id,stage:final.stage,counts:final.counts,endpoints:final.endpoints.map(e=>({method:e.method,path:e.path,selected:e.selected,visited:e.visited})),received_delta:receivedDelta,transport:{verdict:transport.verdict.verdict,attempts:transport.verdict.attempts,receipts:transport.verdict.receipts},approvals,qwen:'NOT_RUN'},null,2));
 }
 console.log(JSON.stringify({phase:mode,status:'PASS',assertions,job_id:jobID||undefined,qwen:'NOT_RUN'}));socket.close();
})().catch(error=>{
 // 중간 실패·시간 초과도 이미 확인한 식별자와 사유를 남긴다. 저장 실패는 따로 알리고 실패 종료는 그대로다.
 try{fs.writeFileSync(path.join(outputDir,mode+'-failure.json'),JSON.stringify({phase:mode,status:'FAIL',reason:error.message,assertions,job:jobID||undefined,task:taskID||undefined,at:new Date().toISOString()},null,2));}catch{console.error(JSON.stringify({phase:mode,status:'FAIL',reason:'failure_evidence_not_saved'}));}
 console.error(JSON.stringify({phase:mode,status:'FAIL',reason:error.message,job_id:jobID||undefined}));if(socket)socket.close();process.exitCode=1;});
