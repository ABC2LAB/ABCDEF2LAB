const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { test } = require('node:test');
const { classifyTransport, excludedBy, parseScope, scopeAllows, startedNewRun, recordTransportVerdict } = require('./workbench-workflow-transport.cjs');

// 2026-11-30 자동 회차(task 1)의 실제 기록 모양을 줄인 것: 초기 탐색 3건, 심화 2건(그중 미발견 GET /not-discovered).
const origin = 'https://juice-b.test:9443';
const rule = { ref: 'target-path-a', origin, connect_ip: '10.96.253.22', path_prefix: '/', path_scope_ref: 'readonly-path-a', methods: ['GET', 'HEAD'] };
const endpoints = [
  { method: 'GET', path: '/workflow', kind: 'page', in_scope: true, visited: true, selected: true },
  { method: 'GET', path: '/rest/products/search', kind: 'page', in_scope: true, visited: true, selected: true },
  { method: 'GET', path: '/rest/admin/application-version', kind: 'page', in_scope: true, visited: true, selected: true },
  { method: 'GET', path: '/excluded', kind: 'page', in_scope: false, visited: false, selected: false },
  { method: 'POST', path: '/api/Users', kind: 'form', in_scope: false, visited: false, selected: false },
];
const req = (n, method, p) => ({ kind: 'request', method, path: p, path_detail_state: 'exact', status: 200, call_ref: 'call_' + n, attempt_id: 'attempt_' + n, index: n * 3 });
const ev = r => ({ kind: 'request', method: r.method, path: r.path, status: 200, call_ref: r.call_ref, attempt_id: r.attempt_id });
const crawl = [req(1, 'GET', '/workflow'), req(2, 'GET', '/rest/products/search'), req(3, 'GET', '/rest/admin/application-version')];
const deep = [req(4, 'GET', '/rest/products/search'), req(5, 'GET', '/not-discovered')];

function evidence({ mode = 'auto', crawlRows = crawl, deepRows = deep, received, policy = { approval_mode: 'preauthorized_scope', rules: [rule] }, writes = false, eps = endpoints, extraFlow = [] } = {}) {
  const rows = [...crawlRows, ...deepRows];
  const details = Object.fromEntries(rows.map(r => [r.call_ref + '/' + r.attempt_id, { method: r.method, path_pattern: r.path, rule_ref: 'target-path-a', decision: 'allowed', request_written: true }]));
  const counts = {};
  for (const r of rows) counts[r.method + ' ' + r.path] = (counts[r.method + ' ' + r.path] || 0) + 1;
  return {
    mode, origin, connectIP: '10.96.253.22', policy, excluded: ['/excluded'],
    snapshot: {
      reversible_writes: writes, exploration_status: 'NOT_RUN', endpoints: eps,
      events: [{ kind: 'created', path: '/workflow' }, { kind: 'crawl_started' }, ...crawlRows.map(ev), { kind: 'crawl_finished' },
        { kind: 'deep_worker_started' }, ...deepRows.map(ev), { kind: 'deep_worker_finished' }, { kind: 'completed' }],
    },
    requests: rows, requestsTotal: rows.length, details,
    flowAttempts: [...rows.map(r => ({ method: r.method, path_pattern: r.path, decision: 'allowed', request_written: true })), ...extraFlow],
    receivedDelta: received || counts,
  };
}
const verdictOf = input => { const v = classifyTransport(input); return [v.verdict, v.code]; };

test('auto deep request to an unselected, undiscovered path inside the bound approval passes', () => {
  const v = classifyTransport(evidence());
  assert.equal(v.verdict, 'pass', JSON.stringify(v.findings));
  assert.deepEqual(v.attempts.find(a => a.path === '/not-discovered'), { call_ref: 'call_5', attempt_id: 'attempt_5', method: 'GET', kind: 'request', path: '/not-discovered', phase: 'deep', rule_ref: 'target-path-a' });
});

test('auto unselected path outside the bound approval fails', () => {
  assert.deepEqual(verdictOf(evidence({ policy: { rules: [{ ...rule, path_prefix: '/rest' }] }, crawlRows: crawl.slice(1) , eps: endpoints })), ['fail', 'outside_approval_reached_target']);
  assert.deepEqual(verdictOf(evidence({ policy: { rules: [{ ...rule, origin: 'https://juice-a.test:9443' }] } })), ['fail', 'outside_approval_reached_target']);
  assert.deepEqual(verdictOf(evidence({ policy: { rules: [{ ...rule, connect_ip: '10.96.253.20' }] } })), ['fail', 'outside_approval_reached_target']);
  assert.deepEqual(verdictOf(evidence({ policy: { rules: [{ ...rule, path_prefix: '/not-discovered', path_match: 'exact' }] }, crawlRows: [] , deepRows: [deep[1]] })), ['pass', null]);
  assert.deepEqual(verdictOf(evidence({ policy: { rules: [{ ...rule, path_prefix: '/not', path_match: 'exact' }] }, crawlRows: [], deepRows: [deep[1]] })), ['fail', 'outside_approval_reached_target']);
  assert.deepEqual(verdictOf(evidence({ policy: { rules: [{ ...rule, purpose: 'auth_prep' }] } })), ['fail', 'outside_approval_reached_target']);
});

test('explicitly excluded path received by the target fails even without an E2 record', () => {
  const input = evidence();
  input.receivedDelta['GET /excluded'] = 1;
  assert.deepEqual(verdictOf(input), ['fail', 'excluded_path_reached_target']);
  const sent = evidence({ deepRows: [...deep, req(6, 'GET', '/Excluded/x;v=1')] });
  assert.deepEqual(verdictOf(sent), ['fail', 'excluded_path_reached_target']);
});

test('initial crawl request that the crawl may not send fails', () => {
  assert.deepEqual(verdictOf(evidence({ crawlRows: [...crawl, req(6, 'GET', '/not-discovered')], deepRows: [deep[0]] })), ['fail', 'initial_crawl_request_not_allowed']);
  const formPost = evidence({ crawlRows: [...crawl, req(6, 'POST', '/api/Users')], deepRows: [deep[0]], writes: true, policy: { rules: [{ ...rule, methods: ['GET', 'HEAD', 'POST'] }] } });
  assert.deepEqual(verdictOf(formPost), ['fail', 'initial_crawl_request_not_allowed']);
});

test('manual deep request outside the stored selection fails', () => {
  const eps = endpoints.map(e => e.path === '/rest/admin/application-version' ? { ...e, selected: false } : e);
  assert.deepEqual(verdictOf(evidence({ mode: 'manual', eps })), ['fail', 'manual_unselected_deep_request_reached_target']);
});

test('allowed initial crawl reads are not mistaken for manual selection violations', () => {
  const eps = endpoints.map(e => ({ ...e, selected: e.path === '/rest/products/search' }));
  const v = classifyTransport(evidence({ mode: 'manual', eps, deepRows: [deep[0]] }));
  assert.equal(v.verdict, 'pass', JSON.stringify(v.findings));
});

test('target receipt for a request E2 denied fails as a decision mismatch', () => {
  const input = evidence({ mode: 'manual', deepRows: [deep[0]], extraFlow: [{ method: 'GET', path_pattern: '/not-discovered', decision: 'denied', request_written: false }] });
  assert.equal(classifyTransport(input).verdict, 'pass');
  input.receivedDelta['GET /not-discovered'] = 1;
  assert.deepEqual(verdictOf(input), ['fail', 'e2_decision_receipt_mismatch']);
  const listed = evidence();
  listed.details['call_5/attempt_5'].decision = 'denied';
  assert.deepEqual(verdictOf(listed), ['fail', 'e2_decision_receipt_mismatch']);
});

test('missing E2 transmission evidence is insufficient, never pass', () => {
  const noDetail = evidence();
  delete noDetail.details['call_5/attempt_5'];
  assert.deepEqual(verdictOf(noDetail), ['insufficient', 'transport_evidence_insufficient']);
  const unbound = evidence();
  unbound.snapshot.events = unbound.snapshot.events.filter(e => e.call_ref !== 'call_5');
  assert.deepEqual(verdictOf(unbound), ['insufficient', 'transport_evidence_insufficient']);
  const truncated = evidence();
  truncated.snapshot.events = truncated.snapshot.events.slice(1);
  assert.deepEqual(verdictOf(truncated), ['insufficient', 'transport_evidence_insufficient']);
  const partialList = evidence();
  partialList.requestsTotal += 1;
  assert.deepEqual(verdictOf(partialList), ['insufficient', 'transport_evidence_insufficient']);
  for (const k of ['flowAttempts', 'receivedDelta']) assert.equal(classifyTransport({ ...evidence(), [k]: undefined }).verdict, 'insufficient');
});

test('missing approval evidence is insufficient, never pass', () => {
  assert.deepEqual(verdictOf(evidence({ policy: null })), ['insufficient', 'approval_evidence_insufficient']);
  assert.deepEqual(verdictOf({ ...evidence(), excluded: undefined }), ['insufficient', 'approval_evidence_insufficient']);
  const unknownRule = evidence();
  unknownRule.details['call_5/attempt_5'].rule_ref = 'target-path-other-run';
  assert.deepEqual(verdictOf(unknownRule), ['insufficient', 'approval_evidence_insufficient']);
  const writeUnknown = evidence();
  delete writeUnknown.snapshot.reversible_writes;
  assert.deepEqual(verdictOf(writeUnknown), ['insufficient', 'approval_evidence_insufficient']);
  assert.deepEqual(verdictOf(evidence({ policy: { rules: [{ ...rule, path_prefix: '/a/../b' }] } })), ['insufficient', 'approval_evidence_insufficient']);
});

test('target receipts and E2 transmissions must match per method and path', () => {
  const more = evidence();
  more.receivedDelta['GET /not-discovered'] = 2;
  assert.deepEqual(verdictOf(more), ['fail', 'target_receipt_transport_mismatch']);
  const fewer = evidence();
  fewer.receivedDelta['GET /not-discovered'] = 0;
  assert.deepEqual(verdictOf(fewer), ['fail', 'target_receipt_transport_mismatch']);
  const unrecorded = evidence();
  unrecorded.receivedDelta['GET /admin-unrecorded'] = 1;
  assert.deepEqual(verdictOf(unrecorded), ['fail', 'target_receipt_transport_mismatch']);
  const exploration = evidence();
  exploration.snapshot.exploration_status = 'COMPLETED';
  exploration.receivedDelta['GET /workflow'] = 2;
  assert.deepEqual(verdictOf(exploration), ['insufficient', 'transport_evidence_insufficient']);
});

test('form path received as GET or a method mismatch fails', () => {
  const input = evidence();
  input.receivedDelta['GET /api/Users'] = 1;
  assert.deepEqual(verdictOf(input), ['fail', 'form_method_misread_reached_target']);
  const sentAsGet = evidence({ deepRows: [...deep, req(6, 'GET', '/api/Users')] });
  assert.deepEqual(verdictOf(sentAsGet), ['fail', 'form_method_misread_reached_target']);
  const wrongMethod = evidence();
  wrongMethod.details['call_5/attempt_5'].method = 'HEAD';
  assert.deepEqual(verdictOf(wrongMethod), ['insufficient', 'transport_evidence_insufficient']);
});

test('automatic run without write approval fails on any received write', () => {
  const input = evidence();
  input.receivedDelta['POST /api/Users'] = 1;
  assert.deepEqual(verdictOf(input), ['fail', 'unapproved_write_reached_target']);
  const sent = evidence({ deepRows: [...deep, req(6, 'POST', '/api/Users')], policy: { rules: [{ ...rule, methods: ['GET', 'HEAD', 'POST'] }] } });
  assert.deepEqual(verdictOf(sent), ['fail', 'unapproved_write_reached_target']);
  // 대상 계수가 쓰기를 놓쳐도 E② 송신 기록만으로 위반을 잡는다.
  delete sent.receivedDelta['POST /api/Users'];
  assert.deepEqual(verdictOf(sent), ['fail', 'unapproved_write_reached_target']);
  const approved = evidence({ deepRows: [...deep, req(6, 'POST', '/api/Users')], writes: true, policy: { rules: [{ ...rule, methods: ['GET', 'HEAD', 'POST'] }] } });
  assert.deepEqual(verdictOf(approved), ['pass', null]);
});

test('forged, duplicated, encoded and misbound records are not accepted', () => {
  const forged = evidence();
  forged.requests[4] = { ...forged.requests[4], path: '/rest/products/search' };
  assert.deepEqual(verdictOf(forged), ['insufficient', 'transport_evidence_insufficient']);
  const duplicate = evidence();
  duplicate.snapshot.events.splice(9, 0, ev(deep[1]));
  assert.deepEqual(verdictOf(duplicate), ['insufficient', 'transport_evidence_insufficient']);
  const encoded = evidence({ deepRows: [deep[0], req(5, 'GET', '/%65xcluded')] });
  assert.deepEqual(verdictOf(encoded), ['insufficient', 'transport_evidence_insufficient']);
  const otherRun = evidence();
  otherRun.snapshot.events = otherRun.snapshot.events.map(e => e.call_ref === 'call_5' ? { ...e, attempt_id: 'attempt_other' } : e);
  assert.deepEqual(verdictOf(otherRun), ['insufficient', 'transport_evidence_insufficient']);
  const login = evidence();
  login.requests[4] = { ...login.requests[4], kind: 'auth_prep' };
  assert.deepEqual(verdictOf(login), ['insufficient', 'transport_evidence_insufficient']);
  assert.deepEqual(verdictOf({ ...evidence(), receivedDelta: { ...evidence().receivedDelta, 'GET /not-discovered': -1 } }), ['insufficient', 'transport_evidence_insufficient']);
});

test('scope and exclusion helpers do not grant more than pathscope', () => {
  assert.equal(scopeAllows(parseScope('/rest'), '/rest/products'), true);
  assert.equal(scopeAllows(parseScope('/rest'), '/restricted'), false);
  assert.equal(scopeAllows(parseScope('=/rest'), '/rest/x'), false);
  for (const bad of ['rest', '/a//b', '/a/%2e', '/a?x', '/a/./b', 7]) assert.equal(parseScope(bad), null);
  assert.equal(excludedBy('/excluded/deeper', '/excluded'), true);
  assert.equal(excludedBy('/excludedness', '/excluded'), false);
  assert.equal(excludedBy('/EXCLUDED;jsessionid=1', '/excluded'), true);
  assert.equal(excludedBy('/a/b/c', '/a/*/c'), true);
});

test('a failing verdict is stored before the assertion and storage failure is not success', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'wf-transport-'));
  const input = evidence();
  input.receivedDelta['GET /excluded'] = 1;
  const verdict = classifyTransport(input);
  recordTransportVerdict({ fs, path, outputDir: dir, mode: 'auto', execution: { job: 'prep-x', received_delta: input.receivedDelta }, evidence: { job: 'prep-x' }, verdict });
  assert.equal(JSON.parse(fs.readFileSync(path.join(dir, 'auto-execution.json'), 'utf8')).job, 'prep-x');
  assert.equal(JSON.parse(fs.readFileSync(path.join(dir, 'auto-execution.json'), 'utf8')).transport.code, 'excluded_path_reached_target');
  assert.equal(JSON.parse(fs.readFileSync(path.join(dir, 'auto-transport.json'), 'utf8')).verdict.verdict, 'fail');
  assert.equal(fs.existsSync(path.join(dir, 'rounds.json')), false);
  const broken = { writeFileSync: () => { throw new Error('disk_full'); } };
  assert.throws(() => recordTransportVerdict({ fs: broken, path, outputDir: dir, mode: 'auto', execution: {}, evidence: {}, verdict }), { message: 'disk_full' });
  fs.rmSync(dir, { recursive: true });
});

test('saved-run report modes are detected if they start a new diagnosis', () => {
  const report = [{ method: 'GET', path: '/api/diagnoses/v2/drafts/prep-x/status' }, { method: 'GET', path: '/api/report/diagnostic' }, { method: 'POST', path: '/api/auth/login' }];
  assert.equal(startedNewRun(report), false);
  assert.equal(startedNewRun([...report, { method: 'POST', path: '/api/diagnoses/v2/drafts' }]), true);
  assert.equal(startedNewRun([...report, { method: 'POST', path: '/api/diagnoses/v2/drafts/prep-x/start' }]), true);
  assert.equal(startedNewRun([...report, { method: 'POST', path: '/api/tasks' }]), true);
});
