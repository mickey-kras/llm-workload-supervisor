import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';
import {doneSteps} from './onboarding.mjs';

const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}, expectedRevision: 7};
const endpoint = 'http://127.0.0.1:8000';
function installation(models) {
    return {app: 'vllm', label: 'vllm', unit: 'vllm.service', endpoint, recognized: true, configurationStatus: models.length ? 'ready' : 'model-required', instanceStatus: 'not-running', models,
        binding: {unit: 'vllm.service', cgroup: '/trusted', healthURL: `${endpoint}/health`, instance: 'local', model: '', launchFile: '/trusted/unit'}};
}
function prepared({draft}) {
    return {profile: {id: draft.id, label: draft.label, unit: draft.binding.unit, cgroup: '/trusted', healthURL: `${endpoint}/health`, adapter: 'systemd', bootPolicy: 'stop-to-idle',
        nativeModel: {runtime: draft.app, instance: 'local', model: draft.model, endpoint, launchFile: '/trusted/unit'}}};
}
function options(models, extra = {}) {
    return {deferAction: 'unused', responses: {discover: {request: structuredClone(request), units: [], applications: [installation(models)]}, prepare: prepared, fingerprint: {sha256: 'fresh'}}, ...extra};
}
const heading = ui => ui.widgets.find(widget => widget.cssClasses?.includes('title-1'));
const details = ui => ui.by('Technical details');
const continueSetup = ui => ui.by('Continue').emit('clicked');

async function reachFinish(ui) {
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await continueSetup(ui);
    ui.edit(ui.by('Model'), 'selected', 1);
    await continueSetup(ui);
    assert.equal(heading(ui).label, 'Ready to finish');
}

test('a successful Finish setup shows the next steps and a Close button instead of disabled controls', async () => {
    const ui = await launch(options([{id: 'a', label: 'Model A'}, {id: 'b', label: 'Model B'}]));
    await reachFinish(ui);
    assert.equal(ui.by('Close').visible, false);
    await ui.by('Finish setup').emit('clicked');
    assert.equal(ui.calls.filter(call => call.argv[1] === 'apply').length, 1);
    assert.equal(heading(ui).label, 'Setup is complete');
    for (const [index, step] of doneSteps.entries()) assert.ok(ui.visible(ui.by(`${index + 1}. ${step}`)), step);
    for (const label of ['Back', 'Set up later', 'Continue', 'Finish setup']) assert.equal(ui.by(label).visible, false, label);
    assert.equal(ui.by('Close').visible, true);
    assert.ok(ui.by('Close').cssClasses.includes('suggested-action'));
    const spinner = ui.widgets.find(widget => widget.widgetType === 'Spinner');
    assert.equal(spinner.visible || spinner.spinning, false, 'the spinner stops after apply');
    assert.equal(details(ui).visible, false);
    const window = ui.widgets.find(widget => widget.widgetType === 'ApplicationWindow');
    ui.by('Close').emit('clicked');
    assert.equal(window.closed, true);
});

test('a missing model names the application and its fix, and the error clears once the step changes', async () => {
    const ui = await launch(options([]));
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await continueSetup(ui);
    assert.equal(heading(ui).label, 'Choose models');
    await continueSetup(ui);
    assert.equal(heading(ui).label, 'Choose models', 'setup stays on the step that holds the model control');
    assert.ok(ui.visible(ui.by('Choose a model for vLLM, or untick vLLM to set it up later.')));
    assert.equal(ui.widgets.some(widget => widget.label?.startsWith('Setup needs attention.')), false);
    assert.equal(details(ui).visible, true);
    await ui.by('Back').emit('clicked');
    assert.equal(details(ui).visible, false, 'stale technical details do not follow the user to another step');
});

const settle = () => new Promise(resolve => setImmediate(resolve));
const checks = [{name: 'file-allowlist', outcome: 'passed'}, {name: 'chat-template', outcome: 'passed'}, {name: 'behavioral-scan', outcome: 'not_run'}];
const unchecked = (workload, label) => ({workload, label, kind: 'llm', status: 'unchecked', staticChecksPassed: false, rechecked: false, checkAvailable: true, launchBlocked: true, checks: []});
const passed = (workload, label) => ({...unchecked(workload, label), status: 'not_scanned', staticChecksPassed: true, launchBlocked: false, checkedAt: '2026-12-21T00:00:00Z', checks});
const findings = (workload, label) => ({...unchecked(workload, label), status: 'findings', checkedAt: '2026-12-21T00:00:00Z',
    checks: [{name: 'file-allowlist', outcome: 'failed', reason: 'code-or-pickle-file'}, {name: 'chat-template', outcome: 'not_run'}, checks[2]]});
const shown = (ui, text) => ui.visible(ui.widgets.find(widget => widget.label === text));
const checkCalls = ui => ui.calls.filter(call => call.argv[1] === 'model-check');
// withResponses adds responses to the options of one model.
const withResponses = (responses, extra = {}) => options([{id: 'a', label: 'Model A'}], {...extra, responses: {...options([{id: 'a', label: 'Model A'}]).responses, ...responses}});
// modelResults answers model-check with the result of each workload.
const modelResults = results => request => results[request.workload];

test('Finish setup checks each blocked model in turn and shows the result of each', async () => {
    const status = {version: 1, models: [unchecked('qwen', 'Qwen'), unchecked('coder', 'Coder'), {...passed('ready', 'Ready')}, {workload: 'image', label: 'Image', kind: 'image', launchBlocked: false}]};
    const ui = await launch(withResponses({
        'model-status': status, 'model-check': modelResults({qwen: passed('qwen', 'Qwen'), coder: findings('coder', 'Coder')})}, {deferAction: 'model-check'}));
    await reachFinish(ui);
    await ui.by('Finish setup').emit('clicked'); await settle();
    assert.equal(heading(ui).label, 'Setup is complete');
    assert.ok(shown(ui, 'Model checks'));
    assert.deepEqual(checkCalls(ui).map(call => JSON.parse(call.input)), [{version: 1, workload: 'qwen', progress: true}], 'one check runs at a time, and only for blocked LLM workloads');
    assert.ok(shown(ui, 'Checking the model of Qwen (1 of 2)… Setup reads every model file, which can take several minutes for a large model.'));
    assert.ok(shown(ui, 'Coder waits for its check.'));
    assert.equal(ui.by('Stop checks').visible, true);
    assert.equal(ui.by('Close').visible, true, 'the window can close during a check');
    ui.finish(); await settle();
    assert.ok(shown(ui, 'Qwen is ready to start.'));
    assert.equal(checkCalls(ui).length, 2);
    ui.finish(); await settle();
    assert.ok(shown(ui, 'Coder cannot start: the check result blocks the launch. The model folder has a code or pickle file. Its Model scan card in Manage workloads shows the details.'));
    assert.equal(ui.by('Stop checks').visible, false);
    assert.deepEqual(ui.logs, []);
});

test('the done page shows the file that each check reads', async () => {
    const status = {version: 1, models: [unchecked('qwen', 'Qwen')]};
    const reading = {file: 'model-00002-of-00004.safetensors', index: 3, files: 6, bytes: 3 * 2 ** 30, totalBytes: 12 * 2 ** 30};
    const ui = await launch(withResponses({'model-status': status, 'model-check': modelResults({qwen: passed('qwen', 'Qwen')})}, {deferAction: 'model-check', progress: {'model-check': [reading]}}));
    await reachFinish(ui);
    await ui.by('Finish setup').emit('clicked'); await settle();
    assert.ok(shown(ui, 'Checking the model of Qwen… Setup reads every model file, which can take several minutes for a large model. Reading model-00002-of-00004.safetensors, file 3 of 6. 25% of 12.0 GiB read.'));
    ui.finish(); await settle();
    assert.ok(shown(ui, 'Qwen is ready to start.'));
});

test('Stop checks stops the running check and skips the rest', async () => {
    const status = {version: 1, models: [unchecked('qwen', 'Qwen'), unchecked('coder', 'Coder')]};
    const ui = await launch(withResponses({
        'model-status': status, 'model-check': modelResults({qwen: passed('qwen', 'Qwen'), coder: passed('coder', 'Coder')})}, {deferAction: 'model-check'}));
    await reachFinish(ui);
    await ui.by('Finish setup').emit('clicked'); await settle();
    ui.by('Stop checks').emit('clicked'); await settle();
    assert.equal(checkCalls(ui)[0].killed, true, 'the llm-setup process was stopped');
    assert.equal(checkCalls(ui).length, 1, 'the next check does not start');
    assert.ok(shown(ui, 'The check of Qwen was stopped. Setup stored nothing. Qwen cannot start until a check allows it.'));
    assert.ok(shown(ui, 'Coder was not checked. It cannot start until a check allows it. Run the checks on its Model scan card in Manage workloads.'));
    assert.equal(ui.by('Stop checks').visible, false);
    assert.deepEqual(ui.logs, [], 'a stopped check is not a failure');
});

test('a failed check names its fix and the next check still runs', async () => {
    const status = {version: 1, models: [unchecked('qwen', 'Qwen'), unchecked('coder', 'Coder')]};
    const ui = await launch(withResponses({
        'model-status': status, 'model-check': modelResults({qwen: passed('other', 'Other'), coder: passed('coder', 'Coder')})}));
    await reachFinish(ui);
    await ui.by('Finish setup').emit('clicked'); await settle(); await settle();
    assert.ok(shown(ui, 'The check of Qwen did not finish. Setup stored nothing. Run the checks again on its Model scan card in Manage workloads.'));
    assert.ok(shown(ui, 'Coder is ready to start.'));
    assert.deepEqual(ui.logs, ['llm-setup model-check failed: The result is not for this workload.']);
});

test('closing the window during a check stops it', async () => {
    const ui = await launch(withResponses({
        'model-status': {version: 1, models: [unchecked('qwen', 'Qwen')]}, 'model-check': modelResults({qwen: passed('qwen', 'Qwen')})}, {deferAction: 'model-check'}));
    await reachFinish(ui);
    await ui.by('Finish setup').emit('clicked'); await settle();
    ui.by('Close').emit('clicked'); await settle();
    assert.equal(checkCalls(ui)[0].killed, true);
});

test('Finish setup with no blocked model shows no checks', async () => {
    const ui = await launch(withResponses({ 'model-status': {version: 1, models: [passed('qwen', 'Qwen')]}}));
    await reachFinish(ui);
    await ui.by('Finish setup').emit('clicked'); await settle();
    assert.equal(checkCalls(ui).length, 0);
    assert.equal(ui.visible(ui.by('Model checks')), false);
});

test('an unchanged setup is not applied again, and Check models runs the checks of blocked workloads', async () => {
    const responses = {validate: {changes: ['Reviewed change'], unchanged: true},
        'model-status': {version: 1, models: [unchecked('qwen', 'Qwen')]}, 'model-check': modelResults({qwen: passed('qwen', 'Qwen')})};
    const ui = await launch(withResponses(responses));
    await settle();
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await continueSetup(ui);
    ui.edit(ui.by('Model'), 'selected', 1);
    await continueSetup(ui);
    assert.equal(ui.by('Check models').visible, true);
    assert.ok(shown(ui, 'Nothing changed since the last Finish setup. Check models runs the model checks of the workloads that cannot start yet.'));
    await ui.by('Check models').emit('clicked'); await settle();
    assert.equal(ui.calls.some(call => call.argv[1] === 'apply'), false, 'nothing is applied again');
    assert.equal(heading(ui).label, 'Setup is complete');
    assert.ok(shown(ui, 'Nothing changed. Supervisor keeps the active configuration.'));
    assert.ok(shown(ui, 'Qwen is ready to start.'));
});

test('an unchanged setup without a blocked workload keeps Finish setup and applies nothing', async () => {
    const responses = {validate: {changes: ['Reviewed change'], unchanged: true}, 'model-status': {version: 1, models: [passed('qwen', 'Qwen')]}};
    const ui = await launch(withResponses(responses));
    await settle();
    await reachFinish(ui);
    assert.ok(shown(ui, 'Nothing changed since the last Finish setup. Supervisor keeps the active configuration.'));
    await ui.by('Finish setup').emit('clicked'); await settle();
    assert.equal(ui.calls.some(call => call.argv[1] === 'apply'), false);
    assert.equal(heading(ui).label, 'Setup is complete');
});

test('a change after an unchanged review brings back Finish setup and needs a new review', async () => {
    const responses = {validate: {changes: ['Reviewed change'], unchanged: true}, 'model-status': {version: 1, models: [unchecked('qwen', 'Qwen')]}};
    const ui = await launch(withResponses(responses));
    await settle();
    await reachFinish(ui);
    assert.equal(ui.by('Check models').visible, true);
    ui.edit(ui.by('NVIDIA GPU index'), 'text', '1', 'changed');
    assert.equal(ui.by('Finish setup').label, 'Finish setup');
    assert.equal(ui.by('Finish setup').sensitive, false, 'the edit needs a new review');
});

test('a failed status read after Finish says that no check ran and names the fix', async () => {
    const ui = await launch(withResponses({}, {fail: 'model-status'}));
    await reachFinish(ui);
    await ui.by('Finish setup').emit('clicked'); await settle();
    assert.equal(heading(ui).label, 'Setup is complete');
    assert.equal(checkCalls(ui).length, 0);
    assert.ok(shown(ui, 'Model checks'));
    assert.ok(shown(ui, 'Setup could not read the model check results, so it ran no checks. If a workload does not start, open Manage workloads and run the checks on its Model scan card.'));
});
