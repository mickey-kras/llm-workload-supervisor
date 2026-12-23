import test from 'node:test';
import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {launch} from './harness.mjs';
import {reasonText, checkReason} from './model-reasons.mjs';

const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}, expectedRevision: 7};
const label = 'Use the compatible tokenizer (no custom code)';
const qwen4 = {id: '/models/Qwen4', label: 'Qwen4', locality: 'local', tokenizerCompat: true};
const llama = {id: '/models/Llama', label: 'Llama', locality: 'local'};
const managed = models => ({app: 'vllm', label: 'vLLM', sourceKind: 'owned', reference: '/opt/vllm/bin/vllm', referenceKind: 'application', installed: true, recognized: true,
    configurationStatus: 'model-required', instanceStatus: 'installed', inventoryStatus: 'available', models,
    binding: {instance: 'local', owned: {executable: '/opt/vllm/bin/vllm', port: 9000}}});

async function chooseModels(list) {
    const ui = await launch({deferAction: 'unused', responses: {discover: {request: structuredClone(request), units: [], applications: [managed(list)]}, fingerprint: {sha256: 'fresh'}}});
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await ui.by('Continue').emit('clicked');
    return ui;
}
const rendered = ui => JSON.parse(ui.calls.findLast(call => call.argv[1] === 'render-owned').input).draft.binding.owned;
const note = ui => ui.widgets.find(widget => widget.label?.startsWith('This model has a plain tokenizer in its tokenizer-compat folder.'));

test('the compatible tokenizer shows only for a model folder that has it, and is off by default', async () => {
    const ui = await chooseModels([qwen4, llama]);
    assert.equal(ui.visible(ui.by(label)), false, 'no model, no option');
    assert.equal(ui.visible(note(ui)), false);
    ui.edit(ui.by('Model'), 'selected', 2);
    assert.equal(ui.visible(ui.by(label)), false, 'a model without the folder does not offer it');
    ui.edit(ui.by('Model'), 'selected', 1);
    assert.equal(ui.visible(ui.by(label)), true);
    assert.equal(ui.visible(note(ui)), true);
    assert.equal(ui.by(label).active, false);
    assert.match(note(ui).label, /does not see the Python files of the model\. The launch uses --tokenizer-mode hf\.$/);
    await ui.by('Continue').emit('clicked');
    assert.deepEqual(rendered(ui), {executable: '/opt/vllm/bin/vllm', port: 9000, modelPath: '/models/Qwen4'});
});

test('the choice goes in the managed launch draft and belongs to one model folder', async () => {
    const ui = await chooseModels([qwen4, llama, {...qwen4, id: '/models/Qwen4-b', label: 'Qwen4 b'}]);
    ui.edit(ui.by('Model'), 'selected', 1);
    ui.edit(ui.by(label), 'active', true);
    await ui.by('Continue').emit('clicked');
    assert.deepEqual(rendered(ui), {executable: '/opt/vllm/bin/vllm', port: 9000, modelPath: '/models/Qwen4', tokenizerCompat: true});
    await ui.by('Back').emit('clicked');
    assert.equal(ui.by(label).active, true);
    // Another model folder with the option starts with the option off.
    ui.edit(ui.by('Model'), 'selected', 3);
    assert.equal(ui.by(label).active, false);
    assert.equal(ui.visible(ui.by(label)), true);
    ui.edit(ui.by(label), 'active', true);
    // A model folder without it turns the option off and hides it.
    ui.edit(ui.by('Model'), 'selected', 2);
    assert.equal(ui.by(label).active, false);
    assert.equal(ui.visible(ui.by(label)), false);
    await ui.by('Continue').emit('clicked');
    assert.deepEqual(rendered(ui), {executable: '/opt/vllm/bin/vllm', port: 9000, modelPath: '/models/Llama'});
});

test('a model folder from the picker does not keep the choice of the earlier folder', async () => {
    const ui = await launch({deferAction: 'unused', filePath: '/models/selected',
        responses: {discover: {request: structuredClone(request), units: [], applications: [managed([qwen4, llama])]}, fingerprint: {sha256: 'fresh'}}});
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await ui.by('Continue').emit('clicked');
    ui.edit(ui.by('Model'), 'selected', 1);
    ui.edit(ui.by(label), 'active', true);
    await ui.click('Choose another model…');
    await ui.click('Choose model folder...');
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(ui.by('Model directory').text, '/models/selected');
    assert.equal(ui.by(label).active, false);
    await ui.by('Continue').emit('clicked');
    assert.equal(rendered(ui).modelPath, '/models/selected');
    assert.equal('tokenizerCompat' in rendered(ui), false);
});

test('a saved choice stays visible, so you can turn it off', async () => {
    const draft = {id: 'draft-one', app: 'vllm', label: 'Qwen4', binding: {instance: 'local', owned: {port: 8000, modelPath: '/models/Qwen4', tokenizerCompat: true}}};
    const owned = {id: 'vllm-models-qwen4', label: 'Qwen4', adapter: 'systemd', bootPolicy: 'stop-to-idle', unit: 'lws-owned-vllm-models-qwen4.service',
        cgroup: '/user/app.slice/lws-owned-vllm-models-qwen4.service', healthURL: 'http://127.0.0.1:8000/health',
        nativeModel: {runtime: 'vllm', instance: 'local', model: '/models/Qwen4', endpoint: 'http://127.0.0.1:8000', launchFile: '/unit', launchSHA256: 'digest', owned: {port: 8000}}};
    const ui = await launch({responses: {drafts: {drafts: [draft]}, 'render-owned': {profile: owned}}, deferAction: 'unused'});
    assert.equal(ui.by(label).active, true);
    assert.equal(ui.by(label).visible, true, 'discovery lists no model, and the choice still shows');
    await ui.by('Preview managed launch and add for review').emit('clicked');
    assert.deepEqual(rendered(ui), {port: 8000, modelPath: '/models/Qwen4', tokenizerCompat: true});
    const off = await launch({responses: {drafts: {drafts: [draft]}, 'render-owned': {profile: owned}}, deferAction: 'unused'});
    off.edit(off.by(label), 'active', false);
    assert.equal(off.by(label).visible, false, 'the option goes when it is off and the model does not offer it');
    await off.by('Preview managed launch and add for review').emit('clicked');
    assert.deepEqual(rendered(off), {port: 8000, modelPath: '/models/Qwen4'});
});

const identity = name => createHash('sha256').update(name).digest('hex');
const checks = [{name: 'file-allowlist', outcome: 'passed'}, {name: 'chat-template', outcome: 'passed'}, {name: 'behavioral-scan', outcome: 'not_run'}];
const stored = {workload: 'chat', label: 'Chat', kind: 'llm', status: 'not_scanned', staticChecksPassed: true, rechecked: false,
    coverage: 'partial', checker: '2', checkedAt: '2026-12-23T00:00:00Z', checks, identity: identity('path:/models/chat')};
const accepted = compat => ({id: 'chat', label: 'Chat', adapter: 'systemd', bootPolicy: 'stop-to-idle',
    unit: 'lws-owned-vllm-chat.service', cgroup: '/user/app.slice/lws-owned-vllm-chat.service', healthURL: 'http://127.0.0.1:8000/health',
    nativeModel: {runtime: 'vllm', instance: 'local', model: 'chat', endpoint: 'http://127.0.0.1:8000',
        launchFile: '/home/user/.config/systemd/user/lws-owned-vllm-chat.service', launchSHA256: 'digest', owned: {port: 8000, modelPath: '/models/chat', ...(compat ? {tokenizerCompat: true} : {})}}});
async function openSettings(entry, compat = true) {
    const ui = await launch({deferAction: 'unused', profiles: [accepted(compat)], responses: {'model-status': {version: 1, models: [{...stored, ...entry}]}}});
    await ui.by('Edit application').emit('clicked');
    ui.by('Settings for vLLM').emit('clicked');
    return ui;
}
const details = ui => ui.widgets.find(widget => widget.label?.startsWith('Checker revision')).label;
const shown = (ui, text) => ui.visible(ui.by(text)) && ui.by(text).label === text;

test('scan details name the files that the compatible tokenizer left out, and why', async () => {
    const ui = await openSettings({tokenizerCompat: true, compatLeftOut: ['processor_config.json', 'tokenization_qwen4.py', 'tokenizer_config.json'], leftOut: ['README.md']});
    assert.ok(shown(ui, 'File checks passed. Behavioral scan not available yet.'));
    assert.ok(details(ui).includes('\nCompatible tokenizer: the check used the files of the tokenizer-compat folder. Left out, replaced by the compatible tokenizer or custom code: processor_config.json, tokenization_qwen4.py, tokenizer_config.json. vLLM does not see these files, and their code does not run.\nLeft out, not needed by vLLM: README.md. vLLM does not see these files.\n'));
    const none = await openSettings({tokenizerCompat: true});
    assert.ok(details(none).includes('\nCompatible tokenizer: the check used the files of the tokenizer-compat folder.\nThese checks'));
    const odd = await openSettings({tokenizerCompat: true, compatLeftOut: 'tokenizer.json'});
    assert.ok(details(odd).includes('tokenizer-compat folder.\nThese checks'), 'names come only from a list');
    const plain = await openSettings({compatLeftOut: ['tokenizer.json']}, false);
    assert.ok(!details(plain).includes('Compatible tokenizer'), 'a result without the option names no such files');
});

test('a result applies only to a launch with the same tokenizer choice', async () => {
    const other = 'The stored result is for another tokenizer choice. Run the checks again.';
    // The selection turns the option off: the stored result is for the other choice.
    const ui = await openSettings({tokenizerCompat: true});
    assert.ok(shown(ui, 'File checks passed. Behavioral scan not available yet.'));
    await ui.click('Advanced settings');
    ui.edit(ui.by(label), 'active', false);
    await ui.click('Back');
    assert.ok(shown(ui, other));
    assert.equal(ui.visible(ui.by('Check files again')), false, 'a recheck cannot change the tokenizer choice');
    // llm-setup reports a stored result of the other choice.
    const stale = await openSettings({staticChecksPassed: false, reason: 'tokenizer-option-changed', launchBlocked: true});
    assert.ok(shown(stale, other));
    // A selection without the option does not apply a result with it.
    const plain = await openSettings({tokenizerCompat: true}, false);
    assert.ok(shown(plain, other));
});

test('the reasons of the tokenizer-compat folder say what is wrong', () => {
    for (const code of ['compat-tokenizer-missing', 'compat-tokenizer-link', 'compat-tokenizer-nested-folder', 'compat-tokenizer-unlisted-file', 'compat-tokenizer-no-template'])
        assert.match(reasonText(code), /tokenizer-compat folder/, code);
    assert.equal(checkReason({problemFiles: ['README.md', 'x.py']}, {name: 'file-allowlist', reason: 'compat-tokenizer-unlisted-file'}),
        'The tokenizer-compat folder has a file that is not a plain tokenizer file or the chat template. Found: README.md, x.py.');
});
