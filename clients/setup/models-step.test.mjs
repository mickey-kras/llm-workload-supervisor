import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';

const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}, expectedRevision: 7};
const endpoint = 'http://127.0.0.1:8000';
const vllm = {app: 'vllm', label: 'vllm', unit: 'vllm.service', endpoint, recognized: true, configurationStatus: 'ready', instanceStatus: 'not-running',
    models: [{id: 'a', label: 'Model A'}, {id: 'b', label: 'Model B'}],
    binding: {unit: 'vllm.service', cgroup: '/trusted', healthURL: `${endpoint}/health`, instance: 'local', model: '', launchFile: '/trusted/unit'}};
const comfyui = {app: 'comfyui', label: 'ComfyUI', unit: 'comfyui.service', endpoint: 'http://127.0.0.1:8188', location: '/services/comfyui.service', recognized: true,
    instanceStatus: 'not-running', configurationStatus: 'ready', binding: {unit: 'comfyui.service', cgroup: '/comfyui', healthURL: 'http://127.0.0.1:8188/system_stats'}};
function start(applications = [vllm]) {
    return launch({deferAction: 'unused', responses: {discover: {request: structuredClone(request), units: [], applications}, fingerprint: {sha256: 'fresh'}}});
}
const heading = ui => ui.widgets.find(widget => widget.cssClasses?.includes('title-1'));
const parentOf = (ui, widget) => ui.widgets.find(candidate => candidate.children.includes(widget));
const ancestors = (ui, widget) => { const chain = []; for (let node = parentOf(ui, widget); node; node = parentOf(ui, node)) chain.push(node); return chain; };
async function openModels(ui, labels = ['vLLM']) {
    for (const label of labels) ui.edit(ui.by(`Use ${label}`), 'active', true);
    await ui.by('Continue').emit('clicked');
    assert.equal(heading(ui).label, 'Choose models');
}

test('the Model row sits below its application header in the model card', async () => {
    const ui = await start();
    await openModels(ui);
    const model = ui.widgets.find(widget => widget.widgetType === 'ComboRow' && widget.title === 'Model' && ui.visible(widget));
    const list = parentOf(ui, model);
    assert.equal(list.widgetType, 'ListBox', 'the row has its own list, which a preferences group draws in order');
    assert.ok(list.cssClasses.includes('boxed-list'));
    const card = parentOf(ui, list);
    const header = card.children.find(child => child.children.some(part => part.children?.some(text => text.label === 'vLLM')));
    assert.ok(header, 'the card holds the vLLM header');
    assert.ok(card.children.indexOf(header) < card.children.indexOf(list), 'the header comes first');
});

test('Set up vLLM later on the models step unticks vLLM and returns to the applications', async () => {
    const ui = await start();
    await openModels(ui);
    await ui.click('Set up vLLM later');
    assert.equal(ui.by('Use vLLM').active, false);
    assert.equal(heading(ui).label, 'Choose your applications');
    assert.ok(ui.visible(ui.by('vLLM is left for later. Select Use vLLM when you want to set it up.')));
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await ui.by('Continue').emit('clicked');
    assert.equal(heading(ui).label, 'Choose models', 'ticking it again brings its model card back');
    assert.ok(ui.visible(ui.by('Set up vLLM later')));
});

test('leaving one application for later keeps the models step for the others', async () => {
    const ui = await start([comfyui, vllm]);
    await openModels(ui, ['ComfyUI', 'vLLM']);
    await ui.click('Set up ComfyUI later');
    assert.equal(ui.by('Use ComfyUI').active, false);
    assert.equal(heading(ui).label, 'Choose models', 'vLLM still needs its model');
    assert.equal(ui.visible(ui.by('Set up ComfyUI later')), false);
    assert.ok(ui.visible(ui.by('Set up vLLM later')));
});

for (const [label, guidance] of [['ComfyUI', 'Models are chosen in ComfyUI.'], ['vLLM', 'Existing models are chosen in the next step.']]) {
    test(`the ${label} settings page shows its model guidance inside the installation card`, async () => {
        const ui = await start([comfyui, vllm]);
        await ui.click(`Settings for ${label}`);
        const text = ui.widgets.find(widget => widget.label === guidance && ui.visible(widget));
        assert.ok(text, guidance);
        assert.ok(ancestors(ui, text).some(node => node.cssClasses?.includes('setup-status')), 'the guidance belongs to the installation card');
    });
}
