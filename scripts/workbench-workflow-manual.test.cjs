const assert = require('node:assert/strict');
const { test } = require('node:test');
const { selectionTargets, selectionClicks, selectionExact, storedSelectionExact, nextPending, decisionBound, receivedChange } = require('./workbench-workflow-manual.cjs');

// 2026-11-30 수동 회차 화면의 발견 5개(같은 경로 다른 메서드를 일부러 하나 더함).
const ep = (id, method, path, change, extra = {}) => ({ id, method, path, change, in_scope: true, selected: false, ...extra });
const endpoints = [
  ep('e1', 'GET', '/workflow', 'attested_read'),
  ep('e2', 'GET', '/rest/products/search', 'attested_read'),
  ep('e3', 'GET', '/rest/admin/application-version', 'attested_read'),
  ep('e4', 'GET', '/excluded', 'blocked', { in_scope: false }),
  ep('e5', 'POST', '/api/Users', 'possible'),
  ep('e6', 'GET', '/api/Users', 'possible'),
];
const wanted = [['GET', '/rest/products/search'], ['POST', '/api/Users']];
const pill = (e, checked, disabled = false) => ({ id: e.id, label: `${e.method} ${e.path} 점검에 포함`, checked, disabled });
// 화면 기본값: 고를 수 있는 사전 확인 읽기만 미리 체크된다.
const initial = writes => endpoints.map(e => pill(e, e.change === 'attested_read' && e.in_scope, !(e.in_scope && e.change !== 'blocked' && (e.change === 'attested_read' || writes))));

test('exact GET and POST endpoints are chosen by method and path', () => {
  assert.deepEqual(selectionTargets(endpoints, wanted, true), ['e2', 'e5']);
});

test('same path with another method is never chosen', () => {
  assert.deepEqual(selectionTargets(endpoints, [['GET', '/api/Users']], true), ['e6']);
  assert.notDeepEqual(selectionTargets(endpoints, [['POST', '/api/Users']], true), ['e6']);
  assert.throws(() => selectionTargets(endpoints, [['PUT', '/api/Users']], true), { message: 'manual_selection_endpoint_missing' });
  assert.throws(() => selectionTargets([...endpoints, ep('e7', 'POST', '/api/Users', 'possible')], wanted, true), { message: 'manual_selection_endpoint_ambiguous' });
});

test('POST cannot be selected without target write approval', () => {
  assert.throws(() => selectionTargets(endpoints, wanted, false), { message: 'manual_write_selection_unavailable' });
  const ids = ['e2', 'e5'];
  assert.throws(() => selectionClicks(initial(false), endpoints, ids), { message: 'manual_write_selection_unavailable' });
  assert.throws(() => selectionTargets(endpoints, [['GET', '/excluded']], true), { message: 'manual_selection_endpoint_ineligible' });
});

test('clicks clear pre-checked extra reads and add only the write endpoint', () => {
  const clicks = selectionClicks(initial(true), endpoints, ['e2', 'e5']);
  assert.deepEqual(clicks.sort(), ['e1', 'e3', 'e5']);
  const after = initial(true).map(p => clicks.includes(p.id) ? { ...p, checked: !p.checked } : p);
  assert.equal(selectionExact(after, ['e2', 'e5']), true);
});

test('whole-group or extra selection is detected', () => {
  const group = initial(true).map(p => ['e1', 'e2', 'e3', 'e5'].includes(p.id) ? { ...p, checked: true } : p);
  assert.equal(selectionExact(group, ['e2', 'e5']), false);
  const missing = initial(true).map(p => p.id === 'e2' ? { ...p, checked: true } : { ...p, checked: false });
  assert.equal(selectionExact(missing, ['e2', 'e5']), false);
  assert.throws(() => selectionClicks(initial(true).map(p => p.id === 'e1' ? { ...p, disabled: true } : p), endpoints, ['e2', 'e5']), { message: 'manual_selection_cannot_clear' });
});

test('pill whose label does not match the server endpoint stops the run', () => {
  const swapped = initial(true).map(p => p.id === 'e5' ? { ...p, label: 'GET /api/Users 점검에 포함' } : p);
  assert.throws(() => selectionClicks(swapped, endpoints, ['e2', 'e5']), { message: 'manual_selection_pill_mismatch' });
  assert.throws(() => selectionClicks(initial(true).filter(p => p.id !== 'e5'), endpoints, ['e2', 'e5']), { message: 'manual_selection_pill_missing' });
  assert.throws(() => selectionClicks([...initial(true), pill(endpoints[0], false)], endpoints, ['e2', 'e5']), { message: 'manual_selection_pill_mismatch' });
  assert.throws(() => selectionClicks([], endpoints, ['e2', 'e5']), { message: 'manual_selection_pills_missing' });
});

test('stored selection must equal the chosen endpoint ids', () => {
  const stored = endpoints.map(e => ({ ...e, selected: ['e2', 'e5'].includes(e.id) }));
  assert.equal(storedSelectionExact(stored, ['e2', 'e5']), true);
  assert.equal(storedSelectionExact(stored.map(e => e.id === 'e1' ? { ...e, selected: true } : e), ['e2', 'e5']), false);
  assert.equal(storedSelectionExact(stored.map(e => e.id === 'e5' ? { ...e, selected: false } : e), ['e2', 'e5']), false);
  assert.equal(storedSelectionExact(stored.map(e => ({ ...e, id: 'other-' + e.id })), ['e2', 'e5']), false);
  assert.equal(storedSelectionExact(undefined, ['e2', 'e5']), false);
});

test('approval and denial must bind to distinct exact attempts', () => {
  const rows = [
    { attempt_id: 'a1', method: 'POST', path: '/api/Users', state: 'allowed', execution_state: 'completed' },
    { attempt_id: 'a2', method: 'POST', path: '/api/Users', state: 'pending', execution_state: 'not_sent' },
  ];
  assert.equal(nextPending(rows, ['a1'], 'POST', '/api/Users').attempt_id, 'a2');
  assert.throws(() => nextPending(rows, ['a1', 'a2'], 'POST', '/api/Users'), { message: 'pending_approval_missing' });
  assert.throws(() => nextPending([...rows, { ...rows[1], attempt_id: 'a3' }], ['a1'], 'POST', '/api/Users'), { message: 'pending_approval_ambiguous' });
  assert.throws(() => nextPending(rows, [], 'GET', '/api/Users'), { message: 'pending_approval_missing' });
  assert.equal(decisionBound(rows, 'a1', 'allow'), null);
  assert.equal(decisionBound(rows, 'a2', 'allow'), 'allowed_attempt_not_sent');
  assert.equal(decisionBound([{ ...rows[0], execution_state: 'awaiting_dispatch' }], 'a1', 'allow'), 'allowed_attempt_not_sent');
  assert.equal(decisionBound([{ ...rows[1], state: 'denied' }], 'a2', 'deny'), null);
  assert.equal(decisionBound([{ ...rows[1], state: 'denied', execution_state: 'completed' }], 'a2', 'deny'), 'denied_attempt_not_closed_unsent');
  assert.equal(decisionBound(rows, 'a9', 'deny'), 'approval_attempt_missing');
  assert.equal(decisionBound([rows[0], rows[0]], 'a1', 'allow'), 'approval_attempt_duplicated');
});

test('receipt changes detect sends before approval, while paused and after denial', () => {
  const before = { 'POST /api/Users': 3 };
  assert.equal(receivedChange(before, { 'POST /api/Users': 3 }, 'POST /api/Users'), 0);
  assert.equal(receivedChange(before, { 'POST /api/Users': 4 }, 'POST /api/Users'), 1);
  assert.equal(receivedChange({}, { 'POST /api/Users': 1 }, 'POST /api/Users'), 1);
  assert.equal(receivedChange(before, {}, 'POST /api/Users'), -3);
});
