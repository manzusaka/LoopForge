import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { loadApp, settle, WEB_ROOT } from '../lib/load-app.mjs';

const passCheck = () => ({ status: 'pass', code: 'ok', reason: 'ok' });
function readyMsb(overrides = {}) {
  return {
    state: 'ready', online: true, ready: true, supported: true, legacy: false,
    os: 'linux', arch: 'x86_64', runnerVersion: '0.14.0', msbVersion: '0.8.7',
    probedAt: '2026-12-29T06:30:12Z',
    checks: { kvm: passCheck(), runtime: passCheck(), dockerBuild: passCheck(), runnerVersion: passCheck() },
    reasonCode: 'ok', reason: '四项检查全部通过', contribution: 0,
    ...overrides,
  };
}

function cardFor(doc, id) {
  return doc.querySelector(`#runnersList .runner-card[data-runner-id="${id}"]`);
}

async function openPage({ lang = 'zh', runners = [], platformMsb, mode = 'auto', autoAssign, extraDefaults = {} } = {}) {
  const app = await loadApp({ lang });
  app.router.get('/api/runners?projectId=p1', runners);
  app.router.get('/api/runners?mine=1', runners);
  app.router.get('/api/runners/default?projectId=p1', {
    minRunnerVersion: '0.8.0', minMicrosandboxRunnerVersion: '0.14.0', minMicrosandboxMsbVersion: '0.8.7',
    projectRunnerMode: mode,
    platformRunner: { name: '平台执行机器（云端）', status: 'online', runLimit: 10, canEditLimit: true, load: { runningRuns: 0, occupiedRuns: 0 }, msb: platformMsb },
    microsandboxAutoAssign: autoAssign ?? { enabled: mode === 'auto', readyCount: 2, personalSharedCount: 1, platformContribution: 1 },
    ...extraDefaults,
  });
  app.evaluate(`
    state.currentUser={id:1,loginName:'owner'};
    state.data.users=[{id:1,loginName:'owner'}];
    state.data.projects=[{id:'p1',name:'P1',ownerId:1,members:[{userId:1,role:'maintainer'}]}];
    state.projectFilter='p1';
    document.querySelector('#runnersView').classList.add('active');
  `);
  await app.evaluate('refreshRunners(true)');
  await settle(8);
  return app;
}

test('AC-01/AC-11 compact line positions, tones and four checks', async (t) => {
  const runners = [
    { id: 'r-ready', name: 'good', ownerUserId: 1, status: 'online', os: 'linux', arch: 'amd64', runnerVersion: '0.14.0', load: { runningRuns: 0, occupiedRuns: 0 }, msb: readyMsb() },
    { id: 'r-shared', name: 'shared', ownerUserId: 2, status: 'online', os: 'linux', arch: 'arm64', runnerVersion: '0.14.0', load: { runningRuns: 0, occupiedRuns: 0 }, msb: readyMsb({ arch: 'arm64' }) },
    {
      id: 'r-missing', name: 'missing', ownerUserId: 1, status: 'online', os: 'linux', arch: 'amd64', runnerVersion: '0.14.0',
      msb: readyMsb({
        state: 'not_ready', ready: false, msbVersion: '', reasonCode: 'msb_missing', reason: '缺 msb',
        checks: {
          kvm: { status: 'unknown', code: 'kvm_doctor_unconfirmed', reason: '未确认' },
          runtime: { status: 'fail', code: 'msb_missing', reason: '未找到 msb' },
          dockerBuild: passCheck(), runnerVersion: passCheck(),
        },
      }),
    },
    { id: 'r-mac', name: 'mac', ownerUserId: 1, status: 'online', os: 'darwin', arch: 'arm64', runnerVersion: '0.14.0', msb: readyMsb({ state: 'unsupported', ready: false, supported: false, os: 'darwin', reason: '仅支持 Linux', reasonCode: 'unsupported_os' }) },
  ];
  const platformMsb = readyMsb({ contribution: 1, reason: '范围内在线平台节点已满足全部四项' });
  const app = await openPage({ runners, platformMsb });
  t.after(app.close);
  const { document } = app;

  const goodCard = cardFor(document, 'r-ready');
  const line = goodCard.querySelector('.runner-msb-line');
  assert.equal(goodCard.querySelector('.runner-card-title small').nextElementSibling, line);
  assert.equal(line.nextElementSibling.classList.contains('runner-load'), true);
  assert.equal(line.dataset.tone, 'success');
  assert.equal(line.dataset.msbState, 'ready');
  assert.match(line.textContent, /Linux KVM/);
  assert.match(line.textContent, /msb 0\.8\.7/);
  assert.match(line.textContent, /Docker 构建/);
  assert.doesNotMatch(line.textContent, /需 Runner/);

  const sharedCard = cardFor(document, 'r-shared');
  assert.equal(sharedCard.querySelector('.runner-card-title small').nextElementSibling.classList.contains('runner-msb-line'), true);

  const missingLine = cardFor(document, 'r-missing').querySelector('.runner-msb-line');
  assert.equal(missingLine.dataset.tone, 'warn');
  const failSeg = missingLine.querySelector('.runner-msb-item[data-state="fail"]');
  assert.match(failSeg.textContent, /缺 msb/);
  for (const unk of missingLine.querySelectorAll('.runner-msb-item[data-state="unknown"]')) {
    assert.doesNotMatch(unk.textContent, /缺|未安装/);
  }

  const macLine = cardFor(document, 'r-mac').querySelector('.runner-msb-line');
  assert.equal(macLine.dataset.tone, 'neutral');
  assert.match(macLine.textContent, /不支持 · 仅限 Linux KVM/);
  assert.doesNotMatch(macLine.textContent, /缺|需 Runner/);

  const platLine = document.querySelector('.runner-platform-card .runner-msb-line');
  const nameEl = document.querySelector('.runner-platform-card .runner-card-name');
  assert.equal(nameEl.nextElementSibling, platLine);
  assert.equal(platLine.nextElementSibling.classList.contains('runner-load'), true);
  assert.equal(platLine.dataset.msbState, 'ready');
});

test('AC-08 legacy vs qualified no result vs unsupported, upgrade permission and no manual recheck', async (t) => {
  const runners = [
    { id: 'r-old', name: 'old', ownerUserId: 1, status: 'online', os: 'linux', arch: 'amd64', runnerVersion: '0.13.8',
      msb: { state: 'not_ready', online: true, ready: false, supported: true, legacy: true, runnerVersion: '0.13.8', reasonCode: 'legacy_runner_no_report',
        checks: { kvm: { status: 'unknown', code: 'unknown' }, runtime: { status: 'unknown', code: 'unknown' }, dockerBuild: { status: 'unknown', code: 'unknown' }, runnerVersion: { status: 'fail', code: 'runner_version_low' } } } },
    { id: 'r-nores', name: 'nores', ownerUserId: 2, status: 'online', os: 'linux', arch: 'amd64', runnerVersion: '0.14.0',
      msb: { state: 'not_ready', online: true, ready: false, supported: true, legacy: false, runnerVersion: '0.14.0', reasonCode: 'no_valid_result', reason: '尚未收到有效 Microsandbox 探测结果',
        checks: { kvm: { status: 'unknown', code: 'unknown' }, runtime: { status: 'unknown', code: 'unknown' }, dockerBuild: { status: 'unknown', code: 'unknown' }, runnerVersion: passCheck() } } },
    { id: 'r-win', name: 'win', ownerUserId: 1, status: 'online', os: 'windows', arch: 'amd64', runnerVersion: '0.13.8',
      msb: { state: 'unsupported', online: true, ready: false, supported: false, os: 'windows', reason: '仅支持 Linux', checks: {} } },
  ];
  const app = await openPage({ runners });
  t.after(app.close);
  const { document } = app;
  const oldCard = cardFor(document, 'r-old');
  const oldLine = oldCard.querySelector('.runner-msb-line');
  assert.equal(oldLine.dataset.tone, 'warn');
  assert.equal(oldLine.querySelectorAll('.runner-msb-item[data-state="unknown"]').length, 3);
  assert.match(oldLine.textContent, /需 Runner ≥ 0\.14\.0/);
  assert.ok(oldCard.querySelector('[data-runner-check-update="r-old"]'), 'owner keeps check update button');
  assert.match(oldLine.title, /检查更新/);

  // Non-owner hover via pure function (no upgrade permission -> contact owner).
  const nonOwnerHTML = app.evaluate(`microsandboxReadinessLineHTML(${JSON.stringify(runners[0].msb)}, {canManageUpgrade:false, minRunnerVersion:'0.14.0'})`);
  assert.match(nonOwnerHTML, /请联系机器所有者/);
  assert.doesNotMatch(nonOwnerHTML, /data-runner-check-update/);
  assert.equal(document.querySelector('[data-runner-check-update="r-nores"]'), null, 'non-owner has no update button');
  assert.equal(document.querySelector('[data-runner-check-update="r-old"]') === null, false);

  // Clicking check update must not itself mark runner ready before a new probe arrives.
  oldCard.querySelector('[data-runner-check-update="r-old"]').click();
  await settle(3);
  assert.equal(cardFor(document, 'r-old').querySelector('.runner-msb-line').dataset.msbState, 'not_ready');

  const noResLine = cardFor(document, 'r-nores').querySelector('.runner-msb-line');
  assert.equal(noResLine.dataset.msbState, 'not_ready');
  assert.doesNotMatch(noResLine.textContent, /需 Runner/);
  assert.match(noResLine.title, /尚未收到有效/);

  const winLine = cardFor(document, 'r-win').querySelector('.runner-msb-line');
  assert.equal(winLine.dataset.tone, 'neutral');
  assert.doesNotMatch(winLine.textContent, /需 Runner/);

  const buttonsText = [...document.querySelectorAll('#runnersView button')].map(b => b.textContent).join('|');
  assert.doesNotMatch(buttonsText, /重新检测|立即检测/);
  assert.equal(document.querySelector('[data-msb-recheck]'), null);
});

test('AC-10 same-name machines bind by id, full load included, auto summary only in auto mode', async (t) => {
  const failDocker = readyMsb({
    state: 'not_ready', ready: false, reasonCode: 'docker_daemon_stopped',
    checks: { kvm: passCheck(), runtime: passCheck(), dockerBuild: { status: 'fail', code: 'docker_daemon_stopped' }, runnerVersion: passCheck() },
  });
  const runners = [
    { id: 'same-1', name: 'identical', ownerUserId: 1, status: 'online', os: 'linux', arch: 'amd64', runnerVersion: '0.14.0', runLimit: 1, load: { runningRuns: 1, occupiedRuns: 1, queuedRuns: 2 }, msb: readyMsb() },
    { id: 'same-2', name: 'identical', ownerUserId: 1, status: 'online', os: 'linux', arch: 'amd64', runnerVersion: '0.14.0', msb: failDocker },
  ];
  const app = await openPage({ runners, autoAssign: { enabled: true, readyCount: 3, personalSharedCount: 2, platformContribution: 1 } });
  t.after(app.close);
  const { document } = app;
  const cards = [...document.querySelectorAll('#runnersList .runner-card')];
  assert.equal(cards.length, 2);
  const lines = cards.map(c => c.querySelector('.runner-msb-line'));
  assert.deepEqual(lines.map(l => l.dataset.msbState).sort(), ['not_ready', 'ready']);
  const readyLine = lines.find(l => l.dataset.msbState === 'ready');
  assert.match(readyLine.textContent, /已就绪/);
  assert.equal(readyLine.dataset.tone, 'success');
  assert.match(document.querySelector('#runnerPoolStatus').textContent, /3 台 Microsandbox 就绪/);

  // Switch project mode off auto -> no Microsandbox summary appended.
  app.router.get('/api/runners/default?projectId=p1', {
    minRunnerVersion: '0.8.0', minMicrosandboxRunnerVersion: '0.14.0', projectRunnerMode: 'platform',
    platformRunner: { name: '平台执行机器（云端）', status: 'online', runLimit: 10, load: { runningRuns: 0, occupiedRuns: 0 } },
    microsandboxAutoAssign: { enabled: false, readyCount: 0, personalSharedCount: 0, platformContribution: 0 },
  });
  await app.evaluate('refreshRunners(true)');
  await settle(6);
  assert.doesNotMatch(document.querySelector('#runnerPoolStatus').textContent, /Microsandbox 就绪/);
});

test('AC-07 offline retains history and AC-11 hover redaction, timer and CSS tokens', async (t) => {
  const off = readyMsb({
    state: 'offline', online: false, ready: false,
    checks: { kvm: passCheck(), runtime: { status: 'fail', code: 'msb_missing' }, dockerBuild: passCheck(), runnerVersion: passCheck() },
  });
  off.reason = '上次失败路径 /home/alice/secret 与 MSB_HOME=/root/.microsandbox token=afr_123456789 abc ghp_9876543210';
  const dirtyReady = readyMsb({ state: 'not_ready', ready: false, reason: '失败 /Users/bob/x MSB_HOME=/root token=afr_zzzzzzzzzz /dev/kvm/../../etc/passwd' });
  const runners = [
    { id: 'r-off', name: 'off', ownerUserId: 1, status: 'offline', os: 'linux', arch: 'amd64', runnerVersion: '0.14.0', msb: off },
    { id: 'r-dirty', name: 'dirty', ownerUserId: 1, status: 'online', os: 'linux', arch: 'amd64', runnerVersion: '0.14.0', msb: dirtyReady },
  ];
  const app = await openPage({ runners });
  t.after(app.close);
  const { document } = app;
  const offLine = cardFor(document, 'r-off').querySelector('.runner-msb-line');
  assert.equal(offLine.dataset.msbState, 'offline');
  assert.match(offLine.textContent, /离线/);
  assert.equal(offLine.querySelectorAll('.runner-msb-item[data-state="fail"]').length, 1, 'historical failure retained');
  for (const line of [offLine, cardFor(document, 'r-dirty').querySelector('.runner-msb-line')]) {
    for (const bad of ['/home/', '/Users/', '/root/', 'MSB_HOME', 'afr_', 'ghp_', '/etc', '/passwd']) {
      assert.ok(!line.title.includes(bad), `title leaked ${bad}: ${line.title}`);
      assert.ok(!line.outerHTML.includes(bad), `HTML leaked ${bad}`);
    }
  }

  const src = await readFile(`${WEB_ROOT}/app/runners.js`, 'utf8');
  assert.match(src, /\},\s*15000\);/);
  const css = await readFile(`${WEB_ROOT}/product-v4.css`, 'utf8');
  for (const token of ['--hui-success', '--hui-warn', '--hui-error', '--hui-muted']) {
    assert.ok(css.includes(token), `CSS missing ${token}`);
  }
  assert.match(css, /\.runner-msb-line/);
});

test('review Q7: msb version unparseable maps to neutral unknown segment, not red runtime error', async (t) => {
  const msb = readyMsb({ state: 'not_ready', ready: false, msbVersion: '', reasonCode: 'msb_version_unparseable' });
  msb.checks.runtime = { status: 'fail', code: 'msb_version_unparseable', reason: '版本无法解析' };
  const app = await loadApp({ lang: 'zh' });
  t.after(app.close);
  const html = app.evaluate(`microsandboxReadinessLineHTML(${JSON.stringify(msb)}, {minRunnerVersion:'0.14.0'})`);
  app.document.body.innerHTML = html;
  const items = [...app.document.querySelectorAll('.runner-msb-item')];
  const target = items.find(el => el.textContent.includes('msb'));
  assert.ok(target, html);
  assert.equal(target.dataset.state, 'unknown');
  assert.doesNotMatch(target.textContent, /运行时异常/);
});
