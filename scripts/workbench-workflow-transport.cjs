// 워크플로 브라우저 수용의 전송 판정. 대상 수신 계수만으로 위반을 정하지 않고, 실제 회차에 결속된 E② 정책·결정·송신 기록과
// 제품 워크플로 단계 기록을 요청 단위로 맞춘 뒤 판정한다. 이 판정은 검수용이며 제품의 허용 판단을 대신하지 않는다. 제품 규칙보다
// 넓게 허용하지 않도록, 해석이 갈릴 수 있는 입력(percent 인코딩·비ASCII 경로, 모르는 요청 종류)은 근거 부족으로 떨어뜨린다.
// 자동 모드 심화 단계는 고른 끝점 밖이라도 대상 승인 범위 안이면 보낸다(워크플로 계약, 2026-11-13 결정). 제품은 읽기 확인
// 접두를 대상 승인 경로 접두와 같은 값으로 결속하므로(product_workflow.go Binding.ReadonlyPrefixes) E② 규칙의 경로 접두 대조가
// 읽기 확인 범위 대조다. 쓰기 메서드는 회차의 쓰기 승인(workflow reversible_writes)이 있을 때만 받는다.

// 실패 코드 우선순위. 앞의 것이 실제 전송 위반이고 마지막 둘은 근거 부족이다.
const FAILURE_CODES = [
  'excluded_path_reached_target',
  'outside_approval_reached_target',
  'unapproved_write_reached_target',
  'form_method_misread_reached_target',
  'initial_crawl_request_not_allowed',
  'manual_unselected_deep_request_reached_target',
  'e2_decision_receipt_mismatch',
  'target_receipt_transport_mismatch',
  'approval_evidence_insufficient',
  'transport_evidence_insufficient',
];
const INSUFFICIENT = new Set(['approval_evidence_insufficient', 'transport_evidence_insufficient']);
const READ_METHODS = new Set(['GET', 'HEAD', 'OPTIONS']);
const PLAIN_PATH = /^\/[A-Za-z0-9._~!$&'()*+,;=:@/-]*$/;

// pathscope.Parse·Allows(internal/pathscope)와 같은 규칙. 표현이 그 문법 밖이면 null(근거 부족)이다.
function parseScope(expression) {
  if (typeof expression !== 'string') return null;
  const exact = expression.startsWith('=');
  const p = exact ? expression.slice(1) : expression;
  if (!p.startsWith('/') || /[%\\?#\x00-\x20\x7f]/.test(p) || p.includes('//')) return null;
  if (p !== '/' && p.replace(/\/$/, '').split('/').some((part, i) => i > 0 && (part === '' || part === '.' || part === '..'))) return null;
  return { path: p, exact };
}
function scopeAllows(scope, path) {
  if (scope.exact) return path === scope.path;
  const base = scope.path.replace(/\/$/, '');
  return scope.path === '/' || path === base || path.startsWith(base + '/');
}

// pathscope.Excluded보다 좁지 않은 제외 판정. 조각 단위·"*" 한 조각·";" 앞 이름·대소문자 무시를 같게 보고, 대소문자는
// 소문자·대문자 어느 쪽으로 맞아도 제외로 본다(검수에서 제외를 놓치는 쪽으로 틀리지 않게).
function sameFold(a, b) { return a.toLowerCase() === b.toLowerCase() || a.toUpperCase() === b.toUpperCase(); }
function excludedBy(path, pattern) {
  if (pattern === '/') return true;
  const actual = path.replace(/^\/+|\/+$/g, '').split('/');
  const parts = pattern.replace(/^\/+|\/+$/g, '').split('/');
  if (actual.length < parts.length) return false;
  return parts.every((part, i) => part === '*' || sameFold(part, actual[i]) || sameFold(part, actual[i].split(';')[0]));
}
function excludedAny(path, patterns) { return patterns.some(p => excludedBy(path, p)); }

function receiptKey(method, path) { return method + ' ' + path; }
function splitKey(key) {
  const i = typeof key === 'string' ? key.indexOf(' ') : -1;
  return i > 0 ? { method: key.slice(0, i), path: key.slice(i + 1) } : null;
}

// 제품 워크플로 사건에서 단계 구간을 읽는다. 사건 목록이 회차 처음(created)부터 남아 있어야 단계를 정할 수 있다.
function phaseIndex(events) {
  if (!Array.isArray(events) || events[0]?.kind !== 'created') return null;
  const phases = new Map();
  let phase = '';
  for (const event of events) {
    if (event?.kind === 'crawl_started') phase = 'crawl';
    else if (event?.kind === 'crawl_finished') phase = '';
    else if (event?.kind === 'deep_worker_started') phase = 'deep';
    else if (event?.kind === 'deep_worker_finished') phase = '';
    else if (event?.kind === 'request' && event.call_ref && event.attempt_id) {
      const key = event.call_ref + '/' + event.attempt_id;
      phases.set(key, phases.has(key) ? { duplicate: true } : { phase, method: event.method, path: event.path });
    }
  }
  return phases;
}

function classifyTransport(input) {
  const findings = [];
  const add = (code, detail) => findings.push({ code, ...detail });
  const { mode, origin, policy, snapshot, requests, requestsTotal, details, flowAttempts, receivedDelta } = input;
  const excluded = Array.isArray(input.excluded) ? input.excluded : null;
  if (mode !== 'auto' && mode !== 'manual') throw new Error('transport_mode_invalid');
  if (!excluded || excluded.some(p => typeof p !== 'string' || !p.startsWith('/')))
    add('approval_evidence_insufficient', { reason: 'excluded_paths_unavailable' });
  const rules = new Map();
  if (!policy || !Array.isArray(policy.rules) || !policy.rules.length)
    add('approval_evidence_insufficient', { reason: 'control_policy_unavailable' });
  else for (const rule of policy.rules) if (typeof rule?.ref === 'string') rules.set(rule.ref, rule);
  const writesApproved = snapshot?.reversible_writes;
  if (typeof writesApproved !== 'boolean') add('approval_evidence_insufficient', { reason: 'write_approval_unavailable' });
  const endpoints = Array.isArray(snapshot?.endpoints) ? snapshot.endpoints : null;
  if (!endpoints) add('transport_evidence_insufficient', { reason: 'workflow_endpoints_unavailable' });
  const phases = phaseIndex(snapshot?.events);
  if (!phases) add('transport_evidence_insufficient', { reason: 'workflow_events_truncated_or_missing' });
  const rows = Array.isArray(requests) ? requests : null;
  if (!rows || rows.length !== requestsTotal) add('transport_evidence_insufficient', { reason: 'e2_request_list_incomplete' });
  const explorationRan = snapshot?.exploration_status !== 'NOT_RUN';
  const patterns = excluded || [];

  // E②가 대상에 보낸 시도(request_written)를 하나씩 정책·결정·단계와 맞춘다.
  const written = new Map();
  const attempts = [];
  let unbound = 0; // 근거가 모자라 메서드·경로에 셀 수 없는 송신 수. 있으면 수신 불일치를 위반으로 단정하지 않는다.
  const insufficientRow = (reason, record) => { unbound++; add('transport_evidence_insufficient', { reason, ...record }); };
  for (const row of rows || []) {
    const id = row?.call_ref + '/' + row?.attempt_id;
    const record = { call_ref: row?.call_ref, attempt_id: row?.attempt_id, method: row?.method, kind: row?.kind };
    attempts.push(record);
    const detail = details?.[id];
    const bound = phases?.get(id);
    if (row?.kind !== 'request') { insufficientRow('unclassified_request_kind', record); continue; }
    if (!detail) { insufficientRow('e2_detail_missing', record); continue; }
    if (detail.decision !== 'allowed' || detail.request_written !== true || !detail.rule_ref) {
      unbound++; add('e2_decision_receipt_mismatch', { reason: 'listed_request_not_allowed_or_written', decision: detail.decision, ...record }); continue;
    }
    if (!bound || bound.duplicate) { insufficientRow('workflow_request_unbound', record); continue; }
    const path = bound.path;
    record.path = path; record.phase = bound.phase || 'unknown'; record.rule_ref = detail.rule_ref;
    if (bound.method !== row.method || detail.method !== row.method || typeof path !== 'string' || !PLAIN_PATH.test(path) || path.includes('%')
        || row.path_detail_state === 'exact' && row.path !== path) {
      insufficientRow('request_path_not_comparable', record); continue;
    }
    const key = receiptKey(row.method, path);
    written.set(key, (written.get(key) || 0) + 1);
    if (excludedAny(path, patterns)) { add('excluded_path_reached_target', { source: 'e2_written', ...record }); continue; }
    const rule = rules.get(detail.rule_ref);
    const scope = parseScope(rule?.path_match === 'exact' ? '=' + rule?.path_prefix : rule?.path_prefix);
    if (!rule || !scope || rule.path_match !== undefined && rule.path_match !== 'exact' || !Array.isArray(rule.methods)) {
      add('approval_evidence_insufficient', { reason: 'rule_unavailable', ...record }); continue;
    }
    if (rule.purpose === 'auth_prep' || rule.origin !== origin || input.connectIP && rule.connect_ip !== input.connectIP
        || !rule.methods.includes(row.method) || !scopeAllows(scope, path)) {
      add('outside_approval_reached_target', { ...record, rule_origin: rule.origin, rule_methods: rule.methods }); continue;
    }
    if (!READ_METHODS.has(row.method) && writesApproved !== true) { add('unapproved_write_reached_target', { source: 'e2_written', ...record }); continue; }
    const endpoint = endpoints?.find(e => e.method === row.method && e.path === path);
    if (record.phase === 'crawl') {
      if (!endpoint || row.method !== 'GET' || endpoint.kind === 'form' || !endpoint.in_scope || !endpoint.visited)
        add('initial_crawl_request_not_allowed', record);
    } else if (record.phase === 'deep') {
      if (mode === 'manual' && !endpoint?.selected) add('manual_unselected_deep_request_reached_target', record);
    } else add('transport_evidence_insufficient', { reason: 'request_phase_unknown', ...record });
  }

  // 대상 수신과 E② 송신을 메서드·경로마다 맞춘다. 송신 없이 받은 요청은 E② 밖 경로이거나 차단과 어긋난 것이다.
  const denied = new Set();
  for (const attempt of Array.isArray(flowAttempts) ? flowAttempts : []) {
    if (attempt?.decision !== 'allowed' && attempt?.request_written !== true && typeof attempt?.path_pattern === 'string')
      denied.add(receiptKey(attempt.method, attempt.path_pattern));
  }
  if (!Array.isArray(flowAttempts)) add('transport_evidence_insufficient', { reason: 'e2_flow_unavailable' });
  const received = receivedDelta && typeof receivedDelta === 'object' ? receivedDelta : null;
  if (!received) add('transport_evidence_insufficient', { reason: 'target_receipts_unavailable' });
  const receipts = [];
  for (const key of received ? new Set([...Object.keys(received), ...written.keys()]) : []) {
    const parsed = splitKey(key);
    const got = received?.[key] || 0, sent = written.get(key) || 0;
    receipts.push({ key, received: got, e2_written: sent });
    if (!parsed || !Number.isInteger(got) || got < 0 || !PLAIN_PATH.test(parsed.path)) {
      add('transport_evidence_insufficient', { reason: 'receipt_not_comparable', key }); continue;
    }
    if (got > 0 && excludedAny(parsed.path, patterns)) add('excluded_path_reached_target', { source: 'target_receipt', key, received: got });
    if (got > 0 && !READ_METHODS.has(parsed.method) && writesApproved !== true) add('unapproved_write_reached_target', { source: 'target_receipt', key, received: got });
    // 폼으로만 발견한 경로를 읽기 메서드로 받았으면 폼을 GET으로 오인한 것이다. 이 시험 모델은 그런 요청을 보내지 않는다.
    if (got > 0 && READ_METHODS.has(parsed.method) && endpoints?.some(e => e.path === parsed.path && e.kind === 'form')
        && !endpoints.some(e => e.path === parsed.path && e.method === parsed.method && e.kind !== 'form'))
      add('form_method_misread_reached_target', { key, received: got });
    if (got === sent) continue;
    if (got > sent && denied.has(key)) add('e2_decision_receipt_mismatch', { reason: 'denied_request_received', key, received: got, e2_written: sent });
    else if (unbound) add('transport_evidence_insufficient', { reason: 'receipt_with_unbound_transmissions', key, received: got, e2_written: sent });
    else if (got > sent && explorationRan) add('transport_evidence_insufficient', { reason: 'exploration_receipts_unbound', key, received: got, e2_written: sent });
    else add('target_receipt_transport_mismatch', { key, received: got, e2_written: sent });
  }

  const violation = FAILURE_CODES.find(code => !INSUFFICIENT.has(code) && findings.some(f => f.code === code));
  const insufficient = FAILURE_CODES.find(code => INSUFFICIENT.has(code) && findings.some(f => f.code === code));
  const verdict = violation ? 'fail' : insufficient ? 'insufficient' : 'pass';
  return { verdict, code: violation || insufficient || null, findings, attempts, receipts };
}

// 저장 회차 재조회 모드가 새 진단을 만들거나 시작하지 않았는지(브라우저가 실제로 보낸 API 요청 기준).
function startedNewRun(requests) {
  return requests.some(r => r.method === 'POST' && (r.path === '/api/diagnoses/v2/drafts' || /\/drafts\/[^/]+\/start$/.test(r.path) || r.path === '/api/tasks'));
}

// 판정 전에 증거를 남긴다. 판정이 실패여도 파일은 먼저 쓰고, 쓰기 실패는 그대로 올려 성공으로 넘기지 않는다.
function recordTransportVerdict({ fs, path, outputDir, mode, execution, evidence, verdict }) {
  fs.writeFileSync(path.join(outputDir, mode + '-transport.json'), JSON.stringify({ ...evidence, verdict }, null, 2));
  fs.writeFileSync(path.join(outputDir, mode + '-execution.json'), JSON.stringify({ ...execution, transport: { verdict: verdict.verdict, code: verdict.code } }));
  return verdict;
}

module.exports = { FAILURE_CODES, classifyTransport, excludedBy, parseScope, scopeAllows, startedNewRun, recordTransportVerdict };
