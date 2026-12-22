import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';
import {joinLabels} from './progress.mjs';

const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}, expectedRevision: 7};
const endpoint = 'http://127.0.0.1:8000';
const installation = {app: 'vllm', label: 'vllm', unit: 'vllm.service', endpoint, recognized: true, configurationStatus: 'ready', instanceStatus: 'not-running',
    models: [{id: 'a', label: 'Model A'}, {id: 'b', label: 'Model B'}],
    binding: {unit: 'vllm.service', cgroup: '/trusted', healthURL: `${endpoint}/health`, instance: 'local', model: '', launchFile: '/trusted/unit'}};
function prepared(owned) {
    return ({draft}) => ({profile: {id: draft.id, label: 'Chat model', unit: draft.binding.unit, cgroup: '/trusted', healthURL: `${endpoint}/health`, adapter: 'systemd', bootPolicy: 'stop-to-idle',
        nativeModel: {runtime: draft.app, instance: 'local', model: draft.model, endpoint, launchFile: '/trusted/unit', ...(owned ? {owned: {port: 8000, artifactSandbox: true}} : {})}}});
}
function start(deferAction, {owned = false, fail, deferOccurrence = null} = {}) {
    return launch({deferAction, deferOccurrence, fail, responses: {discover: {request: structuredClone(request), units: [], applications: [installation]},
        prepare: prepared(owned), fingerprint: {sha256: 'fresh'}, 'sandbox-check': {status: 'ready', profileInstalled: true}}});
}
const settle = async () => { for (let turn = 0; turn < 5; turn++) await new Promise(resolve => setImmediate(resolve)); };
// The footer spinner sits next to the Set up later button.
const spinner = ui => ui.widgets.find(widget => widget.widgetType === 'Spinner' && ui.widgets.some(parent => parent.children.includes(widget) && parent.children.includes(ui.by('Set up later'))));
async function chooseModel(ui) {
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await ui.by('Continue').emit('clicked');
    ui.edit(ui.by('Model'), 'selected', 1);
}
function assertWorking(ui, text) {
    assert.equal(spinner(ui).visible, true, `the spinner runs during: ${text}`);
    assert.equal(spinner(ui).spinning, true);
    assert.ok(ui.visible(ui.by(text)), `the status line reads: ${text}`);
}

test('joinLabels lists one, two or more application names', () => {
    assert.equal(joinLabels([]), '');
    assert.equal(joinLabels(['vLLM']), 'vLLM');
    assert.equal(joinLabels(['ComfyUI', 'vLLM']), 'ComfyUI and vLLM');
    assert.equal(joinLabels(['A', 'B', 'C']), 'A, B and C');
});

test('the first discovery shows the spinner until it ends', async () => {
    const ui = await start('discover');
    assertWorking(ui, 'Checking your desktop and available services…');
    ui.finish(); await settle();
    assert.equal(spinner(ui).visible, false);
    assert.equal(ui.visible(ui.by('Checking your desktop and available services…')), false);
});

for (const [action, text, owned] of [
    ['prepare', 'Checking vLLM without starting anything…', false],
    ['fingerprint', 'Reading the launch file of Chat model…', false],
    ['validate', 'Checking the configuration…', false],
    ['verify-bindings', 'Checking that each workload matches its service…', false],
    ['sandbox-check', 'Checking the vLLM sandbox…', true],
]) {
    test(`Continue names the ${action} step while it runs, then shows the result`, async () => {
        const ui = await start(action, {owned});
        await chooseModel(ui);
        const continuing = ui.by('Continue').emit('clicked'); await settle();
        assertWorking(ui, text);
        ui.finish(); await continuing; await settle();
        assert.equal(spinner(ui).visible, false, 'the spinner stops when the step ends');
        assert.equal(ui.visible(ui.by(text)), false, 'the step text goes');
        assert.ok(ui.visible(ui.by('Finish setup')), 'the review reached Ready to finish');
        assert.ok(ui.widgets.some(widget => ui.visible(widget) && widget.label?.startsWith('Finish setup allows Supervisor to start and stop these workloads.')));
    });
}

test('a failed step stops the spinner and leaves no step text behind', async () => {
    const ui = await start('unused', {fail: 'validate'});
    await chooseModel(ui);
    await ui.by('Continue').emit('clicked'); await settle();
    assert.equal(spinner(ui).visible, false);
    assert.equal(ui.visible(ui.by('Checking the configuration…')), false);
    assert.ok(ui.visible(ui.by('Continue')), 'the user can correct and continue again');
});

test('Use installation in the settings of ComfyUI stops the spinner after its review', async () => {
    const comfyui = {app: 'comfyui', label: 'ComfyUI', unit: 'comfyui.service', endpoint: 'http://127.0.0.1:8188', location: '/services/comfyui.service', recognized: true,
        instanceStatus: 'not-running', configurationStatus: 'ready', binding: {unit: 'comfyui.service', cgroup: '/comfyui', healthURL: 'http://127.0.0.1:8188/system_stats'}};
    const profile = {id: 'images', label: 'ComfyUI', adapter: 'systemd', unit: comfyui.unit, cgroup: '/comfyui', healthURL: comfyui.binding.healthURL,
        bootPolicy: 'stop-to-idle', launchBinding: {runtime: 'comfyui', launchFile: '/services/comfyui.service'}};
    const ui = await launch({deferAction: 'validate', responses: {discover: {request: structuredClone(request), units: [], applications: [comfyui]}, prepare: {profile}}});
    await ui.click('Settings for ComfyUI');
    const using = ui.by('Use installation').emit('clicked'); await settle();
    assertWorking(ui, 'Checking the configuration…');
    ui.finish(); await using; await settle();
    assert.ok(ui.visible(ui.by('Finish setup')), 'the review reached Ready to finish');
    assert.equal(ui.calls.some(call => call.argv[1] === 'sandbox-check'), false, 'ComfyUI needs no sandbox check');
    assert.equal(spinner(ui).visible, false, 'the spinner stops without a sandbox check');
    assert.equal(spinner(ui).spinning, false);
});
