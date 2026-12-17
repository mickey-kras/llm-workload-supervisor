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
