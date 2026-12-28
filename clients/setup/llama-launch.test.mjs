import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';
import {unsupportedDraft} from './onboarding.mjs';
import {libraryStatus, modelSource} from './model-source.mjs';
import {ownedNumbersProblem} from './review.mjs';

const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}, expectedRevision: 7};
const discover = applications => ({request: structuredClone(request), units: [], applications});
const heading = ui => ui.widgets.find(widget => widget.cssClasses?.includes('title') && ui.visible(widget)) ?? ui.widgets.find(widget => widget.cssClasses?.includes('title-1'));
const executable = '/opt/llama.cpp/llama-server';
// ownedProfile answers render-owned as the backend does: the profile has
// the launch of the draft, with the GGUF file that setup reads.
function ownedProfile({draft}) {
    const owned = {...draft.binding.owned, alias: draft.binding.owned.alias ?? draft.id, llama: {...draft.binding.owned.llama, file: 'model.Q6_K.gguf'}};
    return {profile: {id: draft.id, label: draft.label, adapter: 'systemd', bootPolicy: 'stop-to-idle', unit: `lws-owned-${draft.id}.service`,
        cgroup: '/owned', healthURL: `http://127.0.0.1:${owned.port}/health`, nativeModel: {runtime: draft.app, instance: draft.binding.instance,
            model: owned.alias, endpoint: `http://127.0.0.1:${owned.port}`, launchFile: '/owned.service', launchSHA256: 'fixture', owned}}};
}
const installed = (owned = {}) => ({app: 'llama.cpp', label: 'llama.cpp', sourceKind: 'owned', recognized: true, configurationStatus: 'model-required', instanceStatus: 'installed',
    reference: executable, referenceKind: 'application', models: [],
    binding: {instance: 'instance-llama', owned: {executable, port: 8080, llama: {gpuLayers: 'all'}, ...owned}}});

test('llama.cpp: an executable and a GGUF folder make a managed launch for review', async () => {
    const paths = [executable, '/models/qwen-gguf'];
    const ui = await launch({deferAction: 'unused', filePath: () => paths.shift(), responses: {discover: discover([]), 'render-owned': ownedProfile}});
    await ui.click('Settings for llama.cpp'); await ui.click('Change installation…');
    // Setup does not adopt a running llama-server or a service of the owner.
    assert.equal(ui.visible(ui.by('Application address')), false);
    assert.equal(ui.visible(ui.by('Choose application address…')), false);
    assert.equal(ui.widgets.some(widget => widget.title === 'Existing user service' && widget.widgetType === 'EntryRow'), false);
    await ui.click('Choose installed executable…');
    assert.equal(ui.calls.some(call => call.argv[1] === 'render-owned'), false);
    await ui.click('Back'); await ui.click('Advanced settings'); await ui.click('Review changes');
    assert.equal(heading(ui).label, 'Choose models');
    await ui.click('Choose another model…');
    await ui.click('Choose model folder...');
    await ui.click('Continue');
    assert.equal(heading(ui).label, 'Ready to finish');
    const rendered = JSON.parse(ui.calls.find(call => call.argv[1] === 'render-owned').input).draft;
    assert.equal(rendered.app, 'llama.cpp');
    assert.deepEqual(rendered.binding.owned, {executable, port: 8080, modelPath: '/models/qwen-gguf', llama: {gpuLayers: 'all'}});
    assert.equal(rendered.endpoint, undefined);
    // The catalog needs the version of a llama-server launch.
    const validated = JSON.parse(ui.calls.find(call => call.argv[1] === 'validate').input).catalog;
    assert.equal(validated.version, 9);
    assert.equal(validated.profiles[0].nativeModel.owned.llama.file, 'model.Q6_K.gguf');
    assert.equal(ui.calls.some(call => ['prepare', 'fingerprint', 'apply'].includes(call.argv[1])), false);
});

test('llama.cpp: the launch has llama-server options and no vLLM option', async () => {
    const ui = await launch({deferAction: 'unused', filePath: '/models/qwen-gguf', responses: {discover: discover([installed()]), 'render-owned': ownedProfile}});
    await ui.click('Settings for llama.cpp'); await ui.click('Advanced settings'); await ui.click('Launch details');
    for (const absent of ['Pin the KV cache and batching defaults', 'Keep vLLM caches between runs', 'Use the compatible tokenizer (no custom code)', 'Maximum model length'])
        assert.equal(ui.widgets.some(widget => widget.app === undefined && (widget.label === absent || widget.title === absent) && ui.visible(widget)), false, absent);
    assert.equal(ui.by('Launch port').text, '8080');
    assert.equal(ui.by('GPU layers (all, or a number)').text, 'all');
    ui.edit(ui.by('Context size (tokens)'), 'text', '65536');
    ui.edit(ui.by('Requests at the same time (slots)'), 'text', '2');
    ui.edit(ui.by('Folder of the CUDA libraries (optional)'), 'text', ' /opt/llama.cpp/cuda ');
    ui.edit(ui.by('Model directory'), 'text', '/models/qwen-gguf');
    for (const [title, text, message] of [['GPU layers (all, or a number)', 'auto', /GPU layers must be all/], ['Requests at the same time (slots)', '65', /at most 64 slots/], ['Launch port', 'x', /whole numbers/]]) {
        const row = ui.by(title); const before = row.text;
        ui.edit(row, 'text', text);
        await ui.click('Preview managed launch and add for review');
        assert.ok(ui.widgets.some(widget => message.test(widget.label ?? '')), `${title} = ${text}`);
        ui.edit(row, 'text', before);
    }
    assert.equal(ui.calls.some(call => call.argv[1] === 'render-owned'), false);
    await ui.click('Preview managed launch and add for review');
    const rendered = JSON.parse(ui.calls.find(call => call.argv[1] === 'render-owned').input).draft;
    assert.deepEqual(rendered.binding.owned, {executable, port: 8080, modelPath: '/models/qwen-gguf', maxModelLen: 65536,
        llama: {gpuLayers: 'all', parallel: 2, libraryPath: '/opt/llama.cpp/cuda'}});
});

test('llama.cpp: the models folder lists GGUF folders and names what a model folder holds', async () => {
    const library = {version: 1, folder: '/models', models: [{id: '/models/qwen-gguf', label: 'qwen-gguf', source: 'library', loaded: 'unknown', locality: 'local'}]};
    const ui = await launch({deferAction: 'unused', filePath: '/models', responses: {discover: discover([installed()]), 'model-library': library, 'render-owned': ownedProfile}});
    await ui.click('Settings for llama.cpp'); await ui.leaveSettings(); await ui.click('Continue');
    assert.equal(heading(ui).label, 'Choose models');
    // Setup downloads safetensors models only.
    assert.equal(ui.widgets.some(widget => widget.label === 'Where to get a model' && ui.visible(widget)), false);
    await ui.click('Choose another model…'); await ui.click('Choose your models folder…');
    assert.deepEqual(JSON.parse(ui.calls.find(call => call.argv[1] === 'model-library').input), {version: 1, folder: '/models', executable});
    await ui.click('Continue');
    const rendered = JSON.parse(ui.calls.find(call => call.argv[1] === 'render-owned').input).draft;
    assert.equal(rendered.binding.owned.modelPath, '/models/qwen-gguf');
    assert.match(rendered.id, /^llama-cpp-/);
    assert.match(libraryStatus({folder: '/models', models: []}, true, 'llama.cpp'), /holds one GGUF file/);
    assert.match(libraryStatus({folder: '/models', models: []}, true), /holds a config\.json file/);
    assert.equal(modelSource('llama.cpp'), null);
});

test('llama.cpp: a workload opens in the editor with its llama-server options and keeps them', async () => {
    const gguf = {id: 'gguf', label: 'GGUF', adapter: 'systemd', bootPolicy: 'stop-to-idle', unit: 'lws-owned-gguf.service', nativeModel: {runtime: 'llama.cpp', instance: 'gguf', model: 'gguf', endpoint: 'http://127.0.0.1:8013',
        owned: {executable, modelPath: '/models/gguf', port: 8013, maxModelLen: 4096, alias: 'gguf', llama: {file: 'model.gguf', gpuLayers: '40', parallel: 2}}}};
    const ui = await launch({profiles: [gguf], deferAction: 'unused', responses: {'render-owned': ownedProfile}});
    await ui.click('Settings for llama.cpp'); await ui.click('Advanced settings'); await ui.click('Launch details');
    assert.equal(ui.by('Launch port').text, '8013');
    assert.equal(ui.by('GPU layers (all, or a number)').text, '40');
    assert.equal(ui.by('Requests at the same time (slots)').text, '2');
    assert.equal(ui.by('Served model name').text, 'gguf');
    ui.edit(ui.by('Requests at the same time (slots)'), 'text', '4');
    await ui.click('Preview managed launch and add for review');
    const rendered = JSON.parse(ui.calls.find(call => call.argv[1] === 'render-owned').input).draft;
    assert.equal(rendered.id, 'gguf');
    assert.deepEqual(rendered.binding.owned, {executable, modelPath: '/models/gguf', port: 8013, maxModelLen: 4096, alias: 'gguf', llama: {gpuLayers: '40', parallel: 4}});
    // The draft of the workload carries its address. Setup continues with it.
    assert.equal(rendered.endpoint, 'http://127.0.0.1:8013');
    const again = await launch({profiles: [gguf], deferAction: 'unused', responses: {'render-owned': ownedProfile}});
    await again.click('Settings for llama.cpp'); await again.click('Advanced settings'); await again.click('Launch details');
    again.edit(again.by('Requests at the same time (slots)'), 'text', '4');
    await again.leaveSettings(); await again.click('Continue');
    assert.equal(again.widgets.some(widget => /Remove unsupported saved selections/.test(widget.label ?? '') && again.visible(widget)), false);
    assert.equal(JSON.parse(again.calls.find(call => call.argv[1] === 'render-owned').input).draft.binding.owned.llama.parallel, 4);
});

test('llama.cpp: Check again checks the executable of a workload, not its address', async () => {
    const gguf = {id: 'gguf', label: 'GGUF', adapter: 'systemd', bootPolicy: 'stop-to-idle', unit: 'lws-owned-gguf.service', nativeModel: {runtime: 'llama.cpp', instance: 'gguf', model: 'gguf', endpoint: 'http://127.0.0.1:8013',
        owned: {executable, modelPath: '/models/gguf', port: 8013, maxModelLen: 4096, alias: 'gguf', llama: {file: 'model.gguf', gpuLayers: 'all'}}}};
    const ui = await launch({profiles: [gguf], deferAction: 'unused', responses: {probe: installed({port: 8013, modelPath: '/models/gguf'}), 'render-owned': ownedProfile}});
    await ui.click('Settings for llama.cpp'); await ui.click('View details'); await ui.click('Check again');
    assert.deepEqual(JSON.parse(ui.calls.find(call => call.argv[1] === 'probe').input), {app: 'llama.cpp', reference: executable, referenceKind: 'application'});
    // The address and the launch of the workload are not overrides.
    assert.equal(ui.widgets.some(widget => ui.visible(widget) && widget.label?.includes?.('Open Change installation… to correct the saved address')), false);
    assert.equal(ui.visible(ui.by('Configuration needs attention')), false);
    // The check keeps the launch of the workload.
    await ui.click('Back'); await ui.click('Advanced settings'); await ui.click('Launch details');
    assert.equal(ui.by('Launch port').text, '8013');
    assert.equal(ui.by('Model directory').text, '/models/gguf');
});

test('llama.cpp: a service of the owner is not an installation choice', async () => {
    const service = {app: 'llama.cpp', label: 'llama.cpp', sourceKind: 'configuration', unit: 'llama.service', cgroup: '/user/llama.service', reference: 'llama.service', referenceKind: 'configuration',
        recognized: false, instanceStatus: 'unsupported', configurationStatus: 'unsupported', models: []};
    const paths = [executable, '/models/qwen-gguf'];
    const ui = await launch({deferAction: 'unused', filePath: () => paths.shift(), responses: {discover: discover([service]), 'render-owned': ownedProfile}});
    await ui.click('Settings for llama.cpp'); await ui.click('Change installation…');
    assert.equal(ui.widgets.some(widget => (widget.accessibleProperties?.label ?? '').includes('llama.service')), false);
    // The owner can choose the executable in its place.
    await ui.click('Choose installed executable…');
    await ui.click('Back'); await ui.click('Advanced settings'); await ui.click('Launch details');
    assert.equal(ui.by('Installed executable').text, executable);
    ui.edit(ui.by('Model directory'), 'text', '/models/qwen-gguf');
    await ui.click('Preview managed launch and add for review');
    const rendered = JSON.parse(ui.calls.find(call => call.argv[1] === 'render-owned').input).draft;
    assert.equal(rendered.binding.unit, undefined);
    assert.equal(rendered.binding.owned.executable, executable);
});

test('llama.cpp: a draft in progress opens in the editor, and a draft of an earlier release can only be removed', async () => {
    assert.equal(unsupportedDraft({id: 'a', app: 'llama.cpp'}), false);
    assert.equal(unsupportedDraft({id: 'a', app: 'llama.cpp', reference: executable, referenceKind: 'application', binding: {instance: 'local', owned: {executable, port: 8080}}}), false);
    assert.equal(unsupportedDraft({id: 'a', app: 'llama.cpp', endpoint: 'http://127.0.0.1:8080'}), true);
    assert.equal(unsupportedDraft({id: 'a', app: 'llama.cpp', endpoint: 'http://127.0.0.1:8080', binding: {instance: 'a', owned: {executable, port: 8080}}}), false);
    assert.equal(unsupportedDraft({id: 'a', app: 'llama.cpp', binding: {unit: 'llama.service'}}), true);
    assert.equal(unsupportedDraft({id: 'a', app: 'llama.cpp', reference: '/etc/llama.service', referenceKind: 'configuration'}), true);
    assert.equal(unsupportedDraft({id: 'a', app: 'ollama'}), true);
    assert.equal(unsupportedDraft({id: 'a', app: 'vllm', endpoint: 'http://127.0.0.1:8000'}), false);
    const drafts = [{id: 'draft-new', label: 'llama.cpp', app: 'llama.cpp'}];
    const ui = await launch({deferAction: 'unused', responses: {discover: discover([]), drafts: {version: 1, revision: 'saved', drafts}, 'save-drafts': {version: 1, revision: 'next'}}});
    assert.equal(ui.by('Use llama.cpp').active, true);
    assert.equal(ui.widgets.some(widget => /^Remove saved selection/.test(widget.label ?? '')), false);
    // Setup can save the draft before it has an executable.
    ui.by('Use ComfyUI').active = true;
    await ui.click('Setup settings'); await ui.click('Save selections for later');
    const saved = JSON.parse(ui.calls.findLast(call => call.argv[1] === 'save-drafts').input);
    assert.equal(saved.version, 1);
    assert.deepEqual(saved.drafts.map(draft => draft.app), ['llama.cpp', 'comfyui']);
    assert.equal(saved.drafts[0].binding, undefined);
});

test('llama.cpp: the launch numbers follow the rules of the backend', () => {
    const input = llama => ({binding: {owned: {port: 8080, llama}}});
    for (const llama of [undefined, {}, {gpuLayers: 'all'}, {gpuLayers: '0'}, {gpuLayers: '9999', parallel: 64}])
        assert.equal(ownedNumbersProblem(input(llama)), '');
    for (const llama of [{gpuLayers: 'auto'}, {gpuLayers: '10000'}, {gpuLayers: '-1'}, {parallel: 65}, {parallel: 1.5}, {parallel: Number('x')}])
        assert.notEqual(ownedNumbersProblem(input(llama)), '', JSON.stringify(llama));
    assert.equal(ownedNumbersProblem({binding: {unit: 'vllm.service'}}), '');
});
