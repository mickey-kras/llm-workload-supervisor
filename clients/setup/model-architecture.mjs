// Advice on the architecture of a local model, from discovery. Discovery
// compares the architecture that the config.json of the model names with
// the architectures that the vLLM of the launch lists. The advice does not
// block a choice: vLLM can also load some models through plugins or its
// Transformers backend, and the model check still runs before a launch.

const architecturePattern = /^[A-Za-z][A-Za-z0-9_]{0,127}$/;
const versionPattern = /^[0-9][0-9A-Za-z.+-]{0,31}$/;

// architectureOf returns the checked advice of a model: its architecture,
// its support, and the version that removed it, or null.
export function architectureOf(model) {
    const architecture = model?.architecture;
    if (typeof architecture !== 'string' || !architecturePattern.test(architecture)) return null;
    const support = model.architectureSupport;
    if (support === 'removed') {
        const removedIn = versionPattern.test(model.architectureRemovedIn ?? '') ? model.architectureRemovedIn : '';
        return {architecture, support, removedIn};
    }
    if (support === 'listed' || support === 'unlisted') return {architecture, support, removedIn: ''};
    return null;
}

// architectureWarning returns the text that warns about a model that the
// vLLM of the launch cannot load, or '' when there is no warning.
export function architectureWarning(model) {
    const advice = architectureOf(model);
    if (advice?.support === 'unlisted')
        return `This vLLM does not list ${advice.architecture}, the architecture of this model. The model can fail to load. Update vLLM, or choose another model.`;
    if (advice?.support === 'removed') {
        const when = advice.removedIn ? `, in version ${advice.removedIn}` : '';
        return `vLLM removed support for ${advice.architecture}, the architecture of this model${when}. The model does not load in this vLLM. Choose another model.`;
    }
    return '';
}

// choiceLabel is the name of a model in the model list, with a short mark
// when the vLLM of the launch cannot load it.
export function choiceLabel(model) {
    const label = model.label || model.id;
    const advice = architectureOf(model);
    if (advice?.support === 'unlisted') return `${label} (not listed by this vLLM)`;
    if (advice?.support === 'removed') return `${label} (removed from vLLM)`;
    return label;
}
