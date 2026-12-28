import {applicationHeader, wrappedCheckButton} from './presentation.mjs';
import {InstallationSettings, installationChoiceLabel} from './settings-pages.mjs';
import {watchInstanceSelection, addRefreshButton, addFilePickers} from './discovery-inputs.mjs';
import {addOwnedEditor, addBindingEditor, checkOwnedNumbers, compatTokenizerField, llamaKeys} from './launch-ui.mjs';
import {ApplicationDraft, applications, candidateChoice, candidateIdentity, managedOnly, profileIDFromModel} from './onboarding.mjs';
import {PlainLimitError, UnitLimitsForm, checkFormLimits, withFormLimits} from './limits-ui.mjs';
import {ServingOptionsForm, checkFormServing, toolParserFor, withFormServing} from './serving-ui.mjs';
import {architectureWarning, choiceLabel} from './model-architecture.mjs';
import {adviceOf, libraryFolder, libraryStatus, mergeLibraryModels, modelSource, withLibrary} from './model-source.mjs';
import {ModelDownloader} from './model-download.mjs';

// Backend error detail stays available but collapsed behind the actionable summary.
export function addErrorReporter({Adw, Gtk, parent, status}) {
    const details = new Adw.ExpanderRow({title: 'Technical details', visible: false});
    const text = new Gtk.Label({wrap: true, xalign: 0, selectable: true});
    details.add_row(text);
    if (parent.add) parent.add(details); else parent.append(details);
    const report = (summary, error) => {
        status.label = summary; status.visible = true;
        text.label = error.message;
        details.expanded = false;
        details.visible = true;
    };
    // clear hides the details of an earlier error, so they do not stay on a
    // later step or after the cause is fixed.
    report.clear = () => { text.label = ''; details.expanded = false; details.visible = false; };
    return report;
}

// modelMissing is the error when a selected application has no model yet.
export const modelMissing = 'Choose an existing model.';

export function addDraftEditor(options) { return new DraftEditor(options).view(); }

class DraftEditor {
    constructor({Adw, Gtk, window, parent, initial, detected, discovered, gpuUUIDs, gpuInventoryStatus, discoveryErrors, modelAdvice, command, changed, removed, bind, taken, modelParent, openSettings, setUpLater, reportProblem, navigateSettings, saveSelections}) {
        this.Adw = Adw; this.Gtk = Gtk;
        this.window = window; this.parent = parent;
        this.initial = initial; this.detected = detected;
        this.discovered = discovered; this.discoveryErrors = discoveryErrors;
        this.command = command;
        this.changed = value => changed(withFormServing(this.serving, this.draft, withFormLimits(this.limits, this.draft, value)));
        this.removed = removed;
        this.bind = bind; this.taken = taken;
        this.modelParent = modelParent;
        this.openSettings = openSettings; this.setUpLater = setUpLater; this.reportProblem = reportProblem; this.navigateSettings = navigateSettings; this.saveSelections = saveSelections;
        this.discoveryErrors ??= [];
        this.modelAdvice = modelAdvice ?? adviceOf(null);
        this.syncing = false; this.bindingFields = {}; this.ownedFields = {}; this.overrides = {}; this.bindingEdits = new Set();
        if (Object.hasOwn(initial, 'requiredMiB')) this.overrides.requiredMiB = initial.requiredMiB || undefined;
        if (Object.hasOwn(initial, 'bootPolicy')) this.overrides.bootPolicy = initial.bootPolicy || undefined;
        this.installationEvidence = null;
        this.buildBasics(gpuUUIDs, gpuInventoryStatus); this.connectAddress(); this.buildModels();
        this.connectModelPicker();
        this.connectInputs(); this.buildResources(); this.addActions(); this.initialDiscovery();
    }
    buildBasics(gpuUUIDs, gpuInventoryStatus) {
        this.draft = new ApplicationDraft(this.initial.app);
        this.draft.edit(this.initial);
        this.settings = new InstallationSettings({Adw: this.Adw, Gtk: this.Gtk, app: this.initial.app, window: this.window, gpuUUIDs, gpuInventoryStatus, navigate: this.navigateSettings, correctGPU: async (candidate, plan) => {
            const result = JSON.parse(await this.command(['/usr/bin/llm-setup', 'correct-gpu'], JSON.stringify({app: this.initial.app, unit: candidate.unit, fingerprint: plan?.fingerprint, confirm: Boolean(plan)})));
            if (result.applied) await this.refresh.check();
            return result;
        }});
        this.group = this.settings.root;
        this.name = new this.Adw.EntryRow({title: 'Display name', text: this.initial.label});
        this.name.update_property([this.Gtk.AccessibleProperty.LABEL], ['Installation display name']);
        this.settings.general.add(this.name);
        this.name.connect('changed', () => {
            if (this.syncing) return;
            this.draft.edit({label: this.name.text}); this.changed(this.draft.snapshot());
        });
        this.status = this.settings.status;
        this.reportError = (summary, error) => {
            this.settings.problem(summary, error);
            if (this.modelStatus) this.modelStatus.label = summary;
            if (!this.group.visible) this.reportProblem?.(summary, error);
        };
        this.probeGuidance = null;
        this.instances = this.offered(this.detected);
        const original = this.instances.find(candidate => candidate.unit === this.initial.binding?.unit);
        for (const [key, value] of Object.entries(this.initial.binding ?? {})) {
            if (value && value !== original?.binding?.[key]) this.bindingEdits.add(key);
        }
        this.endpointEdited = Boolean(this.initial.endpoint && this.initial.endpoint !== original?.endpoint);
        // The index remains the shared selection controller. The visible picker
        // uses wrapped, accessible rows instead of an elided combo popup.
        this.instance = new this.Adw.ComboRow({title: 'Detected instance', visible: false, use_markup: false,
            model: this.Gtk.StringList.new(['Choose an instance...', ...this.instances.map(candidateChoice)]), selected: 0});
        this.settings.selection.add(this.instance);
        this.instanceChoices = new this.Gtk.Box({orientation: this.Gtk.Orientation.VERTICAL, spacing: 8});
        this.settings.selection.add(this.instanceChoices);
        this.choiceButtons = [];
        this.rebuildInstanceChoices(this.detected);
        this.details = this.settings.launch;
        this.endpoint = new this.Adw.EntryRow({title: 'Application address', text: this.initial.endpoint ?? ''}); this.settings.selection.add(this.endpoint);
        this.health = new this.Adw.EntryRow({title: 'Health endpoint', text: this.initial.binding?.healthURL ?? ''}); this.settings.general.add(this.health);
        this.health.connect('changed', () => {
            if (this.syncing) return;
            const input = this.draft.snapshot();
            this.bindingEdits.add('healthURL'); this.draft.edit({binding: {...input.binding, healthURL: this.health.text}});
            this.syncing = true;
            if (this.bindingFields.healthURL) this.bindingFields.healthURL.text = this.health.text;
            this.syncing = false;
            this.installationEvidence = null; this.settings.invalidate(); this.changed(this.draft.snapshot());
        });
        this.reference = new this.Gtk.Label({label: this.initial.reference ?? 'No file or folder selected', wrap: true, xalign: 0, selectable: true}); this.settings.selection.add(this.reference);
    }
    // offered returns the detected installations of this application that
    // setup can use. A managed-only application has no service to adopt, so
    // a service of the owner is not a choice.
    offered(detected) {
        return detected.filter(candidate => candidate.app === this.initial.app && !(managedOnly(this.initial.app) && candidate.unit));
    }
    instanceIndex(candidate) {
        if (!candidate) return 0;
        return this.instances.findIndex(instance => candidate.unit ? instance.unit === candidate.unit : candidateIdentity(instance) === candidateIdentity(candidate)) + 1;
    }
    rebuildInstanceChoices(detected) {
        const selected = this.instances[this.instance.selected - 1];
        // Selection listeners retain this array; refresh its contents without
        // selecting or adopting any newly discovered installation.
        this.instances.splice(0, this.instances.length, ...this.offered(detected));
        const syncing = this.syncing;
        this.syncing = true;
        this.instance.model = this.Gtk.StringList.new(['Choose an instance...', ...this.instances.map(candidateChoice)]);
        this.instance.selected = this.instanceIndex(selected);
        this.syncing = syncing;
        for (const button of this.choiceButtons) {
            button.visible = false;
            this.instanceChoices.remove(button);
        }
        this.choiceButtons = this.instances.map((candidate, index) => {
            const button = new this.Gtk.Button({hexpand: true});
            const identity = candidateChoice(candidate);
            button.set_child(installationChoiceLabel(this.Gtk, identity));
            button.update_property([this.Gtk.AccessibleProperty.LABEL], [identity]);
            button.connect('clicked', () => { this.syncing = true; this.instance.selected = 0; this.syncing = false; this.instance.selected = index + 1; this.settings.back(); });
            this.instanceChoices.append(button);
            return button;
        });
    }
    updateDiscovery(discovery) {
        const unit = this.draft.snapshot().binding?.unit;
        const previous = this.detected.find(candidate => candidate.app === this.initial.app && candidate.unit === unit);
        this.detected = discovery.applications ?? [];
        this.discoveryErrors = discovery.errors ?? [];
        this.rebuildInstanceChoices(this.detected);
        const current = this.detected.find(candidate => candidate.app === this.initial.app && candidate.unit === unit);
        if (unit && (!current || JSON.stringify(previous) !== JSON.stringify(current))) {
            this.installationEvidence = null;
            this.settings.invalidate();
        }
        this.settings.updateGPUInventory(discovery.gpuUUIDs ?? [], discovery.gpuInventoryStatus);
        this.modelAdvice = adviceOf(discovery);
        this.showModelSource();
    }
    connectAddress() {
        this.endpoint.connect('changed', () => {
            if (this.syncing) return;
            this.resetSelection(); this.endpointEdited = true; this.draft.endpoint(this.endpoint.text); this.reference.label = 'No file or folder selected';
            this.clearBinding(); this.clearModels();
            this.clearOwnedReference();
            this.installationEvidence = null; this.settings.invalidate(); this.changed(this.draft.snapshot());
        });
        const addressPicker = new this.Gtk.Button({label: 'Choose application address…'}); this.settings.selection.add(addressPicker);
        addressPicker.connect('clicked', () => { this.endpoint.grab_focus(); });
        // Setup does not adopt a running server of this application.
        if (managedOnly(this.initial.app)) { this.endpoint.visible = false; addressPicker.visible = false; }
    }
    buildModels() {
        this.modelGroup = this.modelParent ? new this.Adw.PreferencesGroup() : this.settings.selection;
        if (this.modelParent) {
            this.modelParent.append(this.modelGroup); this.modelGroup.add_css_class('setup-card');
            const modelSettings = new this.Gtk.Button({icon_name: 'emblem-system-symbolic', tooltip_text: 'Advanced application settings'});
            modelSettings.update_property([this.Gtk.AccessibleProperty.LABEL], [`Settings for ${applications.find(app => app.id === this.initial.app).label}`]);
            modelSettings.connect('clicked', () => this.openSettings?.(modelSettings));
            const subtitle = this.draft.needsModel ? null : new this.Gtk.Label({label: 'Models are selected in your workflows.', wrap: true, xalign: 0});
            subtitle?.add_css_class('dim-label'); subtitle?.add_css_class('setup-guidance');
            this.modelGroup.add(applicationHeader(this.Gtk, this.initial.app, applications.find(app => app.id === this.initial.app).label, modelSettings, subtitle));
        }
        this.modelStatus = new this.Gtk.Label({wrap: true, xalign: 0, selectable: true});
        if (this.draft.needsModel) this.modelGroup.add(this.modelStatus);
        this.model = null;
        if (this.draft.needsModel) {
            this.model = new this.Adw.ComboRow({title: 'Model', use_markup: false, model: this.Gtk.StringList.new([this.initial.model || 'Check an instance to list models']), selected: 0});
            // A preferences group draws its rows before its other children,
            // so the row gets its own list to stay below the card header.
            if (this.modelParent) {
                const list = new this.Gtk.ListBox({selection_mode: this.Gtk.SelectionMode.NONE}); list.add_css_class('boxed-list');
                list.append(this.model); this.modelGroup.add(list);
            } else this.modelGroup.add(this.model);
            // The architecture note warns, before any check, about a model
            // that the vLLM of this launch cannot load.
            this.architectureNote = new this.Gtk.Label({wrap: true, xalign: 0, visible: false});
            this.architectureNote.add_css_class('setup-guidance'); this.architectureNote.add_css_class('warning');
            this.modelGroup.add(this.architectureNote);
            // The compatible tokenizer shows only for a model folder that
            // has a tokenizer-compat folder. It is a vLLM choice.
            if (!managedOnly(this.initial.app)) {
                this.compatTokenizer = compatTokenizerField(this.Gtk);
                this.modelGroup.add(this.compatTokenizer.button); this.modelGroup.add(this.compatTokenizer.note);
            }
        }
        this.models = [];
        this.buildModelSource();
    }
    // buildModelSource says, in the model card, where to get another model.
    // Setup never downloads one. The section opens by itself while the
    // installation lists no model to choose.
    buildModelSource() {
        if (!this.modelParent || !modelSource(this.initial.app)) return;
        this.sourceText = new this.Gtk.Label({wrap: true, xalign: 0});
        this.sourceText.add_css_class('setup-guidance');
        this.sourceCommand = new this.Gtk.Label({wrap: true, xalign: 0, selectable: true});
        this.sourceCommand.add_css_class('monospace');
        this.sourceCommand.update_property([this.Gtk.AccessibleProperty.LABEL], ['Download command']);
        this.source = new this.Gtk.Box({orientation: this.Gtk.Orientation.VERTICAL, spacing: 8, visible: false});
        this.source.append(this.sourceText); this.source.append(this.sourceCommand);
        this.downloader = new ModelDownloader({command: this.command, reportError: this.reportError, folder: () => libraryFolder(this.modelAdvice),
            executable: () => this.draft.snapshot().binding?.owned?.executable, downloaded: (result, model) => this.showDownload(result, model)});
        this.source.append(this.downloader.root);
        this.sourceToggle = new this.Gtk.Button({label: 'Where to get a model', halign: this.Gtk.Align.START, margin_top: 12});
        this.sourceToggle.add_css_class('flat'); this.sourceToggle.add_css_class('setup-link');
        this.sourceToggle.connect('clicked', () => this.openModelSource(!this.source.visible));
        this.openModelSource(false);
        this.modelGroup.add(this.sourceToggle); this.modelGroup.add(this.source);
        this.showModelSource();
    }
    openModelSource(open) {
        this.source.visible = open;
        this.sourceToggle.update_state([this.Gtk.AccessibleState.EXPANDED], [open ? this.Gtk.AccessibleTristate.TRUE : this.Gtk.AccessibleTristate.FALSE]);
    }
    showModelSource() {
        if (!this.source) return;
        const {text, command} = modelSource(this.initial.app, this.modelAdvice);
        this.sourceText.label = text; this.sourceCommand.label = command;
    }
    // showLibrary shows the models of the models folder for a vLLM that
    // Supervisor starts, and reports whether this is one.
    showLibrary(library) {
        this.modelAdvice = withLibrary(this.modelAdvice, library.folder); this.showModelSource();
        const managed = Boolean(this.draft.snapshot().binding?.owned);
        if (managed && this.model) {
            // An executable that the user chose has no discovery
            // candidate of its own, and an earlier candidate can be of
            // a service: the draft and the listed models then stand in.
            const own = this.lastCandidate?.binding?.owned ? this.lastCandidate : null;
            const base = own ?? {binding: this.draft.snapshot().binding, models: this.lastCandidate ? [] : this.models};
            const shown = {...base, models: mergeLibraryModels(base.models ?? [], library.models)};
            if (own) this.lastCandidate = shown;
            this.chosenLibrary = library.folder;
            this.showModels(shown);
            this.changed(this.draft.snapshot());
        }
        return managed;
    }
    // useModelLibrary lists the model folders in the folder that the user
    // chose. Setup stores the folder, so a later discovery lists them too.
    async useModelLibrary(folder) {
        const executable = this.draft.snapshot().binding?.owned?.executable;
        this.sayLibrary(`Looking for models in ${folder}…`);
        try {
            const library = JSON.parse(await this.command(['/usr/bin/llm-setup', 'model-library'], JSON.stringify({version: 1, folder, ...(executable ? {executable} : {})})));
            this.sayLibrary(libraryStatus(library, this.showLibrary(library), this.initial.app));
        } catch (error) {
            this.sayLibrary('Setup could not read the models folder. Choose another folder.');
            this.reportError('Setup could not read the models folder. Choose another folder.', error);
        }
    }
    // relistLibrary lists the models folder of this session again after
    // Check again, because a check of one executable lists no folder. A
    // model that the user downloaded since then shows too.
    relistLibrary() {
        // useModelLibrary reports its own errors.
        if (this.chosenLibrary && this.draft.snapshot().binding?.owned) this.useModelLibrary(this.chosenLibrary).catch(() => {});
    }
    // sayLibrary shows the result of the models folder on the status line
    // of the settings page and, on the models step, in the model card.
    sayLibrary(text) {
        this.status.label = text;
        if (this.libraryNote) { this.libraryNote.label = text; this.libraryNote.visible = true; }
    }
    // addLibraryNote gives the model card of the models step its own line
    // for the result, because the status line is on the settings page.
    addLibraryNote() {
        if (!this.modelParent) return;
        this.libraryNote = new this.Gtk.Label({wrap: true, xalign: 0, visible: false});
        this.libraryNote.add_css_class('setup-guidance');
        this.modelGroup.add(this.libraryNote);
    }
    // showDownload lists the downloaded model and chooses it for a vLLM
    // that Supervisor starts. It returns the text for the download note.
    showDownload(result, model) {
        const managed = this.showLibrary(result);
        const index = this.models.findIndex(item => item.id === result.model);
        if (index < 0) return `Setup downloaded ${model} to ${result.model}, and found no config.json file in it. Thus setup cannot list it as a model.`;
        if (!managed) return `Setup downloaded ${model} to ${result.model}. This installation keeps the model of its service.`;
        this.model.selected = index + 1;
        return `Setup downloaded ${model} to ${result.model} and chose it. The model check runs before the first start.`;
    }
    // addSetUpLater gives the model card a way to leave this application for
    // later without going back to the first step.
    addSetUpLater() {
        if (!this.modelParent || !this.setUpLater) return;
        const label = applications.find(app => app.id === this.initial.app).label;
        const later = new this.Gtk.Button({label: `Set up ${label} later`, halign: this.Gtk.Align.START, margin_top: 12});
        later.add_css_class('flat'); later.add_css_class('setup-link');
        later.connect('clicked', () => this.setUpLater());
        this.modelGroup.add(later);
    }
    clearModels() {
        this.models = [];
        this.syncing = true;
        if (this.model) { this.model.model = this.Gtk.StringList.new(['Check an instance to list models']); this.model.selected = 0; }
        this.syncing = false;
        this.draft.edit({model: undefined});
        this.showArchitecture();
    }
    clearOwnedReference() {
        if (this.ownedFields.modelPath) this.ownedFields.modelPath.text = '';
    }
    selectOwnedReference(path, kind) {
        if (!this.ownedFields.modelPath) return;
        const expected = 'model-directory';
        this.ownedFields.modelPath.text = kind === expected ? path : '';
    }
    clearBinding() {
        this.syncing = true;
        for (const field of Object.values(this.bindingFields)) field.text = '';
        this.syncing = false;
        const binding = this.draft.snapshot().binding;
        const owned = binding?.owned ? {...binding.owned} : null;
        if (owned) delete owned.modelPath;
        this.draft.edit({binding: owned ? {instance: binding.instance, owned} : undefined});
    }
    connectModelPicker() {
        this.model?.connect('notify::selected', () => {
            if (this.syncing) return;
            const selected = this.models[this.model.selected - 1];
            if (!selected) return;
            const input = this.draft.snapshot();
            this.draft.edit({model: selected.id, binding: input.binding && !input.binding.owned ? {...input.binding, model: selected.id} : input.binding});
            this.syncing = true;
            if (this.bindingFields.model) this.bindingFields.model.text = selected.id;
            this.syncing = false;
            if (this.ownedFields.modelPath) this.ownedFields.modelPath.text = selected.id.startsWith('/') ? selected.id : '';
            this.showArchitecture();
            this.changed(this.draft.snapshot());
        });
    }
    showModels(candidate) {
        const chosen = this.draft.snapshot().model;
        this.models = candidate.models ?? [];
        // Existing vLLM services pin their launch model. Alternate
        // models require a separately validated launch, never a unit rewrite.
        if (candidate.recognized && this.initial.app === 'vllm' && candidate.binding?.model)
            this.models = this.models.filter(item => item.id === candidate.binding.model);
        const listed = id => this.models.findIndex(item => item.id === id) + 1;
        // An alias hides the model folder of a managed launch.
        const selection = listed(chosen) || listed(this.draft.snapshot().binding?.owned?.modelPath);
        const prompt = this.modelPrompt(candidate, chosen, selection);
        this.syncing = true;
        this.advisedExecutable = candidate.binding?.owned?.executable; this.adviceApplies = this.adviceIsCurrent();
        this.model.model = this.Gtk.StringList.new([prompt, ...this.modelLabels()]);
        this.model.selected = selection || (candidate.recognized && this.models.length === 1 && !chosen ? 1 : 0);
        this.syncing = false;
        if (candidate.recognized && !chosen && this.models.length === 1) this.chooseOnlyModel(candidate);
        if (this.source && !this.models.length) this.openModelSource(true);
        this.model.visible = !(candidate.recognized && candidate.configurationStatus === 'ready' && this.draft.snapshot().model);
        this.showArchitecture();
    }
    // chooseOnlyModel takes the one listed model. A vLLM that Supervisor
    // starts also needs the folder of the model for its launch.
    chooseOnlyModel(candidate) {
        const [only] = this.models;
        this.draft.edit({model: only.id});
        if (candidate.binding?.owned && this.ownedFields.modelPath && only.id.startsWith('/')) this.ownedFields.modelPath.text = only.id;
    }
    // showArchitecture shows the architecture warning of the chosen model:
    // the model of the draft, or the model folder of a managed launch.
    showArchitecture() {
        if (!this.architectureNote) return;
        const input = this.draft.snapshot();
        const chosen = input.model || input.binding?.owned?.modelPath;
        // The architecture of the model selects its tool call parser.
        // A served alias is not a listed model. Then use the model folder.
        const folder = this.models.find(item => item.id === input.binding?.owned?.modelPath);
        const architecture = (this.models.find(item => item.id === chosen) ?? folder)?.architecture;
        if (typeof architecture === 'string') this.serving?.offerTools(toolParserFor(architecture));
        // Discovery marks the model folders that have a compatible tokenizer.
        this.compatTokenizer?.offer(folder?.tokenizerCompat === true);
        const applies = this.adviceIsCurrent();
        if (this.models.length && applies !== this.adviceApplies) { this.adviceApplies = applies; this.relabelModels(); }
        const text = applies ? architectureWarning(this.models.find(item => item.id === chosen)) : '';
        this.architectureNote.label = text; this.architectureNote.visible = Boolean(text);
    }
    // The advice of discovery is about one vLLM. It does not apply while the
    // launch names another executable.
    adviceIsCurrent() { return this.draft.snapshot().binding?.owned?.executable === this.advisedExecutable; }
    modelLabels() { return this.models.map(item => (this.adviceApplies ? choiceLabel(item) : item.label || item.id)); }
    relabelModels() {
        const {selected} = this.model;
        this.syncing = true;
        this.model.model = this.Gtk.StringList.new([this.model.model.get_string(0), ...this.modelLabels()]); this.model.selected = selected;
        this.syncing = false;
    }
    modelPrompt(candidate, chosen, selection) {
        if (chosen && !selection) return `Saved model unavailable: ${chosen}`;
        if (this.models.length) return 'Choose a model...';
        if (candidate.binding?.owned) return 'Choose your models folder to list models';
        if (candidate.inventoryStatus === 'available') return 'No models reported by this application';
        if (candidate.inventoryStatus === 'unsupported') return 'Models could not be listed. Choose a model location.';
        return 'Check this installation to list models';
    }
    show(candidate) {
        this.lastCandidate = candidate;
        if (candidate.binding?.owned && this.draft.snapshot().referenceKind === 'application-directory') {
            this.draft.reference(candidate.reference, 'application'); this.selectExecutable(candidate.reference);
        }
        this.installationEvidence = candidate.recognized ? candidate : null;
        this.reconcileService(candidate);
        this.settings.candidate(candidate);
        const input = this.draft.snapshot();
        // A managed-only application has no service of the owner, so its
        // address and its launch are not overrides of an installation.
        const mismatch = !managedOnly(input.app) && ((this.endpointEdited && input.endpoint !== candidate.endpoint) ||
            [...this.bindingEdits].some(key => key !== 'model' && candidate.binding && input.binding?.[key] !== candidate.binding[key]));
        if (mismatch) this.settings.problem('An override does not match this installation.', new Error('Open Change installation… to correct the saved address or choose the intended installation; edit service settings in Advanced settings → Launch details. Then Check again. Your service has not been changed.'));
        this.syncing = true; this.health.text = this.draft.snapshot().binding?.healthURL ?? ''; this.health.editable = !this.draft.snapshot().binding?.owned; this.syncing = false;
        if (this.model) this.showModels(candidate);
        this.changed(this.draft.snapshot());
    }
    reconcileService(candidate) {
        const input = this.draft.snapshot();
        if (!candidate.recognized || !candidate.binding || candidate.unit !== input.binding?.unit || input.binding?.owned) return;
        const binding = {...input.binding};
        for (const key of ['unit', 'cgroup', 'healthURL', 'instance', 'launchFile']) {
            if (!this.bindingEdits.has(key)) binding[key] = candidate.binding[key];
        }
        const reference = input.referenceKind === 'configuration' && input.reference === candidate.unit ? undefined : input.reference;
        let endpoint = this.endpointEdited ? input.endpoint : candidate.endpoint;
        if (reference) endpoint = undefined;
        this.draft.edit({binding, endpoint, reference, referenceKind: reference ? input.referenceKind : undefined});
        this.reference.label = reference ?? 'No file or folder selected';
        this.syncing = true;
        this.endpoint.text = endpoint ?? '';
        for (const [key, field] of Object.entries(this.bindingFields)) field.text = binding[key] ?? '';
        this.syncing = false;
    }
    connectInputs() {
        watchInstanceSelection({beforeSelection: () => { this.bindingEdits.clear(); this.endpointEdited = false; }, isSyncing: () => this.syncing, instance: this.instance, instances: this.instances, draft: this.draft, endpoint: this.endpoint, reference: this.reference, clearBinding: () => this.clearBinding(), clearModels: () => this.clearModels(), show: (candidate) => this.show(candidate),
            getBindingFields: () => this.bindingFields, setSync: value => this.syncing = value, selectOwnedBinding: binding => {
                this.syncing = true;
                for (const [key, field] of Object.entries(this.ownedFields)) {
                    if (typeof field === 'function') continue;
                    let value = '';
                    if (key === 'instance') value = binding.instance ?? '';
                    else if (llamaKeys.includes(key)) value = binding.owned.llama?.[key] ?? '';
                    else if (key !== 'model') value = binding.owned[key] ?? '';
                    field.text = String(value);
                }
                this.syncing = false;
                // The candidate carries the serving defaults the probe seeded
                // for a new managed launch; adopt them before the field
                // rebuild of selectLaunch, which would drop them.
                this.serving?.sync(binding.owned?.serving);
                this.ownedFields.selectLaunch();
            },
            setProbeGuidance: guidance => this.probeGuidance = guidance, clearOwnedReference: () => this.clearOwnedReference(), selectOwnedReference: (path, kind) => this.selectOwnedReference(path, kind)});
        this.refresh = addRefreshButton({Gtk: this.Gtk, group: {add: child => this.settings.pages.get('configuration').append(child)}, draft: this.draft, status: this.status, command: this.command, show: (candidate) => { this.show(candidate); this.relistLibrary(); }, reportError: this.reportError, guidance: () => this.probeGuidance, checking: busy => this.settings.checking(busy), inspectService: async input => {
            const discovery = JSON.parse(await this.command(['/usr/bin/llm-setup', 'discover']));
            if (this.discovered) this.discovered(discovery);
            else this.updateDiscovery(discovery);
            return discovery.applications?.find(candidate => candidate.app === input.app && candidate.unit === input.binding.unit) ?? null;
        }});
        addFilePickers({Gtk: this.Gtk, window: this.window, group: this.settings.selection, advancedGroup: this.settings.selection, draft: this.draft, reference: this.reference, endpoint: this.endpoint, status: this.status, changed: this.changed, clearBinding: () => this.clearBinding(), clearModels: () => this.clearModels(), clearOwnedReference: () => this.clearOwnedReference(), setSync: value => this.syncing = value, selectedReference: (path, kind) => this.selectOwnedReference(path, kind), selectedExecutable: path => this.selectExecutable(path), modelGroup: this.modelParent ? this.modelGroup : null, selectionChanged: () => this.resetSelection(), chooseLibrary: folder => this.useModelLibrary(folder), sayLibrary: text => this.sayLibrary(text)});
        this.addLibraryNote();
        this.addSetUpLater();
        if (this.draft.needsModel) this.ownedFields = addOwnedEditor({Adw: this.Adw, Gtk: this.Gtk, group: this.details, draftGroup: this.group, draft: this.draft, initial: this.initial, checkLimits: input => { this.check(input); }, command: this.command, bind: this.bind, changed: value => { this.showArchitecture(); this.changed(value); }, taken: this.taken, status: this.status, isSyncing: () => this.syncing, edited: changedSource => {
            if (changedSource && this.serving) this.serving.toolCallParser.active = false;
            this.installationEvidence = null; this.settings.invalidate();
        }, reportError: this.reportError, parent: this.parent, removed: this.removed, compatTokenizer: this.compatTokenizer});
        if (!managedOnly(this.initial.app)) this.bindingFields = addBindingEditor({Adw: this.Adw, Gtk: this.Gtk, group: this.details, draftGroup: this.group, draft: this.draft, initial: this.initial, checkLimits: input => { this.check(input); }, status: this.status, parent: this.parent, removed: this.removed, bind: this.bind, command: this.command, changed: this.changed, taken: this.taken, reportError: this.reportError, isSyncing: () => this.syncing, edited: key => {
                this.bindingEdits.add(key); this.installationEvidence = null; this.settings.invalidate();
                this.syncing = true; this.health.text = this.draft.snapshot().binding?.healthURL ?? ''; this.syncing = false;
                this.settings.showIdentity({...this.draft.snapshot(), ...this.draft.snapshot().binding});
            }});
    }
    buildResources() {
        this.capacity = new this.Adw.EntryRow({title: 'Measured VRAM requirement (MiB; optional)', text: ''});
        this.settings.resources.add(this.capacity);
        this.capacity.connect('changed', () => {
            if (this.syncing) return;
            this.overrides.requiredMiB = this.capacity.text.trim() === '' ? undefined : Number(this.capacity.text);
            this.draft.edit({requiredMiB: this.overrides.requiredMiB ?? 0}); this.changed(this.draft.snapshot());
        });
        this.retain = wrappedCheckButton(this.Gtk, 'Keep this workload running at login if already active', {});
        this.settings.resources.add(this.retain);
        this.retain.connect('toggled', () => {
            if (this.syncing) return;
            this.overrides.bootPolicy = this.retain.active ? 'retain' : 'stop-to-idle'; this.draft.edit({bootPolicy: this.overrides.bootPolicy}); this.changed(this.draft.snapshot());
        });
        this.limits = new UnitLimitsForm({Adw: this.Adw, Gtk: this.Gtk, page: this.settings.pages.get('resources'), initial: this.initial.binding?.owned?.limits, changed: () => this.changed(this.draft.snapshot())});
        // The serving options are vLLM options.
        this.serving = managedOnly(this.initial.app) ? null : new ServingOptionsForm({Adw: this.Adw, Gtk: this.Gtk, page: this.settings.pages.get('launch'), initial: this.initial.binding?.owned?.serving, changed: () => this.changed(this.draft.snapshot())});
    }
    // check refuses the values of the forms that the backend refuses.
    check(input) {
        checkFormLimits(this.limits, input);
        checkFormServing(this.serving, input);
        checkOwnedNumbers(input);
    }
    addActions() {
        const save = new this.Gtk.Button({label: 'Save selections for later'}); this.details.add(save); save.connect('clicked', () => this.saveSelections());
        this.finish = new this.Gtk.Button({label: 'Use installation', visible: false}); this.group.append(this.finish);
        // Advanced checks reuse the safeguarded preparation path; the wizard owns activation.
        this.finish.connect('clicked', async () => {
            const input = this.draft.snapshot();
            const appLabel = applications.find(app => app.id === input.app).label;
            const proposed = profileIDFromModel(input.app, input.model);
            if (input.id.startsWith('draft-') && proposed && !this.taken().includes(proposed)) input.id = proposed;
            if (input.model && input.label === appLabel) input.label = `${appLabel} - ${input.model}`;
            const generation = this.draft.generation;
            this.finish.sensitive = false; this.settings.checking(true);
            try {
                this.check(input);
                const action = input.binding?.owned ? 'render-owned' : 'prepare';
                const result = JSON.parse(await this.command(['/usr/bin/llm-setup', action], JSON.stringify({draft: input})));
                if (generation !== this.draft.generation) return;
                await this.bind(result.profile, () => generation === this.draft.generation, true);
                if (generation !== this.draft.generation) return;
                this.draft.cancel(); this.parent.remove(this.group); this.removed(true);
            } catch (error) {
                if (generation === this.draft.generation) this.reportError(error instanceof PlainLimitError ? error.message : 'Setup could not finish. Check the installation or Advanced settings, then retry.', error);
            } finally { this.finish.sensitive = true; this.settings.checking(false); }
        });
        const remove = new this.Gtk.Button({label: 'Remove this application'}); this.details.add(remove);
        remove.connect('clicked', () => { this.draft.cancel(); this.parent.remove(this.group); if (this.modelParent) { this.modelParent.remove(this.modelGroup); } this.removed(); });
        this.parent.append(this.group);
    }
    initialDiscovery() {
        const recognized = this.instances.filter(candidate => candidate.recognized);
        if (!this.initial.binding?.unit && !this.initial.endpoint && !this.initial.reference && recognized.length === 1) {
            this.instance.selected = this.instances.indexOf(recognized[0]) + 1;
            this.instance.visible = false;
        } else if (this.initial.binding?.unit) {
            const selected = this.instances.find(candidate => candidate.unit === this.initial.binding.unit);
            if (selected) { this.syncing = true; this.instance.selected = this.instances.indexOf(selected) + 1; this.syncing = false; this.show(selected); }
            else this.show({app: this.initial.app, label: this.initial.label, unit: this.initial.binding.unit, endpoint: this.initial.endpoint, recognized: false, configurationStatus: 'unverified', instanceStatus: 'candidate'});
        } else if (this.initial.binding?.owned?.executable) {
            this.showManaged(this.initial.binding.owned.executable);
        } else if (!recognized.length && this.instances.length) {
            const selected = this.instances.find(candidate => candidate.unit || candidate.installed) ?? this.instances[0];
            this.instance.selected = this.instances.indexOf(selected) + 1;
        } else if (!this.instances.length) {
            this.settings.problem('Installation not detected', new Error(`${applications.find(app => app.id === this.initial.app).label} wasn’t detected. Install it first, or choose its location. Supported detection uses recognized user services; custom launch wrappers need Advanced settings.`));
        }
    }
    // showManaged shows the installation of a managed launch that setup knows
    // from its workload or a saved selection. It keeps every launch setting.
    showManaged(executable) {
        const found = this.instances.find(candidate => candidate.binding?.owned?.executable === executable);
        if (!found) {
            this.settings.showIdentity({sourceKind: 'owned', reference: executable});
            this.settings.problem('The installation of this workload was not detected. Check that its executable still exists, or choose another installation.', new Error(`Setup did not detect ${executable}.`));
            return;
        }
        this.syncing = true; this.instance.selected = this.instances.indexOf(found) + 1; this.syncing = false;
        this.lastCandidate = found;
        this.settings.candidate(found);
        if (this.model) this.showModels(found);
    }
    view() {
        return {
            latestCandidate: () => this.lastCandidate,
            updateDiscovery: discovery => this.updateDiscovery(discovery),
            app: this.initial.app, id: this.initial.id, originalModel: this.initial.model ?? this.initial.binding?.owned?.modelPath, group: this.group, modelGroup: this.modelGroup, mainPage: this.settings.pages.get('main'), finish: this.finish,
            showSettings: profile => {
                this.syncing = true;
                const required = Object.hasOwn(this.overrides, 'requiredMiB') ? this.overrides.requiredMiB : profile?.requiredMiB;
                if (!Number.isNaN(required)) this.capacity.text = String(required ?? '');
                this.retain.active = (this.overrides.bootPolicy ?? profile?.bootPolicy) === 'retain'; this.syncing = false;
                this.health.editable = !this.draft.snapshot().binding?.owned;
                if (!this.health.editable && profile?.healthURL) { this.syncing = true; this.health.text = profile.healthURL; this.syncing = false; }
                this.group.visible = true; this.settings.history = []; this.settings.show(); this.settings.change.grab_focus();
            },
            settingsAction: () => {
                if (this.settings.page === 'configuration') return this.refresh.emit('clicked');
                if (['selection', 'resources', 'launch'].includes(this.settings.page)) return this.settings.back();
                return this.finish.emit('clicked');
            },
            settingsBack: () => this.settings.back(),
            settingsOverrides: () => this.overrides,
            setHostUsage: usage => this.limits.setUsage(usage), checkLimits: () => this.check(this.draft.snapshot()),
            showProblem: this.reportError,
            cancel: () => this.draft.cancel(),
            stopDownload: () => this.downloader?.cancel(),
            checking: () => this.settings.busy,
            needsModelDecision: () => this.draft.needsModel && (this.models.length > 1 || !(this.draft.snapshot().model || this.draft.snapshot().binding?.owned?.modelPath)),
            prepare: () => this.prepare(),
        };
    }
    resetSelection() { this.syncing = true; this.instance.selected = 0; this.syncing = false; this.installationEvidence = null; this.bindingEdits.clear(); this.settings.invalidate(); }
    selectExecutable(path) {
        this.installationEvidence = null;
        this.ownedFields.executable.text = path;
        this.ownedFields.selectLaunch();
        this.reference.label = path;
        this.status.label = 'Executable selected. Choose an existing model, then Continue to validate and preview a Supervisor-managed launch. Nothing starts during preview.';
    }
    modelInput(input, selectedModel) {
        const value = {...input, model: selectedModel, binding: input.binding && !input.binding.owned ? {...input.binding, model: selectedModel} : input.binding};
        const changedModel = selectedModel !== (this.initial.model ?? this.initial.binding?.owned?.modelPath);
        const proposed = profileIDFromModel(input.app, selectedModel);
        if (proposed && (input.id.startsWith('draft-') || changedModel)) value.id = proposed;
        const appLabel = applications.find(app => app.id === input.app).label;
        if (selectedModel && (input.label === appLabel || changedModel)) value.label = `${appLabel} - ${this.models.find(item => item.id === selectedModel)?.label || selectedModel}`;
        return value;
    }
    async prepare() {
        if (this.settings.busy) throw new Error('Wait for the installation check to finish before continuing.');
        const input = this.draft.snapshot();
        const generation = this.draft.generation;
        const selectedModel = this.draft.needsModel ? input.model || input.binding?.owned?.modelPath || '' : '';
        if (this.draft.needsModel && !selectedModel) throw new Error(modelMissing);
        this.check(input);
        const value = this.modelInput(input, selectedModel);
        const result = JSON.parse(await this.command(['/usr/bin/llm-setup', input.binding?.owned ? 'render-owned' : 'prepare'], JSON.stringify({draft: value})));
        if (generation !== this.draft.generation) throw new Error('Application changed while checking it. Continue again.');
        return {profile: result.profile, current: () => generation === this.draft.generation};
    }
}


