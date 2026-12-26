// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Adw from 'gi://Adw?version=1';
// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Gtk from 'gi://Gtk?version=4.0';
// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Gio from 'gi://Gio';
// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import GLib from 'gi://GLib';
import {applicationHeader, roundedCard} from './presentation.mjs';
import {createShell, createSettings, createApplicationCards, createFooter} from './setup-layout.mjs';
import {ReviewedConfiguration, draftsVersion, hasLimits, lowestCatalogVersion} from './review.mjs';
import {createProfileEditor} from './profile-ui.mjs';
import {addDraftEditor, modelMissing} from './discovery-ui.mjs';
import {applications, candidateDiagnostics, recordFingerprint} from './onboarding.mjs';
import {labelledLimitCheck, limitSummary, refuseAdoptedLimits} from './limits-ui.mjs';
import {servingSummary, servingSummaries} from './serving-ui.mjs';
import {hostRequest} from './host-protection.mjs';
import {createHostProtection} from './host-page.mjs';
import {FinishChecks, blockedWorkloads} from './finish-checks.mjs';
import {Progress, joinLabels} from './progress.mjs';
import {adviceOf} from './model-source.mjs';
import {cancelModelChecks, clearSummaryStatus, dropModelStatus, loadModelStatus, modelStatusLine, refreshModelStatus, showModelStatus} from './model-status.mjs';

// The caller supplies transport; fixture callers never invoke the production subprocess.
// sandboxHelper installs and loads the packaged AppArmor profile as root.
export const sandboxHelper = '/usr/libexec/llm-workload-supervisor/allow-sandbox';

const sandboxMessages = {
    'needs-permission': {title: 'Allow the vLLM sandbox', action: 'Allow the vLLM sandbox',
        body: 'This computer limits the user namespaces that the vLLM sandbox needs. Allowing it loads a small AppArmor profile that lets the systemd user manager create them. The profile applies to every account on this computer. Your administrator password is required.'},
    'needs-restart': {title: 'Turn on the vLLM sandbox', action: 'Turn on the sandbox',
        body: 'The sandbox permission is loaded, but your user services started before it. Setup restarts the user service manager. Running services keep running.'},
    unknown: {title: 'The vLLM sandbox was not checked', action: 'Check again',
        body: 'Setup could not check that vLLM can start in its sandbox. You can finish setup now. If vLLM fails to start, check again here.'},
};

function usesSandbox(items) { return items.some(profile => profile.nativeModel?.owned?.artifactSandbox === true); }
function sandboxBlocks(check) { return ['needs-permission', 'needs-restart'].includes(check?.status); }

// prepareEditor records which editor refused, so the error can name its
// application.
async function prepareEditor(editor) {
    try { return await editor.prepare(); } catch (error) {
        if (error instanceof Error && !error.editor) error.editor = editor;
        throw error;
    }
}

// prepareEditors checks the editors at the same time: each check runs its own
// llm-setup process. The first refusal in editor order is reported, as before.
async function prepareEditors(editors) {
    const settled = await Promise.allSettled(editors.map(prepareEditor));
    const refused = settled.find(outcome => outcome.status === 'rejected');
    if (refused) throw refused.reason;
    return settled.map((outcome, index) => ({editor: editors[index], result: outcome.value}));
}

export function createSetupWindow(options) { const ui = new SetupWindow(options); void ui.start(); return ui; }

class SetupWindow {
    constructor({app, command}) {
        this.app = app; this.command = command;
        this.step = 0;
        this.ready = false;
        this.closed = false;
        this.discovered = [];
        this.discoveryErrors = [];
        this.draftRevision = '';
        this.drafts = [];
        this.draftGeneration = 0;
        this.draftEditors = [];
        this.request = null;
        this.pending = false;
        this.units = [];
        this.valid = false;
        this.profiles = [];
        this.profileApps = new Map();
        this.profileRows = new Map();
        this.reviewed = new ReviewedConfiguration();
        this.editedLabels = new WeakMap();
        this.applicationCards = new Map();
        this.suspendedApplications = new Map();
        for (const name of ['field', 'invalidate', 'preparedStillCurrent', 'preparedProfile',
            'continueSetup', 'saveDraftSelections', 'postponeSetup', 'goBack', 'activateConfiguration', 'closeRequested', 'allowSandbox', 'checkSandbox'])
            this[name] = this[name].bind(this);
        createShell(this); createSettings(this); createApplicationCards(this); createFooter(this); createHostProtection(this);
        this.finishChecks = new FinishChecks(this); this.donePage.append(this.finishChecks.root);
        this.work = new Progress(this);
        this.unchanged = false;
        this.review.connect('clicked', () => {
            if (this.hostPage) return this.closeHostProtection();
            const editor = this.applicationSettings?.editor;
            if (!editor || (['main', 'advanced'].includes(this.applicationSettings.page) && (editor.needsModelDecision() || this.drafts.some(draft => draft.id !== editor.id)))) return this.continueSetup();
            return editor.settingsAction();
        });
        this.apply.connect('clicked', this.activateConfiguration);
        this.sandboxCard.action.connect('clicked', () => this.sandbox?.status === 'unknown' ? this.checkSandbox() : this.allowSandbox());
        this.window.connect('close-request', this.closeRequested);
    }

    start() {
        this.window.present(); this.initialized = this.initialize();
        return this.initialized;
    }

    renderSummary(items) {
        for (const card of this.summaryCards) this.summary.remove(card);
        this.summaryCards.length = 0; clearSummaryStatus(this);
        for (const profile of items) {
            const appID = this.runtimeOf(profile);
            const card = roundedCard(Gtk); card.add_css_class('setup-summary-card');
            if (appID) card.append(applicationHeader(Gtk, appID, profile.label || profile.id));
            else card.append(new Gtk.Label({label: profile.label || profile.id, wrap: true, xalign: 0}));
            card.append(modelStatusLine(this, profile, appID));
            const servingLine = servingSummary(profile);
            if (servingLine) { const label = new Gtk.Label({label: servingLine, wrap: true, xalign: 0}); label.add_css_class('dim-label'); card.append(label); }
            this.summary.append(card); this.summaryCards.push(card);
        }
        if (!items.length) { const label = new Gtk.Label({label: 'No workloads selected. Supervisor configuration will be updated.', wrap: true, xalign: 0}); this.summary.append(label); this.summaryCards.push(label); }
    }

    addProfile(profile, resetReview = true) {
        if (resetReview) this.invalidate();
        const current = {...profile};
        if (this.editedLabels.has(profile)) this.editedLabels.set(current, this.editedLabels.get(profile));
        this.profiles.push(current);
        const removalOnly = ['ollama', 'llama.cpp'].includes(current.nativeModel?.runtime);
        const parent = this.profileContainer(current);
        const group = createProfileEditor({current, Adw, Gtk, GLib, units: this.units, field: this.field, invalidate: this.invalidate,
            applicationRuntime: this.profileApps.get(current.id), removalOnly,
            onLabelEdit: label => this.editedLabels.set(current, label),
            onRemove: group => {
                this.profiles.splice(this.profiles.indexOf(current), 1);
                parent.remove(group);
                this.profileRows.delete(current);
                this.invalidate();
            },
            onEdit: draft => { const editor = this.appendDraft(draft, current, true); if (this.applicationSettings && editor) this.openApplicationSettings(editor, this.applicationSettings.origin); }});
        parent.append(group); this.profileRows.set(current, group); return current;
    }

    profileContainer(profile) {
        return ['ollama', 'llama.cpp'].includes(profile.nativeModel?.runtime) ? this.draftRows : this.rows;
    }

    setStep(next) {
        if (next !== 0 && this.applicationSettings) this.closeApplicationSettings(false);
        this.reportError.clear();
        this.step = next;
        this.box.spacing = this.step === 2 ? 10 : 14;
        this.heading.label = ['Choose your applications', 'Choose models', 'Ready to finish'][this.step];
        this.introduction.label = ['Use applications already installed on this computer.', 'The selected model appears as a workload in GPU Control.', 'Supervisor will switch between these workloads.'][this.step];
        this.applicationPage.visible = this.step === 0; this.modelPage.visible = this.step === 1; this.finishPage.visible = this.step === 2;
        this.draftRows.visible = this.step === 0;
        this.setupSettings.visible = this.step === 0; this.back.visible = this.step > 0; this.later.visible = this.step === 0; this.status.visible = this.step === 2 || this.pending; this.apply.visible = this.step === 2; this.review.visible = this.step !== 2;
        this.review.label = 'Continue'; this.review.sensitive = Boolean(this.request);
        (this.step > 0 ? this.back : this.findApplication).grab_focus();
        this.scroll.get_vadjustment().value = 0;
    }

    openApplicationSettings(editor, origin) {
        this.invalidate();
        if (!this.applicationSettings) this.applicationSettings = {step: this.step, origin, scroll: this.scroll.get_vadjustment().value};
        this.setStep(0);
        this.applicationSettings.editor = editor;
        this.heading.label = applications.find(app => app.id === editor.app).label;
        this.heading.visible = false; this.settingsBack.visible = true; this.back.visible = false;
        this.settingsTitle.visible = true; this.headerBar.set_title_widget(this.settingsTitle);
        this.introduction.visible = false;
        this.applicationGroup.visible = false; this.findApplication.visible = false; this.settings.visible = false;
        this.setupSettings.visible = false; this.back.visible = false;
        this.saveDrafts.visible = false; this.later.visible = false;
        for (const draftEditor of this.draftEditors) draftEditor.group.visible = draftEditor === editor;
        editor.showSettings(editor.replacing); showModelStatus(this, editor); this.settingsBack.grab_focus();
    }

    closeApplicationSettings(restoreFocus = true) {
        const saved = this.applicationSettings;
        if (!saved) return;
        this.applicationSettings = null;
        this.saveDrafts.visible = false; this.introduction.visible = true; this.heading.visible = true; this.settingsBack.visible = false; this.settingsTitle.visible = false; this.headerBar.set_title_widget(null);
        for (const editor of this.draftEditors) editor.group.visible = false;
        this.applicationGroup.visible = true; this.findApplication.visible = true;
        this.setStep(saved.step);
        GLib.idle_add(GLib.PRIORITY_DEFAULT_IDLE, () => {
            if (this.closed) return GLib.SOURCE_REMOVE;
            if (restoreFocus) saved.origin.grab_focus();
            this.scroll.get_vadjustment().value = saved.scroll;
            return GLib.SOURCE_REMOVE;
        });
    }

    navigateApplicationSettings(editor, {title, page, ready, busy}) {
        if (!editor || !this.applicationSettings || this.applicationSettings.editor !== editor) return;
        const previous = this.applicationSettings.page;
        this.applicationSettings.scrolls ??= new Map();
        if (previous !== page) this.applicationSettings.scrolls.set(previous, this.scroll.get_vadjustment().value);
        this.applicationSettings.page = page;
        this.heading.label = title; this.settingsTitle.label = title; refreshModelStatus(this);
        this.review.label = {main: 'Use installation', configuration: 'Check again', advanced: 'Review changes'}[page] ?? 'Done';
        this.review.sensitive = !busy && (page === 'main' ? ready : true);
        this.status.visible = false;
        if (previous !== page) {
            this.scroll.get_vadjustment().value = this.applicationSettings.scrolls.get(page) ?? 0;
            this.settingsBack.grab_focus();
        }
    }

    selectApplication(choice) {
        const suspended = this.suspendedApplications.get(choice.id);
        if (suspended) {
            for (const {profile, row} of suspended.profiles) {
                this.profiles.push(profile); this.rows.append(row); this.profileRows.set(profile, row);
            }
            this.drafts.push(...suspended.drafts);
            for (const editor of suspended.editors) editor.modelGroup.visible = true;
            this.suspendedApplications.delete(choice.id); this.draftGeneration++; this.saveDrafts.sensitive = !this.pending;
            if (suspended.profiles.length || suspended.drafts.length) return;
        }
        if (this.drafts.some(draft => draft.app === choice.id) || this.profiles.some(profile => this.runtimeOf(profile) === choice.id)) return;
        this.appendDraft({id: `draft-${GLib.uuid_string_random()}`, label: choice.label, app: choice.id});
        this.draftGeneration++; this.saveDrafts.sensitive = true;
    }

    // setUpLater unticks an application from the models step. With no model
    // left to choose, setup returns to the applications.
    setUpLater(app) {
        const label = applications.find(item => item.id === app).label;
        this.applicationCards.get(app).select.active = false;
        if (!this.drafts.length) this.setStep(0);
        this.status.label = `${label} is left for later. Select Use ${label} when you want to set it up.`; this.status.visible = true;
    }

    appendDraft(initial, replacing = null, reveal = false) {
        if (this.drafts.some(draft => draft.id === initial.id)) { this.status.label = 'This workload already has an open selection. Finish or remove that selection first.'; return this.draftEditors.find(editor => editor.id === initial.id); }
        this.drafts.push(initial);
        let editor;
        editor = addDraftEditor({Adw, Gtk, Gio, window: this.window, parent: this.draftRows, initial, detected: this.discovered, discovered: discovery => this.updateDiscovery(discovery), gpuUUIDs: this.gpuUUIDs, gpuInventoryStatus: this.gpuInventoryStatus, discoveryErrors: this.discoveryErrors, modelAdvice: this.modelAdvice, command: this.command, modelParent: this.modelPage, reportProblem: this.reportError, navigateSettings: state => this.navigateApplicationSettings(editor, state), saveSelections: () => this.saveDraftSelections(), openSettings: origin => this.openApplicationSettings(editor, origin), setUpLater: () => this.setUpLater(initial.app),
            bind: async (profile, current, finish = false) => {
                replacing ??= this.profiles.find(existing => existing.id === initial.id) ?? null;
                if (replacing && !this.profiles.includes(replacing)) throw new Error('The original workload was removed. Reopen Manage workloads before editing it.');
                const preserveSettings = () => this.refuseAdoptedSourceLimits(replacing ? {...replacing, ...profile, id: replacing.id, requiredMiB: replacing.requiredMiB, bootPolicy: replacing.bootPolicy, ...editor.settingsOverrides()} : {...profile, ...editor.settingsOverrides()}, replacing);
                if (this.profiles.some(existing => existing !== replacing && (existing.id === profile.id || (profile.unit && existing.unit === profile.unit && existing.nativeModel?.model === profile.nativeModel?.model)))) throw new Error('This installation and model is already configured.');
                const candidate = JSON.stringify(this.requestFor([...this.profiles.filter(existing => existing !== replacing), preserveSettings()]));
                await this.command(['/usr/bin/llm-setup', 'verify-bindings'], candidate);
                if (replacing && !this.profiles.includes(replacing)) throw new Error('The original workload changed during preview. Reopen Manage workloads.');
                if (!current()) return;
                const prepared = preserveSettings();
                const commit = () => {
                    if (replacing) {
                        this.profiles.splice(this.profiles.indexOf(replacing), 1);
                        this.profileContainer(replacing).remove(this.profileRows.get(replacing)); this.profileRows.delete(replacing);
                    }
                    this.profileApps.set(prepared.id, initial.app);
                    this.addProfile(prepared, !finish);
                };
                if (finish) {
                    if (this.drafts.some(draft => draft.id !== initial.id)) throw new Error('Other included applications still need a check. Return to setup and Continue to check every selected installation.');
                    const items = [...this.profiles.filter(existing => existing !== replacing), prepared];
                    if (!await this.reviewConfiguration({items, current, commit}))
                        throw new Error('The configuration needs another check before confirmation. Your draft is kept.');
                    await this.showFinish(items);
                } else {
                    commit();
                    this.status.label = 'Application checked. Finish setup to confirm the changes.';
                }
            },
            changed: value => {
                if (this.drafts.find(item => item.id === initial.id)?.label !== value.label) this.editedLabels.delete(editor?.replacing ?? replacing);
                this.invalidate(); this.drafts = this.drafts.map(item => item.id === initial.id ? value : item); this.draftGeneration++; this.saveDrafts.sensitive = !this.pending;
            },
            removed: (finished = false) => { editor.stopDownload(); if (!finished) { this.invalidate(); if (this.applicationSettings?.editor === editor) this.closeApplicationSettings(); } editor.group.visible = false; editor.modelGroup.visible = false; this.drafts = this.drafts.filter(item => item.id !== initial.id); this.draftEditors = this.draftEditors.filter(item => item !== editor); dropModelStatus(this, editor); this.draftGeneration++; this.saveDrafts.sensitive = !this.pending; },
            taken: () => this.profiles.map(profile => profile.id)});
        editor.group.visible = reveal; editor.replacing = replacing; this.draftEditors.push(editor);
        editor.setHostUsage(this.hostProtection.usage);
        return editor;
    }

    appendUnsupportedDraft(draft) {
        this.drafts.push(draft);
        const group = new Adw.PreferencesGroup({title: draft.label, description: `${draft.app} is no longer supported. Remove this selection, then save.`});
        const remove = new Gtk.Button({label: `Remove saved selection: ${draft.label}`});
        group.add(remove); this.draftRows.append(group);
        remove.connect('clicked', () => {
            this.invalidate(); this.draftRows.remove(group);
            this.drafts = this.drafts.filter(item => item !== draft);
            this.draftGeneration++; this.saveDrafts.sensitive = !this.pending;
        });
    }

    cancelEditors() {
        for (const editor of this.draftEditors) editor.cancel();
    }

    // stopDownloads stops each model download before the window closes. A
    // download that setup started does not outlive setup.
    stopDownloads() {
        for (const editor of this.draftEditors) editor.stopDownload();
    }

    async reviewConfiguration({items, current, commit}) {
        if (!this.request) return;
        this.invalidate(); this.review.sensitive = false;
        try {
            const candidate = this.reviewed.begin(this.serialize(items));
            if (!this.pending) {
                const snapshot = JSON.parse(candidate.request);
                // Keep probes sequential so a failed fingerprint stops the review immediately.
                const external = snapshot.catalog.profiles.filter(p => p.nativeModel && !p.nativeModel.owned);
                if (external.length) {
                    await external.reduce(async (previous, profile) => {
                        await previous;
                        this.work.show(`Reading the launch file of ${profile.label || profile.id}…`);
                        const result = JSON.parse(await this.command(['/usr/bin/llm-setup', 'fingerprint'], JSON.stringify({binding: profile.nativeModel})));
                        recordFingerprint(profile.nativeModel, result);
                    }, Promise.resolve());
                }
                candidate.request = JSON.stringify(snapshot);
            }
            this.work.show('Checking the configuration…');
            const preview = JSON.parse(await this.command(['/usr/bin/llm-setup', 'validate'], candidate.request));
            this.hostProtection.setStep(preview.hostCap);
            if (!this.pending) {
                this.work.show('Checking that each workload matches its service…');
                await this.command(['/usr/bin/llm-setup', 'verify-bindings'], candidate.request);
            }
            if (!current() || !this.reviewed.accept(candidate)) {
                this.status.label = 'Configuration changed during review. Review the updated configuration.';
                return;
            }
            commit();
            this.changes.label = [preview.changes.join('\n'), ...servingSummaries(JSON.parse(candidate.request).catalog?.profiles ?? [])].filter(Boolean).join('\n');
            const removedProfiles = (this.request.catalog.profiles ?? []).filter(original => !items.some(profile => profile.id === original.id));
            const removal = removedProfiles.length ? ` Remove ${removedProfiles.map(profile => profile.label || profile.id).join(', ')} from Supervisor? Their applications and files are preserved.` : '';
            this.status.label = `Finish setup allows Supervisor to start and stop these workloads. Finish active jobs before continuing.${removal}`;
            if (!this.pending && preview.unchanged === true) this.markUnchanged();
            this.valid = true; return true;
        } catch (error) {
            this.reportError(limitSummary(error) ?? 'Review failed. Correct the fields above or reopen Manage workloads to refresh, then review again.', error);
            this.invalidate(); return false;
        }
        finally { this.work.done(); this.review.sensitive = true; }
    }

    preparedStillCurrent({editor, result}) {
        return result.current() && (!editor.replacing || this.profiles.includes(editor.replacing));
    }

    preparedProfile({editor, result}) {
        const {profile} = result;
        const previous = editor.replacing;
        if (previous) {
            const updated = {...previous, ...profile, label: this.editedLabels.get(previous) ?? (profile.nativeModel?.model === editor.originalModel ? profile.label : previous.label), id: previous.id, requiredMiB: previous.requiredMiB, bootPolicy: previous.bootPolicy, ...editor.settingsOverrides()};
            if (this.editedLabels.has(previous)) this.editedLabels.set(updated, this.editedLabels.get(previous));
            return this.refuseAdoptedSourceLimits(updated, previous);
        }
        return this.refuseAdoptedSourceLimits({...profile, ...editor.settingsOverrides()}, null);
    }

    // refuseAdoptedSourceLimits refuses limits on an adopted source unit.
    // The render already carries the limits of the Resource checks page.
    refuseAdoptedSourceLimits(profile, previous) {
        return refuseAdoptedLimits(profile, Boolean(previous && !previous.nativeModel?.owned));
    }

    async continueSetup() {
        if (this.drafts.some(draft => !applications.some(app => app.id === draft.app))) {
            this.status.label = 'Remove unsupported saved selections, then save before continuing.'; this.status.visible = true; return;
        }
        if (!this.request || this.closed) return;
        this.closeApplicationSettings(false);
        const editors = this.draftEditors.filter(editor => this.drafts.some(draft => draft.id === editor.id));
        if (editors.some(editor => editor.checking())) { this.status.label = 'Wait for the installation check to finish before continuing.'; this.status.visible = true; return; }
        if (this.step === 0 && editors.some(editor => editor.needsModelDecision())) { this.setStep(1); return; }
        this.reportError.clear();
        this.review.sensitive = false;
        const generation = this.draftGeneration;
        try {
            // With nothing to check, review starts in this turn, as it did before.
            if (editors.length) this.work.show(`Checking ${joinLabels(editors.map(editor => applications.find(app => app.id === editor.app).label))} without starting anything…`);
            const prepared = editors.length ? await prepareEditors(editors) : [];
            const current = () => !this.closed && generation === this.draftGeneration && prepared.every(this.preparedStillCurrent);
            if (!current()) { this.status.label = 'The selected application changed while checking it. Reopen setup to refresh.'; this.status.visible = true; return; }
            const replaced = new Set(prepared.flatMap(({editor}) => editor.replacing ? [editor.replacing] : []));
            const additions = prepared.map(this.preparedProfile);
            const items = [...this.profiles.filter(profile => !replaced.has(profile)), ...additions];
            const keys = new Set(); const ids = new Set();
            for (const profile of items) {
                const key = `${profile.unit ?? ''}|${profile.nativeModel?.model ?? ''}`;
                if (ids.has(profile.id) || (profile.unit && keys.has(key))) throw new Error('This installation and model is already configured. Select it once.');
                ids.add(profile.id); keys.add(key);
            }
            const commit = () => {
                for (const profile of replaced) { this.profiles.splice(this.profiles.indexOf(profile), 1); this.profileContainer(profile).remove(this.profileRows.get(profile)); this.profileRows.delete(profile); }
                prepared.forEach(({editor}, index) => {
                    const profile = additions[index];
                    this.profileApps.set(profile.id, editor.app);
                    editor.replacing = this.addProfile(profile, false);
                });
            };
            if (await this.reviewConfiguration({items, current, commit})) await this.showFinish(items);
        } catch (error) { this.reportContinueError(error); this.invalidate(); }
        finally { this.work.done(); this.review.sensitive = true; }
    }

    // reportContinueError names the application and the fix when an editor
    // refused to continue, and opens the step that holds the control.
    reportContinueError(error) {
        const label = applications.find(app => app.id === error.editor?.app)?.label;
        if (label && error.message === modelMissing) {
            this.setStep(1);
            return this.reportError(`Choose a model for ${label}, or untick ${label} to set it up later.`, error);
        }
        this.reportError(limitSummary(error) ?? (label ? `${label} needs attention. Open its settings, check the installation and model, then continue again.` :
            'Setup needs attention. Check the selected applications and models, then continue again.'), error);
    }

    updateDiscovery(discovery) {
        this.discovered = discovery.applications ?? [];
        this.gpuUUIDs = discovery.gpuUUIDs ?? [];
        this.gpuInventoryStatus = discovery.gpuInventoryStatus;
        this.discoveryErrors = discovery.errors ?? [];
        this.modelAdvice = adviceOf(discovery);
        for (const editor of this.draftEditors) editor.updateDiscovery(discovery);
        this.hostProtection.setDiscovery(discovery);
        for (const [appID, card] of this.applicationCards) {
            const candidates = this.discovered.filter(candidate => candidate.app === appID);
            card.detection.label = this.detectionMessage(candidates.filter(candidate => candidate.recognized), candidates, appID);
        }
    }

    updateApplicationCards() {
        for (const [appID, card] of this.applicationCards) {
            const candidates = this.discovered.filter(candidate => candidate.app === appID);
            const known = candidates.filter(candidate => candidate.recognized);
            card.detection.label = this.detectionMessage(known, candidates, appID);
            card.select.sensitive = !this.pending; card.gear.sensitive = !this.pending;
            card.select.active = this.drafts.some(draft => draft.app === appID) || this.profiles.some(profile => this.runtimeOf(profile) === appID);
        }
    }

    // configuredMessage counts the managed workloads of an application, or
    // returns null when setup did not detect the installation of each one.
    configuredMessage(known, appID) {
        const executables = this.profiles.filter(profile => this.runtimeOf(profile) === appID).map(profile => profile.nativeModel?.owned?.executable);
        if (!executables.length || !executables.every(path => path && known.some(candidate => candidate.binding?.owned?.executable === path))) return null;
        return `Installed · ${executables.length === 1 ? '1 workload' : `${executables.length} workloads`} set up`;
    }

    detectionMessage(known, candidates, appID) {
        const configured = this.configuredMessage(known, appID);
        if (configured) return configured;
        const states = {'unreachable': 'Address unreachable · Installation unverified', 'inspection-failed': 'Inspection failed · Open settings', 'discovery-error': 'Detection failed · Open settings', 'missing': 'Location missing · Open settings', 'invalid': 'Configuration unreadable · Open settings', 'unsupported': 'Unsupported · Open settings'};
        if (known.length > 1) return 'Choose an installation in settings.';
        const selected = known[0] ?? candidates.find(candidate => candidate.sourceKind === 'configuration' || candidate.unit) ?? candidates.find(candidate => candidate.installed) ?? candidates[0];
        if (candidateDiagnostics(selected).length > 1) return 'Configuration needs attention · Open settings';
        if (selected?.installed && !selected?.recognized) return 'Installed · Qualification blocked · Open settings';
        const configuration = {'inspection-failed': 'Inspection failed · Open settings', 'model-missing': 'Configured model missing · Open settings', 'gpu-unresolved': 'GPU identity needs setup · Open settings'}[selected?.configurationStatus];
        if (configuration) return configuration;
        if (!known.length) return states[selected?.instanceStatus] ?? (selected?.instanceStatus === 'not-running' && !selected.unit ? 'Default address unavailable · Installation unverified' : 'Not detected');
        if (selected.instanceStatus === 'unreachable') return 'Installed · Address unreachable · Ready to configure';
        const state = states[selected.instanceStatus];
        if (state) return state;
        if (selected.configurationStatus === 'model-required') return 'Installed · Choose an existing model';
        if (selected.instanceStatus === 'not-running') return 'Installed · Stopped · Ready to configure';
        if (selected.instanceStatus === 'installed') return 'Installed · Preview a managed launch';
        return 'Detected';
    }

    invalidate() {
        this.ready = false; this.unchanged = false; this.apply.label = 'Finish setup';
        this.reviewed.invalidate(); this.valid = false; this.apply.sensitive = false;
    }

    field(parent, title, value, changed) {
        const row = new Adw.EntryRow({title, text: String(value ?? '')});
        row.connect('changed', () => { changed(row.text); this.invalidate(); });
        if (parent instanceof Adw.ExpanderRow) parent.add_row(row);
        else parent.add(row);
        return row;
    }

    runtimeOf(profile) { return profile.nativeModel?.runtime ?? profile.launchBinding?.runtime ?? this.profileApps.get(profile.id) ?? (profile.adapter === 'comfyui' ? 'comfyui' : undefined); }

    catalogFor(items) { return ({...this.request.catalog, version: lowestCatalogVersion(items), profiles: items, disabled: items.length === 0}); }

    serialize(items = this.profiles) {
        // A pending activation must resume the recorded request without defaults or edits.
        if (this.pending) return JSON.stringify(this.request);
        if (!Number.isSafeInteger(this.request.profile.gpuIndex) || this.request.profile.gpuIndex < 0 ||
            items.some(profile => !Number.isSafeInteger(profile.requiredMiB ?? 0) || (profile.requiredMiB ?? 0) < 0))
            throw new Error('GPU index and VRAM requirements must be nonnegative whole numbers.');
        return JSON.stringify(this.requestFor(items));
    }

    // requestFor returns the request for items with the Host protection
    // page's values. A host cap needs at least one workload with resource
    // limits; serving options alone do not qualify it.
    requestFor(items) {
        const request = hostRequest(this.request, this.hostProtection.values(), items.some(hasLimits));
        return {...request, catalog: this.catalogFor(items), confirmQuiesced: false};
    }

    async saveDraftSelections() {
        const generation = this.draftGeneration;
        let saved = false;
        this.saveDrafts.sensitive = false;
        try {
            if (this.drafts.some(draft => !Number.isSafeInteger(draft.requiredMiB ?? 0) || (draft.requiredMiB ?? 0) < 0))
                throw new Error('VRAM requirements must be nonnegative whole numbers within the supported numeric range.');
            for (const draft of this.drafts) labelledLimitCheck(draft.label || draft.id, () => this.draftEditors.find(editor => editor.id === draft.id)?.checkLimits());
            const result = JSON.parse(await this.command(['/usr/bin/llm-setup', 'save-drafts'], JSON.stringify({version: draftsVersion(this.drafts), expectedRevision: this.draftRevision, drafts: this.drafts})));
            this.draftRevision = result.revision; saved = true;
            this.status.label = 'Selections saved. Saved applications still need a check before they can run. They are not selectable in GPU Control until safe start and stop control is set up and checked.';
        } catch (error) { this.reportError(limitSummary(error) ?? 'Selections were not saved. Check the VRAM requirements and resource limits, or reopen Manage workloads to refresh before retrying.', error); }
        finally { this.saveDrafts.sensitive = !this.pending && (!saved || generation !== this.draftGeneration); }
    }

    postponeSetup() {
        this.cancelEditors(); this.stopDownloads(); cancelModelChecks(this); this.closed = true; this.releasePresentation(); this.window.close();
    }

    goBack() {
        this.invalidate();
        if (this.hostPage) return this.closeHostProtection();
        if (this.applicationSettings?.editor?.settingsBack()) return;
        this.cancelEditors();
        if (this.applicationSettings) this.closeApplicationSettings(); else this.setStep(this.step === 2 && this.draftEditors.some(editor => this.drafts.some(draft => draft.id === editor.id) && editor.needsModelDecision()) ? 1 : 0);
    }

    // showFinish opens the Ready to finish step. A managed vLLM launch needs
    // the sandbox, so Finish setup waits for the sandbox check.
    async showFinish(items) {
        this.ready = true; this.renderSummary(items); this.setStep(2);
        this.sandboxItems = items;
        this.apply.sensitive = false;
        await this.checkSandbox();
    }

    async checkSandbox() {
        const card = this.sandboxCard;
        if (!usesSandbox(this.sandboxItems ?? [])) { card.root.visible = card.action.visible = false; this.apply.sensitive = this.ready; return; }
        let check;
        this.work.show('Checking the vLLM sandbox…');
        try { check = JSON.parse(await this.command(['/usr/bin/llm-setup', 'sandbox-check'])); } catch (error) { check = {status: 'unknown', detail: error.message}; }
        finally { this.work.done(); }
        if (this.closed || this.step !== 2) return;
        this.sandbox = check;
        const message = sandboxMessages[check.status] ?? sandboxMessages.unknown;
        card.root.visible = card.action.visible = check.status !== 'ready';
        card.title.label = message.title; card.body.label = message.body; card.action.label = message.action;
        card.action.sensitive = true;
        this.apply.sensitive = this.ready && !sandboxBlocks(check);
    }

    // allowSandbox installs the profile through pkexec when it is missing,
    // re-executes the user manager so it runs under the profile, then checks
    // again. Running services keep running.
    async allowSandbox() {
        const status = this.sandbox?.status;
        this.sandboxCard.action.sensitive = false; this.apply.sensitive = false;
        this.reportError.clear();
        try {
            if (status === 'needs-permission') await this.command(['/usr/bin/pkexec', sandboxHelper]);
            await this.command(['/usr/bin/systemctl', '--user', 'daemon-reexec']);
        } catch (error) {
            this.reportError('The vLLM sandbox was not allowed. Enter the administrator password when asked, or follow the AppArmor steps in OPERATIONS.md in a terminal.', error);
            this.sandboxCard.action.sensitive = true;
            return;
        }
        await this.checkSandbox();
        if (sandboxBlocks(this.sandbox)) this.reportError('The vLLM sandbox still does not work. Log out and log back in, then open setup again.', new Error(this.sandbox.detail || this.sandbox.status));
    }

    async activateConfiguration() {
        if (!this.valid || !this.ready || (usesSandbox(this.sandboxItems ?? []) && sandboxBlocks(this.sandbox))) return;
        if (this.unchanged) { this.showDone(false); return; }
        const activationRequest = this.reviewed.confirmed();
        this.apply.sensitive = false; this.review.sensitive = false; this.add.sensitive = false;
        this.rows.sensitive = false; this.settings.sensitive = false;
        this.draftRows.sensitive = false; this.applicationGroup.sensitive = false; this.back.sensitive = false; this.saveDrafts.sensitive = false; this.later.sensitive = false;
        this.reportError.clear();
        this.status.label = 'Applying the configuration. Keep this window open. If it is interrupted, setup can resume it.';
        this.progress.visible = true; this.progress.spinning = true;
        try {
            await this.command(['/usr/bin/llm-setup', 'apply'], activationRequest);
            this.showDone();
        } catch (error) {
            this.reportError(limitSummary(error) ?? 'Setup needs attention. Switch to Idle and finish active jobs before changing configured workloads. Reopen Manage workloads to refresh or resume an interrupted activation. State and backups are preserved.', error);
            this.review.sensitive = true; this.later.sensitive = true;
        }
        finally { this.progress.spinning = false; this.progress.visible = false; this.invalidate(); }
    }

    // markUnchanged notes a review that matches the active setup, so Finish
    // setup applies nothing.
    markUnchanged() {
        this.unchanged = true;
        const blocked = blockedWorkloads(this).length;
        this.apply.label = blocked ? 'Check models' : 'Finish setup';
        this.status.label = blocked ? 'Nothing changed since the last Finish setup. Check models runs the model checks of the workloads that cannot start yet.' :
            'Nothing changed since the last Finish setup. Supervisor keeps the active configuration.';
    }

    // showDone replaces the review with the next steps and a Close button,
    // then checks each model that blocks its workload.
    showDone(applied = true) {
        this.done = true;
        this.reportError.clear();
        this.heading.label = 'Setup is complete';
        this.introduction.label = applied ? 'Supervisor now controls the selected workloads. Reconciliation is on for future logins.' :
            'Nothing changed. Supervisor keeps the active configuration.';
        this.applicationPage.visible = false; this.modelPage.visible = false; this.finishPage.visible = false; this.donePage.visible = true;
        this.status.visible = false;
        for (const button of [this.back, this.later, this.review, this.apply]) button.visible = false;
        this.close.visible = true; this.close.grab_focus();
        this.scroll.get_vadjustment().value = 0;
        void this.finishChecks.run();
    }

    closeRequested() {
        this.invalidate();
        this.closed = true; this.cancelEditors(); this.stopDownloads(); cancelModelChecks(this); this.finishChecks.cancel(); this.releasePresentation(); return false;
    }

    async initialize() {
        this.work.show('Checking your desktop and available services…');
        try {
            const version = await this.command(['/usr/bin/gnome-shell', '--version']);
            if (!/\b50(?:\.|\s|$)/.test(version) || !GLib.getenv('XDG_CURRENT_DESKTOP')?.includes('GNOME'))
                throw new Error('This package requires a GNOME Shell 50 desktop session.');
            const discovery = JSON.parse(await this.command(['/usr/bin/llm-setup', 'discover']));
            this.hostProtection.setDiscovery(discovery, true);
            this.request = discovery.request; this.units = discovery.units; this.pending = Boolean(discovery.pending); this.discovered = discovery.applications ?? []; this.gpuUUIDs = discovery.gpuUUIDs ?? []; this.gpuInventoryStatus = discovery.gpuInventoryStatus; this.modelAdvice = adviceOf(discovery); this.discoveryErrors = discovery.errors ?? [];
            let draftWarning = '';
            if (!this.pending) {
                const saved = JSON.parse(await this.command(['/usr/bin/llm-setup', 'drafts']));
                this.draftRevision = saved.revision ?? '';
                draftWarning = saved.warning ?? '';
                for (const draft of saved.drafts ?? []) {
                    if (applications.some(app => app.id === draft.app)) this.appendDraft(draft);
                    else this.appendUnsupportedDraft(draft);
                }
            }
            this.applicationGroup.sensitive = !this.pending;
            this.status.label = this.pending ? 'Interrupted setup found. Review and resume its original configuration.' :
                'Select applications below. Discovery does not start applications or load models.';
            this.status.visible = this.pending;
            this.field(this.advanced, 'State database path', this.request.profile.statePath, text => this.request.profile.statePath = text);
            this.field(this.advanced, 'NVIDIA GPU index', this.request.profile.gpuIndex, text => this.request.profile.gpuIndex = Number(text));
            for (const profile of this.request.catalog.profiles ?? []) this.addProfile(profile);
            for (const editor of this.draftEditors) editor.replacing ??= this.profiles.find(profile => profile.id === editor.id) ?? null;
            this.add.sensitive = !this.pending; this.rows.sensitive = !this.pending; this.draftRows.sensitive = !this.pending; this.settings.sensitive = !this.pending;
            this.updateApplicationCards(); void loadModelStatus(this);
            this.review.sensitive = true;
            if (draftWarning) this.reportError('Remove unsupported saved selections, then save. Other selections are kept.', new Error(draftWarning));
            if (this.discoveryErrors.length) this.reportError('Some installations could not be checked. Choose an application location or reopen setup to retry discovery.', new Error(this.discoveryErrors.join('\n')));
        } catch (error) { this.status.label = error.message; this.status.visible = true; this.review.sensitive = false; }
        finally { this.work.done(); }
    }
}


