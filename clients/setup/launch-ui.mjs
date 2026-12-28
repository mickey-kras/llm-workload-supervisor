import {applications, managedOnly, profileIDFromModel, recordFingerprint} from './onboarding.mjs';
import {PlainLimitError} from './limits-ui.mjs';
import {ownedNumbersProblem} from './review.mjs';
import {wrappedCheckButton} from './presentation.mjs';

const keepCacheLabel = 'Keep vLLM caches between runs';

// keepCacheField shows the keepCache choice as a check button with the
// text protocol of the entry rows, so the field sync and the cancel
// snapshot treat it as one more field: 'true' or ''.
function keepCacheField(Gtk, active) {
    const button = wrappedCheckButton(Gtk, keepCacheLabel, {active});
    return {button, get text() { return button.active ? 'true' : ''; }, set text(value) { button.active = value === 'true'; }};
}

const compatTokenizerLabel = 'Use the compatible tokenizer (no custom code)';
const compatTokenizerNote = 'This model has a plain tokenizer in its tokenizer-compat folder. With this option, vLLM uses that tokenizer and its chat template, and does not see the Python files of the model. The launch uses --tokenizer-mode hf.';

// compatTokenizerField shows the tokenizerCompat choice of a managed
// launch, with the text protocol of keepCacheField. The check box and its
// note show only while the chosen model offers the compatible tokenizer, or
// while the choice is on, so the operator can always turn it off.
export function compatTokenizerField(Gtk) {
    const button = wrappedCheckButton(Gtk, compatTokenizerLabel, {active: false, visible: false});
    const note = new Gtk.Label({label: compatTokenizerNote, wrap: true, xalign: 0, visible: false});
    note.add_css_class('dim-label');
    const field = {button, note, offered: false,
        get text() { return button.active ? 'true' : ''; },
        set text(value) { button.active = value === 'true'; field.show(); },
        offer(offered) { field.offered = offered; field.show(); },
        show() { const visible = field.offered || button.active; button.visible = visible; note.visible = visible; }};
    return field;
}

// The check boxes of the owned launch. A box that is on stores true, and a
// box that is off stores nothing.
const ownedChoices = new Set(['keepCache', 'tokenizerCompat']);

// The llama-server options of the owned launch. The launch stores them in
// its llama object.
export const llamaKeys = new Set(['gpuLayers', 'parallel', 'libraryPath']);
const llamaOptions = [['gpuLayers', 'GPU layers (all, or a number)'], ['parallel', 'Requests at the same time (slots)'], ['libraryPath', 'Folder of the CUDA libraries (optional)']];
const llamaNote = 'llama-server keeps the layers that do not fit on the GPU in system memory. Each slot gets the full context size, so more slots use more memory. Set the folder of the CUDA libraries when they are not in the folder of llama-server.';
const numberKeys = new Set(['port', 'maxModelLen', 'parallel']);

// ownedValues reads the owned launch from its fields. An empty field
// stores nothing.
function ownedValues(fields) {
    const owned = {};
    const llama = {};
    for (const [key, field] of Object.entries(fields).filter(([, field]) => typeof field !== 'function')) {
        const text = llamaKeys.has(key) ? field.text.trim() : field.text;
        if (key === 'instance' || text === '') continue;
        if (ownedChoices.has(key)) owned[key] = true;
        else (llamaKeys.has(key) ? llama : owned)[key] = numberKeys.has(key) ? Number(text) : text;
    }
    if (Object.keys(llama).length) owned.llama = llama;
    return owned;
}

// checkOwnedNumbers refuses a launch number that is not a whole number,
// and llama-server options that the backend refuses.
export function checkOwnedNumbers(input) {
    const problem = ownedNumbersProblem(input);
    if (problem) throw new PlainLimitError(problem);
}

// ownedDefaults gives the first field values of the owned launch. A new
// llama.cpp launch puts all layers on the GPU and uses the default port of
// llama-server.
function ownedDefaults(initial, llama) {
    const owned = initial.binding?.owned;
    const fresh = llama ? {port: 8080, ...(owned ? {} : {gpuLayers: 'all'})} : {port: 8000};
    return {executable: initial.referenceKind === 'application' ? initial.reference ?? '' : '', instance: initial.binding?.instance ?? 'local',
        modelPath: initial.referenceKind === 'model-directory' ? initial.reference ?? '' : '', ...fresh, ...owned, ...owned?.llama};
}

export function addOwnedEditor({Adw, Gtk, group, draftGroup, draft, initial, checkLimits, command, bind, changed, taken, status, reportError, parent, removed, isSyncing, edited, compatTokenizer}) {
    const launch = new Adw.PreferencesGroup({title: 'Supervisor-managed launch',
        description: 'Create a service for this model using the installed application. Applications and model files are preserved.'});
    group.add(launch);
    const fields = {};
    const expectedModelReference = 'model-directory';
    const llama = managedOnly(initial.app);
    const defaults = ownedDefaults(initial, llama);
    const entries = [['executable', 'Installed executable'], ['instance', 'Instance name'], ['port', 'Launch port'], ['modelPath', 'Model directory']];
    const advanced = new Adw.PreferencesGroup({title: 'Launch options'});
    const options = llama ? [['maxModelLen', 'Context size (tokens)'], ['alias', 'Served model name'], ...llamaOptions] : [['maxModelLen', 'Maximum model length'], ['alias', 'Served model name']];
    let resetting = false;
    let compatModel;
    // The compatible tokenizer is a choice for one model folder. A picker
    // clears the launch before it sets the new folder, so the folder of the
    // choice is kept here.
    function keepCompatChoice(owned) {
        if (!owned.tokenizerCompat) compatModel = undefined;
        else if (compatModel === undefined) compatModel = owned.modelPath;
        else if (compatModel !== owned.modelPath) {
            delete owned.tokenizerCompat; compatModel = undefined;
            resetting = true; fields.tokenizerCompat.text = ''; resetting = false;
        }
    }
    function save(markEdited = true) {
        if (isSyncing() || resetting) return;
        const owned = ownedValues(fields);
        const previous = draft.snapshot();
        if (!owned.modelPath && previous.referenceKind === expectedModelReference && previous.reference) owned.modelPath = previous.reference;
        const changedModelPath = previous.binding?.owned?.modelPath !== owned.modelPath;
        keepCompatChoice(owned);
        draft.edit({binding: {instance: fields.instance.text, owned}, ...(changedModelPath ? {model: undefined} : {})});
        if (markEdited) edited(changedModelPath || previous.binding?.owned?.executable !== owned.executable);
        changed(draft.snapshot());
    }
    fields.selectLaunch = () => save(false);
    for (const [key, title] of [...entries, ...options]) {
        const row = new Adw.EntryRow({title, text: String(defaults[key] ?? '')});
        fields[key] = row;
        if (options.some(([option]) => option === key)) advanced.add(row); else launch.add(row);
        row.connect('changed', () => save());
    }
    if (llama) {
        const note = new Gtk.Label({label: llamaNote, wrap: true, xalign: 0});
        note.add_css_class('dim-label'); advanced.add(note);
    } else addCacheChoice();
    // The service can write only its own runtime directory, which systemd
    // removes when it stops. Keeping the caches saves the compiled kernels
    // for the next start, in a cache directory of this launch only.
    function addCacheChoice() {
        fields.keepCache = keepCacheField(Gtk, defaults.keepCache === true);
        const cacheNote = new Gtk.Label({label: 'vLLM can write only its own temporary folder, which is removed when it stops. Turn this on to keep its compiled kernels in a cache folder for this model, so the next start is faster. Leave it off for a model that you do not fully trust.', wrap: true, xalign: 0});
        cacheNote.add_css_class('dim-label');
        advanced.add(fields.keepCache.button); advanced.add(cacheNote);
        fields.keepCache.button.connect('toggled', () => save());
    }
    if (compatTokenizer) {
        fields.tokenizerCompat = compatTokenizer;
        compatTokenizer.text = defaults.tokenizerCompat === true ? 'true' : '';
        if (defaults.tokenizerCompat === true) compatModel = defaults.modelPath;
        compatTokenizer.button.connect('toggled', () => { compatTokenizer.show(); save(); });
    }
    launch.add(advanced);
    const preview = new Gtk.Button({label: 'Preview managed launch and add for review'}); launch.add(preview);
    preview.connect('clicked', async () => {
        preview.sensitive = false;
        try {
            save(false);
            const input = draft.snapshot();
            checkLimits(input);
            checkOwnedNumbers(input);
            const proposed = profileIDFromModel(input.app, input.model || input.binding.owned.modelPath);
            if (input.id.startsWith('draft-') && proposed && !taken().includes(proposed)) input.id = proposed;
            const appLabel = applications.find(app => app.id === input.app).label;
            if (input.label === appLabel && input.model) input.label = `${appLabel} - ${input.model}`;
            const generation = draft.generation;
            const result = JSON.parse(await command(['/usr/bin/llm-setup', 'render-owned'], JSON.stringify({draft: input})));
            if (generation !== draft.generation) { status.label = 'Draft changed during preview. Preview the updated launch.'; return; }
            await bind(result.profile, () => generation === draft.generation);
            if (generation !== draft.generation) { status.label = 'Draft changed during preview. Preview the updated launch.'; return; }
            draft.cancel(); parent.remove(draftGroup); removed();
        } catch (error) { reportError(error instanceof PlainLimitError ? error.message : 'Launch preview failed. Check the model, instance and launch options, then retry.', error); }
        finally { preview.sensitive = true; }
    });
    return fields;
}

export function addBindingEditor({Adw, Gtk, group, draftGroup, draft, initial, checkLimits, status, parent, removed, bind, command, changed, taken, reportError, isSyncing, edited}) {
    const binding = new Adw.PreferencesGroup({title: 'Existing service', description: 'Adopt an existing isolated service and its loaded configuration. This does not create a new launch. Saved fields remain unverified.'});
    group.add(binding);
    const fields = {};
    for (const [key, title] of [['unit', 'Existing user service'], ['cgroup', 'Cgroup path'], ['healthURL', 'Loopback health URL'], ...(draft.needsModel ? [['instance', 'Runtime instance ID'], ['model', 'Exact model ID'], ['launchFile', 'Loaded service file path'], ['launchSHA256', 'Service file SHA-256']] : [])]) {
        const row = new Adw.EntryRow({title, text: initial.binding?.[key] ?? (key === 'model' ? initial.model ?? '' : ''), editable: key !== 'launchSHA256'});
        binding.add(row); fields[key] = row;
        if (key !== 'launchSHA256') row.connect('changed', () => {
            if (isSyncing()) return;
            const values = Object.fromEntries(Object.entries(fields).filter(([name]) => name !== 'launchSHA256').map(([name, field]) => [name, field.text]));
            const previous = draft.snapshot().binding;
            const changedSource = ['unit', 'instance', 'launchFile'].some(key => values[key] !== previous?.[key]);
            const changedModel = values.model !== previous?.model;
            let modelChanges = {};
            if (changedSource) modelChanges = {model: undefined};
            else if (changedModel) modelChanges = {model: values.model};
            draft.edit({binding: values, ...modelChanges});
            if (changedSource && fields.model) fields.model.text = '';
            edited(key); changed(draft.snapshot());
        });
    }
    const promote = new Gtk.Button({label: 'Verify binding and add for review'}); binding.add(promote);
    promote.connect('clicked', async () => {
        const input = draft.snapshot();
        const appLabel = applications.find(app => app.id === input.app).label;
        const label = input.model && input.label === appLabel ? `${appLabel} - ${input.model}` : input.label;
        const proposed = profileIDFromModel(input.app, input.model);
        const id = proposed && !taken().includes(proposed) ? proposed : input.id;
        const profile = {id, label, adapter: 'systemd', bootPolicy: 'stop-to-idle',
            unit: fields.unit.text, cgroup: fields.cgroup.text, healthURL: fields.healthURL.text};
        if (draft.needsModel) profile.nativeModel = {runtime: input.app, instance: fields.instance.text, model: fields.model.text,
            endpoint: input.endpoint ?? '', launchFile: fields.launchFile.text, launchSHA256: fields.launchSHA256.text};
        const generation = draft.generation;
        promote.sensitive = false;
        try {
            // The submitted profile has no owned launch, whatever the draft holds.
            checkLimits({...input, binding: undefined});
            if (profile.nativeModel) {
                const result = JSON.parse(await command(['/usr/bin/llm-setup', 'fingerprint'], JSON.stringify({binding: profile.nativeModel})));
                recordFingerprint(profile.nativeModel, result);
                if (generation !== draft.generation) { status.label = 'Draft changed during verification. Verify the updated binding.'; return; }
                fields.launchSHA256.text = result.sha256;
            }
            await bind(profile, () => generation === draft.generation);
            if (generation !== draft.generation) { status.label = 'Draft changed during verification. Verify the updated binding.'; return; }
            draft.cancel(); parent.remove(draftGroup); removed();
        } catch (error) { reportError(error instanceof PlainLimitError ? error.message : 'Binding is not verified. Check Advanced launch binding, then retry.', error); }
        finally { promote.sensitive = true; }
    });
    return fields;
}

