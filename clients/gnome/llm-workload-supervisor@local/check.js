// aislop-ignore-next-line ai-slop/hallucinated-import -- GNOME 50 GJS runtime supplies this native module, not npm.
import Gio from 'gi://Gio';
// aislop-ignore-next-line ai-slop/hallucinated-import -- GNOME 50 GJS runtime supplies this native module, not npm.
import GLib from 'gi://GLib';
import { progressOf } from './check-text.js';

const SETUP = '/usr/bin/llm-setup';

// ModelCheck runs llm-setup model-check for one workload, as the desktop
// user, and reads its output line by line. Each progress line goes to
// onProgress. onDone gets the outcome once: passed or blocked with the
// stored status entry, failed, or stopped.
export class ModelCheck {
    constructor(workload, { onProgress, onDone }) {
        this.workload = workload;
        this.onProgress = onProgress;
        this.onDone = onDone;
        this.cancellable = new Gio.Cancellable();
        this.lines = [];
        this.done = false;
    }
    start() {
        try {
            this.proc = Gio.Subprocess.new(
                [SETUP, 'model-check'],
                Gio.SubprocessFlags.STDIN_PIPE |
                    Gio.SubprocessFlags.STDOUT_PIPE |
                    Gio.SubprocessFlags.STDERR_SILENCE,
            );
            const input = JSON.stringify({ version: 1, workload: this.workload, progress: true });
            const stdin = this.proc.get_stdin_pipe();
            stdin.write_bytes(new GLib.Bytes(new TextEncoder().encode(input)), null);
            stdin.close(null);
            this.stdout = new Gio.DataInputStream({ base_stream: this.proc.get_stdout_pipe() });
            this._next();
        } catch {
            this._finish({ state: 'failed' });
        }
    }
    stop() {
        if (this.done) return;
        this.cancellable.cancel();
        this.proc?.force_exit();
        this._finish({ state: 'stopped' });
    }
    _next() {
        this.stdout.read_line_async(GLib.PRIORITY_DEFAULT, this.cancellable, (stream, result) => {
            if (this.done) return;
            try {
                const [line] = stream.read_line_finish_utf8(result);
                if (line === null) {
                    this._wait();
                    return;
                }
                const progress = progressOf(line);
                if (progress) this.onProgress(progress);
                else this.lines.push(line);
                this._next();
            } catch {
                this._finish({ state: 'failed' });
            }
        });
    }
    _wait() {
        this.proc.wait_async(null, (proc, result) => {
            if (this.done) return;
            try {
                proc.wait_finish(result);
                this._finish(this._outcome(proc.get_successful()));
            } catch {
                this._finish({ state: 'failed' });
            }
        });
    }
    // The result is the last line that is not progress: the status entry
    // of the stored result, for this workload.
    _outcome(successful) {
        if (!successful) return { state: 'failed' };
        let entry = null;
        try {
            entry = JSON.parse(this.lines.at(-1) ?? 'null');
        } catch {
            return { state: 'failed' };
        }
        if (entry?.workload !== this.workload || typeof entry.launchBlocked !== 'boolean')
            return { state: 'failed' };
        return { state: entry.launchBlocked ? 'blocked' : 'passed' };
    }
    _finish(outcome) {
        if (this.done) return;
        this.done = true;
        this.onDone(outcome);
    }
}
