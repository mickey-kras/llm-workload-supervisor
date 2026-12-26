// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Adw from 'gi://Adw?version=1';
// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import Gio from 'gi://Gio';
// aislop-ignore-next-line ai-slop/hallucinated-import -- GJS runtime supplies this native module, not npm.
import GLib from 'gi://GLib';
import {createSetupWindow} from './setup-window.mjs';

// The setup application is short-lived. Runtime controls use llm-operator.
// A canceled command stops its process and rejects. With onProgress, the
// command reads the output line by line: each {"progress": ...} line goes
// to onProgress, and the last other line is the result.
function command(argv, input = null, cancellable = null, onProgress = null) {
    if (onProgress) return streamCommand(argv, input, cancellable, onProgress);
    return new Promise((resolve, reject) => {
        const proc = Gio.Subprocess.new(argv, Gio.SubprocessFlags.STDIN_PIPE |
            Gio.SubprocessFlags.STDOUT_PIPE | Gio.SubprocessFlags.STDERR_PIPE);
        cancellable?.connect(() => proc.force_exit());
        proc.communicate_utf8_async(input, cancellable, (child, result) => {
            try {
                const [, stdout, stderr] = child.communicate_utf8_finish(result);
                if (!child.get_successful()) throw new Error(stderr.trim() || 'Command failed');
                resolve(stdout);
            } catch (error) { reject(error); }
        });
    });
}
// progressOf is the progress of a progress line, or null for another line.
function progressOf(line) {
    if (!line.startsWith('{"progress":')) return null;
    try { return JSON.parse(line).progress ?? null; } catch { return null; }
}

function readLines(stream) {
    const lines = [];
    for (let [line] = stream.read_line_utf8(null); line !== null; [line] = stream.read_line_utf8(null)) lines.push(line);
    return lines;
}

function streamCommand(argv, input, cancellable, onProgress) {
    return new Promise((resolve, reject) => {
        const proc = Gio.Subprocess.new(argv, Gio.SubprocessFlags.STDIN_PIPE |
            Gio.SubprocessFlags.STDOUT_PIPE | Gio.SubprocessFlags.STDERR_PIPE);
        cancellable?.connect(() => proc.force_exit());
        const stdin = proc.get_stdin_pipe();
        stdin.write_bytes(new GLib.Bytes(new TextEncoder().encode(input ?? '')), null); stdin.close(null);
        const stdout = new Gio.DataInputStream({base_stream: proc.get_stdout_pipe()});
        const result = [];
        const finish = () => proc.wait_async(null, (child, done) => {
            try {
                child.wait_finish(done);
                if (cancellable?.is_cancelled()) throw new Error('Operation was cancelled');
                const stderr = readLines(new Gio.DataInputStream({base_stream: child.get_stderr_pipe()})).join('\n');
                if (!child.get_successful()) throw new Error(stderr.trim() || 'Command failed');
                resolve(result.at(-1) ?? '');
            } catch (error) { reject(error); }
        });
        const next = () => stdout.read_line_async(GLib.PRIORITY_DEFAULT, cancellable, (stream, done) => {
            try {
                const [line] = stream.read_line_finish_utf8(done);
                if (line === null) { finish(); return; }
                const progress = progressOf(line);
                if (progress) onProgress(progress); else result.push(line);
                next();
            } catch (error) { reject(error); }
        });
        next();
    });
}

// Draw without the GPU. GTK can select the NVIDIA GPU, and the supervisor
// refuses to start a workload while another process uses that GPU. A value
// that the user set stays.
GLib.setenv('GSK_RENDERER', 'cairo', false);

const app = new Adw.Application({application_id: 'io.github.mickey_kras.LLMWorkloadSupervisor.Setup'});
app.connect('activate', () => createSetupWindow({app, command}));
app.run([]);
