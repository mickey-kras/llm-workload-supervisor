import {createHash} from 'node:crypto';
import {createWidgetClass} from './harness-widgets.mjs';
import {loadGjsModule} from '../gnome/tests/gjs-modules.js';

// The native icon constructor returns a property bag in this widget fixture.
function FileIcon(properties) { return {...properties}; }
function fileAtURI() { return {get_parent: () => ({get_child: () => ({query_exists: () => true})})}; }

// Substitute only GI widgets and subprocesses; run the setup's real event handlers.
export async function launch({units = [], profiles = [], pending = false, fail = null, version = 'GNOME Shell 50.1', responses = {}, filePath = '/models/selected', fileError = null, deferAction = 'validate', deferOccurrence = null, stderr = {}, progress = {}} = {}) {
    const widgets = []; const calls = []; const deferred = []; const environment = []; let uuidSequence = 0;
    const Widget = createWidgetClass(widgets);
    const request = {profile: {statePath: '/state.db', gpuIndex: 2, extra: 'profile'},
        catalog: {version: 1, profiles, extra: {keep: true}}, expectedRevision: 7,
        confirmQuiesced: false, extra: 'request'};
    class StringObject {
        static $gtype = 'GtkStringObject';
        constructor(string) { this.string = string; }
    }
    const appearance = {dark: true, high_contrast: false, handlers: new Map(),
        connect(signal, fn) { const id = this.handlers.size + 1; this.handlers.set(id, {signal, fn}); return id; },
        disconnect(id) { this.handlers.delete(id); },
    };
    const styleProviders = new Set();
    const native = {
        'gi://Adw?version=1': {default: {StyleManager: {get_default: () => appearance}, ...Object.fromEntries(['Application', 'ApplicationWindow', 'HeaderBar', 'ToolbarView', 'PreferencesGroup', 'EntryRow', 'ComboRow', 'ExpanderRow'].map(name => [name, class extends Widget { constructor(properties) { super(properties); this.widgetType = name; } }]))}},
        'gi://Gtk?version=4.0': {default: {
            ...Object.fromEntries(['Box', 'Label', 'ScrolledWindow', 'Button', 'CheckButton', 'Image', 'Picture', 'Separator', 'Expander', 'Spinner', 'ListBox'].map(name => [name, class extends Widget { constructor(properties) { super(properties); this.widgetType = name; } }])),
            IconTheme: {get_for_display: () => ({lookup_by_gicon: (icon, size, scale) => ({icon, size, scale})})},
            TextDirection: {NONE: 0}, IconLookupFlags: {FORCE_REGULAR: 1},
            CssProvider: class { load_from_data(data) { this.data = data; } }, StyleContext: {add_provider_for_display(display, provider) { styleProviders.add(provider); },
                remove_provider_for_display(display, provider) { styleProviders.delete(provider); }}, STYLE_PROVIDER_PRIORITY_APPLICATION: 600,
            ContentFit: {CONTAIN: 1},
            Align: {CENTER: 3, START: 1}, SelectionMode: {NONE: 0}, AccessibleRole: {PRESENTATION: 1, HEADING: 2},
            FileDialog: class { open(window, cancel, callback) { callback(this, {}); } select_folder(window, cancel, callback) { callback(this, {}); }
                open_finish() {
                    if (fileError) throw fileError;
                    return {get_path: () => typeof filePath === 'function' ? filePath() : filePath};
                }
                select_folder_finish() { return this.open_finish(); } }, DialogError: {DISMISSED: 1},
            AccessibleProperty: {LABEL: 'label'},
            AccessibleState: {EXPANDED: 'expanded'},
            AccessibleTristate: {FALSE: 0, TRUE: 1},
            Orientation: {VERTICAL: 1, HORIZONTAL: 0}, PolicyType: {NEVER: 2},
            StringObject,
            StringList: {new: strings => ({get_string: index => strings[index],
                get_item: index => new StringObject(strings[index]), get_n_items: () => strings.length})},
            PropertyExpression: {new: (type, expression, property) => ({
                evaluate: item => type === StringObject.$gtype && expression === null && item instanceof StringObject && property in item ? [true, item[property]] : [false, null],
            })},
        }},
        'gi://Pango': {default: {WrapMode: {WORD_CHAR: 2}}},
        'gi://Gdk?version=4.0': {default: {ContentProvider: {new_for_value: value => ({value})}}},
        'gi://GObject': {default: {TYPE_STRING: 'string', Value: class { init(type) { this.type = type; } set_string(text) { this.text = text; } }}},
        'gi://GLib': {default: {Bytes: class { constructor(data) { this.data = data; } }, ChecksumType: {SHA256: 2}, compute_checksum_for_string: (type, text) => createHash('sha256').update(text).digest('hex'), PRIORITY_DEFAULT_IDLE: 200, SOURCE_REMOVE: false, idle_add(priority, callback) { callback(); return 1; }, getenv: () => 'GNOME', setenv: (name, value, overwrite) => { environment.push({name, value, overwrite, windows: widgets.length}); return true; }, uuid_string_random: () => uuidSequence++ ? `unique-id-${uuidSequence}` : 'unique-id',
            markup_escape_text: text => text.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;'),
        }},
        'gi://Gio': {default: {FileIcon, ThemedIcon: FileIcon, File: {new_for_uri: fileAtURI}, SubprocessFlags: {STDIN_PIPE: 1, STDOUT_PIPE: 2, STDERR_PIPE: 4},
            Cancellable, DataInputStream, Subprocess: subprocesses({calls, deferred, deferAction, deferOccurrence, version, responses, fallback: {request, units, pending}, fail, stderr, progress})}},
    };
    // The application log of the module, as console.warn writes it in GJS.
    const logs = [];
    await loadGjsModule('../../setup/setup.js', native, {console: {warn: message => logs.push(message)}});
    await new Promise(resolve => setImmediate(resolve));
    const by = label => {
        const matches = widgets.filter(widget => widget.label === label || widget.title === label || widget.accessibleProperties?.label === label);
        return matches.find(visible) ?? matches[0];
    };
    const visible = widget => {
        if (!widget || widget.visible === false) return false;
        const parent = widgets.find(candidate => candidate.children.includes(widget));
        if (!parent) return true;
        if (['ExpanderRow', 'Expander'].includes(parent.widgetType) && !parent.expanded) return false;
        return visible(parent);
    };
    const click = async label => {
        const widget = by(label);
        if (!visible(widget) || !widget.sensitive) throw new Error(`Control is not actionable: ${label}`);
        await widget.emit('clicked');
    };
    // leaveSettings presses the header Back until the detail page closes.
    const leaveSettings = async (steps = 8) => {
        const back = widgets.find(widget => widget.icon_name === 'go-previous-symbolic' && widget.accessibleProperties?.label === 'Back');
        if (!steps || !visible(back)) return;
        await back.emit('clicked');
        await leaveSettings(steps - 1);
    };
    return {widgets, calls, logs, environment, request, appearance, styleProviders, by, visible, click, leaveSettings, selectApplication(index) {
        const label = ['ComfyUI', 'vLLM'][index];
        by(`Use ${label}`).active = true;
        by(`Settings for ${label}`).emit('clicked');
    }, finish: () => deferred.shift()(),
        edit(widget, property, value) { widget[property] = value; }};
}

// Like Gio.Cancellable, connect takes the callback alone: GJS shadows the
// signal connect of GObject with g_cancellable_connect.
class Cancellable {
    handlers = []; cancelled = false;
    connect(fn) { this.handlers.push(fn); }
    is_cancelled() { return this.cancelled; }
    cancel() { this.cancelled = true; for (const fn of this.handlers) fn(); }
}

// DataInputStream reads the lines of a fake pipe.
class DataInputStream {
    constructor({base_stream: pipe}) { this.pipe = pipe; }
    read_line_async(priority, cancellable, callback) { this.pipe.next(line => callback(this, {line}), cancellable); }
    read_line_finish_utf8({line}) { return [line, line?.length ?? 0]; }
    read_line_utf8() { const line = this.pipe.lines.shift() ?? null; return [line, line?.length ?? 0]; }
}

// FakeProcess answers one llm-setup call. Deferred calls complete with
// finish(); a call stopped before then never does. A streamed call writes
// its progress lines at once; finish() then releases its result line.
class FakeProcess {
    constructor(argv, options) {
        this.argv = argv; this.options = options;
        this.call = null; this.waiting = null; this.killed = false; this.output = null; this.input = null;
    }

    start(input, cancellable) {
        this.call = {argv: this.argv, input, cancellable}; this.options.calls.push(this.call);
    }

    deferred() {
        const {calls, deferAction, deferOccurrence} = this.options;
        return this.argv[1] === deferAction && (deferOccurrence === null || calls.filter(item => item.argv[1] === deferAction).length === deferOccurrence);
    }

    wait(release) {
        this.waiting = release;
        this.options.deferred.push(() => this.waiting?.());
    }

    communicate_utf8_async(input, cancellable, callback) {
        this.start(input, cancellable);
        if (this.deferred()) this.wait(() => callback(this, {}));
        else callback(this, {});
    }

    force_exit() {
        this.killed = true;
        if (this.call) this.call.killed = true;
        const release = this.waiting; this.waiting = null; release?.();
    }

    response() {
        const {version, responses, fallback, calls} = this.options;
        const action = this.argv[1];
        if (action === '--version') return version;
        const response = action === 'discover' ? fallback : {changes: ['Reviewed change']};
        return JSON.stringify(typeof responses[action] === 'function' ? responses[action](JSON.parse(this.call?.input ?? 'null'), calls) : responses[action] ?? response);
    }

    communicate_utf8_finish() {
        if (this.killed) throw new Error('Operation was cancelled');
        return [true, this.response(), this.options.stderr[this.argv[1]] ?? 'Backend unavailable'];
    }

    get_successful() { return this.argv[1] !== this.options.fail; }

    get_stdin_pipe() {
        return {write_bytes: bytes => { this.input = new TextDecoder().decode(bytes.data); }, close: () => this.start(this.input, null)};
    }

    // nextLine gives the progress lines, then the result line, then the end.
    nextLine(deliver, cancellable) {
        if (this.call) this.call.cancellable = cancellable;
        this.output ??= (this.options.progress[this.argv[1]] ?? []).map(item => (typeof item === 'string' ? item : JSON.stringify({progress: item})));
        if (this.killed || this.output.done) { deliver(null); return; }
        if (this.output.length) { deliver(this.output.shift()); return; }
        const last = () => { this.output.done = true; deliver(this.killed || !this.get_successful() ? null : this.response()); };
        if (this.deferred() && !this.output.released) { this.output.released = true; this.wait(last); } else last();
    }

    get_stdout_pipe() { return {next: (deliver, cancellable) => this.nextLine(deliver, cancellable)}; }

    get_stderr_pipe() {
        const {fail, stderr} = this.options;
        return {lines: this.argv[1] === fail ? [stderr[this.argv[1]] ?? 'Backend unavailable'] : []};
    }

    wait_async(cancellable, callback) { callback(this, {}); }

    wait_finish() { return true; }
}

function subprocesses(options) {
    return {new: argv => new FakeProcess(argv, options)};
}
