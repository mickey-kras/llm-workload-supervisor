import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';
import {libraryStatus, mergeLibraryModels, modelSource, withLibrary} from './model-source.mjs';

const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}, expectedRevision: 7};
const endpoint = 'http://127.0.0.1:8000';
const managed = models => ({app: 'vllm', label: 'vLLM', sourceKind: 'owned', reference: '/opt/vllm/bin/vllm', referenceKind: 'application', installed: true, recognized: true,
    configurationStatus: 'model-required', instanceStatus: 'installed', inventoryStatus: 'available', models,
    binding: {instance: 'local', owned: {executable: '/opt/vllm/bin/vllm', port: 9000}}});
const service = {app: 'vllm', label: 'vllm', unit: 'vllm.service', endpoint, recognized: true, configurationStatus: 'ready', instanceStatus: 'not-running', inventoryStatus: 'available',
    models: [{id: 'a', label: 'Model A'}, {id: 'b', label: 'Model B'}],
    binding: {unit: 'vllm.service', cgroup: '/trusted', healthURL: `${endpoint}/health`, instance: 'local', model: '', launchFile: '/trusted/unit'}};
const llama = {id: '/models/Llama', label: 'Llama', source: 'library', locality: 'local'};
const qwen = {id: '/models/Qwen9', label: 'Qwen9', source: 'library', locality: 'local', architecture: 'Qwen9ForCausalLM', architectureSupport: 'unlisted'};
const mamba = {id: '/models/Mamba', label: 'Mamba', source: 'directory', locality: 'local'};
const heading = ui => ui.widgets.find(widget => widget.cssClasses?.includes('title-1'));
const choices = ui => {
    const list = ui.by('Model').model;
    return Array.from({length: list.get_n_items()}, (_, index) => list.get_string(index));
};
const status = (ui, text) => ui.widgets.find(widget => widget.label === text && ui.visible(widget));

async function modelsStep(candidate, options = {}) {
    const ui = await launch({deferAction: 'unused', filePath: '/models', ...options,
        responses: {discover: {request: structuredClone(request), units: [], applications: [candidate]}, fingerprint: {sha256: 'fresh'}, ...options.responses}});
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await ui.by('Continue').emit('clicked');
    assert.equal(heading(ui).label, 'Choose models');
    return ui;
}
async function chooseFolder(ui) {
    await ui.click('Choose another model…');
    await ui.click('Choose your models folder…');
    await new Promise(resolve => setImmediate(resolve));
}

test('the models folder lists its models for a vLLM that Supervisor starts', async () => {
    const ui = await modelsStep(managed([]), {responses: {'model-library': input => ({version: 1, folder: input.folder, models: [llama, qwen]})}});
    assert.deepEqual(choices(ui), ['Choose your models folder to list models']);
    await chooseFolder(ui);
    const call = ui.calls.find(item => item.argv[1] === 'model-library');
    assert.deepEqual(JSON.parse(call.input), {version: 1, folder: '/models', executable: '/opt/vllm/bin/vllm'});
    assert.deepEqual(choices(ui), ['Choose a model...', 'Llama', 'Qwen9 (not listed by this vLLM)']);
    assert.ok(status(ui, 'Setup found 2 models in /models. Choose one in the Model list.'));
    assert.equal(ui.by('Download command').label, 'hf download ORG/MODEL --local-dir /models/MODEL', 'the download command names the folder');
    ui.edit(ui.by('Model'), 'selected', 1);
    assert.equal(ui.by('Model directory').text, '/models/Llama');
    await ui.by('Continue').emit('clicked');
    assert.notEqual(heading(ui).label, 'Choose models', 'a model from the folder completes the step');
});

test('a folder with one model chooses it with its folder for the launch', async () => {
    const ui = await modelsStep(managed([]), {responses: {'model-library': {version: 1, folder: '/models', models: [llama]}}});
    await chooseFolder(ui);
    assert.equal(ui.by('Model').selected, 1);
    assert.equal(ui.by('Model directory').text, '/models/Llama', 'the launch has the folder of the model');
    assert.ok(status(ui, 'Setup found 1 model in /models. Choose one in the Model list.'));
    await ui.by('Continue').emit('clicked');
    const render = ui.calls.find(item => item.argv[1] === 'render-owned');
    assert.equal(JSON.parse(render.input).binding?.owned?.modelPath ?? JSON.parse(render.input).draft?.binding?.owned?.modelPath, '/models/Llama');
});

test('an executable chosen by hand lists the models of the folder too', async () => {
    const paths = ['/installed/vllm', '/models', '/models'];
    const ui = await launch({deferAction: 'unused', filePath: () => paths.shift(),
        responses: {discover: {request: structuredClone(request), units: [], applications: []}, 'model-library': {version: 1, folder: '/models', models: [llama, qwen]}}});
    await ui.click('Settings for vLLM'); await ui.click('Change installation…'); await ui.click('Choose installed executable…');
    await ui.click('Back'); await ui.click('Advanced settings'); await ui.click('Review changes');
    assert.equal(heading(ui).label, 'Choose models');
    await chooseFolder(ui);
    assert.deepEqual(JSON.parse(ui.calls.find(item => item.argv[1] === 'model-library').input), {version: 1, folder: '/models', executable: '/installed/vllm'});
    assert.deepEqual(choices(ui), ['Choose a model...', 'Llama', 'Qwen9 (not listed by this vLLM)']);
    await ui.click('Choose your models folder…');
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(choices(ui), ['Choose a model...', 'Llama', 'Qwen9 (not listed by this vLLM)'], 'a second choice lists each model once');
});

test('an executable chosen in place of a service lists the folder, not the model of the service', async () => {
    const paths = ['/installed/vllm', '/models'];
    const ui = await launch({deferAction: 'unused', filePath: () => paths.shift(),
        responses: {discover: {request: structuredClone(request), units: [], applications: [service]}, fingerprint: {sha256: 'fresh'}, 'model-library': {version: 1, folder: '/models', models: [llama, qwen]}}});
    await ui.click('Settings for vLLM'); await ui.click('Change installation…'); await ui.click('Choose installed executable…');
    await ui.by('Choose your models folder…').emit('clicked');
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(choices(ui), ['Choose a model...', 'Llama', 'Qwen9 (not listed by this vLLM)']);
    assert.equal(ui.by('Model').visible, true);
});

test('Check again lists the models folder of this session again', async () => {
    const paths = ['/installed/vllm', '/models'];
    const found = [[llama], [llama, qwen]];
    const ui = await launch({deferAction: 'unused', filePath: () => paths.shift(),
        responses: {discover: {request: structuredClone(request), units: [], applications: []}, 'model-library': () => ({version: 1, folder: '/models', models: found.shift()}),
            probe: {...managed([]), reference: '/installed/vllm', binding: {instance: 'local', owned: {executable: '/installed/vllm', port: 9000}}}}});
    await ui.click('Settings for vLLM'); await ui.click('Change installation…'); await ui.click('Choose installed executable…');
    await ui.by('Choose your models folder…').emit('clicked');
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(choices(ui).slice(1), ['Llama']);
    await ui.by('Check again').emit('clicked');
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(ui.calls.filter(item => item.argv[1] === 'model-library').length, 2);
    assert.deepEqual(choices(ui).slice(1), ['Llama', 'Qwen9 (not listed by this vLLM)'], 'a model downloaded since then shows');
});

test('a second choice of the folder keeps the listed models once', async () => {
    const ui = await modelsStep(managed([mamba, llama]), {responses: {'model-library': {version: 1, folder: '/models', models: [llama, qwen]}}});
    await chooseFolder(ui);
    await ui.click('Choose your models folder…');
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(choices(ui), ['Choose a model...', 'Mamba', 'Llama', 'Qwen9 (not listed by this vLLM)']);
});

test('a folder without model folders says what a model folder is', async () => {
    const ui = await modelsStep(managed([]), {responses: {'model-library': {version: 1, folder: '/models', models: []}}});
    await chooseFolder(ui);
    assert.ok(status(ui, 'No model folder is in /models. A model folder holds a config.json file. Choose the folder that holds your model folders.'));
    assert.deepEqual(choices(ui), ['Choose your models folder to list models']);
});

test('an existing service keeps its own model when a models folder is chosen', async () => {
    const ui = await modelsStep(service, {responses: {'model-library': {version: 1, folder: '/models', models: [llama]}}});
    const before = choices(ui);
    await chooseFolder(ui);
    assert.deepEqual(JSON.parse(ui.calls.find(item => item.argv[1] === 'model-library').input), {version: 1, folder: '/models'});
    assert.deepEqual(choices(ui), before);
    assert.ok(status(ui, 'Setup found 1 model in /models. This installation keeps the model of its service. The list is for a vLLM that Supervisor starts.'));
});

test('a models folder that setup cannot read reports the problem', async () => {
    const ui = await modelsStep(managed([mamba, llama]), {fail: 'model-library', stderr: {'model-library': 'choose an existing folder; a link is not accepted'}});
    await chooseFolder(ui);
    assert.ok(status(ui, 'Setup could not read the models folder. Choose another folder.'));
    assert.deepEqual(choices(ui), ['Choose a model...', 'Mamba', 'Llama']);
});

test('a dismissed or failed folder dialog calls no backend action', async () => {
    const dismissed = Object.assign(new Error('dismissed'), {matches: () => true});
    for (const [fileError, filePath, text] of [[dismissed, '/models', null], [new Error('portal failed'), '/models', 'File selection failed: portal failed'], [null, null, null]]) {
        const ui = await modelsStep(managed([mamba, llama]), {fileError, filePath});
        await chooseFolder(ui);
        assert.equal(ui.calls.some(item => item.argv[1] === 'model-library'), false);
        if (text) assert.ok(status(ui, text));
    }
});

test('the library helpers merge models and put the chosen folder first', () => {
    assert.deepEqual(mergeLibraryModels([llama], [llama, qwen]), [llama, qwen]);
    assert.deepEqual(withLibrary({libraries: ['/a', '/b'], gpuMemoryMiB: 1}, '/b'), {libraries: ['/b', '/a'], gpuMemoryMiB: 1});
    assert.equal(libraryStatus({folder: '/models', models: [llama]}, true), 'Setup found 1 model in /models. Choose one in the Model list.');
    assert.match(modelSource('vllm').text, /Then select Choose another model and Choose your models folder, and choose that folder\./);
});
