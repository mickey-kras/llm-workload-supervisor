import test from 'node:test';
import assert from 'node:assert/strict';
import { settings, settle, shell, status } from './shell-fixture.js';

test('extension renders committed ownership, catalog actions, freshness and setup visibility', async () => {
    const { extension: e, timers, session, launches, advance } = await shell();
    assert.equal(e._toggle.checked, false);
    assert.match(e._toggle.subtitle, /Unavailable/);
    // Shell 50 cuts tile titles after about 11 characters.
    assert.equal(e._toggle.title, 'Workloads');
    assert.equal(e._detailRows[0].label.text, 'No accepted observation');
    e.ownership();
    assert.equal(e._dialog, null);
    e._setup.action();
    assert.deepEqual(launches, ['launch-context']);
    session.allowSettings = false;
    session.update();
    assert.equal(e._setup.visible, false);
    const requests = [];
    e._transport.call = async request => {
        if (request.action === 'get-settings') return settings();
        requests.push(request);
        return { code: 'ok', status: status('user', request.target ?? 'render') };
    };
    await e._call('status');
    assert.equal(e._toggle.subtitle, 'Rendering · Manual');
    assert.equal(e._toggle.checked, true);
    assert.equal(e._workloadItems[1].item.ornament, 'dot');
    assert.equal(e._workloadItems[1].item.sensitive, false);
    e._workloadItems[1].item.action();
    assert.equal(requests.length, 1);
    e._workloadItems[0].item.action();
    assert.equal(e._toggle.subtitle, 'Request pending…');
    await settle();
    assert.equal(requests.at(-1).action, 'user-switch');
    assert.equal(e._toggle.subtitle, 'Idle · Manual');
    const rows = e._detailRows;
    e._render();
    assert.equal(e._detailRows, rows);
    advance(30000);
    assert.equal(timers.get(e._ageTimer).callback(), true);
    assert.equal(e._toggle.subtitle, 'Status is stale');
    assert.equal(e._workloadItems[1].item.sensitive, false);
    e._model.error = 'unrecognized';
    e._render();
    assert.equal(e._toggle.subtitle, 'Unavailable');
    e._refresh.action();
    await settle();
    const poll = timers.get(e._timer);
    assert.equal(poll.callback(), false);
    await settle();
    const toggle = e._toggle;
    const indicator = e._indicator;
    e.disable();
    assert.equal(toggle.destroyed, true);
    assert.equal(indicator.destroyed, true);
    assert.equal(session.disconnected, 7);
    assert.equal(e._model, null);
    e.disable();
});

test('ownership confirmation commits only fresh decisions and refreshes stale prompts', async () => {
    const { extension: e, advance } = await shell();
    const actions = [];
    e._transport.call = async request => {
        actions.push(request.action);
        const owner = request.action === 'take-control' ? 'user' : 'supervisor';
        return { code: 'ok', status: status(owner) };
    };
    await e._call('status');
    assert.equal(e._toggle.subtitle, 'Rendering · Supervisor');
    e._toggle.click();
    const taking = e._dialog;
    e.ownership();
    assert.equal(e._dialog, taking);
    assert.equal(e._toggle.checked, false);
    taking.buttons[1].action();
    await settle();
    assert.equal(actions.at(-1), 'take-control');
    assert.equal(e._toggle.checked, true);
    e.ownership();
    const returning = e._dialog;
    assert.equal(returning.buttons[1].label, 'Stop and Return');
    advance(30000);
    returning.buttons[1].action();
    await settle();
    assert.equal(actions.at(-1), 'status');
    e.ownership();
    const disabledPrompt = e._dialog;
    e.disable();
    disabledPrompt.buttons[1].action();
    await settle();
    assert.equal(disabledPrompt.destroyed, true);
    assert.equal(actions.at(-1), 'status');
});

test('pending requests cannot replay and late completion after disable cannot schedule polling', async () => {
    const { extension: e, timers } = await shell();
    let complete;
    let calls = 0;
    e._transport.call = () => {
        calls++;
        return new Promise(resolve => { complete = resolve; });
    };
    const pending = e._call('status');
    await e._call('status');
    assert.equal(calls, 1);
    const model = e._model;
    const age = timers.get(e._ageTimer);
    e.disable();
    assert.equal(age.callback(), false);
    complete({ code: 'ok', status: status('user') });
    await pending;
    assert.equal(model.status, null);
    assert.equal(timers.size, 0);
    await e._call('status');
    assert.equal(calls, 1);
});

test('a refused start shows GPU in use with Close for own processes and Retry', async () => {
    const { extension: e, advance } = await shell();
    const requests = [];
    const replies = [];
    e._transport.call = async request => {
        if (request.action === 'get-settings') return settings();
        requests.push(request);
        const active = request.action === 'user-switch' ? request.target : 'render';
        return replies.shift() ?? { code: 'ok', status: status('user', active) };
    };
    await e._call('status');
    assert.deepEqual(e._gpu.items, []);
    replies.push({
        code: 'gpu_in_use',
        gpuCheck: {
            processes: [
                { pid: 4242, name: 'python3', user: 'alice', usedMiB: 2048, closable: true },
                { pid: 77, name: '', user: '', usedMiB: null, closable: false },
            ],
        },
    });
    e._workloadItems[0].item.action();
    await settle();
    assert.equal(e._toggle.subtitle, 'GPU in use — see menu');
    assert.deepEqual(e._gpu.items.map(i => i.label.text), [
        'GPU in use — Idle not started',
        'python3 · PID 4242 · alice · 2048 MiB',
        'unknown program · PID 77 · unknown user · unknown memory',
        'Close python3…',
        'Retry',
    ]);
    const [close, retry] = e._gpu.items.slice(3);
    assert.equal(close.sensitive, true);
    assert.equal(retry.sensitive, false, 'Retry waits for a fresh status');
    const shown = e._gpu.items;
    e._render();
    assert.equal(e._gpu.items, shown, 'an unchanged refusal is not rebuilt');

    // Close asks first; Cancel sends nothing.
    close.action();
    const cancelled = e._dialog;
    assert.equal(cancelled.buttons[1].label, 'Close It');
    e.closeProcess(4242);
    assert.equal(e._dialog, cancelled, 'one prompt at a time');
    cancelled.buttons[0].action();
    assert.equal(e._dialog, null);
    assert.equal(requests.length, 2);
    e.closeProcess(77);
    assert.equal(e._dialog, null, 'no Close for a process of another user');

    // Confirm: SIGTERM is requested for the listed PID, then the GPU is free.
    close.action();
    e._dialog.buttons[1].action();
    await settle();
    assert.equal(JSON.stringify(requests.at(-1)), JSON.stringify({
        protocolVersion: 1,
        requestId: requests.at(-1).requestId,
        action: 'close-gpu-process',
        target: 'idle',
        pid: 4242,
    }));
    assert.deepEqual(e._gpu.items.map(i => i.label.text), ['GPU is free — retry Idle', 'Retry']);
    assert.equal(e._gpu.items[1].sensitive, true);
    e._gpu.items[1].action();
    await settle();
    assert.equal(requests.at(-1).action, 'user-switch');
    assert.equal(requests.at(-1).target, 'idle');
    assert.deepEqual(e._gpu.items, []);
    e.retry();
    assert.equal(requests.at(-1).action, 'user-switch', 'no Retry without a refusal');

    // A failed check shows the failure, never a free GPU.
    replies.push({ code: 'gpu_check_failed', gpuCheck: { failure: 'the nvidia-smi process query timed out' } });
    advance(1);
    e._workloadItems[1].item.action();
    await settle();
    assert.equal(e._toggle.subtitle, 'GPU check failed — see menu');
    assert.deepEqual(e._gpu.items.map(i => i.label.text), [
        'GPU check failed: the nvidia-smi process query timed out — Rendering not started',
        'Retry',
    ]);
    e.disable();
});

test('a close prompt confirmed after the refusal is gone sends nothing', async () => {
    const { extension: e } = await shell();
    const requests = [];
    e._transport.call = async request => {
        requests.push(request);
        if (request.action === 'user-switch')
            return { code: 'gpu_in_use', gpuCheck: { processes: [{ pid: 9, name: 'x', user: 'alice', usedMiB: 1, closable: true }] } };
        return { code: 'ok', status: status('user') };
    };
    await e._call('status');
    e._workloadItems[0].item.action();
    await settle();
    e.closeProcess(9);
    const prompt = e._dialog;
    e._model.blocked = null;
    prompt.buttons[1].action();
    await settle();
    assert.equal(requests.at(-1).action, 'user-switch');
    e.disable();
});

test('auto-idle reads the global policy, enables at 60 minutes, changes and disables it', async () => {
    const { extension: e } = await shell();
    const requests = [];
    let policy = 0;
    let revision = 1;
    e._transport.call = async request => {
        requests.push(request);
        if (request.action === 'get-settings') return settings(policy, `s${revision}`);
        if (request.action === 'set-idle-policy') {
            policy = request.settings.timeoutMinutes;
            return settings(policy, `s${++revision}`);
        }
        return { code: 'ok', status: status() };
    };
    assert.equal(e._idle.state, false);
    assert.equal(e._idle.sensitive, false, 'no switch before settings are read');
    await e._call('status');
    assert.deepEqual(requests.map(r => r.action), ['status', 'get-settings']);
    assert.equal(e._idle.label.text, 'Auto-idle after inactivity');
    assert.equal(e._idle.state, false, 'Off by default');
    assert.equal(e._idle.sensitive, true);
    assert.equal(e._idleTimeout.visible, false);
    assert.deepEqual(e._idleTimeout.menu.items.map(i => i.label.text),
        ['15 minutes', '30 minutes', '60 minutes', '120 minutes', '240 minutes']);

    const decision = e._model.idleIntent(60, 0);
    assert.equal(e._model.begin('set-idle-policy', 0, null), null);
    assert.equal(e._model.begin('set-idle-policy', 0, { ...decision, settingsRevision: 'old' }), null,
        'a decision from older settings sends nothing');
    e._idle.toggle();
    await settle();
    assert.equal(JSON.stringify(requests.at(-1)), JSON.stringify({
        protocolVersion: 1,
        requestId: requests.at(-1).requestId,
        action: 'set-idle-policy',
        expected: { incarnation: 'a', version: '1', owner: 'supervisor', configurationRevision: 'c1' },
        settings: { timeoutMinutes: 60, settingsRevision: 's1' },
    }));
    assert.equal(e._idle.state, true);
    assert.equal(e._idleTimeout.visible, true);
    assert.equal(e._idleTimeout.label.text, 'Idle timeout: 60 minutes');
    const items = e._idleTimeout.menu.items;
    assert.deepEqual(items.map(i => i.ornament), ['none', 'none', 'dot', 'none', 'none']);
    assert.equal(items[2].sensitive, false, 'the current timeout is a no-op');

    items[4].action();
    await settle();
    assert.equal(JSON.stringify(requests.at(-1).settings), JSON.stringify({ timeoutMinutes: 240, settingsRevision: 's2' }));
    assert.equal(e._idleTimeout.label.text, 'Idle timeout: 240 minutes');

    e._idle.toggle();
    await settle();
    assert.equal(JSON.stringify(requests.at(-1).settings), JSON.stringify({ timeoutMinutes: 0, settingsRevision: 's3' }));
    assert.equal(e._idle.state, false);
    assert.equal(e._idleTimeout.visible, false);

    // A click without a fresh decision sends nothing and keeps the switch.
    const sent = requests.length;
    e._model.pending = {};
    e._idle.toggle();
    assert.equal(requests.length, sent);
    assert.equal(e._idle.state, false);
    e._model.pending = null;

    // Opening the menu reads status and the settings again.
    e._toggle.menu.opened(e._toggle.menu, false);
    assert.equal(requests.length, sent);
    e._toggle.menu.opened(e._toggle.menu, true);
    await settle();
    assert.deepEqual(requests.slice(sent).map(r => r.action), ['status', 'get-settings']);
    const menu = e._toggle.menu;
    e.disable();
    menu.opened(menu, true);
    assert.equal(requests.length, sent + 2, 'no read after disable');
});

test('a refused auto-idle write shows the error, then refreshes status and settings', async () => {
    const { extension: e, timers } = await shell();
    const requests = [];
    const replies = [];
    e._transport.call = async request => {
        requests.push(request);
        if (request.action === 'get-settings') return settings(0, `s${requests.length}`);
        if (request.action === 'set-idle-policy') return replies.shift();
        return { code: 'ok', status: status() };
    };
    await e._call('status');
    replies.push({ code: 'stale_state' });
    e._idle.toggle();
    await settle();
    assert.equal(requests.at(-1).settings.timeoutMinutes, 60);
    assert.equal(e._toggle.subtitle, 'Status is stale — refresh required');
    assert.equal(e._idle.state, false, 'the switch shows the committed policy');
    assert.equal(e._idle.sensitive, false, 'retry waits for a refresh');
    const sent = requests.length;
    timers.get(e._timer).callback();
    await settle();
    assert.deepEqual(requests.slice(sent).map(r => r.action), ['status', 'get-settings']);
    assert.equal(e._idle.sensitive, true);
    replies.push({ code: 'busy' });
    e._idle.toggle();
    await settle();
    assert.equal(requests.at(-1).settings.settingsRevision, `s${sent + 2}`);
    assert.equal(e._toggle.subtitle, 'Workload control is busy');
    e.disable();
});

test('an operator without the idle policy keeps status and disables the control', async () => {
    const { extension: e } = await shell();
    e._transport.call = async request => (request.action === 'get-settings'
        ? { code: 'invalid_request' }
        : { code: 'ok', status: status() });
    await e._call('status');
    assert.equal(e._toggle.subtitle, 'Rendering · Supervisor');
    assert.equal(e._model.settings, null);
    assert.equal(e._idle.sensitive, false);
    assert.equal(e._idleTimeout.visible, false);
    e.setIdle(60);
    assert.equal(e._model.pending, null);
    e.disable();
});

test('rendering a saved non-default timeout does not overwrite it', async () => {
    const { extension: e } = await shell();
    const requests = [];
    e._transport.call = async request => {
        requests.push(request);
        return request.action === 'get-settings' ? settings(240) : { code: 'ok', status: status() };
    };
    await e._call('status');
    assert.equal(e._idle.state, true);
    assert.equal(e._idleTimeout.label.text, 'Idle timeout: 240 minutes');
    assert.deepEqual(requests.map(r => r.action), ['status', 'get-settings']);
    assert.equal(e._model.pending, null, 'rendering sent no set-idle-policy');
    e.disable();
});
