import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';
import {adviceOf, fitText, libraryFolder, modelSource} from './model-source.mjs';

const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}, expectedRevision: 7};
const endpoint = 'http://127.0.0.1:8000';
const vllm = (models) => ({app: 'vllm', label: 'vllm', unit: 'vllm.service', endpoint, recognized: true, configurationStatus: 'ready', instanceStatus: 'not-running',
    inventoryStatus: 'available', models,
    binding: {unit: 'vllm.service', cgroup: '/trusted', healthURL: `${endpoint}/health`, instance: 'local', model: '', launchFile: '/trusted/unit'}});
const comfyui = {app: 'comfyui', label: 'ComfyUI', unit: 'comfyui.service', endpoint: 'http://127.0.0.1:8188', location: '/services/comfyui.service', recognized: true,
    instanceStatus: 'not-running', configurationStatus: 'ready', binding: {unit: 'comfyui.service', cgroup: '/comfyui', healthURL: 'http://127.0.0.1:8188/system_stats'}};
const heading = ui => ui.widgets.find(widget => widget.cssClasses?.includes('title-1'));

async function models(applications, extra = {}) {
    const ui = await launch({deferAction: 'unused', responses: {discover: {request: structuredClone(request), units: [], applications, ...extra}, fingerprint: {sha256: 'fresh'}}});
    for (const app of applications) ui.edit(ui.by(`Use ${app.app === 'vllm' ? 'vLLM' : 'ComfyUI'}`), 'active', true);
    await ui.by('Continue').emit('clicked');
    assert.equal(heading(ui).label, 'Choose models');
    return ui;
}
const source = ui => ui.widgets.find(widget => widget.widgetType === 'Button' && widget.label === 'Where to get a model');
const opened = ui => ui.visible(ui.widgets.find(widget => widget.label?.startsWith('Setup can download a model')));

test('with no model to choose, the model card opens where to get one, in the model library', async () => {
    const ui = await models([vllm([])], {modelLibraries: ['/mnt/models'], gpuMemoryMiB: 32607});
    const section = source(ui);
    assert.ok(section && ui.visible(section), 'the section is in the model card');
    assert.equal(opened(ui), true, 'it opens by itself when nothing can be chosen');
    await ui.click('Where to get a model');
    assert.equal(opened(ui), false, 'the button closes it');
    await ui.click('Where to get a model');
    const text = ui.widgets.find(widget => widget.label?.startsWith('Setup can download a model'));
    assert.ok(ui.visible(text));
    assert.match(text.label, /Enter the name from the model page and select Download\. The model goes into \/mnt\/models\./);
    assert.match(text.label, /Your GPU has 32 GiB of memory\. Choose a model whose files take at most about 23 GiB/);
    assert.ok(ui.visible(ui.by('hf download ORG/MODEL --local-dir /mnt/models/MODEL')));
    assert.equal(ui.by('hf download ORG/MODEL --local-dir /mnt/models/MODEL').selectable, true, 'the command can be copied');
});

test('with models to choose, where to get another one stays closed', async () => {
    const ui = await models([vllm([{id: 'a', label: 'Model A'}, {id: 'b', label: 'Model B'}])]);
    assert.ok(ui.visible(source(ui)));
    assert.equal(opened(ui), false);
    assert.equal(ui.visible(ui.by('hf download ORG/MODEL --local-dir /path/to/models/MODEL')), false);
});

test('ComfyUI chooses its models in its workflows, so its card has no download advice', async () => {
    const ui = await models([comfyui, vllm([])]);
    assert.equal(ui.widgets.filter(widget => widget.widgetType === 'Button' && widget.label === 'Where to get a model').length, 1, 'only vLLM has the advice');
});

test('the advice names a safe library folder and quotes it for the shell', () => {
    assert.equal(modelSource('vllm', {libraries: ["/home/u/My Models/"]}).command, "hf download ORG/MODEL --local-dir '/home/u/My Models'/MODEL");
    assert.equal(modelSource('vllm', {libraries: ["/m/it's"]}).command, "hf download ORG/MODEL --local-dir '/m/it'\\''s'/MODEL");
    for (const bad of ['relative/models', '/m/\u202emodels', `/${'a'.repeat(4096)}`, 7])
        assert.equal(modelSource('vllm', {libraries: [bad]}).command, 'hf download ORG/MODEL --local-dir /path/to/models/MODEL', String(bad));
    assert.match(modelSource('vllm').text, /First select Choose another model and Choose your models folder, and choose one folder for all your models\./);
    assert.equal(libraryFolder({libraries: ['relative', '/mnt/models/']}), '/mnt/models');
    assert.equal(libraryFolder({libraries: []}), '');
    assert.equal(modelSource('comfyui'), null);
});

test('size advice needs a known GPU memory', () => {
    assert.equal(fitText(24564), 'Your GPU has 24 GiB of memory. Choose a model whose files take at most about 17 GiB, so that the context fits too. A quantized model, for example 4-bit, takes less memory.');
    for (const unknown of [0, -1, 1.5, undefined, '32607']) assert.equal(fitText(unknown), '');
    assert.deepEqual(adviceOf(null), {libraries: [], gpuMemoryMiB: 0});
    assert.deepEqual(adviceOf({modelLibraries: 'x', gpuMemoryMiB: 8}), {libraries: [], gpuMemoryMiB: 8});
});
