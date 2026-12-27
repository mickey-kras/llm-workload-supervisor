import test from 'node:test';
import assert from 'node:assert/strict';
import {launch} from './harness.mjs';

// The supervisor refuses a start while another process uses the NVIDIA GPU.
// The setup window must not be that process.
test('setup draws without the GPU before it makes a window and keeps a value that the user set', async () => {
    const {environment} = await launch();
    assert.deepEqual(environment, [{name: 'GSK_RENDERER', value: 'cairo', overwrite: false, windows: 0}]);
});
