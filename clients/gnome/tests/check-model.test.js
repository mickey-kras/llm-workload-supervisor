import test from 'node:test';
import assert from 'node:assert/strict';
import { settle, shell, status } from './shell-fixture.js';
import { checkHeader, progressOf, progressText, safeText } from '../llm-workload-supervisor@local/check-text.js';

const reading = { file: 'model-00001-of-00002.safetensors', index: 2, files: 4, bytes: 2 * 2 ** 30, totalBytes: 8 * 2 ** 30 };
const line = (progress) => JSON.stringify({ progress });
const entry = (launchBlocked) => JSON.stringify({ workload: 'render', launchBlocked });

// fakeChecks answers llm-setup model-check. hold keeps the last line back
// until release().
function fakeChecks(script) {
    const procs = [];
    const factory = (argv) => {
        const { lines = [], successful = true, readError = null, waitError = null, spawnError = null, ...rest } = script.shift() ?? {};
        let { hold = false } = rest;
        if (spawnError) throw spawnError;
        const proc = {
            argv, input: null, killed: false, held: null,
            get_stdin_pipe: () => ({ write_bytes: (bytes) => { proc.input = JSON.parse(new TextDecoder().decode(bytes.data)); }, close() {} }),
            get_stdout_pipe: () => ({
                next(deliver) {
                    if (readError) { deliver(readError); return; }
                    if (proc.killed) { deliver(null); return; }
                    if (hold && lines.length <= 1) { proc.held = () => deliver(lines.shift() ?? null); return; }
                    deliver(lines.shift() ?? null);
                },
            }),
            release() { hold = false; const held = proc.held; proc.held = null; held?.(); },
            force_exit() { proc.killed = true; },
            wait_async(cancellable, callback) { callback(proc, {}); },
            wait_finish() { if (waitError) throw waitError; return true; },
            get_successful: () => successful,
        };
        procs.push(proc);
        return proc;
    };
    return { factory, procs };
}

// refused opens the extension with Render refused by its model check.
async function refused(script = [], extra = {}) {
    const checks = fakeChecks(script);
    const { extension: e, session } = await shell({ subprocess: checks.factory, ...extra });
    const requests = [];
    const replies = [{ code: 'model_check_required' }];
    e._transport.call = async (request) => {
        requests.push(request);
        if (request.action === 'user-switch') return replies.shift() ?? { code: 'ok', status: status('user', request.target) };
        return { code: 'ok', status: status('user', 'idle') };
    };
    await e._call('status');
    e._workloadItems[1].item.action();
    await settle();
    return { e, session, requests, procs: checks.procs, texts: () => e._check.items.map((item) => item.label.text) };
}

test('a start that the model check refuses offers Check model, shows its progress, then Retry', async () => {
    const { e, requests, procs, texts } = await refused([{ lines: [line(reading), entry(false)], hold: true }]);
    assert.equal(e._toggle.subtitle, 'Model check needed — see menu');
    assert.deepEqual(texts(), ['Rendering cannot start until its model is checked', 'Check model']);
    e._check.items[1].action();
    assert.deepEqual([...procs[0].argv], ['/usr/bin/llm-setup', 'model-check']);
    assert.deepEqual(procs[0].input, { version: 1, workload: 'render', progress: true });
    assert.deepEqual(texts(), ['Checking the model of Rendering…', progressText(reading), 'Stop check']);
    e.checkModel();
    assert.equal(procs.length, 1, 'one check runs at a time');
    procs[0].release(); await settle();
    assert.deepEqual(texts(), ['The model check of Rendering passed', 'Retry']);
    assert.equal(e._check.items[1].sensitive, false, 'Retry waits for a fresh status');
    await e._call('status');
    assert.equal(e._check.items[1].sensitive, true);
    e._check.items[1].action(); await settle();
    assert.equal(requests.at(-1).action, 'user-switch');
    assert.equal(requests.at(-1).target, 'render');
    assert.deepEqual(texts(), [], 'a started workload needs no check');
    e.checkRetry();
    assert.equal(requests.filter((r) => r.action === 'user-switch').length, 2, 'no Retry without a refusal');
    e.disable();
});

test('a result that blocks the start offers no Retry', async () => {
    const { e, texts } = await refused([{ lines: [entry(true)] }]);
    e.checkModel(); await settle();
    assert.deepEqual(texts(), ['The check result blocks Rendering. Manage workloads shows the details.']);
    e.disable();
});

for (const [name, run] of Object.entries({
    'a failed exit': { lines: [entry(false)], successful: false },
    'a result for another workload': { lines: [JSON.stringify({ workload: 'other', launchBlocked: false })] },
    'a result that is not JSON': { lines: ['not json'] },
    'no result': { lines: [] },
    'a read error': { readError: new Error('broken pipe') },
    'a wait error': { lines: [entry(false)], waitError: new Error('wait failed') },
})) {
    test(`${name} is a check that did not finish`, async () => {
        const { e, texts } = await refused([run]);
        e.checkModel(); await settle();
        assert.deepEqual(texts(), ['The check of Rendering did not finish. Nothing was stored.', 'Check model']);
        e.disable();
    });
}

test('a check that cannot start did not finish', async () => {
    const { e, procs, texts } = await refused([{ spawnError: new Error('no llm-setup') }]);
    e.checkModel(); await settle();
    assert.equal(procs.length, 0);
    assert.deepEqual(texts(), ['The check of Rendering did not finish. Nothing was stored.', 'Check model']);
    e.disable();
});

test('Stop check stops the process and stores nothing', async () => {
    const { e, procs, texts } = await refused([{ lines: [line(reading), entry(false)], hold: true }]);
    e.checkModel();
    e._check.items[2].action(); await settle();
    assert.equal(procs[0].killed, true);
    assert.deepEqual(texts(), ['The check of Rendering was stopped. Nothing was stored.', 'Check model']);
    procs[0].release(); await settle();
    assert.deepEqual(texts(), ['The check of Rendering was stopped. Nothing was stored.', 'Check model'], 'a late line changes nothing');
    e.disable();
});

test('the lock screen offers no Check model', async () => {
    const { e, session, procs, texts } = await refused([{ lines: [entry(false)] }]);
    session.allowSettings = false; session.update();
    assert.deepEqual(texts(), ['Rendering cannot start until its model is checked']);
    e.checkModel();
    assert.equal(procs.length, 0);
    e.disable();
});

test('disable stops a running check', async () => {
    const { e, procs } = await refused([{ lines: [entry(false)], hold: true }]);
    e.checkModel();
    e.disable();
    assert.equal(procs[0].killed, true);
});

test('a switch to another workload stops the check of the refused one', async () => {
    const { e, procs, texts } = await refused([{ lines: [line(reading), entry(false)], hold: true }]);
    e.checkModel();
    const withChat = (target) => {
        const s = status('user', target);
        return { ...s, workloads: [...s.workloads, { id: 'chat', label: 'Chat' }] };
    };
    e._transport.call = async (request) => ({ code: 'ok', status: withChat(request.target ?? 'idle') });
    await e._call('status');
    assert.equal(procs[0].killed, false, 'a status alone keeps the check');
    e._workloadItems.find((w) => w.id === 'chat').item.action(); await settle();
    assert.equal(procs[0].killed, true, 'no check runs without Stop check');
    assert.deepEqual(texts(), []);
    procs[0].release(); await settle();
    assert.deepEqual(texts(), [], 'a late line changes nothing');
    e.disable();
});

test('progress lines are checked before they are shown', () => {
    assert.deepEqual(progressOf(line(reading)), reading);
    for (const bad of ['{"other":1}', '{"progress": not json', line(null), line({ ...reading, file: 'a\u202eb' }), line({ ...reading, file: '' }),
        line({ ...reading, index: 0 }), line({ ...reading, index: 5 }), line({ ...reading, bytes: -1 }), line({ ...reading, totalBytes: 1.5 })])
        assert.equal(progressOf(bad), null, bad);
    assert.equal(safeText('x'.repeat(256)), false);
    assert.equal(progressText({ ...reading, totalBytes: 0 }), 'Reading model-00001-of-00002.safetensors, file 2 of 4. 0% of 0.0 GiB read.');
    assert.equal(progressText({ ...reading, bytes: 9 * 2 ** 30 }), 'Reading model-00001-of-00002.safetensors, file 2 of 4. 100% of 8.0 GiB read.');
    assert.equal(checkHeader('needed', 'A'), 'A cannot start until its model is checked');
});

test('model_check_required is a response only of an action that starts a workload', async () => {
    const { parseResponse } = await import('../llm-workload-supervisor@local/contract.js');
    const refusal = JSON.stringify({ protocolVersion: 1, requestId: 'r1', code: 'model_check_required' });
    for (const action of ['user-switch', 'activate-workload']) assert.equal(parseResponse(refusal, 'r1', action).code, 'model_check_required');
    for (const action of ['status', 'close-gpu-process', 'take-control']) assert.throws(() => parseResponse(refusal, 'r1', action), action);
    assert.throws(() => parseResponse(JSON.stringify({ protocolVersion: 1, requestId: 'r1', code: 'model_check_required', gpuCheck: {} }), 'r1', 'user-switch'));
});

test('the model forgets the refused target on retire', async () => {
    const { Model } = await import('../llm-workload-supervisor@local/model.js');
    const m = new Model();
    m.needsCheck = { target: 'render' };
    m.retire();
    assert.equal(m.needsCheck, null);
    assert.equal(m.checkRetryIntent(0), null);
});
