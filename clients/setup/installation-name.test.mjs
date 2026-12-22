import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';
import {candidateDetails, candidateIdentity, candidateName} from './onboarding.mjs';

const unit = 'comfyui-production-rendering.service';
const service = {app: 'comfyui', unit, location: `/home/example/.config/systemd/user/${unit}`, endpoint: 'http://127.0.0.1:18188'};

test('a service is named without its suffix and its details have one part per line', () => {
    assert.equal(candidateName(service), 'Service: comfyui-production-rendering');
    assert.equal(candidateDetails(service), `Service: ${unit}\nLaunch file: ${service.location}\nAddress: ${service.endpoint}`);
    assert.equal(candidateIdentity(service), `Service: ${unit} · ${service.location} · ${service.endpoint}`, 'choice rows keep the full identity');
});

test('other installations are named by the last part of the path or by the address', () => {
    assert.equal(candidateName({sourceKind: 'owned', reference: '/opt/vllm/bin/vllm'}), 'Executable: vllm');
    assert.equal(candidateDetails({sourceKind: 'owned', reference: '/opt/vllm/bin/vllm'}), 'Executable: /opt/vllm/bin/vllm');
    assert.equal(candidateName({endpoint: 'http://127.0.0.1:8000'}), 'Address: http://127.0.0.1:8000');
    assert.equal(candidateName({referenceKind: 'model-directory', reference: '/models/a/'}), 'Location: a');
    assert.equal(candidateName({referenceKind: 'configuration', reference: '/'}), 'Configuration: /');
    assert.equal(candidateName({id: 'abc'}), 'Location: abc');
    assert.equal(candidateDetails({id: 'abc'}), 'Location: abc');
    assert.equal(candidateDetails({unit, location: unit}), `Service: ${unit}`, 'a repeated value shows once');
    assert.equal(candidateDetails({referenceKind: 'model-directory', reference: '/m', location: '/l'}), 'Location: /l\nLocation: /m');
});

test('settings show the short name and keep the full identity in Advanced settings', async () => {
    const ready = {...service, label: 'ComfyUI', recognized: true, instanceStatus: 'not-running', inventoryStatus: 'not-applicable', configurationStatus: 'ready', models: [],
        binding: {unit, cgroup: '/comfyui', healthURL: `${service.endpoint}/system_stats`}};
    const request = {profile: {statePath: '/state.db', gpuIndex: 0}, catalog: {version: 1, profiles: []}};
    const ui = await launch({deferAction: 'unused', responses: {discover: {request, units: [], applications: [ready]}}});
    await ui.click('Settings for ComfyUI');
    assert.equal(ui.visible(ui.by('Service: comfyui-production-rendering')), true);
    assert.equal(ui.widgets.some(widget => ui.visible(widget) && widget.label?.includes(service.location)), false);
    await ui.click('Advanced settings');
    assert.equal(ui.visible(ui.by(candidateDetails(ready))), true);
});
