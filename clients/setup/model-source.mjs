// Pure: where to get a model for an application, and what size fits the
// GPU. The text says how to download a model in setup or by hand.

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
    const folder = libraryFolder({libraries});
    const target = folder ? `${shellQuote(folder)}/MODEL` : '/path/to/models/MODEL';
    return {
        text: [
            'Setup can download a model from Hugging Face in the safetensors format, into its own folder.',
            folder
                ? `Enter the name from the model page and select Download. The model goes into ${folder}.`
                : 'First select Choose another model and Choose your models folder, and choose one folder for all your models. Then enter the name from the model page and select Download.',
            'To download it yourself, replace ORG/MODEL in the command with that name.',
            fitText(gpuMemoryMiB),
        ].filter(Boolean).join(' '),
        command: `hf download ORG/MODEL --local-dir ${target}`,
    };
}

// libraryFolder is the models folder that a download uses: the first
// usable model library, or ''.
export function libraryFolder(advice) {
    return withoutTrailingSlashes(advice.libraries.find(usableFolder) ?? '');
}

// adviceOf takes the facts for the advice from a discovery result.
export function adviceOf(discovery) {
    return {
        libraries: Array.isArray(discovery?.modelLibraries) ? discovery.modelLibraries : [],
        gpuMemoryMiB: discovery?.gpuMemoryMiB ?? 0,
    };
}

// withLibrary puts the models folder that the user chose first in the
// advice, so the download command names it.
export function withLibrary(advice, folder) {
    return {...advice, libraries: [folder, ...advice.libraries.filter(item => item !== folder)]};
}

// mergeLibraryModels adds the models of the models folder after the models
// that the installation already lists.
export function mergeLibraryModels(models, found) {
    const listed = new Set(models.map(item => item.id));
    return [...models, ...found.filter(item => !listed.has(item.id))];
}

// libraryStatus says what setup found in the models folder. Only a vLLM
// that Supervisor starts can use another model from the folder.
export function libraryStatus({folder, models}, managed, app = 'vllm') {
    const holds = app === 'llama.cpp' ? 'one GGUF file' : 'a config.json file';
    if (!models.length) return `No model folder is in ${folder}. A model folder holds ${holds}. Choose the folder that holds your model folders.`;
    const found = models.length === 1 ? '1 model' : `${models.length} models`;
    if (!managed) return `Setup found ${found} in ${folder}. This installation keeps the model of its service. The list is for a vLLM that Supervisor starts.`;
    return `Setup found ${found} in ${folder}. Choose one in the Model list.`;
}

const namePart = String.raw`[A-Za-z\d][\w.-]{0,95}`;
const namePattern = new RegExp(`^${namePart}/${namePart}$`);

// validModelName accepts a model name of Hugging Face in the form
// ORG/MODEL, as the backend does.
export function validModelName(name) {
    return typeof name === 'string' && namePattern.test(name) && !name.includes('..');
}

function size(bytes) {
    if (bytes >= 2 ** 30) return `${(bytes / 2 ** 30).toFixed(1)} GiB`;
    return `${Math.floor(bytes / 2 ** 20)} MiB`;
}

// downloadText says how much of a model that setup downloads is on disk.
export function downloadText(model, {bytes, files}) {
    const count = files === 1 ? '1 file' : `${files} files`;
    return `Downloading ${model}… ${size(bytes)} in ${count} on disk.`;
}

export const needsFolder = 'Choose your models folder first: select Choose another model, then Choose your models folder.';
export const needsName = 'Enter the name from the model page on Hugging Face, in the form ORG/MODEL.';
