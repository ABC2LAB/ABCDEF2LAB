const assert = require('node:assert/strict');
const { test } = require('node:test');
const { expectedProfileID, selectInstalledProfile, workflowRunWaitMs } = require('./workbench-workflow-profile.cjs');

const modelName = 'owned-synthetic-workflow';
const local = { id: 'installed-local', model_profile_ref: 'model-local_only', model_label: modelName };
const catalog = profiles => ({ version: 'diagnosis-api.v2', profiles });
const option = (value, disabled = false) => ({ value, disabled });
const view = (value, options, disabled = false) => ({ exists: true, value, options, disabled });

function fixture(profiles, snapshots) {
  let index = 0, selections = 0, elapsed = 0;
  return {
    args: {
      modelName,
      readCatalog: async () => catalog(profiles),
      readSnapshot: async () => snapshots[Math.min(index++, snapshots.length - 1)],
      selectOption: async id => { selections++; assert.equal(id, local.id); return true; },
      now: () => elapsed,
      sleep: async ms => { elapsed += ms; },
      timeoutMs: 300,
    },
    selections: () => selections,
  };
}

test('one installed local profile is ready when already selected', async () => {
  const f = fixture([local], [view(local.id, [option(local.id)])]);
  assert.equal(await selectInstalledProfile(f.args), local.id);
  assert.equal(f.selections(), 0);
});

test('multiple installed profiles select the expected local profile through the UI', async () => {
  const other = { id: 'other-local', model_profile_ref: 'model-local_only', model_label: 'another-model' };
  const f = fixture([other, local, { id: 'external', model_profile_ref: 'model-openrouter', model_label: modelName, model: { external_transfer: true } }], [
    view(other.id, [option(other.id), option(local.id)]),
    view(local.id, [option(other.id), option(local.id)]),
  ]);
  assert.equal(await selectInstalledProfile(f.args), local.id);
  assert.equal(f.selections(), 1);
});

test('empty, wrong, duplicate and invalid catalogs fail before any UI selection', async () => {
  for (const [profiles, reason] of [
    [[], 'installed_workflow_profile_missing'],
    [[{ ...local, model_label: 'wrong' }], 'installed_workflow_profile_missing'],
    [[local, { ...local, id: 'second-local' }], 'installed_workflow_profile_ambiguous'],
    [[local, local], 'installed_workflow_catalog_duplicate_id'],
  ]) {
    const f = fixture(profiles, [view('', [])]);
    await assert.rejects(selectInstalledProfile(f.args), { message: reason });
    assert.equal(f.selections(), 0);
  }
  assert.throws(() => expectedProfileID({ version: 'wrong', profiles: [local] }, modelName), { message: 'installed_workflow_catalog_invalid' });
});

test('a profile that differs only by model_profile_ref is not the installed local profile', async () => {
  // model 칸이 없고 모델 이름도 같아 다른 조건으로 먼저 빠지지 않는다. ref 조건만 이 프로필을 거른다.
  const otherRef = { id: 'same-name-other-ref', model_profile_ref: 'model-openrouter', model_label: modelName };
  const alone = fixture([otherRef], [view(otherRef.id, [option(otherRef.id)])]);
  await assert.rejects(selectInstalledProfile(alone.args), { message: 'installed_workflow_profile_missing' });
  assert.equal(alone.selections(), 0);
  const both = fixture([otherRef, local], [
    view(otherRef.id, [option(otherRef.id), option(local.id)]),
    view(local.id, [option(otherRef.id), option(local.id)]),
  ]);
  assert.equal(await selectInstalledProfile(both.args), local.id);
  assert.equal(both.selections(), 1);
});

test('delayed UI catalog load succeeds within the bounded wait', async () => {
  const f = fixture([local], [{ exists: false }, view('', []), view(local.id, [option(local.id)])]);
  assert.equal(await selectInstalledProfile(f.args), local.id);
});

test('catalog read failure and absent UI option have distinct reasons', async () => {
  const f = fixture([local], [view('', [option('other')])]);
  await assert.rejects(selectInstalledProfile({ ...f.args, readCatalog: async () => { throw new Error('secret'); } }), { message: 'installed_workflow_catalog_load_failed' });
  await assert.rejects(selectInstalledProfile({ ...f.args, readCatalog: async () => { throw Object.assign(new Error('deadline'), { name: 'TimeoutError' }); } }), { message: 'installed_workflow_catalog_load_timeout' });
  await assert.rejects(selectInstalledProfile(f.args), { message: 'installed_workflow_option_missing' });
  assert.equal(f.selections(), 0);
});

test('disabled option and locked saved run cannot be treated as ready', async () => {
  for (const [snapshot, reason] of [
    [view(local.id, [option(local.id, true)]), 'installed_workflow_option_disabled'],
    [view(local.id, [option(local.id)], true), 'installed_workflow_selection_locked'],
  ]) {
    const f = fixture([local], [snapshot]);
    await assert.rejects(selectInstalledProfile(f.args), { message: reason });
    assert.equal(f.selections(), 0);
  }
});

test('selection mismatch does not report readiness', async () => {
  const f = fixture([local], [view('wrong', [option('wrong'), option(local.id)])]);
  await assert.rejects(selectInstalledProfile(f.args), { message: 'installed_workflow_selection_mismatch' });
  assert.equal(f.selections(), 1);
});

test('a selection that locks between inspection and the UI event fails', async () => {
  const f = fixture([local], [view('wrong', [option('wrong'), option(local.id)])]);
  await assert.rejects(selectInstalledProfile({ ...f.args, selectOption: async () => false }), { message: 'installed_workflow_selection_locked' });
  assert.equal(f.selections(), 0);
});

test('run closure wait includes the installed workflow limit and bounded drain time', () => {
  assert.equal(workflowRunWaitMs({}), 1860000);
  assert.equal(workflowRunWaitMs({ runtime_limits: { workflow: { run_seconds: 300 } } }), 360000);
  assert.equal(workflowRunWaitMs({ runtime_limits: { workflow: { run_seconds: 3600 } } }), 3660000);
  for (const seconds of [0, -1, 3601, 1.5, '300']) {
    assert.throws(() => workflowRunWaitMs({ runtime_limits: { workflow: { run_seconds: seconds } } }),
      { message: 'installed_workflow_run_limit_invalid' });
  }
});
