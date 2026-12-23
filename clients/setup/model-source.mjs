// Pure: where to get a model for an application, and what size fits the
// GPU. Setup never downloads a model; this text says how to do it yourself.

// A model's files take about this share of GPU memory at most, so the
// context cache and the runtime fit beside them.
const WEIGHT_SHARE = 0.75;
const MAX_FOLDER = 4096;
const UNSAFE = /[\p{Cc}\u202a-\u202e\u2066-\u2069]/u;

// A single quote inside a single-quoted POSIX shell word.
const QUOTED_QUOTE = String.raw`'\''`;

// shellQuote quotes a folder for a POSIX shell.
function shellQuote(text) {
    return /^[\w./-]+$/.test(text) ? text : `'${text.replaceAll("'", QUOTED_QUOTE)}'`;
}

function usableFolder(folder) {
    return typeof folder === 'string' && folder.startsWith('/') && folder.length <= MAX_FOLDER && !UNSAFE.test(folder);
}

// withoutTrailingSlashes uses a plain scan, which stays linear.
function withoutTrailingSlashes(folder) {
    let end = folder.length;
    while (end > 0 && folder[end - 1] === '/') end--;
    return folder.slice(0, end);
}

// fitText is the size advice for the largest GPU, or '' when its memory is
// not known.
export function fitText(gpuMemoryMiB) {
    if (!Number.isSafeInteger(gpuMemoryMiB) || gpuMemoryMiB <= 0) return '';
    const total = Math.round(gpuMemoryMiB / 1024);
    const files = Math.floor((gpuMemoryMiB * WEIGHT_SHARE) / 1024);
    return `Your GPU has ${total} GiB of memory. Choose a model whose files take at most about ${files} GiB, so that the context fits too. A quantized model, for example 4-bit, takes less memory.`;
}

// modelSource is the advice for one application: the text, and a command
// to copy, or null when the application chooses its models elsewhere, as
// ComfyUI workflows do.
export function modelSource(app, {libraries = [], gpuMemoryMiB = 0} = {}) {
    if (app !== 'vllm') return null;
    const folder = withoutTrailingSlashes(libraries.find(usableFolder) ?? '');
    const target = folder ? `${shellQuote(folder)}/MODEL` : '/path/to/models/MODEL';
    return {
        text: [
            'Setup does not download models. Get a model from Hugging Face in the safetensors format, into its own folder.',
            'Replace ORG/MODEL with the name on the model page.',
            folder
                ? `The command puts it beside your other models, in ${folder}. Then select Check again, and choose the new model.`
                : 'Use one folder for all your models. Then select Choose another model, and choose the new folder.',
            fitText(gpuMemoryMiB),
        ].filter(Boolean).join(' '),
        command: `hf download ORG/MODEL --local-dir ${target}`,
    };
}

// adviceOf takes the facts for the advice from a discovery result.
export function adviceOf(discovery) {
    return {
        libraries: Array.isArray(discovery?.modelLibraries) ? discovery.modelLibraries : [],
        gpuMemoryMiB: discovery?.gpuMemoryMiB ?? 0,
    };
}
