// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Gio from 'gi://Gio';
// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Gtk from 'gi://Gtk?version=4.0';
// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Pango from 'gi://Pango';
import {progressText} from './check-progress.mjs';
import {blockingReason} from './model-reasons.mjs';
import {loadModelStatus, logFailure} from './model-status.mjs';

// needsCheck selects an accepted LLM workload that cannot start until a
// check stores a result that allows it, and whose model folder setup can
// check.
export function needsCheck(entry) {
    return entry?.kind === 'llm' && entry.checkAvailable === true && entry.launchBlocked === true;
}

// blockedWorkloads lists the stored status entries that need a check.
export function blockedWorkloads(ui) {
    return ui.modelStatus?.state === 'loaded' ? [...ui.modelStatus.entries.values()].filter(needsCheck) : [];
}

function runningText(label, index, count) {
    const turn = count > 1 ? ` (${index} of ${count})` : '';
    return `Checking the model of ${label}${turn}… Setup reads every model file, which can take several minutes for a large model.`;
}

// resultText describes the stored result of one finished check.
function resultText(label, entry) {
    if (!entry.launchBlocked) return {icon: 'emblem-ok-symbolic', text: `${label} is ready to start.`};
    const reason = blockingReason(entry);
    return {icon: 'dialog-warning-symbolic', text: [`${label} cannot start: the check result blocks the launch.`, reason, 'Its Model scan card in Manage workloads shows the details.'].filter(Boolean).join(' ')};
}

function line(icon, text) {
    const row = new Gtk.Box({orientation: Gtk.Orientation.HORIZONTAL, spacing: 8});
    const image = new Gtk.Image({icon_name: icon, valign: Gtk.Align.START, accessible_role: Gtk.AccessibleRole.PRESENTATION});
    const label = new Gtk.Label({label: text, wrap: true, wrap_mode: Pango.WrapMode.WORD_CHAR, xalign: 0, hexpand: true});
    row.append(image); row.append(label);
    return {row, set(nextIcon, nextText) { image.icon_name = nextIcon; label.label = nextText; }};
}

// FinishChecks runs the model checks of every blocked LLM workload after
// Finish setup, one at a time, on the Done page. Each workload has one line
// that shows its turn, its run and its result. Stop checks ends the run and
// skips the rest; nothing that a stopped run read is stored.
export class FinishChecks {
    constructor(ui) {
        this.ui = ui;
        this.root = new Gtk.Box({orientation: Gtk.Orientation.VERTICAL, spacing: 8, visible: false});
        const title = new Gtk.Label({label: 'Model checks', xalign: 0});
        title.add_css_class('heading');
        this.root.append(title);
        this.lines = new Gtk.Box({orientation: Gtk.Orientation.VERTICAL, spacing: 6});
        this.root.append(this.lines);
        const actions = new Gtk.Box({orientation: Gtk.Orientation.HORIZONTAL, spacing: 8});
        this.spinner = new Gtk.Spinner({visible: false, spinning: false});
        this.stop = new Gtk.Button({label: 'Stop checks', visible: false, halign: Gtk.Align.START});
        this.stop.connect('clicked', () => this.cancel());
        actions.append(this.spinner); actions.append(this.stop);
        this.root.append(actions);
        this.cancellable = null;
    }

    cancel() {
        this.stopped = true;
        this.cancellable?.cancel();
    }

    // run reads the stored status again, because apply can change which
    // results the launch gate accepts, then checks each blocked workload.
    async run() {
        const {ui} = this;
        await loadModelStatus(ui);
        if (ui.closed) return;
        if (ui.modelStatus.state !== 'loaded') {
            this.root.visible = true;
            this.lines.append(line('dialog-warning-symbolic', 'Setup could not read the model check results, so it ran no checks. If a workload does not start, open Manage workloads and run the checks on its Model scan card.').row);
            return;
        }
        const pending = blockedWorkloads(ui);
        if (!pending.length) return;
        this.root.visible = true;
        const lines = pending.map(entry => {
            const item = line('content-loading-symbolic', `${entry.label} waits for its check.`);
            this.lines.append(item.row);
            return item;
        });
        this.spinner.visible = this.spinner.spinning = true;
        this.stop.visible = true; this.stop.sensitive = true;
        // The checks run one at a time: each reads every file of a model.
        await pending.reduce((previous, entry, index) => previous.then(() => this.check(ui, entry, lines[index], index, pending.length)), Promise.resolve());
        this.spinner.visible = this.spinner.spinning = false;
        this.stop.visible = false;
    }

    async check(ui, entry, item, index, total) {
        if (this.stopped || ui.closed) { item.set('dialog-information-symbolic', `${entry.label} was not checked. It cannot start until a check allows it. Run the checks on its Model scan card in Manage workloads.`); return; }
        const running = runningText(entry.label, index + 1, total);
        item.set('content-loading-symbolic', running);
        const cancellable = this.cancellable = new Gio.Cancellable();
        const report = progress => { if (!cancellable.is_cancelled()) item.set('content-loading-symbolic', `${running} ${progressText(progress)}`); };
        try {
            const result = JSON.parse(await ui.command(['/usr/bin/llm-setup', 'model-check'], JSON.stringify({version: 1, workload: entry.workload, progress: true}), this.cancellable, report));
            if (result?.workload !== entry.workload) throw new Error('The result is not for this workload.');
            ui.modelStatus.entries.set(entry.workload, result);
            const shown = resultText(entry.label, result);
            item.set(shown.icon, shown.text);
        } catch (error) {
            if (this.cancellable.is_cancelled()) item.set('dialog-information-symbolic', `The check of ${entry.label} was stopped. Setup stored nothing. ${entry.label} cannot start until a check allows it.`);
            else {
                logFailure(error, 'model-check');
                item.set('dialog-warning-symbolic', `The check of ${entry.label} did not finish. Setup stored nothing. Run the checks again on its Model scan card in Manage workloads.`);
            }
        } finally { this.cancellable = null; }
    }
}
