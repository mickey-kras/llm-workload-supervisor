package modelcheck

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrLaunchRefused marks a launch that a stored model check result refuses.
// The error text names the cause as a fixed code; it never holds a path,
// template text or a token.
var ErrLaunchRefused = errors.New("the model check refuses this launch")

// launchChecks are the checks that must pass before a launch. The
// behavioral scan is not available yet, so it can stay not run.
var launchChecks = checkOrder[:len(checkOrder)-1]

// AllowLaunch returns nil when r is a current passing check for the model in
// root and the launch pins the template that the check passed.
//
// root is the launch's model directory, or empty when the launch does not
// name one; templateSHA256 is the digest of the pinned --chat-template file.
// view names the files of the launch's model view in name order, or is nil
// for a launch that shows the whole model directory. compat tells whether
// the launch uses the compatible tokenizer; the result must be of a check
// with the same choice.
//
// AllowLaunch does not rehash the model files: it compares the stored file
// identities. It rejects any checked file that is missing, rewritten or
// replaced. A launch without a view also rejects any extra file, and any
// left-out file: only a view keeps the loader from reading it.
func (r Record) AllowLaunch(root, templateSHA256 string, view []string, compat bool) error {
	if err := r.AllowLaunchRecord(root, templateSHA256, view, compat); err != nil {
		return err
	}
	return r.FilesUnchanged(view != nil)
}

// FilesUnchanged compares the model directory with the file fingerprint of
// r: no checked file is missing, written or replaced since the check. With
// inView false, no file is extra either. With inView true, other files can
// come and go: the model view of the launch shows only the checked files.
func (r Record) FilesUnchanged(inView bool) error {
	if err := filesUnchanged(r.layout(), r.FileStats, inView); err != nil {
		return fmt.Errorf("%w: %w", ErrLaunchRefused, err)
	}
	return nil
}

// AllowLaunchRecord is AllowLaunch without the read of the model directory.
func (r Record) AllowLaunchRecord(root, templateSHA256 string, view []string, compat bool) error {
	if err := r.Validate(); err != nil {
		return fmt.Errorf("%w: the stored result is not valid", ErrLaunchRefused)
	}
	if r.Format != "" {
		// The launch gate is for a vLLM launch, which loads safetensors.
		return fmt.Errorf("%w: the result is for a %s model; check the model again", ErrLaunchRefused, r.Format)
	}
	if root != "" && root != r.Root {
		return fmt.Errorf("%w: the result is for another model directory; check the model again", ErrLaunchRefused)
	}
	switch {
	case compat && !r.TokenizerCompat:
		return fmt.Errorf("%w: the launch uses the compatible tokenizer and the result does not; check the model again", ErrLaunchRefused)
	case r.TokenizerCompat && !compat:
		return fmt.Errorf("%w: the result uses the compatible tokenizer and the launch does not; check the model again", ErrLaunchRefused)
	case compat && view == nil:
		return fmt.Errorf("%w: the compatible tokenizer needs a model view; finish setup again", ErrLaunchRefused)
	case view == nil && len(r.LeftOut) > 0:
		return fmt.Errorf("%w: the model folder has files that only the model view leaves out; finish setup again", ErrLaunchRefused)
	case view != nil && !slices.Equal(view, sortedNames(r.Files)):
		return fmt.Errorf("%w: the checked files differ from the files of the model view; finish setup again", ErrLaunchRefused)
	}
	return r.passedWithPin(templateSHA256)
}

// AllowLlamaLaunchRecord is the launch gate for a llama-server launch,
// without the read of the model directory. The result must be for a GGUF
// model folder at root, for the GGUF file of the launch, and for the same
// chat template: the template file of the folder when sidecar is true, else
// the template in the GGUF file. llama-server reads only these files, so
// other files in the folder do not block the launch.
func (r Record) AllowLlamaLaunchRecord(root, templateSHA256, file string, sidecar bool) error {
	if err := r.Validate(); err != nil {
		return fmt.Errorf("%w: the stored result is not valid", ErrLaunchRefused)
	}
	if r.Format != FormatGGUF {
		return fmt.Errorf("%w: the result is not for a GGUF model; check the model again", ErrLaunchRefused)
	}
	if root != r.Root {
		return fmt.Errorf("%w: the result is for another model directory; check the model again", ErrLaunchRefused)
	}
	_, checkedFile := r.Files[file]
	_, checkedTemplate := r.Files[compatTemplate]
	if !checkedFile || !strings.HasSuffix(file, ggufSuffix) || sidecar != checkedTemplate {
		return fmt.Errorf("%w: the checked files differ from the files of the launch; finish setup again", ErrLaunchRefused)
	}
	return r.passedWithPin(templateSHA256)
}

// passedWithPin requires each launch check to pass, the chat template of
// the launch, and a file fingerprint.
func (r Record) passedWithPin(templateSHA256 string) error {
	for i, name := range launchChecks {
		if check := r.Checks[i]; check.Name != name || check.Outcome != OutcomePassed {
			return fmt.Errorf("%w: status %s, check %s gave %s %s", ErrLaunchRefused, r.Status, check.Name, check.Outcome, check.Reason)
		}
	}
	switch {
	case templateSHA256 == "":
		return fmt.Errorf("%w: the launch pins no chat template", ErrLaunchRefused)
	case templateSHA256 != r.ChatTemplateSHA256:
		return fmt.Errorf("%w: the chat template changed after the model check; check the model again", ErrLaunchRefused)
	case len(r.FileStats) == 0:
		return fmt.Errorf("%w: the result has no file fingerprint; check the model again", ErrLaunchRefused)
	}
	return nil
}
