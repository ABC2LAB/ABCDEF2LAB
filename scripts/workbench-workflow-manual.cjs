// 수동(사용자 승인) 브라우저 수용의 선택·승인 판정. 범위 확인 화면(workflowViews.tsx ScopeSelection)의 찾은 경로 알약은
// `#sTree [data-ep=<endpoint id>]` 안에 `<METHOD> <path> 점검에 포함` 체크박스를 둔다. 서버가 선택 범위를 정하므로 화면 표시와
// 서버 endpoint(id·메서드·경로)를 맞춘 뒤 정확히 원하는 끝점만 고르고, 묶음(상위) 체크박스는 쓰지 않는다.

const READ = new Set(['GET', 'HEAD', 'OPTIONS']);

// 원하는 메서드·경로마다 서버가 발견한 endpoint 하나를 정한다. 같은 경로의 다른 메서드는 다른 끝점이다.
function selectionTargets(endpoints, wanted, reversibleWrites) {
  if (!Array.isArray(endpoints)) throw new Error('manual_selection_endpoints_unavailable');
  return wanted.map(([method, path]) => {
    const found = endpoints.filter(e => e?.method === method && e?.path === path);
    if (!found.length) throw new Error('manual_selection_endpoint_missing');
    if (found.length !== 1 || typeof found[0].id !== 'string' || !found[0].id) throw new Error('manual_selection_endpoint_ambiguous');
    const e = found[0];
    // 화면·서버 선택 검사와 같은 조건(범위 안 · 막힘 아님 · 사전 확인 읽기 또는 대상 쓰기 승인).
    if (!e.in_scope || e.change === 'blocked' || e.change !== 'attested_read' && reversibleWrites !== true)
      throw new Error(READ.has(method) ? 'manual_selection_endpoint_ineligible' : 'manual_write_selection_unavailable');
    return e.id;
  });
}

// 화면 알약 상태에서 눌러야 할 알약 id를 정한다. 알약 이름이 서버 endpoint와 다르면 멈춘다.
function selectionClicks(pills, endpoints, wantedIds) {
  if (!Array.isArray(pills) || !pills.length) throw new Error('manual_selection_pills_missing');
  const byId = new Map(endpoints.map(e => [e.id, e]));
  const seen = new Set();
  const clicks = [];
  for (const pill of pills) {
    const e = byId.get(pill.id);
    if (!e || seen.has(pill.id) || pill.label !== `${e.method} ${e.path} 점검에 포함`) throw new Error('manual_selection_pill_mismatch');
    seen.add(pill.id);
    const want = wantedIds.includes(pill.id);
    if (want === pill.checked) continue;
    if (pill.disabled) throw new Error(want ? (READ.has(e.method) ? 'manual_selection_unavailable' : 'manual_write_selection_unavailable') : 'manual_selection_cannot_clear');
    clicks.push(pill.id);
  }
  if (wantedIds.some(id => !seen.has(id))) throw new Error('manual_selection_pill_missing');
  return clicks;
}

function sameSet(a, b) { return a.length === b.length && a.every(x => b.includes(x)) && new Set(a).size === a.length; }
// 화면에서 체크된 알약이 정확히 원하는 끝점인지.
function selectionExact(pills, wantedIds) { return sameSet(pills.filter(p => p.checked).map(p => p.id), wantedIds); }
// 서버에 저장된 선택이 정확히 원하는 끝점인지(다른 회차·이전 판의 선택은 id가 달라 맞지 않는다).
function storedSelectionExact(endpoints, wantedIds) { return Array.isArray(endpoints) && sameSet(endpoints.filter(e => e.selected).map(e => e.id), wantedIds); }

// 승인 대기 행 중 처음 보는 쓰기 대기 하나를 고른다. 같은 attempt를 두 번 결정하지 않는다.
function nextPending(approvals, decided, method, path) {
  const rows = (approvals || []).filter(a => a.state === 'pending' && a.method === method && a.path === path && !decided.includes(a.attempt_id));
  if (rows.length !== 1) throw new Error(rows.length ? 'pending_approval_ambiguous' : 'pending_approval_missing');
  return rows[0];
}

// 결정이 그 attempt에 결속됐고 실행 상태가 결정과 맞는지. 허용은 실제 전송 완료, 거부는 미전송이어야 한다.
function decisionBound(approvals, attemptId, decision) {
  const rows = (approvals || []).filter(a => a.attempt_id === attemptId);
  if (rows.length !== 1) return rows.length ? 'approval_attempt_duplicated' : 'approval_attempt_missing';
  const r = rows[0];
  if (decision === 'allow') return r.state === 'allowed' && r.execution_state === 'completed' ? null : 'allowed_attempt_not_sent';
  return r.state === 'denied' && r.execution_state === 'not_sent' ? null : 'denied_attempt_not_closed_unsent';
}

// 대상 수신 한 키의 변화.
function receivedChange(before, after, key) { return (after?.[key] || 0) - (before?.[key] || 0); }

module.exports = { selectionTargets, selectionClicks, selectionExact, storedSelectionExact, nextPending, decisionBound, receivedChange };
