// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Gtk from 'gi://Gtk?version=4.0';
// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Gio from 'gi://Gio';
// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Adw from 'gi://Adw?version=1';
import {downloadText, needsFolder, needsName, validModelName} from './model-source.mjs';

// A guided download of one model from Hugging Face into the models folder.
// The backend action llm-setup model-download runs the hf command. Setup
// runs no code of the model, and the model check still runs before a launch.

// ModelDownloader adds the model name, Download and Stop download to the
// model card. folder and executable give the models folder and the vLLM of
// the launch at the time of the download. downloaded gets the result.
export class ModelDownloader {
    constructor({command, folder, executable, downloaded, reportError}) {
        Object.assign(this, {command, folder, executable, downloaded, reportError});
        this.cancellable = null;
        this.root = new Gtk.Box({orientation: Gtk.Orientation.VERTICAL, spacing: 8});
        const list = new Gtk.ListBox({selection_mode: Gtk.SelectionMode.NONE});
        list.add_css_class('boxed-list');
        this.name = new Adw.EntryRow({title: 'Model name on Hugging Face (ORG/MODEL)', text: ''});
        list.append(this.name);
        const actions = new Gtk.Box({orientation: Gtk.Orientation.HORIZONTAL, spacing: 8});
        this.start = new Gtk.Button({label: 'Download'});
        this.stop = new Gtk.Button({label: 'Stop download', visible: false});
        actions.append(this.start); actions.append(this.stop);
        this.note = new Gtk.Label({wrap: true, xalign: 0, visible: false});
        this.note.add_css_class('setup-guidance');
        this.root.append(list); this.root.append(actions); this.root.append(this.note);
        this.start.connect('clicked', () => this.download());
        this.stop.connect('clicked', () => this.cancel());
    }

    say(text) { this.note.label = text; this.note.visible = true; }

    // cancel stops a running download. The files so far stay on disk, and
    // a later download continues with them.
    cancel() { this.cancellable?.cancel(); }

    running(cancellable) {
        this.cancellable = cancellable;
        this.start.sensitive = !cancellable; this.name.sensitive = !cancellable; this.stop.visible = Boolean(cancellable);
    }

    async download() {
        const model = this.name.text.trim();
        const folder = this.folder();
        if (!validModelName(model)) return this.say(needsName);
        if (!folder) return this.say(needsFolder);
        const cancellable = new Gio.Cancellable();
        const executable = this.executable();
        this.running(cancellable); this.say(`Downloading ${model}…`);
        try {
            const request = {version: 1, model, folder, progress: true, ...(executable ? {executable} : {})};
            const report = progress => { if (!cancellable.is_cancelled()) this.say(downloadText(model, progress)); };
            const result = JSON.parse(await this.command(['/usr/bin/llm-setup', 'model-download'], JSON.stringify(request), cancellable, report));
            this.say(this.downloaded(result, model));
        } catch (error) {
            if (cancellable.is_cancelled()) this.say(`Download stopped. The files so far stay in ${folder}. Select Download to continue.`);
            else { this.say(`The download of ${model} did not finish.`); this.reportError(`The download of ${model} did not finish. Check the model name and your network, then select Download again.`, error); }
        } finally { this.running(null); }
    }
}
