package modelcheck

import (
	"errors"
	"os"
	"path"
	"path/filepath"
)

// CompatDirectory is the folder of a model directory that holds a plain
// tokenizer for runtimes that run no model code. A check with the
// compatible tokenizer reads its files as if they were at the top level.
// It equals control.TokenizerCompatDirectory; modelcheck does not import
// control.
const CompatDirectory = "tokenizer-compat"

// compatTemplate is the chat template that the folder must hold.
const compatTemplate = "chat_template.jinja"

// maxCompatEntries bounds the entries of the folder that a check reads.
const maxCompatEntries = 16

// compatFiles are the only files that the folder can hold: a plain
// tokenizer and one chat template. They equal control.TokenizerCompatFiles.
var compatFiles = map[string]bool{
	"tokenizer.json": true, tokenizerConfigFile: true, "special_tokens_map.json": true,
	"added_tokens.json": true, "vocab.json": true, "merges.txt": true, compatTemplate: true,
}

// compatReplaced are the top-level tokenizer, template and processor files
// that the compatible tokenizer replaces. A check with the compatible
// tokenizer leaves them out by name and does not read them.
var compatReplaced = map[string]bool{
	"tokenizer.json": true, tokenizerConfigFile: true, "special_tokens_map.json": true,
	"added_tokens.json": true, "vocab.json": true, "merges.txt": true, compatTemplate: true,
	"tokenizer.model": true, "vocab.txt": true, "chat_template.json": true, "processor_config.json": true,
}

// Reasons that the folder of the compatible tokenizer gives to the file
// allowlist. They name the kind of problem, never a path.
const (
	ReasonCompatMissing    = "compat-tokenizer-missing"
	ReasonCompatLink       = "compat-tokenizer-link"
	ReasonCompatNested     = "compat-tokenizer-nested-folder"
	ReasonCompatUnlisted   = "compat-tokenizer-unlisted-file"
	ReasonCompatNoTemplate = "compat-tokenizer-no-template"
)

// CompatFileNames returns the names that the folder of the compatible
// tokenizer can hold, in name order.
func CompatFileNames() []string {
	return sortedKeys(compatFiles)
}

// layout maps the files of a model to their places in the model
// directory. With compat, the files of the compatible tokenizer come from
// CompatDirectory and take the top-level names of the model.
type layout struct {
	root   string
	compat bool
	// gguf marks a GGUF model folder, where a GGUF file is the weights.
	gguf bool
}

// path returns the place of the model file name.
func (l layout) path(name string) string {
	if l.compat && compatFiles[name] {
		return filepath.Join(l.root, CompatDirectory, name)
	}
	return filepath.Join(l.root, name)
}

// leavesOut reports a top-level file that only a check with the compatible
// tokenizer leaves out: a Python file of the model, or a file that the
// compatible tokenizer replaces. The model view does not show it.
func (l layout) leavesOut(name string) bool {
	return l.compat && compatLeftOutName(name)
}

func compatLeftOutName(name string) bool {
	return displayableName(name) && (path.Ext(name) == ".py" || compatReplaced[name])
}

// skips reports the top-level entry of the compatible tokenizer, which a
// check with it reads on its own.
func (l layout) skips(entry os.DirEntry) bool {
	return l.compat && entry.IsDir() && entry.Name() == CompatDirectory
}

// compatEntries reads the folder of the compatible tokenizer. It reads
// only the names and types of the entries. A reason describes a folder
// that a check cannot use, and names the entries that have the problem.
func compatEntries(root string) ([]os.DirEntry, string, []string, error) {
	directory := filepath.Join(root, CompatDirectory)
	info, err := os.Lstat(directory)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, ReasonCompatMissing, nil, nil
	case err != nil:
		return nil, "", nil, errUnreadable
	case info.Mode()&os.ModeSymlink != 0:
		return nil, ReasonCompatLink, []string{CompatDirectory}, nil
	case !info.IsDir():
		return nil, ReasonCompatMissing, nil, nil
	}
	entries, err := readDirectory(directory, maxCompatEntries)
	if errors.Is(err, errTooManyEntries) {
		return nil, ReasonCompatUnlisted, nil, nil
	}
	if err != nil {
		return nil, "", nil, errUnreadable
	}
	template := false
	for _, entry := range entries {
		if reason := compatEntryReason(entry); reason != "" {
			return nil, reason, sameCompatProblem(entries, reason), nil
		}
		template = template || entry.Name() == compatTemplate
	}
	if !template {
		return nil, ReasonCompatNoTemplate, nil, nil
	}
	return entries, "", nil, nil
}

// compatEntryReason checks the type and the name of one entry of the
// folder, without reading it.
func compatEntryReason(entry os.DirEntry) string {
	switch {
	case entry.IsDir():
		return ReasonCompatNested
	case !entry.Type().IsRegular():
		return ReasonCompatLink
	case !compatFiles[entry.Name()]:
		return ReasonCompatUnlisted
	}
	return ""
}

func sameCompatProblem(entries []os.DirEntry, reason string) []string {
	var names []string
	for _, entry := range entries {
		if compatEntryReason(entry) == reason {
			names = append(names, entry.Name())
		}
	}
	return displayableNames(names...)
}

// CompatAvailable reports whether root holds a compatible tokenizer that a
// check can use: a real folder CompatDirectory that holds only regular
// files of the compatible tokenizer, the chat template among them. It
// reads only the names and types of at most maxCompatEntries entries and
// follows no link. The model checks still decide whether the model can
// launch.
func CompatAvailable(root string) bool {
	if !cleanAbsolute(root) || noParentLinks(root) != nil {
		return false
	}
	entries, reason, _, err := compatEntries(root)
	return err == nil && reason == "" && len(entries) > 0
}

// validCompatLeftOut needs distinct names in name order that a check with
// the compatible tokenizer leaves out, and none without it. An empty list
// is nil, as in validLeftOut.
func validCompatLeftOut(names []string, compat bool) bool {
	if names == nil {
		return true
	}
	if !compat || len(names) == 0 || len(names) > MaxModelFiles {
		return false
	}
	for i, name := range names {
		if !compatLeftOutName(name) || (i > 0 && names[i-1] >= name) {
			return false
		}
	}
	return true
}
