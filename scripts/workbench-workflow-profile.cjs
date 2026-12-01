// The acceptance browser must select the installed local fixture, not infer
// readiness from the number of options (the single-profile install is valid).
function expectedProfileID(catalog, modelName) {
  if (catalog?.version !== 'diagnosis-api.v2' || !Array.isArray(catalog.profiles))
    throw new Error('installed_workflow_catalog_invalid');
  const ids = new Set();
  for (const profile of catalog.profiles) {
    if (typeof profile?.id !== 'string' || !profile.id || ids.has(profile.id))
      throw new Error('installed_workflow_catalog_duplicate_id');
    ids.add(profile.id);
  }
  const matches = catalog.profiles.filter(profile =>
    profile.model_label === modelName && profile.model_profile_ref === 'model-local_only' && profile.model === undefined);
  if (!matches.length) throw new Error('installed_workflow_profile_missing');
  if (matches.length !== 1) throw new Error('installed_workflow_profile_ambiguous');
  return matches[0].id;
}

function profileOptionState(snapshot, id) {
  if (!snapshot?.exists) return 'waiting';
  const matches = snapshot.options?.filter(option => option.value === id) || [];
  if (!matches.length) return 'waiting';
  if (matches.length !== 1) return 'installed_workflow_option_ambiguous';
  if (matches[0].disabled) return 'installed_workflow_option_disabled';
  if (snapshot.disabled) return 'installed_workflow_selection_locked';
  return snapshot.value === id ? 'selected' : 'select';
}

function workflowRunWaitMs(config) {
  const seconds = config.runtime_limits?.workflow?.run_seconds ?? 1800;
  if (!Number.isInteger(seconds) || seconds < 1 || seconds > 3600)
    throw new Error('installed_workflow_run_limit_invalid');
  return (seconds + 60) * 1000;
}

async function selectInstalledProfile({ modelName, readCatalog, readSnapshot, selectOption, now = Date.now, sleep = ms => new Promise(resolve => setTimeout(resolve, ms)), timeoutMs = 30000 }) {
  let catalog;
  try { catalog = await readCatalog(); }
  catch (error) { throw new Error(error?.name === 'TimeoutError' || error?.name === 'AbortError'
    ? 'installed_workflow_catalog_load_timeout' : 'installed_workflow_catalog_load_failed'); }
  const id = expectedProfileID(catalog, modelName);
  const deadline = now() + timeoutMs;
  let state;
  do {
    state = profileOptionState(await readSnapshot(), id);
    if (state !== 'waiting') break;
    if (now() >= deadline) throw new Error('installed_workflow_option_missing');
    await sleep(150);
  } while (true);
  if (state !== 'selected' && state !== 'select') throw new Error(state);
  if (state === 'select' && !(await selectOption(id))) throw new Error('installed_workflow_selection_locked');
  do {
    state = profileOptionState(await readSnapshot(), id);
    if (state === 'selected') return id;
    if (state !== 'select' && state !== 'waiting') throw new Error(state);
    if (now() >= deadline) throw new Error('installed_workflow_selection_mismatch');
    await sleep(150);
  } while (true);
}

module.exports = { expectedProfileID, profileOptionState, selectInstalledProfile, workflowRunWaitMs };
