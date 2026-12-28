package modelcheck

import "context"

// CheckerVersion is the checker version that StoredStatus accepts. A record
// of another version reads as not scanned, so a new checker checks each
// model again. The setup action that runs the checks, llm-setup
// model-check, sets Checker.Version to CheckerVersion.
//
// Version 2 leaves out the top-level files that no loader reads instead of
// failing on them; see LeftOut.
const CheckerVersion = "2"

// Reasons of a display status that differs from the stored status. They
// never hold paths or file content. See also ReasonFilesChanged.
const (
	ReasonNoResult         = "no-result"
	ReasonOtherDirectory   = "other-directory"
	ReasonCheckerChanged   = "checker-changed"
	ReasonResultUnusable   = "result-unusable"
	ReasonTemplateChanged  = "template-changed"
	ReasonFilesUnavailable = "files-unavailable"
	// ReasonTokenizerChanged marks a result of a check with the compatible
	// tokenizer for a launch without it, or the other way round.
	ReasonTokenizerChanged = "tokenizer-option-changed"
)

// StoredStatus returns the status of r for the model files at root using
// only the stored digests; it does not read the files. A record for another
// model, root, checker version or configuration is not_scanned with a
// reason. An empty root accepts the record's root, for a launch that names
// no model directory.
//
// pin is the launch's chat template SHA-256. As in the launch gate, a record
// whose template check passed applies only to a launch with the same pin (an
// unpinned launch pins no template). Other records, such as findings, keep
// their status.
//
// compat tells whether the launch uses the compatible tokenizer. A record
// of a check with the other choice is not_scanned.
func StoredStatus(r Record, model, root, pin string, compat bool) (Status, string) {
	return storedStatus(r, model, root, pin, compat, "")
}

// StoredGGUFStatus is StoredStatus for a llama-server launch, which needs
// a result for a GGUF model folder.
func StoredGGUFStatus(r Record, model, root, pin string) (Status, string) {
	return storedStatus(r, model, root, pin, false, FormatGGUF)
}

func storedStatus(r Record, model, root, pin string, compat bool, format string) (Status, string) {
	switch {
	case r.Model != model:
		return StatusNotScanned, ReasonNoResult
	case root != "" && r.Root != root:
		return StatusNotScanned, ReasonOtherDirectory
	case r.Checker != CheckerVersion || r.Configuration != CurrentConfiguration():
		return StatusNotScanned, ReasonCheckerChanged
	case r.Format != format:
		return StatusNotScanned, ReasonOtherFormat
	case r.TokenizerCompat != compat:
		return StatusNotScanned, ReasonTokenizerChanged
	case len(r.Checks) == len(checkOrder) && r.Checks[templateIndex].Outcome == OutcomePassed && r.ChatTemplateSHA256 != pin:
		return StatusNotScanned, ReasonTemplateChanged
	}
	return r.Status, ""
}

// RecheckStatus rereads the files under the record root and returns their
// status. Files that differ from the stored digests are not_scanned; files
// that cannot be read, such as a missing directory, are not_scanned with
// ReasonFilesUnavailable. A canceled read returns the context error and no
// status.
func RecheckStatus(ctx context.Context, r Record, model, root, pin string, compat bool) (Status, string, error) {
	status, reason := StoredStatus(r, model, root, pin, compat)
	return recheckStatus(ctx, r, status, reason)
}

// RecheckGGUFStatus is RecheckStatus for a llama-server launch.
func RecheckGGUFStatus(ctx context.Context, r Record, model, root, pin string) (Status, string, error) {
	status, reason := StoredGGUFStatus(r, model, root, pin)
	return recheckStatus(ctx, r, status, reason)
}

func recheckStatus(ctx context.Context, r Record, status Status, reason string) (Status, string, error) {
	if reason != "" {
		return status, reason, nil
	}
	match, err := filesMatch(ctx, r, r.Root)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", "", ctxErr
	}
	switch {
	case err != nil:
		return StatusNotScanned, ReasonFilesUnavailable, nil
	case !match:
		return StatusNotScanned, ReasonFilesChanged, nil
	}
	return r.Status, "", nil
}

// StaticChecksPassed reports a record whose file and template checks
// passed while the behavioral scan did not run.
func (r Record) StaticChecksPassed() bool {
	if len(r.Checks) != len(checkOrder) {
		return false
	}
	for _, check := range r.Checks {
		want := OutcomePassed
		if check.Name == CheckBehavior {
			want = OutcomeNotRun
		}
		if check.Outcome != want {
			return false
		}
	}
	return true
}
