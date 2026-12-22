import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';

const ready = {app: 'comfyui', label: 'ComfyUI', unit: 'comfyui.service', endpoint: 'http://127.0.0.1:8188', location: '/services/comfyui.service', recognized: true,
    instanceStatus: 'not-running', inventoryStatus: 'not-applicable', configurationStatus: 'ready', models: [],
    binding: {unit: 'comfyui.service', cgroup: '/comfyui', healthURL: 'http://127.0.0.1:8188/system_stats'}};
const broken = {...ready, recognized: false, configurationStatus: 'inspection-failed'};
const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}};
const options = (candidate, responses) => ({deferAction: 'probe', responses: {discover: {request, units: [], applications: [candidate]}, ...responses}});
const tick = () => new Promise(resolve => setImmediate(resolve));
// The spinners of the settings pages, not the window spinner beside Set up later.
const spinners = ui => ui.widgets.filter(widget => widget.widgetType === 'Spinner' && widget.accessibleProperties?.label === 'Checking the installation');
const spinning = ui => spinners(ui).filter(spinner => spinner.visible && spinner.spinning).length;
const title = (ui, label) => ui.widgets.some(widget => widget.label === label && ui.visible(widget));

test('Check again shows spinners and a checking title until the result arrives', async () => {
    const ui = await launch(options(broken, {probe: ready}));
    await ui.click('Settings for ComfyUI');
    assert.equal(spinners(ui).length, 2);
    assert.equal(spinning(ui), 0);
    await ui.click('View details');
    const checking = ui.by('Check again').emit('clicked'); await tick();
    assert.equal(spinning(ui), 2);
    assert.ok(title(ui, 'Checking configuration…'));
    assert.equal(ui.widgets.find(widget => widget.icon_name === 'dialog-warning-symbolic' && widget.pixel_size === 32).visible, false);
    ui.finish(); await checking;
    assert.equal(spinning(ui), 0);
    assert.equal(ui.widgets.some(widget => widget.label === 'Checking configuration…'), false, 'the result replaces the checking title');
    await ui.click('Back');
    assert.ok(title(ui, 'Needs setup'), 'the result replaces the checking title');
    assert.equal(ui.widgets.some(widget => widget.label === 'Checking installation…'), false);
    assert.ok(ui.widgets.some(widget => ['dialog-warning-symbolic', 'emblem-ok-symbolic'].includes(widget.icon_name) && widget.pixel_size === 32 && ui.visible(widget)));
});

test('a check whose result is dropped restores the earlier titles', async () => {
    const ui = await launch(options(broken, {probe: ready}));
    await ui.click('Settings for ComfyUI'); await ui.click('View details');
    const checking = ui.by('Check again').emit('clicked'); await tick();
    await ui.click('Back'); await ui.click('Change installation…'); ui.edit(ui.by('Application address'), 'text', 'http://127.0.0.1:9000');
    ui.finish(); await checking;
    assert.equal(spinning(ui), 0);
    assert.equal(ui.widgets.some(widget => ['Checking installation…', 'Checking configuration…'].includes(widget.label)), false);
});
