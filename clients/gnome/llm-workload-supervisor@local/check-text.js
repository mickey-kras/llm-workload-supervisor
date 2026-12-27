// Pure, shared by GJS and Node: the text of a model check in LLM Workload Control.
const UNSAFE_TEXT = /[\p{Cc}\u202a-\u202e\u2066-\u2069]/u;
const MAX_NAME = 255;

// safeText is a short string without control or bidirectional characters.
export function safeText(text) {
    return typeof text === 'string' && text.length > 0 && text.length <= MAX_NAME && !UNSAFE_TEXT.test(text);
}

const count = (value) => Number.isSafeInteger(value) && value >= 0;

// progressOf is the progress of a {"progress": ...} line, or null for a
// line that is not valid progress.
export function progressOf(line) {
    if (!line.startsWith('{"progress":')) return null;
    let progress;
    try {
        progress = JSON.parse(line).progress;
    } catch {
        return null;
    }
    const { file, index, files, bytes, totalBytes } = progress ?? {};
    if (!safeText(file) || ![index, files, bytes, totalBytes].every(count) || index < 1 || index > files) return null;
    return { file, index, files, bytes, totalBytes };
}

const gib = (bytes) => `${(bytes / 2 ** 30).toFixed(1)} GiB`;

// progressText names the file that the check reads and how much of the
// model it has read.
export function progressText({ file, index, files, bytes, totalBytes }) {
    const share = totalBytes > 0 ? Math.min(100, Math.floor((bytes * 100) / totalBytes)) : 0;
    return `Reading ${file}, file ${index} of ${files}. ${share}% of ${gib(totalBytes)} read.`;
}

// checkHeader is the first row of the model check section.
export function checkHeader(state, label) {
    switch (state) {
        case 'running':
            return `Checking the model of ${label}…`;
        case 'passed':
            return `The model check of ${label} passed`;
        case 'blocked':
            return `The check result blocks ${label}. Manage workloads shows the details.`;
        case 'failed':
            return `The check of ${label} did not finish. Nothing was stored.`;
        case 'stopped':
            return `The check of ${label} was stopped. Nothing was stored.`;
        default:
            return `${label} cannot start until its model is checked`;
    }
}
