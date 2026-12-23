import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';
import {architectureOf, architectureWarning, choiceLabel} from './model-architecture.mjs';

const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}, expectedRevision: 7};
const endpoint = 'http://127.0.0.1:8000';
const vllm = (models) => ({app: 'vllm', label: 'vllm', unit: 'vllm.service', endpoint, recognized: true, configurationStatus: 'ready', instanceStatus: 'not-running',
    inventoryStatus: 'available', models,
    binding: {unit: 'vllm.service', cgroup: '/trusted', healthURL: `${endpoint}/health`, instance: 'local', model: '', launchFile: '/trusted/unit'}});
const heading = ui => ui.widgets.find(widget => widget.cssClasses?.includes('title-1'));

const listed = {id: '/models/Llama', label: 'Llama', locality: 'local', architecture: 'LlamaForCausalLM', architectureSupport: 'listed'};
const newer = {id: '/models/Qwen9', label: 'Qwen9', locality: 'local', architecture: 'Qwen9ForCausalLM', architectureSupport: 'unlisted'};
const removed = {id: '/models/Mamba', label: 'Mamba', locality: 'local', architecture: 'MambaForCausalLM', architectureSupport: 'removed', architectureRemovedIn: '0.34.0'};
const unlistedText = 'This vLLM does not list Qwen9ForCausalLM, the architecture of this model. The model can fail to load. Update vLLM, or choose another model.';
const removedText = 'vLLM removed support for MambaForCausalLM, the architecture of this model, in version 0.34.0. The model does not load in this vLLM. Choose another model.';

const managed = models => ({app: 'vllm', label: 'vLLM', sourceKind: 'owned', reference: '/opt/vllm/bin/vllm', referenceKind: 'application', installed: true, recognized: true,
    configurationStatus: 'model-required', instanceStatus: 'installed', inventoryStatus: 'available', models,
    binding: {instance: 'local', owned: {executable: '/opt/vllm/bin/vllm', port: 9000}}});

async function models(list, candidate = vllm) {
    const ui = await launch({deferAction: 'unused', responses: {discover: {request: structuredClone(request), units: [], applications: [candidate(list)]}, fingerprint: {sha256: 'fresh'}}});
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await ui.by('Continue').emit('clicked');
    assert.equal(heading(ui).label, 'Choose models');
    return ui;
}
const note = ui => ui.widgets.find(widget => widget.cssClasses?.includes('warning') && widget.cssClasses?.includes('setup-guidance'));
const choices = ui => {
    const list = ui.by('Model').model;
    return Array.from({length: list.get_n_items()}, (_, index) => list.get_string(index));
};

test('the model list marks the models that this vLLM cannot load, and the choice shows why', async () => {
    const ui = await models([listed, newer, removed]);
    assert.deepEqual(choices(ui), ['Choose a model...', 'Llama', 'Qwen9 (not listed by this vLLM)', 'Mamba (removed from vLLM)']);
    assert.equal(ui.visible(note(ui)), false, 'no choice, no warning');
    ui.edit(ui.by('Model'), 'selected', 2);
    assert.equal(ui.visible(note(ui)), true);
    assert.equal(note(ui).label, unlistedText);
    ui.edit(ui.by('Model'), 'selected', 3);
    assert.equal(note(ui).label, removedText);
    ui.edit(ui.by('Model'), 'selected', 1);
    assert.equal(ui.visible(note(ui)), false, 'a listed architecture needs no warning');
    ui.edit(ui.by('Model'), 'selected', 2);
    await ui.by('Continue').emit('clicked');
    assert.notEqual(heading(ui).label, 'Choose models', 'the warning does not block the choice');
});

test('the warning follows the launch fields of a managed launch', async () => {
    const ui = await models([listed, newer], managed);
    ui.edit(ui.by('Model'), 'selected', 2);
    assert.equal(note(ui).label, unlistedText);
    ui.edit(ui.by('Model directory'), 'text', listed.id);
    assert.equal(ui.visible(note(ui)), false, 'a listed model folder clears the warning');
    ui.edit(ui.by('Model directory'), 'text', newer.id);
    assert.equal(note(ui).label, unlistedText);
    assert.equal(ui.visible(note(ui)), true);
    ui.edit(ui.by('Installed executable'), 'text', '/opt/new/bin/vllm');
    assert.equal(ui.visible(note(ui)), false, 'the advice is about another vLLM');
    assert.deepEqual(choices(ui), ['Choose a model...', 'Llama', 'Qwen9']);
    ui.edit(ui.by('Installed executable'), 'text', '/opt/vllm/bin/vllm');
    assert.equal(ui.visible(note(ui)), true);
    assert.deepEqual(choices(ui), ['Choose a model...', 'Llama', 'Qwen9 (not listed by this vLLM)']);
});

test('advice comes only from checked discovery fields', () => {
    for (const model of [null, {}, {architecture: 'Llama For'}, {architecture: 7, architectureSupport: 'listed'}, {architecture: 'A', architectureSupport: 'maybe'}])
        assert.equal(architectureOf(model), null, JSON.stringify(model));
    assert.deepEqual(architectureOf({...removed, architectureRemovedIn: '0.34; rm'}), {architecture: 'MambaForCausalLM', support: 'removed', removedIn: ''});
    assert.equal(architectureWarning({...removed, architectureRemovedIn: undefined}),
        'vLLM removed support for MambaForCausalLM, the architecture of this model. The model does not load in this vLLM. Choose another model.');
    assert.equal(architectureWarning(listed), '');
    assert.equal(architectureWarning(undefined), '');
    assert.equal(choiceLabel({id: '/models/x'}), '/models/x');
    assert.equal(choiceLabel(listed), 'Llama');
});
