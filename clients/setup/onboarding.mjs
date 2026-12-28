export const applications = Object.freeze([
    {id: 'comfyui', label: 'ComfyUI'},
    {id: 'vllm', label: 'vLLM'},
    {id: 'llama.cpp', label: 'llama.cpp'},
]);

// managedOnly names an application that setup starts with a managed launch
// only. Setup does not adopt its running server or a service of the owner.
export function managedOnly(app) { return app === 'llama.cpp'; }

// Mirror of validateDraft in internal/setup/drafts.go: a draft of an
// application that setup does not support, or a llama.cpp draft of an
// earlier release that names an address or a service of the owner. Setup
// can only remove such a draft. A draft with a managed launch can carry the
// address of its workload.
export function unsupportedDraft(draft) {
    if (!applications.some(app => app.id === draft.app)) return true;
    if (!managedOnly(draft.app) || draft.binding?.owned) return false;
    return Boolean(draft.endpoint || draft.referenceKind === 'configuration' || draft.binding);
}

// Discovery is evidence for an editable draft, never permission to start work.
export class ApplicationDraft {
    generation = 0;
    candidate = null;
    constructor(app) {
        if (!applications.some(choice => choice.id === app))
            throw new Error('Choose a supported application.');
        this.input = {app};
    }
    get needsModel() { return this.input.app !== 'comfyui'; }
    edit(values) {
        this.input = {...this.input, ...values};
        this.cancel();
    }
    reference(reference, referenceKind) {
        delete this.input.endpoint;
        this.edit({reference, referenceKind});
    }
    endpoint(endpoint) {
        delete this.input.reference;
        delete this.input.referenceKind;
        this.edit({endpoint});
    }
    cancel() { this.generation++; this.candidate = null; }
    begin() {
        const {app, endpoint, reference, referenceKind} = this.input;
        const request = {app};
        // Setup checks a managed-only application by its executable. The
        // draft of a workload carries an address, which setup does not probe.
        const executable = managedOnly(app) ? this.input.binding?.owned?.executable : undefined;
        if (reference) Object.assign(request, {reference, referenceKind});
        else if (executable) Object.assign(request, {reference: executable, referenceKind: 'application'});
        else if (endpoint) request.endpoint = endpoint;
        return {generation: ++this.generation, request};
    }
    accept(probe, candidate) {
        if (probe.generation !== this.generation) return false;
        this.candidate = candidate;
        return true;
    }
    snapshot() { return {...this.input}; }
}

// The fingerprint result also carries the hardened vLLM settings that it read
// from the launch: the pinned chat template and the API key file.
export function recordFingerprint(nativeModel, result) {
    nativeModel.launchSHA256 = result.sha256;
    for (const key of ['chatTemplate', 'chatTemplateSHA256', 'environmentFile']) {
        if (result[key]) nativeModel[key] = result[key];
        else delete nativeModel[key];
    }
}

// Slugs mirror the backend's ValidWorkloadID rule; null means keep the draft UUID.
// Trimming is index-based (plain scans and slices) so derivation stays linear and
// carries no backtracking regexes (SonarQube javascript:S5852).
export function profileIDFromModel(app, model) {
    if (!model) return null;
    let slug = `${app}-${model}`.toLowerCase().replaceAll(/[^a-z0-9_]+/g, '-');
    // Strip the leading run outside [a-z].
    let start = 0;
    while (start < slug.length && (slug[start] < 'a' || slug[start] > 'z')) start++;
    // Strip trailing dashes before and after the 64-character cut.
    let end = slug.length;
    while (end > start && slug[end - 1] === '-') end--;
    slug = slug.slice(start, end).slice(0, 64);
    end = slug.length;
    while (end > 0 && slug[end - 1] === '-') end--;
    slug = slug.slice(0, end);
    return /^[a-z][a-z0-9_-]{0,63}$/.test(slug) && slug !== 'idle' && slug !== 'unknown' ? slug : null;
}

export function candidateDiagnostics(candidate) {
    return [...new Set((Array.isArray(candidate?.diagnostics) ? candidate.diagnostics : [])
        .filter(value => typeof value === 'string' && value.trim()))];
}

export function candidateMessage(candidate) {
    const diagnostics = candidateDiagnostics(candidate);
    if (diagnostics.length > 1) return 'Several configuration checks need attention. Review the reported problems, then check again.';
    if (candidate?.configurationStatus === 'gpu-unresolved') return 'GPU identity needs setup. Review this service’s GPU visibility settings before choosing a full GPU UUID, reloading the service configuration, and checking again.';
    if (candidate?.installed && !candidate?.recognized) return 'Installation found, but qualification is blocked. Review the blockers and supported correction path.';
    if (candidate?.configurationStatus === 'inspection-failed') return 'Installation inspection failed. Check its service configuration or choose an installed executable.';
    if (candidate?.configurationStatus === 'model-missing') return 'Configured model is missing. Choose an existing model or repair the service configuration.';
    const states = {
        'not-running': stoppedCandidateMessage(candidate),
        ambiguous: 'More than one installation matches. Choose the installation you want to control.',
        'discovery-error': 'Discovery failed. Retry to check this installation.',
        'inspection-failed': 'Installation inspection failed. Check its service configuration or choose an installed executable.',
        installed: 'Installed executable found. Choose an existing model to preview a Supervisor-managed launch.',
        unreachable: candidate?.recognized ? 'Installation recognized. Its address is unreachable; configuration can be checked without starting it.' : 'Address unreachable. An address alone does not verify an installed application. Choose a detected installation or its executable to preview a managed launch.',
        missing: candidate?.referenceKind?.startsWith('model-') ? 'Selected model is missing. Choose another model.' : 'Application location is missing. Choose its installed location.',
        unsupported: 'This setup is not supported. Save the selection for later or choose another instance.',
        invalid: 'Configuration could not be read. Check the selected address or location.',
        candidate: 'Application found. Choose its installation to check start and stop controls.',
        available: 'Application responded. Its start and stop controls still need a check.',
    };
    if (candidateReady(candidate) && candidate.instanceStatus !== 'not-running') return candidate.instanceStatus === 'unreachable' ? states.unreachable : 'Installation recognized. Ready to configure.';
    return states[candidate?.instanceStatus] ?? 'Choose an application instance or provide its location.';
}

// configuredMessage counts the managed workloads of an application, or
// returns null when setup did not detect the installation of each one.
export function configuredMessage(known, profiles) {
    const executables = profiles.map(profile => profile.nativeModel?.owned?.executable);
    if (!executables.length || !executables.every(path => path && known.some(candidate => candidate.binding?.owned?.executable === path))) return null;
    const noun = executables.length === 1 ? 'workload' : 'workloads';
    return `Installed · ${executables.length} ${noun} set up`;
}

export function candidateReady(candidate) {
    return Boolean(candidate?.recognized && candidate.binding && ['ready', 'model-required'].includes(candidate.configurationStatus) &&
        !['invalid', 'missing', 'unsupported', 'inspection-failed', 'discovery-error', 'ambiguous'].includes(candidate.instanceStatus));
}

function stoppedCandidateMessage(candidate) {
    if (candidate?.configurationStatus === 'ready' || candidate?.configurationStatus === 'model-required') return 'Installed and stopped. Ready to configure.';
    if (candidate?.unit) return 'Service found and stopped. Configuration remains unqualified; inspect its blockers or choose the installed executable.';
    return 'Default address is not responding. Installation is unverified; choose its installed location.';
}

// A service and an endpoint are separate candidates unless discovery established
// their binding. Keep their complete identities available even when GTK elides a row.
function identityKind(candidate) {
    if (candidate.unit) return 'Service';
    if (candidate.sourceKind === 'owned' || candidate.referenceKind === 'application') return 'Executable';
    if (candidate.endpoint) return 'Address';
    if (candidate.referenceKind === 'configuration') return 'Configuration';
    return 'Location';
}

export function candidateIdentity(candidate) {
    const identities = [candidate.unit, candidate.location, candidate.reference, candidate.endpoint].filter(Boolean);
    return `${identityKind(candidate)}: ${[...new Set(identities)].join(' · ') || candidate.id || candidate.label}`;
}

// candidateName is the short name of an installation: its service without
// the .service suffix, the last part of a path, or its address.
export function candidateName(candidate) {
    const first = [candidate.unit, candidate.reference, candidate.endpoint, candidate.location].find(Boolean);
    let name = first ?? candidate.id ?? candidate.label;
    if (first && first === candidate.unit) name = first.replace(/\.service$/, '');
    else if (first?.startsWith('/')) name = first.split('/').findLast(Boolean) ?? first;
    return `${identityKind(candidate)}: ${name}`;
}

// candidateDetails names each part of the identity on its own line.
export function candidateDetails(candidate) {
    const kind = identityKind(candidate);
    const parts = [['Service', candidate.unit], [candidate.unit ? 'Launch file' : 'Location', candidate.location],
        [kind === 'Address' || kind === 'Service' ? 'Location' : kind, candidate.reference], ['Address', candidate.endpoint]];
    const seen = new Set();
    const lines = parts.filter(([, value]) => value && !seen.has(value) && seen.add(value)).map(([label, value]) => `${label}: ${value}`);
    return lines.join('\n') || candidateIdentity(candidate);
}

export function candidateChoice(candidate) {
    const status = {'inspection-failed': 'inspection failed', 'model-missing': 'model missing', 'model-required': 'model needed'}[candidate.configurationStatus] ?? (candidate.instanceStatus === 'not-running' && candidate.unit ? 'stopped' : candidate.instanceStatus);
    const statusSuffix = status ? ` · ${status}` : '';
    return `${candidate.label} · ${candidateIdentity(candidate)}${statusSuffix}`;
}

// reportKind names where an entry came from, never its identity.
function reportKind(item) {
    if (item.unit) return 'service';
    if (['owned', 'configuration', 'reference', 'endpoint'].includes(item.sourceKind)) return item.sourceKind;
    return 'unknown';
}

// Discovery probes only these default addresses (application_discovery.go).
const defaultAddresses = {comfyui: 'http://127.0.0.1:8188', vllm: 'http://127.0.0.1:8000'};

// addressOnly is a default address that did not answer. Next to a real
// installation of the same application it says only that the installation
// is stopped, so the report leaves it out. An address that the user chose
// stays in the report.
function addressOnly(item) {
    return reportKind(item) === 'endpoint' && item.endpoint === defaultAddresses[item.app] && !item.installed && !item.recognized && ['unreachable', 'candidate'].includes(item.instanceStatus);
}

// Shareable diagnostics contain only allowlisted states/codes, never local identities.
export function diagnosticReport(candidates, errors = []) {
    const states = new Set(['candidate', 'available', 'installed', 'not-running', 'unreachable', 'missing', 'unsupported', 'invalid', 'inspection-failed', 'discovery-error', 'ambiguous']);
    const configuration = new Set(['ready', 'model-required', 'model-missing', 'gpu-unresolved', 'inspection-failed', 'unsupported']);
    const known = (Array.isArray(candidates) ? candidates : []).slice(0, 256).filter(item => applications.some(app => app.id === item?.app));
    const installedApps = new Set(known.filter(item => item.installed || item.recognized).map(item => item.app));
    const report = known.filter(item => !(addressOnly(item) && installedApps.has(item.app))).map(item => ({
        application: item.app, kind: reportKind(item), installed: Boolean(item.installed || item.recognized), qualified: candidateReady(item),
        state: states.has(item.instanceStatus) ? item.instanceStatus : 'unknown',
        configuration: configuration.has(item.configurationStatus) ? item.configurationStatus : 'unknown',
        blockers: candidateDiagnostics(item).slice(0, 32).map(blockerCode),
    }));
    return JSON.stringify({version: 1, installations: report, discoveryErrorCount: Math.min(Array.isArray(errors) ? errors.length : 0, 256), truncated: (candidates?.length ?? 0) > 256}, null, 2);
}
function blockerCode(message) {
    if (/CUDA_VISIBLE_DEVICES|GPU identity|GPU UUID/.test(message)) return 'gpu-identity';
    if (/\bRestart\b/.test(message)) return 'restart-policy';
    if (/WorkingDirectory|working directory/.test(message)) return 'working-directory';
    if (/Environment|environment variable/.test(message)) return 'environment';
    if (/executable|ownership|owner|writable|trusted|symlink|symbolic link/i.test(message)) return 'execution-trust';
    if (/model/.test(message)) return 'model';
    if (/loaded|reload|drop-in/.test(message)) return 'loaded-configuration';
    return 'launch-configuration';
}

export function correctionPreview(candidate, uuid = '') {
    const diagnostics = candidateDiagnostics(candidate).join('\n');
    const gpu = candidate?.configurationStatus === 'gpu-unresolved' || /CUDA_VISIBLE_DEVICES|GPU identity/.test(diagnostics);
    const restart = /\bRestart\b/.test(diagnostics);
    const validUUID = /^GPU-[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/.test(uuid);
    if (!candidate?.unit || (!gpu && !restart) || (gpu && !validUUID)) return '';
    return ['[Service]', ...(gpu ? [`Environment="CUDA_VISIBLE_DEVICES=${uuid}"`] : []), ...(restart ? ['Restart=no'] : [])].join('\n') + '\n';
}

// Guidance is one line per problem class. Diagnostics already name the path.
export function recoveryGuidance(candidate) {
    const reported = candidateDiagnostics(candidate);
    const diagnostics = reported.length ? reported : [candidate?.nextStep ?? ''];
    const steps = new Set();
    for (const message of diagnostics) {
        const syntax = recoverySyntax(message);
        if (syntax) {
            steps.add(syntax);
        } else if (/group-writable by gid \d+, a group you are not in/.test(message)) {
            steps.add('Fix the named path: choose a path protected from write access by groups you do not belong to. Group write is allowed for your own groups; setup never changes permissions.');
        } else if (/world-writable|owned by uid|missing or broken link|parent directory unavailable|not a directory|not a (?:readable )?regular file|not an executable|path must be absolute and clean|symlink resolution exceeds/.test(message)) {
            steps.add('Fix the named path: exists, owned by you or root, not world-writable. Setup never changes permissions.');
        } else if (legacyPathFailure(message)) {
            steps.add('Review the reported path and its ancestors: use an existing trusted installation or data path. Check ownership, permissions and link targets; setup changes no files.');
        }
    }
    if (steps.size) {
        if (candidate?.unit) steps.add('After editing the unit: systemctl --user daemon-reload.');
        steps.add('Check again re-inspects. Ready does not prove GPU operation.');
    }
    return [...steps];
}

function recoverySyntax(message) {
    if (/Environment(?: variable [A-Za-z_]\w*)?: (?:expected NAME=value|expansion, escapes or whitespace|unterminated whole-assignment quote|quoted fragments|duplicate assignment)/.test(message)) {
        return 'Environment syntax: one literal NAME=value per assignment; quote the whole assignment, for example Environment="HOME=/home/alice".';
    }
    if (/Environment variable (?:PATH|LD_LIBRARY_PATH|PYTHONPATH): empty search path components/.test(message)) {
        return 'Search paths: use existing trusted absolute directories with no empty entries; an empty entry can select the current directory.';
    }
    if (/Environment variable (?:LD_PRELOAD|LD_AUDIT|PYTHONHOME|PYTHONUSERBASE|PYTHONSTARTUP): nonempty code-loading overrides/.test(message)) {
        return 'Code-loading environment: this nonempty override is unsupported. Review the runtime configuration before choosing a supported direct launch.';
    }
    if (/Environment variable LD_LIBRARY_PATH: dynamic library search and transitive loader bindings are not qualified/.test(message)) {
        return 'Library search: review the runtime and its configured directories. Do not remove a required loader setting merely to pass setup.';
    }
    if (/ComfyUI option --extra-model-paths-config configuration file count exceeds supported limit/.test(message)) {
        return 'Configuration-file count: at most 32 files per --extra-model-paths-config.';
    }
    if (/ComfyUI option --[a-z-]+ (?:is repeated;|requires an explicit value|requires an existing trusted absolute directory|requires at least one trusted configuration file|requires its supported full option name and value)/.test(message)) {
        return 'Launch argument syntax: fix the reported option (missing value, repeated flag, missing path).';
    }
    return '';
}

function legacyPathFailure(message) {
    return /Environment variable [A-Za-z_]\w*: requires (?:an existing absolute clean trusted path without links|absolute clean root-owned executable directories)/.test(message) ||
        /(?:WorkingDirectory|ComfyUI option --[a-z-]+) requires (?:an existing (?:absolute clean trusted directory|trusted account-home path)|existing absolute clean trusted regular configuration files) without links/.test(message) ||
        /application script trust:.*launch source component \d+: (?:ownership is outside root or the desktop account|group or world write permission permits replacement|source is not a readable regular file)/.test(message) ||
        /(?:executable|interpreter|application script)(?: trust| target| ancestor| path| alias| component|:).*?(?:not root-owned|group or world writable|group\/world writable|cannot be opened without following links|target unavailable|alias ancestry|alias resolution|alias target unavailable)/.test(message);
}

// The steps after a successful Finish setup. LLM Workload Control lives in the GNOME
// extension, which the shell finds only after the next login.
export const doneSteps = [
    'Log out and log back in.',
    'Open Extensions and turn on “LLM Workload Supervisor”.',
    'Open Workloads in the top-right Quick Settings menu, then start a workload.',
];
