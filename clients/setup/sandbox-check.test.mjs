import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';

const helper = '/usr/libexec/llm-workload-supervisor/allow-sandbox';
const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}, expectedRevision: 7};
const endpoint = 'http://127.0.0.1:8000';
const installation = {app: 'vllm', label: 'vllm', unit: 'vllm.service', endpoint, recognized: true, configurationStatus: 'ready', instanceStatus: 'not-running',
    models: [{id: 'a', label: 'Model A'}, {id: 'b', label: 'Model B'}],
    binding: {unit: 'vllm.service', cgroup: '/trusted', healthURL: `${endpoint}/health`, instance: 'local', model: '', launchFile: '/trusted/unit'}};
function prepared(owned) {
    return ({draft}) => ({profile: {id: draft.id, label: draft.label, unit: draft.binding.unit, cgroup: '/trusted', healthURL: `${endpoint}/health`, adapter: 'systemd', bootPolicy: 'stop-to-idle',
        nativeModel: {runtime: draft.app, instance: 'local', model: draft.model, endpoint, launchFile: '/trusted/unit', ...(owned ? {owned: {port: 8000, artifactSandbox: true}} : {})}}});
}
function launchWith(checks, {owned = true, fail} = {}) {
    let next = 0;
    return launch({deferAction: 'unused', fail, responses: {discover: {request: structuredClone(request), units: [], applications: [installation]},
        prepare: prepared(owned), fingerprint: {sha256: 'fresh'}, 'sandbox-check': () => checks[Math.min(next++, checks.length - 1)]}});
}
async function reachFinish(ui) {
    ui.edit(ui.by('Use vLLM'), 'active', true);
    await ui.by('Continue').emit('clicked');
    ui.edit(ui.by('Model'), 'selected', 1);
    await ui.by('Continue').emit('clicked');
}
const argvs = ui => ui.calls.map(call => call.argv.join(' '));

test('a managed vLLM launch waits for the sandbox; one click allows it and Finish setup turns on', async () => {
    const ui = await launchWith([{status: 'needs-permission', profileInstalled: false}, {status: 'ready', profileInstalled: true}]);
    await reachFinish(ui);
    const allow = ui.widgets.find(widget => widget.label === 'Allow the vLLM sandbox' && widget.widgetType === 'Button');
    assert.ok(ui.visible(allow));
    assert.equal(ui.by('Finish setup').sensitive, false, 'Finish setup waits for the sandbox');
    assert.equal(argvs(ui).some(argv => argv.includes(helper)), false, 'nothing runs as root before the click');
    await allow.emit('clicked');
    const calls = argvs(ui);
    const pkexec = calls.indexOf(`/usr/bin/pkexec ${helper}`);
    const reexec = calls.indexOf('/usr/bin/systemctl --user daemon-reexec');
    assert.ok(pkexec >= 0 && reexec > pkexec, calls.join('\n'));
    assert.equal(calls.lastIndexOf('/usr/bin/llm-setup sandbox-check') > reexec, true, 'setup checks again');
    assert.equal(ui.visible(allow), false);
    assert.equal(ui.by('Finish setup').sensitive, true);
});

test('an installed profile needs only a user manager restart, without pkexec', async () => {
    const ui = await launchWith([{status: 'needs-restart', profileInstalled: true}, {status: 'ready', profileInstalled: true}]);
    await reachFinish(ui);
    await ui.by('Turn on the sandbox').emit('clicked');
    assert.equal(argvs(ui).some(argv => argv.startsWith('/usr/bin/pkexec')), false);
    assert.ok(argvs(ui).includes('/usr/bin/systemctl --user daemon-reexec'));
    assert.equal(ui.by('Finish setup').sensitive, true);
});

test('a refused password or a sandbox that still fails keeps Finish setup off and says what to do', async () => {
    let ui = await launchWith([{status: 'needs-permission'}], {fail: helper});
    await reachFinish(ui);
    await ui.widgets.find(widget => widget.label === 'Allow the vLLM sandbox' && widget.widgetType === 'Button').emit('clicked');
    assert.ok(ui.widgets.some(widget => widget.label?.startsWith('The vLLM sandbox was not allowed.')));
    assert.equal(ui.by('Finish setup').sensitive, false);
    assert.equal(argvs(ui).includes('/usr/bin/systemctl --user daemon-reexec'), false);

    ui = await launchWith([{status: 'needs-restart'}]);
    await reachFinish(ui);
    await ui.by('Turn on the sandbox').emit('clicked');
    assert.ok(ui.widgets.some(widget => widget.label === 'The vLLM sandbox still does not work. Log out and log back in, then open setup again.'));
    assert.equal(ui.by('Finish setup').sensitive, false);
    await ui.by('Finish setup').emit('clicked');
    assert.equal(argvs(ui).some(argv => argv.endsWith(' apply')), false);
});

test('an unknown result does not block, and a workload without the sandbox is not checked', async () => {
    let ui = await launchWith([{status: 'unknown', detail: 'no bus'}, {status: 'ready'}]);
    await reachFinish(ui);
    assert.equal(ui.by('Finish setup').sensitive, true);
    await ui.by('Check again').emit('clicked');
    assert.equal(ui.visible(ui.by('Check again')), false);
    assert.equal(argvs(ui).filter(argv => argv.endsWith('sandbox-check')).length, 2);

    ui = await launchWith([{status: 'needs-permission'}], {owned: false});
    await reachFinish(ui);
    assert.equal(argvs(ui).some(argv => argv.endsWith('sandbox-check')), false);
    assert.equal(ui.by('Finish setup').sensitive, true);
});
