import test from 'node:test';
import assert from 'node:assert/strict';
import { loadApp, settle } from '../lib/load-app.mjs';

// R6-M-1: the first SSE frame serializes admission events as events:null when
// the run carries none of the pass-through set; merging must never let that
// null overwrite the REST payload's queue/launch-failure/rebind events.
test('live SSE frames with events:null keep the REST admission events', async t => {
  const app = await loadApp();
  t.after(app.close);
  const merged = app.evaluate(`(() => {
    state.activeRun = {id:'msb-queued', status:'queued', nodes:{}, events:[
      {id:'e-queued', type:'run.queued', message:'等待兼容机器容量（Microsandbox 就绪机器名额已满）', timestamp:'2026-12-27T00:00:00Z'},
    ]};
    const run = mergeLiveRun('msb-queued', {id:'msb-queued', status:'queued', events:null, nodes:{}}, {});
    return {
      events: run.events,
      callout: queuedRunCalloutHTML(run),
    };
  })()`);
  assert.equal(merged.events.length, 1);
  assert.equal(merged.events[0].type, 'run.queued');
  assert.match(merged.callout, /等待兼容机器容量（Microsandbox 就绪机器名额已满）<\/p>/);
});

// R6-M-3: a run.launch_failed left behind by a rebind must not suppress the
// real terminal run.failed reason once the run failed later on another machine.
test('a stale launch-failure banner yields to the later terminal failure', async t => {
  const app = await loadApp();
  t.after(app.close);
  const evaluation = app.evaluate(`(() => {
    const events = [
      {id:'e-launch', type:'run.launch_failed', code:'sandbox_not_ready',
       message:'执行机器 A Microsandbox 启动前复检未通过：KVM 不可用。请修复后重试', timestamp:'2026-12-27T00:00:00Z'},
      {id:'e-failed', type:'run.failed',
       message:'节点执行异常：script exit 1 on machine B', timestamp:'2026-12-27T00:05:00Z'},
    ];
    const run = {id:'msb-rebound', status:'failed', nodes:{n1:{status:'failed', attempt:1, error:'script exit 1 on machine B'}}, events};
    return {
      banner: runLaunchFailureCalloutHTML(run),
      latest: runLatestEvent(events, 'run.failed')?.id,
    };
  })()`);
  assert.equal(evaluation.banner, '');
  assert.equal(evaluation.latest, 'e-failed');
  // A launch failure at/after the terminal failure still renders its banner.
  const fresh = app.evaluate(`runLaunchFailureCalloutHTML({id:'msb-pinned', status:'failed', nodes:{}, events:[
    {id:'e-failed-2', type:'run.failed', message:'排队任务已失败', timestamp:'2026-12-27T00:05:00Z'},
    {id:'e-launch-2', type:'run.launch_failed', code:'sandbox_resources_exhausted',
     message:'执行机器 B：物理资源不足，已直接停止', timestamp:'2026-12-27T00:05:01Z'},
  ]})`);
  assert.match(fresh, /launch-failed-callout/);
  assert.match(fresh, /宿主机物理资源不足/);
});

// R6-M-2: a pinned Microsandbox queue run that failed while unreachable keeps
// every node pending and only carries run.failed — the detail page must show
// the failure reason instead of nothing.
test('a pinned queue failure without failed nodes shows its run.failed reason', async t => {
  const app = await loadApp();
  t.after(app.close);
  const flow = app.evaluate('structuredClone(state.data.workflows[0])');
  flow.nodes = [{id: 'n1', type: 'script', name: 'Build'}];
  flow.edges = [];
  const run = {
    id: 'msb-pinned-fail', status: 'failed', kind: 'sop', workflowId: flow.id,
    createdAt: '2026-12-27T00:00:00Z', updatedAt: '2026-12-27T00:03:00Z',
    queueEnteredAt: '2026-12-27T00:00:30Z',
    workflowSnapshot: flow,
    executionContext: {projectId: 'project-1', executionMode: 'runner', executionPinned: true},
    events: [{id: 'e-failed-3', type: 'run.failed',
      message: '执行机器 pinned-msb-offline 已离线超过 2 分钟，排队任务已失败；机器恢复在线后请重新启动',
      timestamp: '2026-12-27T00:03:00Z'}],
    nodes: {n1: {status: 'pending', attempt: 0}},
  };
  app.router.get('/api/runs/msb-pinned-fail', run);
  app.evaluate(`state.data.runs=[${JSON.stringify(run)}];state.selectedRun='msb-pinned-fail';state.activeRun=state.data.runs[0]`);
  app.evaluate(`switchView('runs');showRunDetail('msb-pinned-fail')`);
  await settle(6);
  app.evaluate('renderRunDetail(state.activeRun)');
  const detail = app.document.querySelector('#runDetail');
  const callouts = [...detail.querySelectorAll('.run-detail-header ~ .approval-callout')];
  const failureCallout = callouts.find(node => node.textContent.includes('已离线超过 2 分钟'));
  assert.ok(failureCallout, 'run.failed reason must render as a failure callout');
  assert.match(failureCallout.textContent, /排队等待执行机器失败/);
  assert.match(failureCallout.textContent, /机器恢复在线后请重新启动/);
  assert.equal(detail.querySelector('.launch-failed-callout'), null);
});

// R6-M-7 / R6-L-2: offline or checking machines must not show the historical
// ready badge, and the not-ready summary itself expands the check list.
test('machine cards stop showing ready while offline or checking and expand from the summary', async t => {
  const app = await loadApp();
  t.after(app.close);
  const report = {checkedAt: '2026-12-27T00:00:00Z', checks: [
    {key: 'kvm', status: 'passed'},
    {key: 'docker', status: 'passed'},
    {key: 'runtime', status: 'passed'},
  ]};
  const cases = app.evaluate(`(() => {
    const base = {id:'r1', name:'r1', runnerVersion:'0.14.0', microsandboxReadiness:${JSON.stringify(report)}, microsandboxProblems:0};
    const html = r => {
      const host = document.createElement('div');
      host.innerHTML = runnerMicrosandboxHTML(r);
      return {
        cls: host.querySelector('.runner-msb').className,
        badges: [...host.querySelectorAll('.runner-msb-head .hui-badge-label')].map(b => b.textContent),
        summary: host.querySelector('.msb-checks > summary')?.textContent || '',
      };
    };
    return {
      offlineReady: html({...base, status:'offline', microsandboxState:'ready'}),
      checkingReady: html({...base, status:'online', microsandboxState:'ready', microsandboxChecking:true}),
      ready: html({...base, status:'online', microsandboxState:'ready'}),
      notReady: html({...base, status:'online', microsandboxState:'not_ready', microsandboxProblems:3,
        microsandboxReadiness:{...${JSON.stringify(report)}, checks:[{key:'kvm', status:'failed', reason:'KVM 不可用', fix:'启用虚拟化'}]}}),
    };
  })()`);
  assert.equal(cases.ready.cls.includes('is-ready'), true);
  assert.deepEqual([...cases.ready.badges], ['已就绪']);
  assert.equal(cases.offlineReady.cls.includes('is-ready'), false);
  assert.ok(cases.offlineReady.badges.includes('机器离线'));
  assert.ok(!cases.offlineReady.badges.includes('已就绪'));
  assert.equal(cases.checkingReady.cls.includes('is-ready'), false);
  assert.ok(!cases.checkingReady.badges.includes('已就绪'));
  assert.equal(cases.checkingReady.badges.filter(label => label === '检测中').length, 1);
  assert.equal(cases.notReady.summary, 'Microsandbox 未就绪 · 3 项问题');
});
