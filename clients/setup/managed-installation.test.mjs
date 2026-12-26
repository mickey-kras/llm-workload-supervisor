import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';

const executable = '/opt/vllm/bin/vllm';
const modelPath = '/models/Chat';
const profile = {id: 'chat', label: 'vLLM - Chat', adapter: 'systemd', unit: 'lws-owned-vllm-chat.service', cgroup: '/owned', healthURL: 'http://127.0.0.1:8000/health',
    nativeModel: {runtime: 'vllm', model: modelPath, instance: 'chat', endpoint: 'http://127.0.0.1:8000', launchFile: '/trusted/unit', launchSHA256: 'digest',
        owned: {executable, port: 8000, maxModelLen: 4096, modelPath}}};
const managed = path => ({app: 'vllm', label: 'vLLM', sourceKind: 'owned', reference: path, referenceKind: 'application', installed: true, recognized: true,
    configurationStatus: 'model-required', instanceStatus: 'installed', inventoryStatus: 'available',
    models: [{id: modelPath, label: 'Chat'}, {id: '/models/Other', label: 'Other'}], binding: {instance: 'new', owned: {executable: path, port: 9000}}});
const endpoint = {app: 'vllm', label: 'vLLM', sourceKind: 'endpoint', endpoint: 'http://127.0.0.1:8000', instanceStatus: 'unreachable', models: []};

async function edit(applications, model = modelPath) {
    const saved = {...profile, nativeModel: {...profile.nativeModel, model}};
    const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: [saved]}, expectedRevision: 7};
    const ui = await launch({deferAction: 'unused', responses: {discover: {request, units: [], applications}, 'render-owned': {profile: saved}}});
    await ui.by('Edit application').emit('clicked');
    ui.by('Settings for vLLM').emit('clicked');
    return ui;
}
const shown = (ui, label) => ui.widgets.some(widget => widget.label === label && ui.visible(widget));

test('the settings of a managed workload name its installation', async () => {
    const ui = await edit([endpoint, managed('/opt/other/bin/vllm'), managed(executable)]);
    assert.ok(shown(ui, 'Executable: vllm'));
    assert.ok(shown(ui, 'Installed'));
    assert.ok(shown(ui, 'Ready for setup'));
    assert.equal(shown(ui, 'No installation selected'), false);
    assert.equal(ui.by('Use installation').sensitive, true);
    assert.equal(ui.by('Model').selected, 1, 'its model stays selected');
    await ui.click('Use installation');
    assert.ok(shown(ui, 'Choose models'), 'with several models, setup asks for the model');
    await ui.click('Continue');
    const {draft} = JSON.parse(ui.calls.find(call => call.argv[1] === 'render-owned').input);
    assert.deepEqual(draft.binding, {instance: 'chat', owned: {executable, port: 8000, maxModelLen: 4096, modelPath}}, 'the launch settings are kept');
});

test('a managed launch with an alias keeps its model folder selected', async () => {
    const ui = await edit([managed(executable)], 'my-alias');
    assert.equal(ui.by('Model').selected, 1);
});

test('a managed workload whose executable is gone says so, and selects no other installation', async () => {
    const ui = await edit([endpoint]);
    assert.ok(shown(ui, 'Executable: vllm'));
    assert.ok(shown(ui, 'The installation of this workload was not detected. Check that its executable still exists, or choose another installation.'));
    assert.equal(ui.by('Use installation').sensitive, false);
});

test('the first screen counts the managed workloads when each installation is detected', async () => {
    const second = {...profile, id: 'code', unit: 'lws-owned-vllm-code.service', nativeModel: {...profile.nativeModel, instance: 'code', owned: {...profile.nativeModel.owned, executable: '/opt/other/bin/vllm', port: 8001}}};
    const start = (profiles, applications) => launch({deferAction: 'unused', responses: {discover: {request: {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles}, expectedRevision: 7}, units: [], applications}}});
    const both = [endpoint, managed(executable), managed('/opt/other/bin/vllm')];
    assert.ok(shown(await start([profile], both), 'Installed · 1 workload set up'));
    assert.ok(shown(await start([profile, second], both), 'Installed · 2 workloads set up'));
    assert.ok(shown(await start([profile, second], [endpoint, managed(executable)]), 'Installed · Choose an existing model'), 'a missing installation is not hidden');
});
