// Bind activation to one validated snapshot and retire late validation replies.
export class ReviewedConfiguration {
    generation = 0;
    request = null;

    invalidate() {
        this.generation++;
        this.request = null;
    }

    begin(request) {
        return {generation: this.generation, request};
    }

    accept(candidate) {
        if (candidate.generation !== this.generation)
            return false;
        this.request = candidate.request;
        return true;
    }

    confirmed() {
        if (this.request === null)
            throw new Error('Review the current configuration before applying.');
        const request = JSON.parse(this.request);
        request.confirmQuiesced = true;
        return JSON.stringify(request);
    }
}

// Mirror of control.WorkloadProfile.HasLimits: an empty, null or all-zero
// limits object is absent, and the backend decoder rejects it.
export function hasLimits(profile) {
    const limits = profile.nativeModel?.owned?.limits;
    return limits !== null && typeof limits === 'object' && Object.values(limits).some(Boolean);
}

// Mirror of control.WorkloadProfile.HasServingOptions: an empty or null
// serving object is absent, and the backend decoder rejects it.
function hasServingOptions(profile) {
    const serving = profile.nativeModel?.owned?.serving;
    return serving !== null && typeof serving === 'object' && Object.values(serving).some(Boolean);
}

// Mirror of draftsVersion in internal/setup/drafts.go: 4 with a llama.cpp
// draft that has a managed launch, 3 with serving options, 2 with resource limits, 1 otherwise.
export function draftsVersion(drafts) {
    if (drafts.some(draft => draft.app === 'llama.cpp' && draft.binding?.owned))
        return 4;
    if (drafts.some(draft => draft.binding?.owned?.serving))
        return 3;
    return drafts.some(draft => draft.binding?.owned?.limits) ? 2 : 1;
}

// Mirror of LlamaOptions.Validate in internal/control/llama_options.go.
const maxLlamaParallel = 64;

// ownedNumbersProblem returns the problem of the numbers of a managed
// launch in plain words, or an empty text: a launch number that is not a
// whole number, or llama-server options that the backend refuses.
export function ownedNumbersProblem(input) {
    const owned = input.binding?.owned;
    if (!owned) return '';
    const numbers = [owned.port, owned.maxModelLen, owned.llama?.parallel].filter(value => value !== undefined);
    if (numbers.some(value => !Number.isSafeInteger(value) || value < 0)) return 'Launch numbers must be nonnegative whole numbers.';
    const layers = owned.llama?.gpuLayers;
    if (layers !== undefined && layers !== 'all' && !(/^\d{1,4}$/.test(String(layers)))) return 'GPU layers must be all, or a number from 0 to 9999.';
    if ((owned.llama?.parallel ?? 0) > maxLlamaParallel) return `llama-server accepts at most ${maxLlamaParallel} slots.`;
    return '';
}

// Mirror of WorkloadProfile.RemovedRuntime in
// internal/control/catalog_recovery.go: Ollama, and the llama.cpp form of an
// earlier release, which has no llama-server options. Setup can only remove
// such a profile.
export function removedRuntime(profile) {
    const runtime = profile.nativeModel?.runtime;
    return runtime === 'ollama' || (runtime === 'llama.cpp' && !profile.nativeModel?.owned?.llama);
}

// Mirror of control.LowestCatalogVersion in internal/control/catalog.go: the
// lowest catalog version that the profiles need. The backend recomputes it
// before preview and apply.
export function lowestCatalogVersion(profiles) {
    if (profiles.some(profile => profile.nativeModel?.owned?.serving?.sleepMode === true))
        return 10;
    if (profiles.some(profile => profile.nativeModel?.owned?.llama))
        return 9;
    if (profiles.some(profile => profile.nativeModel?.owned?.artifactSandbox === true && profile.nativeModel.owned.modelFiles))
        return 8;
    if (profiles.some(profile => profile.nativeModel?.owned?.artifactSandbox === true))
        return 7;
    if (profiles.some(hasServingOptions))
        return 6;
    if (profiles.some(hasLimits))
        return 5;
    if (profiles.some(profile => profile.trainer))
        return 4;
    return profiles.some(profile => profile.nativeModel?.owned) ? 2 : 1;
}
