// Plain text for the reason codes of the model checks. A reason code never
// holds a path or file content, and its text does not either.
const reasonTexts = {
    'code-or-pickle-file': 'The model folder has a code or pickle file.',
    'unlisted-file': 'The model folder has a file that the allowlist does not accept, such as a file with an unprintable name or an unexpected file in .cache.',
    'unbindable-file-name': 'A model file has a name that setup cannot pass to vLLM, such as a name with a space or a colon. Rename the file, then run the checks again.',
    'nested-file': 'The model folder has a subfolder.',
    'adapter-redirect': 'The model folder has the configuration file of an adapter.',
    'model-redirect': 'A configuration file points to another model.',
    'file-path-redirect': 'A configuration file points to another file.',
    'remote-code-mapping': 'A configuration file maps remote code.',
    'invalid-json': 'A JSON file is not valid strict JSON.',
    'json-file-too-large': 'A JSON file is larger than the limit.',
    'misplaced-chat-template': 'A chat template is in a file that cannot hold it.',
    'files-changed': 'The model files changed during the check.',
    'unreadable': 'Setup could not read a model file.',
    'no-safetensors-weights': 'The model folder has no .safetensors weights.',
    'no-model-configuration': 'The model folder has no model configuration.',
    'no-gguf-weights': 'The model folder has no .gguf file.',
    'several-gguf-files': 'The model folder has more than one .gguf file.',
    'safetensors-and-gguf-weights': 'The model folder has .safetensors weights and a .gguf file.',
    'invalid-gguf-file': 'The .gguf file is not a valid GGUF file.',
    'other-model-format': 'The stored result is for another model format.',
    'link-or-nonregular-file': 'The model folder has a link or a special file. A Hugging Face cache folder holds links: download a copy with hf download --local-dir and select that folder.',
    'too-many-files': 'The model folder has more files than the limit.',
    'invalid-shard-index': 'The shard index of the weights is not valid.',
    'shard-index-too-large': 'The shard index of the weights is larger than the limit.',
    'no-chat-template': 'The model has no chat template.',
    'named-chat-templates': 'The model has named chat templates, which the check does not support.',
    'chat-template-too-large': 'The chat template is larger than the limit.',
    'chat-template-invalid': 'The chat template is not valid.',
    'chat-template-conflict': 'The model files hold different chat templates.',
    'compat-tokenizer-missing': 'The model folder has no tokenizer-compat folder. Turn off the compatible tokenizer for this model.',
    'compat-tokenizer-link': 'The tokenizer-compat folder is a link, or it has a link or a special file.',
    'compat-tokenizer-nested-folder': 'The tokenizer-compat folder has a subfolder.',
    'compat-tokenizer-unlisted-file': 'The tokenizer-compat folder has a file that is not a plain tokenizer file or the chat template.',
    'compat-tokenizer-no-template': 'The tokenizer-compat folder has no chat_template.jinja file.',
};

// failureCauses map a fixed part of a llm-setup error to its cause. The
// errors hold no path.
const failureCauses = [
    ['setup was busy with another change', 'Setup was busy with another change. Try again.'],
    ['deployment is in maintenance', 'Setup is in maintenance. Finish setup, then try again.'],
    ['installed release is not activated', 'The installed release is not activated. Finish setup, then try again.'],
    ['need an activated setup', 'Finish setup first.'],
    ['does not apply to the accepted workload', 'The workload changed during the action. Run the checks again.'],
    ['stopped at its time limit', 'The action stopped at its time limit.'],
];

// failureCause returns the cause of a failed llm-setup action, or ''.
export const failureCause = error => failureCauses.find(([part]) => error?.message?.includes(part))?.[1] ?? '';

// reasonText returns the text for a reason code, or a fallback naming the code.
export const reasonText = reason => reasonTexts[reason] ?? `Reason code: ${reason}`;

// maxShownNames bounds the file names that one line shows.
const maxShownNames = 8;

// fileNames lists the first names, and how many more there are.
export function fileNames(names) {
    const more = names.length > maxShownNames ? ` and ${names.length - maxShownNames} more` : '';
    return `${names.slice(0, maxShownNames).join(', ')}${more}`;
}

// Files with these reasons do not belong to a safetensors model, so the fix
// is to move them. Setup never changes the model folder itself.
const movable = new Set(['code-or-pickle-file', 'nested-file', 'adapter-redirect']);

// checkReason returns the text for the reason of a check of entry. For the
// file allowlist it also names the files that have the problem.
export function checkReason(entry, check) {
    const names = check.name === 'file-allowlist' && Array.isArray(entry.problemFiles) ? entry.problemFiles : [];
    if (!names.length) return reasonText(check.reason);
    const fix = movable.has(check.reason) ? ' Move it out of the model folder, then run the checks again.' : '';
    return `${reasonText(check.reason)} Found: ${fileNames(names)}.${names.length > 1 ? fix.replace(' it ', ' them ') : fix}`;
}

// blockingReason returns the reason text of the first check that did not
// pass and has a reason, or ''.
export function blockingReason(entry) {
    const check = entry?.checks?.find(item => item.reason && item.outcome !== 'passed');
    return check ? checkReason(entry, check) : '';
}
