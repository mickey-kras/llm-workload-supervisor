import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';
import {downloadText, needsFolder, needsName, validModelName} from './model-source.mjs';

const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}, expectedRevision: 7};
const endpoint = 'http://127.0.0.1:8000';
const managed = models => ({app: 'vllm', label: 'vLLM', sourceKind: 'owned', reference: '/opt/vllm/bin/vllm', referenceKind: 'application', installed: true, recognized: true,
    configurationStatus: 'model-required', instanceStatus: 'installed', inventoryStatus: 'available', models,
    binding: {instance: 'local', owned: {executable: '/opt/vllm/bin/vllm', port: 9000}}});
const service = {app: 'vllm', label: 'vllm', unit: 'vllm.service', endpoint, recognized: true, configurationStatus: 'ready', instanceStatus: 'not-running', inventoryStatus: 'available',
    models: [{id: 'a', label: 'Model A'}, {id: 'b', label: 'Model B'}],
    binding: {unit: 'vllm.service', cgroup: '/trusted', healthURL: `${endpoint}/health`, instance: 'local', model: '', launchFile: '/trusted/unit'}};
const llama = {id: '/models/Llama', label: 'Llama', source: 'library', locality: 'local'};
const qwen = {id: '/models/Qwen9', label: 'Qwen9', source: 'library', locality: 'local'};
const heading = ui => ui.widgets.find(widget => widget.cssClasses?.includes('title-1'));
const name = ui => ui.by('Model name on Hugging Face (ORG/MODEL)');
const said = (ui, text) => ui.widgets.some(widget => widget.label === text && ui.visible(widget));
const settle = () => new Promise(resolve => setImmediate(resolve));
const downloads = ui => ui.calls.filter(item => item.argv[1] === 'model-download');

async function modelsStep(candidate, options = {}) {
    const ui = await launch({deferAction: 'unused', ...options,
        responses: {discover: {request: structuredClone(request), units: [], applications: [candidate], modelLibraries: ['/models'], ...options.discovery}, fingerprint: {sha256: 'fresh'}, ...options.responses}});
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await ui.by('Continue').emit('clicked');
    assert.equal(heading(ui).label, 'Choose models');
    if (!ui.visible(name(ui))) await ui.click('Where to get a model');
    return ui;
}

test('Download gets the model into the models folder, shows the size on disk and chooses the model', async () => {
    const ui = await modelsStep(managed([]), {deferAction: 'model-download', progress: {'model-download': [{bytes: 3 * 2 ** 20, files: 1}, {bytes: 5 * 2 ** 29, files: 4}]},
        responses: {'model-download': {version: 1, folder: '/models', model: '/models/Qwen9', models: [llama, qwen]}}});
    ui.edit(name(ui), 'text', ' Org/Qwen9 ');
    const done = ui.by('Download').emit('clicked');
    await settle();
    assert.deepEqual(JSON.parse(downloads(ui)[0].input), {version: 1, model: 'Org/Qwen9', folder: '/models', progress: true, executable: '/opt/vllm/bin/vllm'});
    assert.ok(said(ui, 'Downloading Org/Qwen9… 2.5 GiB in 4 files on disk.'));
    assert.equal(ui.by('Download').sensitive, false);
    assert.equal(name(ui).sensitive, false);
    assert.ok(ui.visible(ui.by('Stop download')));
    ui.finish(); await done; await settle();
    assert.ok(said(ui, 'Setup downloaded Org/Qwen9 to /models/Qwen9 and chose it. The model check runs before the first start.'));
    assert.equal(ui.by('Model directory').text, '/models/Qwen9');
    assert.equal(ui.by('Download').sensitive, true);
    assert.equal(ui.visible(ui.by('Stop download')), false);
    await ui.by('Continue').emit('clicked');
    assert.notEqual(heading(ui).label, 'Choose models', 'the downloaded model completes the step');
});

test('Stop download stops the action and says that the files stay', async () => {
    const ui = await modelsStep(managed([llama, qwen]), {deferAction: 'model-download'});
    ui.edit(name(ui), 'text', 'org/model');
    const done = ui.by('Download').emit('clicked');
    await settle();
    await ui.click('Stop download');
    await done; await settle();
    assert.equal(downloads(ui)[0].killed, true);
    assert.ok(said(ui, 'Download stopped. The files so far stay in /models. Select Download to continue.'));
    assert.equal(ui.by('Download').sensitive, true);
});

test('closing setup stops a running download', async () => {
    for (const close of [ui => ui.widgets.find(widget => widget.widgetType === 'ApplicationWindow').close(), ui => ui.by('Set up later').emit('clicked')]) {
        const ui = await modelsStep(managed([llama, qwen]), {deferAction: 'model-download'});
        ui.edit(name(ui), 'text', 'org/model');
        const done = ui.by('Download').emit('clicked');
        await settle();
        await close(ui);
        await done;
        assert.equal(downloads(ui)[0].killed, true);
    }
});

test('removing the application stops its download', async () => {
    const ui = await modelsStep(managed([llama, qwen]), {deferAction: 'model-download'});
    ui.edit(name(ui), 'text', 'org/model');
    const done = ui.by('Download').emit('clicked');
    await settle();
    await ui.by('Remove this application').emit('clicked');
    await done;
    assert.equal(downloads(ui)[0].killed, true);
});

test('a failed download names the model and keeps the reason in the details', async () => {
    const ui = await modelsStep(managed([llama, qwen]), {fail: 'model-download', stderr: {'model-download': 'the hf command did not finish: Repository Not Found'}});
    ui.edit(name(ui), 'text', 'org/missing');
    await ui.by('Download').emit('clicked'); await settle();
    assert.ok(said(ui, 'The download of org/missing did not finish.'));
    assert.ok(ui.widgets.some(widget => widget.label === 'The download of org/missing did not finish. Check the model name and your network, then select Download again.'));
});

test('Download needs a model name and a models folder', async () => {
    const ui = await modelsStep(managed([]), {discovery: {modelLibraries: []}});
    await ui.click('Download');
    assert.ok(said(ui, needsName));
    for (const bad of ['model', 'org/..', '-org/model', 'hf://org/model', 'org/a/b', 'org/mo del']) {
        ui.edit(name(ui), 'text', bad); await ui.click('Download');
        assert.ok(said(ui, needsName), bad);
    }
    ui.edit(name(ui), 'text', 'org/model'); await ui.click('Download');
    assert.ok(said(ui, needsFolder));
    assert.equal(downloads(ui).length, 0);
});

test('a download without a config.json, and a download for an existing service, choose nothing', async () => {
    const plain = await modelsStep(managed([llama, qwen]), {responses: {'model-download': {version: 1, folder: '/models', model: '/models/data', models: [llama, qwen]}}});
    plain.edit(name(plain), 'text', 'org/data');
    await plain.by('Download').emit('clicked'); await settle();
    assert.ok(said(plain, 'Setup downloaded org/data to /models/data, and found no config.json file in it. Thus setup cannot list it as a model.'));

    const kept = await modelsStep(service, {responses: {'model-download': {version: 1, folder: '/models', model: 'a', models: [llama]}}});
    kept.edit(name(kept), 'text', 'org/model');
    await kept.by('Download').emit('clicked'); await settle();
    assert.equal(JSON.parse(downloads(kept)[0].input).executable, undefined);
    assert.ok(said(kept, 'Setup downloaded org/model to a. This installation keeps the model of its service.'));
});

test('the helpers accept model names as the backend does and write sizes', () => {
    for (const good of ['org/model', 'Org-1/Model_2.5-NVFP4', '0x/a']) assert.equal(validModelName(good), true, good);
    for (const bad of ['', 'model', '/model', 'org/', '.org/model', 'org/.model', `org/${'a'.repeat(97)}`, 7, null]) assert.equal(validModelName(bad), false, String(bad));
    assert.equal(downloadText('o/m', {bytes: 0, files: 0}), 'Downloading o/m… 0 MiB in 0 files on disk.');
    assert.equal(downloadText('o/m', {bytes: 2 ** 30, files: 1}), 'Downloading o/m… 1.0 GiB in 1 file on disk.');
});
