// Progress shows the step that setup works on in the background. The footer
// spinner runs, and the status line names the step. When the work ends, the
// status line returns to its earlier text, unless other code replaced the
// step text in the meantime.
export class Progress {
    constructor(ui) { this.ui = ui; this.saved = null; this.text = null; }

    show(text) {
        const {status, progress} = this.ui;
        if (this.saved === null || status.label !== this.text) this.saved = {label: status.label, visible: status.visible};
        this.text = text; status.label = text; status.visible = true;
        progress.visible = progress.spinning = true;
    }

    done() {
        const {status, progress} = this.ui;
        progress.visible = progress.spinning = false;
        if (this.saved && status.label === this.text) { status.label = this.saved.label; status.visible = this.saved.visible; }
        this.saved = this.text = null;
    }
}

// joinLabels writes "A", "A and B" or "A, B and C".
export function joinLabels(labels) {
    return labels.length > 1 ? `${labels.slice(0, -1).join(', ')} and ${labels.at(-1)}` : labels[0] ?? '';
}
