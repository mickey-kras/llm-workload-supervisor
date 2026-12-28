import test from 'node:test';
import assert from 'node:assert/strict';
import {ReviewedConfiguration, draftsVersion, lowestCatalogVersion, removedRuntime} from './review.mjs';

test('editing while validation runs retires its reply', () => {
    const review = new ReviewedConfiguration();
    const original = review.begin(JSON.stringify({catalog: {profiles: ['original']}}));
    review.invalidate();
    assert.equal(review.accept(original), false);
    assert.throws(() => review.confirmed(), /Review/);
});

test('activation uses the validated immutable snapshot and explicit confirmation', () => {
    const review = new ReviewedConfiguration();
    let draft = {catalog: {profiles: ['reviewed']}, confirmQuiesced: false};
    const token = review.begin(JSON.stringify(draft));
    draft.catalog.profiles[0] = 'later edit';
    assert.equal(review.accept(token), true);
    assert.deepEqual(JSON.parse(review.confirmed()), {
        catalog: {profiles: ['reviewed']}, confirmQuiesced: true,
    });
    review.invalidate();
    assert.throws(() => review.confirmed(), /Review/);
});

test('catalog version is the lowest that the profiles need', () => {
    const owned = {nativeModel: {owned: {port: 8000}}};
    const limited = {nativeModel: {owned: {port: 8000, limits: {version: 1, memoryMaxMiB: 4096}}}};
    const trainer = {trainer: {version: 1}};
    assert.equal(lowestCatalogVersion([]), 1);
    assert.equal(lowestCatalogVersion([{nativeModel: {}}]), 1);
    assert.equal(lowestCatalogVersion([owned]), 2);
    assert.equal(lowestCatalogVersion([owned, trainer]), 4);
    assert.equal(lowestCatalogVersion([trainer, limited]), 5);
    for (const limits of [{}, null, {version: 0}, {version: 0, memoryMaxMiB: 0}])
        assert.equal(lowestCatalogVersion([{nativeModel: {owned: {port: 8000, limits}}}]), 2, JSON.stringify(limits));
});

test('serving options need catalog version 6', () => {
    const serving = {nativeModel: {owned: {port: 8000, serving: {version: 1}}}};
    const limited = {nativeModel: {owned: {port: 8000, limits: {version: 1, memoryMaxMiB: 4096}}}};
    assert.equal(lowestCatalogVersion([serving]), 6);
    assert.equal(lowestCatalogVersion([limited, serving]), 6);
    assert.equal(lowestCatalogVersion([serving, {nativeModel: {owned: {artifactSandbox: true}}}]), 7);
    assert.equal(lowestCatalogVersion([serving, {nativeModel: {owned: {artifactSandbox: true, modelFiles: 'config.json model.safetensors'}}}]), 8);
    for (const options of [{}, null, {version: 0}])
        assert.equal(lowestCatalogVersion([{nativeModel: {owned: {port: 8000, serving: options}}}]), 2, JSON.stringify(options));
});

test('drafts version follows serving options and limits', () => {
    const owned = owned => ({binding: {owned}});
    assert.equal(draftsVersion([]), 1);
    assert.equal(draftsVersion([owned({port: 8000})]), 1);
    assert.equal(draftsVersion([owned({limits: {version: 1}})]), 2);
    assert.equal(draftsVersion([owned({limits: {version: 1}}), owned({serving: {version: 1}})]), 3);
});

test('a llama-server launch needs catalog version 9 and is not a removed runtime', () => {
    const llama = {nativeModel: {runtime: 'llama.cpp', owned: {llama: {file: 'model.gguf'}}}};
    const view = {nativeModel: {runtime: 'vllm', owned: {artifactSandbox: true, modelFiles: 'model.safetensors'}}};
    assert.equal(lowestCatalogVersion([view]), 8);
    assert.equal(lowestCatalogVersion([view, llama]), 9);
    const sleep = {nativeModel: {runtime: 'vllm', owned: {artifactSandbox: true, serving: {version: 1, sleepMode: true}}}};
    assert.equal(lowestCatalogVersion([llama, sleep]), 10);
    assert.equal(lowestCatalogVersion([{nativeModel: {runtime: 'vllm', owned: {artifactSandbox: true, serving: {version: 1}}}}]), 7);
    assert.equal(removedRuntime(llama), false);
    assert.equal(removedRuntime({nativeModel: {runtime: 'llama.cpp', owned: {port: 8080}}}), true);
    assert.equal(removedRuntime({nativeModel: {runtime: 'llama.cpp'}}), true);
    assert.equal(removedRuntime({nativeModel: {runtime: 'ollama'}}), true);
    assert.equal(removedRuntime({nativeModel: {runtime: 'vllm'}}), false);
    assert.equal(removedRuntime({}), false);
});

test('a llama.cpp draft needs drafts version 4', () => {
    const llama = {app: 'llama.cpp', binding: {owned: {port: 8013}}};
    assert.equal(draftsVersion([llama]), 4);
    assert.equal(draftsVersion([{app: 'vllm', binding: {owned: {serving: {version: 1}}}}, llama]), 4);
    assert.equal(draftsVersion([{app: 'llama.cpp'}]), 1);
});
