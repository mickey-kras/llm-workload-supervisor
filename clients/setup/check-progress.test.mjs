import test from 'node:test';
import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {launch} from './harness.mjs';
import {progressText} from './check-progress.mjs';

const gib = 2 ** 30;
const reading = [{file: 'config.json', index: 1, files: 3, bytes: 0, totalBytes: 20 * gib}, {file: 'model-00001-of-00002.safetensors', index: 2, files: 3, bytes: 5 * gib, totalBytes: 20 * gib}];
const latest = 'Reading model-00001-of-00002.safetensors, file 2 of 3. 25% of 20.0 GiB read.';
const settle = () => new Promise(resolve => setImmediate(resolve));
const shown = (ui, text) => ui.widgets.some(widget => widget.label === text && ui.visible(widget));

test('progress names the file, its turn and the share read', () => {
    assert.equal(progressText(reading[1]), latest);
    assert.equal(progressText({file: 'a', index: 1, files: 1, bytes: 0, totalBytes: 0}), 'Reading a, file 1 of 1. 0% of 0.0 GiB read.');
    assert.equal(progressText({file: 'a', index: 1, files: 1, bytes: 9, totalBytes: 8}), 'Reading a, file 1 of 1. 100% of 0.0 GiB read.', 'the share stops at 100%');
});

const checks = [{name: 'file-allowlist', outcome: 'passed'}, {name: 'chat-template', outcome: 'passed'}, {name: 'behavioral-scan', outcome: 'not_run'}];
const stored = {workload: 'chat', label: 'Chat', kind: 'llm', status: 'not_scanned', staticChecksPassed: true, rechecked: false, checkAvailable: true, launchBlocked: false,
    coverage: 'partial', checker: '1', checkedAt: '2026-11-01T00:00:00Z', checks, identity: createHash('sha256').update('path:/models/chat').digest('hex')};
const accepted = {id: 'chat', label: 'Chat', adapter: 'systemd', bootPolicy: 'stop-to-idle',
    unit: 'lws-owned-vllm-chat.service', cgroup: '/user/app.slice/lws-owned-vllm-chat.service', healthURL: 'http://127.0.0.1:8000/health',
    nativeModel: {runtime: 'vllm', instance: 'local', model: 'chat', endpoint: 'http://127.0.0.1:8000',
        launchFile: '/home/user/.config/systemd/user/lws-owned-vllm-chat.service', launchSHA256: 'digest', owned: {port: 8000, modelPath: '/models/chat'}}};

async function card(options) {
    const ui = await launch({deferAction: 'model-check', profiles: [accepted], ...options, responses: {'model-status': {version: 1, models: [stored]}, 'model-check': {...stored, checkedAt: '2026-11-03T00:00:00Z'}, ...options.responses}});
    await ui.by('Edit application').emit('clicked');
    ui.by('Settings for vLLM').emit('clicked');
    return ui;
}

test('the Model scan card shows the file that the check reads', async () => {
    const ui = await card({progress: {'model-check': [...reading, '{"progress": not json', '{"other":1}']}});
    const running = ui.click('Run checks'); await settle();
    assert.ok(shown(ui, `Running checks… ${latest}`));
    ui.finish(); await running;
    assert.ok(shown(ui, 'Checks finished. The result is stored.'), 'lines that are not progress do not hide the result');
});

test('a canceled check shows no more progress', async () => {
    const ui = await card({progress: {'model-check': reading}});
    const running = ui.click('Run checks'); await settle();
    await ui.click('Cancel check'); await running;
    assert.ok(shown(ui, 'Check canceled. The last result is kept.'));
    assert.equal(ui.widgets.some(widget => widget.label?.includes('Reading ') && ui.visible(widget)), false);
});

test('a failed streamed check reports its error', async () => {
    const ui = await card({deferAction: 'unused', fail: 'model-check', stderr: {'model-check': 'model files cannot be inventoried'}, progress: {'model-check': reading}});
    await ui.click('Run checks'); await settle();
    assert.ok(ui.widgets.some(widget => widget.label?.startsWith('The checks did not store a result.') && ui.visible(widget)));
    assert.ok(ui.logs.some(line => line.includes('model files cannot be inventoried')));
});
