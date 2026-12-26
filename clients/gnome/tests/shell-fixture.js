import { loadGjsModule } from './gjs-modules.js';

class Item {
    constructor(text) { this.label = { text }; }
    setSensitive(value) { this.sensitive = value; }
    setOrnament(value) { this.ornament = value; }
    destroy() { this.destroyed = true; }
}
class Menu {
    items = [];
    addMenuItem(item) { this.items.push(item); }
    addAction(text, action) {
        const item = new Item(text);
        item.action = action;
        this.items.push(item);
        return item;
    }
    removeAll() { this.items = []; }
    connect(signal, callback) { this.opened = callback; }
    setHeader() {}
    close() { this.closed = true; }
}
class Toggle extends Item {
    menu = new Menu();
    constructor(options) { super(); this.title = options?.title; }
    connect(signal, callback) { this.click = callback; }
}
class Indicator extends Item {
    quickSettingsItems = [];
}
class SubMenu extends Item {
    menu = new Menu();
}
class Switch extends Item {
    constructor(text, state) { super(text); this.state = state; }
    // Like Shell 50, a state change emits toggled even when code sets it.
    setToggleState(value) {
        if (this.state === value) return;
        this.state = value;
        this.toggled?.(this, value);
    }
    connect(signal, callback) { this.toggled = callback; }
    toggle() { this.state = !this.state; this.toggled(this, this.state); }
}
class Dialog extends Item {
    contentLayout = { add_child() {} };
    setButtons(buttons) { this.buttons = buttons; }
    connect(signal, callback) { this.closed = callback; }
    open() { return true; }
    close() { this.closed(); }
}
function Label(properties) { return { ...properties, clutter_text: {} }; }
export function status(owner = 'supervisor', activeWorkload = 'render') {
    return {
        owner, activeWorkload, desiredWorkload: activeWorkload,
        phase: 'stable', health: 'healthy', admission: 'closed',
        observedAt: '2026-10-04T00:00:00Z',
        expected: { incarnation: 'a', version: '1', owner, configurationRevision: 'c1' },
        workloads: [{ id: 'idle', label: 'Idle' }, { id: 'render', label: 'Rendering' }],
        capabilities: { takeControl: owner === 'supervisor', returnControl: owner === 'user', userSwitch: owner === 'user' },
    };
}
export function settings(timeoutMinutes = 0, settingsRevision = 's1') {
    return { code: 'ok', settings: { policy: { timeoutMinutes }, settingsRevision } };
}
export const settle = () => new Promise(resolve => setImmediate(resolve));
// shell enables the extension with fake Shell modules. subprocess, when
// set, answers Gio.Subprocess.new for llm-setup.
export async function shell({ subprocess = null } = {}) {
    let time = 0;
    let next = 1;
    const timers = new Map();
    const launches = [];
    const session = {
        allowSettings: true,
        connect(signal, callback) { this.update = callback; return 7; },
        disconnect(id) { this.disconnected = id; },
    };
    const GLib = {
        PRIORITY_DEFAULT: 0, SOURCE_REMOVE: false, SOURCE_CONTINUE: true,
        get_monotonic_time: () => time * 1000,
        timeout_add(priority, delay, callback) {
            const id = next++;
            timers.set(id, { delay, callback });
            return id;
        },
        timeout_add_seconds(priority, seconds, callback) {
            return this.timeout_add(priority, seconds * 1000, callback);
        },
        source_remove(id) { timers.delete(id); },
        Bytes: class { constructor(data) { this.data = data; } },
    };
    const Gio = {
        Cancellable: class { cancel() {} },
        SubprocessFlags: { STDIN_PIPE: 1, STDOUT_PIPE: 2, STDERR_SILENCE: 4 },
        Subprocess: {
            new(argv) {
                if (subprocess && argv[0] === '/usr/bin/llm-setup') return subprocess(argv);
                throw new Error('Operator unavailable');
            },
        },
        DataInputStream: class {
            constructor({ base_stream: pipe }) { this.pipe = pipe; }
            read_line_async(priority, cancellable, callback) { this.pipe.next((line) => callback(this, { line }), cancellable); }
            read_line_finish_utf8({ line }) {
                if (line instanceof Error) throw line;
                return [line, line?.length ?? 0];
            }
        },
    };
    const GioUnix = {
        DesktopAppInfo: { new: () => ({ launch: (args, context) => launches.push(context) }) },
    };
    const native = {
        'gi://Gio': { default: Gio },
        'gi://GioUnix': { default: GioUnix },
        'gi://GLib': { default: GLib },
        'gi://GObject': { default: { registerClass: cls => cls } },
        'gi://Clutter': { default: { KEY_Escape: 65307 } },
        'gi://St': { default: { Label } },
        'resource:///org/gnome/shell/extensions/extension.js': { Extension: class {} },
        'resource:///org/gnome/shell/ui/main.js': {
            sessionMode: session,
            panel: { statusArea: { quickSettings: { addExternalIndicator() {} } } },
        },
        'resource:///org/gnome/shell/ui/popupMenu.js': {
            PopupMenuSection: Menu, PopupSeparatorMenuItem: Item,
            PopupSubMenuMenuItem: SubMenu, PopupMenuItem: Item, PopupSwitchMenuItem: Switch,
            Ornament: { DOT: 'dot', NONE: 'none' },
        },
        'resource:///org/gnome/shell/ui/quickSettings.js': { QuickMenuToggle: Toggle, SystemIndicator: Indicator },
        'resource:///org/gnome/shell/ui/modalDialog.js': { ModalDialog: Dialog },
    };
    const { default: Extension } = await loadGjsModule('extension.js', native, {
        global: { create_app_launch_context: () => 'launch-context' },
    });
    const extension = new Extension();
    extension.enable();
    await settle();
    return { extension, timers, session, launches, advance: ms => { time += ms; } };
}
