import test from 'node:test';
import assert from 'node:assert/strict';
import {loadApp, settle, chooseOption} from '../lib/load-app.mjs';

const MICRO_HINT = '仅支持已就绪的 Microsandbox 执行机器。';
const SHARE_FORBIDDEN_MSG = '你没有该沙箱的共享权限，请联系沙箱维护者或选择其他已共享沙箱。';

const SANDBOXES = [
  {id:'docker-1',name:'Java 开发环境',projectId:'project-1',driver:'docker'},
  {id:'msb-1',name:'前端开发环境',projectId:'project-1',driver:'microsandbox'},
  {id:'msb-2',name:'Python 微虚机',projectId:'project-1',driver:'microsandbox'},
  {id:'native-1',name:'轻量执行环境',projectId:'project-1',driver:'native'},
  {id:'msb-shared-b',name:'外部共享微虚机',projectId:'project-2',shared:true,driver:'microsandbox'},
  {id:'docker-shared-b',name:'外部共享容器',projectId:'project-2',shared:true,driver:'docker'},
  {id:'msb-private-b',name:'他项目私有微虚机',projectId:'project-2',shared:false,driver:'microsandbox'},
  {id:'priv-docker',name:'特权容器',projectId:'project-1',driver:'docker',privileged:true},
];

function seed(app) {
  app.evaluate(`state.projectFilter='project-1';state.data.sandboxes=${JSON.stringify(SANDBOXES)};`);
}

function baseWorkflow(overrides = {}) {
  return {
    id:'wf-test',name:'需求研发流程',description:'原始描述',owner:'张三',tags:['研发','后端'],
    status:'draft',version:1,revision:1,projectId:'project-1',shared:false,
    sandboxProfileId:'docker-1',nodes:[],edges:[],...overrides,
  };
}

function setWorkflow(app, wf) {
  app.evaluate(`state.workflow=${JSON.stringify(wf)};state.workflowSaved=${JSON.stringify(wf)};state.workflowDirty=false;renderWorkflowMeta();`);
}

function openDrawerFor(app, repo) {
  app.evaluate(`
    state.projectAdminDetailId='project-1';
    if(!state.data.repositories)state.data.repositories=[];
    ${repo ? `state.data.repositories=state.data.repositories.filter(r=>r.id!==${JSON.stringify(repo.id)}).concat([${JSON.stringify(repo)}]);` : ''}
    openRepoDrawer(${JSON.stringify(repo?.id || '')});
  `);
  const form=app.document.querySelector('#repoDrawerForm');
  if(!repo&&form){
    form.elements.repoUrl.value='git@git.example.org:team/new-repo.git';
    form.elements.repoUrl.dispatchEvent(new app.window.Event('input',{bubbles:true}));
  }
  return form;
}

async function submitRepo(app, form) {
  form.dispatchEvent(new app.window.Event('submit', {bubbles:true, cancelable:true}));
  await settle(10);
}

function toasts(app) {
  return [...app.document.querySelectorAll('#toastContainer .toast-item')].map(i => i.querySelector('.toast-item-msg')?.textContent || i.textContent);
}

function clickConfirm(app, ok = true) {
  app.document.querySelector(ok ? '#confirmOkBtn' : '#confirmCancelBtn').click();
}

test('options show driver type and shared badge, and hide other-project private sandboxes', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  setWorkflow(app, baseWorkflow());
  const opts = [...app.document.querySelectorAll('#workflowSandbox option')];
  const text = id => opts.find(o => o.value === id)?.textContent;
  assert.equal(opts[0].value.trim(), '');
  assert.equal(text(' '), '由 Agent 选择');
  assert.equal(text('docker-1'), 'Java 开发环境 · Docker');
  assert.equal(text('msb-1'), '前端开发环境 · Microsandbox');
  assert.equal(text('native-1'), '轻量执行环境 · 系统轻量隔离');
  assert.equal(text('msb-shared-b'), '外部共享微虚机 · Microsandbox · 共享');
  assert.equal(text('msb-private-b'), undefined);

  app.evaluate(`state.sopTemplate='blank';openSOPWizard()`);
  const wizOpts = [...app.document.querySelectorAll('#sopCreateSandbox option')];
  assert.equal(wizOpts.find(o => o.value === 'msb-shared-b')?.textContent, '外部共享微虚机 · Microsandbox · 共享');
  assert.equal(wizOpts.some(o => o.value === 'msb-private-b'), false);

  openDrawerFor(app, null);
  const rOpts = [...app.document.querySelectorAll('#repoDrawerForm select[name="preferredSandboxId"] option')];
  assert.equal(rOpts[0].value, '');
  assert.equal(rOpts[0].textContent, '跟随 LOOP 的设置');
  assert.equal(rOpts.find(o => o.value === 'msb-1')?.textContent, '前端开发环境 · Microsandbox');
  assert.equal(rOpts.find(o => o.value === 'msb-shared-b')?.textContent, '外部共享微虚机 · Microsandbox · 共享');
  assert.equal(rOpts.some(o => o.value === 'msb-private-b'), false);
  assert.equal(rOpts.some(o => o.value === 'priv-docker'), false, 'repo preferred excludes privileged');
});

test('new blank LOOP and repo default to Agent choice and follow LOOP; template valid sandbox inherited', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  app.evaluate('newWorkflow()');
  assert.equal(app.evaluate('state.workflow.autoSelectSandbox'), true);
  assert.equal(app.evaluate('state.workflow.sandboxProfileId'), '');
  assert.equal(app.document.querySelector('#workflowSandbox').value, ' ');

  // Wizard blank default and no-sandbox availability.
  app.evaluate(`state.sopTemplate='blank';state.data.workflows=[];openSOPWizard()`);
  const wizSelect = app.document.querySelector('#sopCreateSandbox');
  assert.equal(wizSelect.disabled, false);
  assert.equal(wizSelect.value, ' ');
  assert.equal(app.document.querySelector('#sopFinish').disabled, false);

  app.evaluate(`state.data.workflows=[{id:'tpl',name:'Tpl',sandboxProfileId:'msb-1',status:'published',nodes:[],edges:[]}];openSOPWizard();state.sopTemplate='tpl';delete document.querySelector('#sopCreateSandbox').dataset.source;syncSOPSandboxSelection()`);
  assert.equal(app.document.querySelector('#sopCreateSandbox').value, 'msb-1', 'valid template sandbox preserved (M1.3)');

  // New repo defaults to follow LOOP and saves empty preferredSandboxId.
  openDrawerFor(app, null);
  const form = app.document.querySelector('#repoDrawerForm');
  assert.equal(form.elements.preferredSandboxId.value, '');
  form.elements.repoUrl.value = 'git@git.example.org:team/repo.git';
  form.elements.repoUrl.dispatchEvent(new app.window.Event('input', {bubbles:true}));
  form.elements.webUrl.value = 'https://git.example.org/team/repo';
  app.router.post('/api/repositories', call => ({status:200, body:{...call.body, id:'repo-default-1'}}));
  await submitRepo(app, form);
  const call = app.router.calls.find(c => c.method === 'POST' && c.path === '/api/repositories');
  assert.ok(call);
  assert.equal(app.evaluate(`state.data.repositories.find(r=>r.id==='repo-default-1')?.preferredSandboxId||''`), '');
});

test('LOOP Microsandbox create/save/reopen and switch preserve other config (AC-01, AC-02)', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  let stored = baseWorkflow();
  app.router.put('/api/workflows', call => {
    const confirm = call.body.confirmShareSandbox;
    assert.equal(confirm, undefined);
    stored = {...call.body, revision: stored.revision + 1, updatedAt: '2026-12-30T00:00:00Z'};
    return {status:200, body:stored};
  });
  setWorkflow(app, stored);

  chooseOption(app.document.querySelector('#workflowSandbox'), 'msb-1');
  assert.equal(app.evaluate('state.workflow.sandboxProfileId'), 'msb-1');
  await app.evaluate('saveWorkflow()');
  assert.equal(stored.sandboxProfileId, 'msb-1');
  assert.equal(stored.name, '需求研发流程');
  assert.equal(stored.description, '原始描述');
  assert.equal(stored.owner, '张三');
  assert.deepEqual(stored.tags, ['研发', '后端']);

  // Reopen from stored server definition.
  setWorkflow(app, stored);
  const sel = app.document.querySelector('#workflowSandbox');
  assert.equal(sel.value, 'msb-1');
  assert.equal(sel.selectedOptions[0].textContent, '前端开发环境 · Microsandbox');
  assert.ok(stored.sandboxProfileId === 'msb-1' && stored.owner === '张三');
});

test('Repo preferred Microsandbox save/modify/clear/echo and LOOP independence (AC-03, AC-15)', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  let serverRepo = {id:'repo-1',projectId:'project-1',name:'atlas',provider:'ssh',gongfengProjectId:'',cloneUrl:'git@git.example.org:team/repo.git',webUrl:'https://git.example.org/team/repo',defaultBranch:'main'};
  let loopBox = {id:'wf-ind',name:'Loop Ind',projectId:'project-1',sandboxProfileId:'docker-1',revision:1,version:1,status:'draft',nodes:[],edges:[]};
  app.router.put('/api/repositories', call => {
    serverRepo = {...serverRepo, ...call.body, preferredSandboxId: call.body.preferredSandboxId || undefined};
    const out = {...serverRepo};
    if (!out.preferredSandboxId) delete out.preferredSandboxId;
    return {status:200, body:out};
  });
  app.router.post('/api/repositories', call => {
    serverRepo = {...serverRepo, ...call.body, id:'repo-1'};
    return {status:200, body:serverRepo};
  });
  app.router.put('/api/workflows', call => {
    loopBox = {...loopBox, ...call.body, revision: loopBox.revision + 1};
    return {status:200, body:loopBox};
  });
  app.evaluate(`state.data.workflows=[${JSON.stringify(loopBox)}];state.workflow=${JSON.stringify(loopBox)};renderWorkflowMeta();`);

  // Save Microsandbox preferred.
  let form = openDrawerFor(app, null);
  chooseOption(form.elements.preferredSandboxId, 'msb-1');
  await submitRepo(app, form);
  assert.equal(serverRepo.preferredSandboxId, 'msb-1');
  assert.equal(app.document.querySelector('#repoDrawer').classList.contains('open'), false);

  // Reopen echoes msb-1, then modify to shared msb.
  form = openDrawerFor(app, serverRepo);
  assert.equal(form.elements.preferredSandboxId.value, 'msb-1');
  chooseOption(form.elements.preferredSandboxId, 'msb-shared-b');
  await submitRepo(app, form);
  assert.equal(serverRepo.preferredSandboxId, 'msb-shared-b');
  assert.equal(loopBox.sandboxProfileId, 'docker-1', 'LOOP explicit binding unaffected');

  // Clear back to follow LOOP.
  form = openDrawerFor(app, serverRepo);
  assert.equal(form.elements.preferredSandboxId.value, 'msb-shared-b');
  chooseOption(form.elements.preferredSandboxId, '');
  await submitRepo(app, form);
  assert.equal(serverRepo.preferredSandboxId, undefined);
  form = openDrawerFor(app, serverRepo);
  assert.equal(form.elements.preferredSandboxId.value, '');
  assert.equal(form.elements.preferredSandboxId.selectedOptions[0].textContent, '跟随 LOOP 的设置');
  assert.equal(loopBox.sandboxProfileId, 'docker-1');
});

test('Microsandbox static hint is identical in both entries and triggers no runner/probe calls (AC-06)', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  app.router.put('/api/workflows', call => ({status:200, body:{...call.body, revision: (call.body.revision||1)+1}}));
  setWorkflow(app, baseWorkflow({sandboxProfileId:'msb-1'}));
  const lHint = app.document.querySelector('#workflowMicrosandboxHint');
  const lDef = app.document.querySelector('#workflowSandboxDefaultHint');
  assert.equal(lHint.hidden, false);
  assert.equal(lHint.textContent, MICRO_HINT);
  assert.equal(lDef.hidden, true);

  const form = openDrawerFor(app, {id:'r-hint',projectId:'project-1',preferredSandboxId:'msb-1',name:'r',repoUrl:'git@git.example.org:a/b.git'});
  const rHint = app.document.querySelector('#repoDrawerMicrosandboxHint');
  const rDef = app.document.querySelector('#repoDrawerDefaultSandboxHint');
  assert.equal(rHint.hidden, false);
  assert.equal(rHint.textContent, lHint.textContent);
  assert.doesNotMatch(rHint.textContent, /\d/);
  assert.equal(rDef.hidden, true);

  chooseOption(app.document.querySelector('#workflowSandbox'), 'docker-1');
  assert.equal(lHint.hidden, true);
  assert.equal(lDef.hidden, false);
  chooseOption(form.elements.preferredSandboxId, '');
  assert.equal(rHint.hidden, true);
  assert.equal(rDef.hidden, false);

  assert.equal(app.router.calls.some(c => c.path.includes('/api/runners') || /microsandbox|preflight|probe/.test(c.path) && c.path !== '/api/workflows'), false, 'no readiness/runner probe calls');
});

test('Workflow settings private share confirm dialog exact copy, cancel keeps draft, confirm shares atomically (AC-07, AC-08, AC-10 FE)', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  const wf = baseWorkflow({id:'wf-share',shared:true,sandboxProfileId:'msb-1'});
  setWorkflow(app, wf);
  let serverLoop = {...wf};
  let calls = 0;
  app.router.put('/api/workflows', call => {
    calls++;
    serverLoop = {...call.body, revision: (serverLoop.revision||1)+1};
    delete serverLoop.confirmShareSandbox;
    return {status:200, body:serverLoop};
  });
  // Modify name in settings form before saving.
  app.document.querySelector('#workflowName').value = '改名后的未保存流程';
  app.document.querySelector('#workflowName').dispatchEvent(new app.window.Event('input', {bubbles:true}));

  const pending = app.evaluate('saveWorkflow()').catch(e => e);
  await settle(4);
  assert.equal(app.document.querySelector('#confirmTitle').textContent, '确认共享沙箱');
  assert.equal(app.document.querySelector('#confirmMessage').textContent, '其他项目将可以使用该沙箱。');
  assert.equal(app.document.querySelector('#confirmOkBtn').textContent, '确认共享并保存');
  assert.equal(app.document.querySelector('#confirmCancelBtn').textContent, '取消');
  clickConfirm(app, false);
  const err = await pending;
  assert.equal(err?.cancelled, true, `expected cancelled error, got ${err?.message || err}`);
  assert.equal(calls, 0, 'cancel must not send PUT');
  assert.equal(app.evaluate('state.workflow.name'), '改名后的未保存流程');
  assert.equal(app.document.querySelector('#workflowName').value, '改名后的未保存流程');
  assert.equal(!!app.evaluate(`state.data.sandboxes.find(s=>s.id==='msb-1').shared`), false);

  const retry = app.evaluate('saveWorkflow()').catch(e => e);
  await settle(4);
  clickConfirm(app, true);
  const saved = await retry;
  assert.equal(saved?.shared, true);
  assert.equal(calls, 1);
  assert.equal(app.evaluate(`state.data.sandboxes.find(s=>s.id==='msb-1').shared`), true, 'local sandbox cache synced to shared');
  assert.equal(app.evaluate(`'confirmShareSandbox' in state.workflow`), false);
  assert.equal(serverLoop.name, '改名后的未保存流程');
});

test('Three share trigger scenarios prompt dialog; toggleShare cancel sends no PUT; unshare LOOP leaves sandbox shared (AC-07, AC-08, AC-11)', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  let shared = false;
  const full = () => ({...baseWorkflow({id:'wf-toggle',shared,sandboxProfileId:'msb-1'})});
  app.router.get('/api/workflows/wf-toggle', () => ({...full()}));
  let puts = [];
  app.router.put('/api/workflows', call => {
    puts.push(call.body);
    shared = !!call.body.shared;
    const saved = {...call.body, revision: (call.body.revision||1)+1};
    delete saved.confirmShareSandbox;
    return {status:200, body:saved};
  });
  app.evaluate(`state.data.workflows=[${JSON.stringify(full())}];state.workflow=null;renderSOPCatalog()`);

  // Scenario 2: private LOOP -> shared via toggleShare. Cancel sandbox modal: no PUT.
  const t1 = app.evaluate(`toggleShare('workflow','wf-toggle')`);
  await settle(4);
  assert.equal(app.document.querySelector('#confirmTitle').textContent, '共享 LOOP');
  clickConfirm(app, true);
  await settle(4);
  assert.equal(app.document.querySelector('#confirmTitle').textContent, '确认共享沙箱');
  clickConfirm(app, false);
  await t1;
  assert.equal(puts.length, 0);
  assert.equal(shared, false);

  // Confirm both → succeeds and shares sandbox locally.
  const t2 = app.evaluate(`toggleShare('workflow','wf-toggle')`);
  await settle(4); clickConfirm(app, true); await settle(4); clickConfirm(app, true);
  await t2;
  assert.equal(puts.length, 1);
  assert.equal(puts[0].shared, true);
  assert.equal(puts[0].confirmShareSandbox, true);
  assert.equal(app.evaluate(`state.data.sandboxes.find(s=>s.id==='msb-1').shared`), true);
  assert.equal(shared, true);

  // AC-11: LOOP unshare → no sandbox share dialog, sandbox remains shared.
  const t3 = app.evaluate(`toggleShare('workflow','wf-toggle',false)`);
  await settle(4);
  assert.equal(app.document.querySelector('#confirmTitle').textContent, '撤回共享 LOOP');
  clickConfirm(app, true);
  await t3;
  assert.equal(puts.length, 2);
  assert.equal(puts[1].shared, false);
  assert.equal(puts[1].confirmShareSandbox, undefined);
  assert.equal(app.evaluate(`state.data.sandboxes.find(s=>s.id==='msb-1').shared`), true);

  // Scenario 3: already shared LOOP switches to another private sandbox via settings save.
  app.evaluate(`state.data.sandboxes.find(s=>s.id==='msb-2').shared=false;`);
  setWorkflow(app, baseWorkflow({id:'wf-shared-switch',shared:true,sandboxProfileId:'msb-2'}));
  let confirmSeen = false;
  app.router.put('/api/workflows', call => {
    if (call.body.sandboxProfileId === 'msb-2' && !call.body.confirmShareSandbox) return {status:400, body:{error:'need confirm', code:'sandbox-share-confirmation-required'}};
    return {status:200, body:{...call.body, revision:2}};
  });
  const p3 = app.evaluate('saveWorkflow()').catch(e => e);
  await settle(4);
  if (app.document.querySelector('#confirmTitle').textContent === '确认共享沙箱') confirmSeen = true;
  clickConfirm(app, true);
  const s3 = await p3;
  assert.ok(confirmSeen, 'private sandbox switch prompts share confirm');
  assert.equal(s3?.sandboxProfileId, 'msb-2');
});

test('Server sandbox-share-confirmation-required triggers confirm retry once; 403 forbidden shows exact message', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  // Sandbox appears shared locally (stale cache), server says private -> code sandbox-share-confirmation-required.
  app.evaluate(`state.data.sandboxes.find(s=>s.id==='msb-1').shared=true;`);
  setWorkflow(app, baseWorkflow({shared:true,sandboxProfileId:'msb-1'}));
  let attempts = 0;
  app.router.put('/api/workflows', call => {
    attempts++;
    if (!call.body.confirmShareSandbox) return {status:400, body:{error:'private', code:'sandbox-share-confirmation-required'}};
    const out = {...call.body, revision:2};
    return {status:200, body:out};
  });
  const p = app.evaluate('saveWorkflow()').catch(e => e);
  await settle(4);
  assert.equal(app.document.querySelector('#confirmTitle').textContent, '确认共享沙箱');
  clickConfirm(app, true);
  const saved = await p;
  assert.equal(saved?.sandboxProfileId, 'msb-1');
  assert.equal(attempts, 2);

  // 403 share-forbidden text surfaces verbatim.
  app.evaluate(`state.data.sandboxes.find(s=>s.id==='msb-2').shared=false;`);
  setWorkflow(app, baseWorkflow({id:'wf-403',shared:true,sandboxProfileId:'msb-2'}));
  app.router.put('/api/workflows', () => ({status:403, body:{error:SHARE_FORBIDDEN_MSG, code:'sandbox-share-forbidden'}}));
  const p403 = app.evaluate('saveWorkflow()').catch(e => e);
  await settle(4);
  clickConfirm(app, true);
  await p403;
  assert.ok(toasts(app).some(t => t.includes(SHARE_FORBIDDEN_MSG)), 'toast must contain exact share-forbidden message');
});

test('Stale LOOP reference renders disabled original ID and blocks save until repaired (AC-13, AC-17)', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  // docker-9 became invisible (unshared by another project).
  setWorkflow(app, baseWorkflow({sandboxProfileId:'docker-gone-99'}));
  const sel = app.document.querySelector('#workflowSandbox');
  const opt = [...sel.options].find(o => o.value === 'docker-gone-99');
  assert.ok(opt, 'unavailable option rendered');
  assert.equal(opt.disabled, true);
  assert.equal(opt.textContent, '已不可用 · docker-gone-99');
  assert.equal(sel.value, 'docker-gone-99');
  assert.equal(app.evaluate('state.workflow.sandboxProfileId'), 'docker-gone-99');

  app.document.querySelector('#workflowName').value = '只改名字';
  app.document.querySelector('#workflowName').dispatchEvent(new app.window.Event('input', {bubbles:true}));
  app.router.get('/api/sandboxes?projectId=project-1', SANDBOXES.filter(s => s.projectId === 'project-1' || s.shared));
  await app.evaluate('saveWorkflow().catch(e=>e)');
  assert.equal(app.router.calls.some(c => c.method === 'PUT' && c.path === '/api/workflows'), false, 'frontend blocks stale save');
  assert.equal(sel.value, 'docker-gone-99', 'stale selection still selected, not silently replaced');
  assert.equal(app.evaluate('state.workflow.sandboxProfileId'), 'docker-gone-99');

  // Repair by choosing Agent choice → saves fine.
  app.router.put('/api/workflows', call => ({status:200, body:{...call.body, revision:2}}));
  chooseOption(sel, ' ');
  await app.evaluate('saveWorkflow()');
  assert.equal(app.evaluate('state.workflow.autoSelectSandbox'), true);
  assert.equal(app.evaluate('state.workflow.sandboxProfileId'), '');
});

test('Stale repo reference renders disabled original ID, blocks save and preserves inputs (AC-13, AC-14)', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  const repo = {id:'repo-stale',projectId:'project-1',name:'old-name',repoUrl:'git@git.example.org:team/r.git',cloneUrl:'git@git.example.org:team/r.git',webUrl:'https://git.example.org/team/r',preferredSandboxId:'repo-box-gone'};
  const form = openDrawerFor(app, repo);
  const sel = form.elements.preferredSandboxId;
  assert.equal(sel.value, 'repo-box-gone');
  const opt = [...sel.options].find(o => o.value === 'repo-box-gone');
  assert.ok(opt?.disabled);
  assert.equal(opt.textContent, '已不可用 · repo-box-gone');

  form.elements.name.value = '用户刚输入的名字';
  await submitRepo(app, form);
  assert.equal(app.router.calls.some(c => (c.method === 'PUT' || c.method === 'POST') && c.path === '/api/repositories'), false);
  assert.equal(app.document.querySelector('#repoDrawer').classList.contains('open'), true);
  assert.equal(form.elements.name.value, '用户刚输入的名字');
  assert.equal(sel.value, 'repo-box-gone');

  // Repair with follow LOOP → saves.
  app.router.put('/api/repositories', call => {
    const body = {...call.body, id:'repo-stale'};
    if (!body.preferredSandboxId) delete body.preferredSandboxId;
    return {status:200, body};
  });
  chooseOption(sel, '');
  await submitRepo(app, form);
  assert.equal(app.router.calls.some(c => c.method === 'PUT' && c.path === '/api/repositories'), true);
});

test('Concurrent invalidation during LOOP edit: server rejects with code, UI keeps draft and refreshes options (AC-14)', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  const wf = baseWorkflow({sandboxProfileId:'msb-1'});
  setWorkflow(app, wf);
  let failOnce = true;
  app.router.get('/api/sandboxes?projectId=project-1', () => SANDBOXES.filter(s => s.id !== 'msb-1' && (s.projectId === 'project-1' || s.shared)));
  app.router.put('/api/workflows', call => {
    if (failOnce) return {status:400, body:{error:'沙箱不属于当前项目且尚未共享', code:'sandbox-reference-unavailable'}};
    return {status:200, body:{...call.body, revision:2}};
  });

  app.document.querySelector('#workflowDescription').value = '并发期间输入的描述';
  app.document.querySelector('#workflowDescription').dispatchEvent(new app.window.Event('input', {bubbles:true}));
  const err = await app.evaluate('saveWorkflow().catch(e=>e)');
  assert.equal(err?.code, 'sandbox-reference-unavailable');
  assert.equal(app.evaluate('state.workflow.description'), '并发期间输入的描述', 'unsaved state.workflow draft not overwritten');
  assert.equal(app.document.querySelector('#workflowDescription').value, '并发期间输入的描述', 'form input retained');
  const sel = app.document.querySelector('#workflowSandbox');
  const disabled = [...sel.options].find(o => o.value === 'msb-1');
  assert.ok(disabled?.disabled, 'refreshed options mark msb-1 as disabled');
  assert.equal(disabled.textContent, '已不可用 · msb-1');
  assert.equal(sel.value, 'msb-1');
  assert.ok(toasts(app).some(t => /不可用|重新选择/.test(t)));

  // Repair with a still-valid sandbox and retry succeeds.
  failOnce = false;
  chooseOption(sel, 'docker-1');
  await app.evaluate('saveWorkflow()');
  assert.equal(app.evaluate('state.workflow.sandboxProfileId'), 'docker-1');
  assert.equal(app.evaluate('state.workflow.description'), '并发期间输入的描述');
});

test('Concurrent invalidation during repo drawer edit: keeps all form inputs and refreshes dropdown (AC-14)', async t => {
  const app = await loadApp(); t.after(app.close);
  seed(app);
  const repo = {id:'repo-conc',projectId:'project-1',name:'原名',repoUrl:'git@git.example.org:team/c.git',cloneUrl:'git@git.example.org:team/c.git',webUrl:'https://git.example.org/team/c',preferredSandboxId:'msb-1'};
  const form = openDrawerFor(app, repo);
  let failOnce = true;
  app.router.get('/api/sandboxes?projectId=project-1', () => SANDBOXES.filter(s => s.id !== 'msb-1' && (s.projectId === 'project-1' || s.shared)));
  app.router.put('/api/repositories', call => {
    if (failOnce) return {status:400, body:{error:'失效', code:'sandbox-reference-unavailable'}};
    const body = {...call.body, id:'repo-conc'};
    if (!body.preferredSandboxId) delete body.preferredSandboxId;
    return {status:200, body};
  });

  form.elements.name.value = '并发修改的仓库名';
  form.elements.defaultBranch.value = 'release/fr02';
  await submitRepo(app, form);

  assert.equal(failOnce, true);
  assert.equal(app.document.querySelector('#repoDrawer').classList.contains('open'), true, 'drawer stays open');
  assert.equal(form.elements.name.value, '并发修改的仓库名', 'repo name input preserved');
  assert.equal(form.elements.defaultBranch.value, 'release/fr02', 'branch input preserved');
  const sel = form.elements.preferredSandboxId;
  assert.equal(sel.value, 'msb-1');
  assert.equal([...sel.options].find(o => o.value === 'msb-1')?.disabled, true);
  assert.ok(toasts(app).some(t => /不可用|重新选择/.test(t)));

  // Choose follow LOOP and save again → succeeds.
  failOnce = false;
  chooseOption(sel, '');
  await submitRepo(app, form);
  assert.equal(app.document.querySelector('#repoDrawer').classList.contains('open'), false);
});

test('Docker and native drivers share confirm and stale rules uniformly; English mode labels have no Chinese suffix residue (AC-17, NFR-004)', async t => {
  const app = await loadApp({lang:'en'}); t.after(app.close);
  seed(app);
  setWorkflow(app, baseWorkflow({sandboxProfileId:'docker-1'}));
  const sel = app.document.querySelector('#workflowSandbox');
  assert.equal([...sel.options].find(o=>o.value==='docker-1')?.textContent, 'Java 开发环境 · Docker');
  assert.equal([...sel.options].find(o=>o.value==='msb-shared-b')?.textContent, '外部共享微虚机 · Microsandbox · Shared');
  assert.equal([...sel.options].find(o=>o.value==='native-1')?.textContent, '轻量执行环境 · Lightweight system isolation');

  // Native private sandbox + shared LOOP needs share confirm; cancel aborts cleanly.
  app.evaluate(`state.data.sandboxes.find(s=>s.id==='native-1').shared=false;`);
  setWorkflow(app, baseWorkflow({shared:true,sandboxProfileId:'native-1'}));
  const p = app.evaluate('saveWorkflow()').catch(e => e);
  await settle(4);
  assert.equal(app.document.querySelector('#confirmTitle').textContent, 'Confirm sandbox sharing');
  assert.equal(app.document.querySelector('#confirmMessage').textContent, 'Other projects will be able to use this sandbox.');
  assert.equal(app.document.querySelector('#confirmOkBtn').textContent, 'Share sandbox and save');
  assert.equal(app.document.querySelector('#confirmCancelBtn').textContent, 'Cancel');
  clickConfirm(app, false);
  const err = await p;
  assert.equal(err?.cancelled, true);
  assert.equal(app.router.calls.some(c => c.path === '/api/workflows' && c.method === 'PUT'), false);
});
