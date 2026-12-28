// Package modelcheck runs the model checks that come before a model can
// serve: a file allowlist, a chat template pin and, later, a behavioral
// scan. The checks read only the local model files. It binds each result
// to the exact SHA-256 digests of the model files. A result is not a proof
// of model safety.
package modelcheck

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// MaxJSONFileBytes bounds each JSON file that the checks read, shard indexes
// included. Large tokenizer files and the indexes of large mixture-of-experts
// models are below this limit.
const MaxJSONFileBytes = 128 << 20

// allowedNames are the configuration, tokenizer and template files that a
// safetensors model can hold, and files that no loader reads. Weights and shard indexes match by suffix.
var allowedNames = map[string]bool{
	"config.json": true, "generation_config.json": true, "hf_quant_config.json": true,
	"preprocessor_config.json": true, "processor_config.json": true, "video_preprocessor_config.json": true,
	"tokenizer.json": true, "tokenizer_config.json": true, "tokenizer.model": true,
	"special_tokens_map.json": true, "added_tokens.json": true,
	"vocab.json": true, "vocab.txt": true, "merges.txt": true,
	"chat_template.jinja": true, "chat_template.json": true,
}

// unloadedNames are documentation and git attribute files. They are allowed
// and bound, but never parsed or shown, so no value can name them.
var unloadedNames = map[string]bool{"README": true, "README.md": true, "LICENSE": true, "LICENSE.md": true, ".gitattributes": true}

// rejectedExtensions name code and pickle formats. The allowlist rejects
// them anyway; the reason makes the report clear.
var rejectedExtensions = map[string]bool{".py": true, ".bin": true, ".pt": true, ".pth": true, ".pkl": true, ".ckpt": true}

// redirectKeys map the shared loader keys to their reasons. The checks
// reject these keys at any depth of each JSON file.
var redirectKeys = func() map[string]string {
	keys := map[string]string{}
	for reason, list := range map[string][]string{
		ReasonRemoteCode:       RemoteCodeKeys,
		ReasonModelRedirect:    ModelRedirectKeys,
		ReasonFilePathRedirect: FileRedirectKeys,
	} {
		for _, key := range list {
			keys[key] = reason
		}
	}
	return keys
}()

// adapterConfig makes a loader load the base model that it names, which
// this check never saw.
const adapterConfig = "adapter_config.json"

// Reasons for a failed allowlist check. They name the kind of problem,
// never a path or file content.
const (
	ReasonCodeOrPickleFile = "code-or-pickle-file"
	ReasonUnlistedFile     = "unlisted-file"
	// ReasonUnbindableName marks a model file whose name the model view
	// cannot bind, such as a name with a space or a colon.
	ReasonUnbindableName   = "unbindable-file-name"
	ReasonNestedFile       = "nested-file"
	ReasonAdapterRedirect  = "adapter-redirect"
	ReasonRemoteCode       = "remote-code-mapping"
	ReasonModelRedirect    = "model-redirect"
	ReasonFilePathRedirect = "file-path-redirect"
	ReasonInvalidJSON      = "invalid-json"
	ReasonJSONTooLarge     = "json-file-too-large"
	// ReasonMisplacedTemplate marks a chat_template key that the chat
	// template check does not read.
	ReasonMisplacedTemplate = "misplaced-chat-template"
	// ReasonFilesChanged and ReasonUnreadable are error reasons.
	ReasonFilesChanged    = "files-changed"
	ReasonUnreadable      = "unreadable"
	ReasonNoWeights       = "no-safetensors-weights"
	ReasonNoConfiguration = "no-model-configuration"
)

var (
	// errChanged marks a file that changed after the inventory.
	errChanged = errors.New("model files changed during the check")
	// errUnreadable marks a file that the check could not read.
	errUnreadable = errors.New("model file is unreadable")
)

// allowed checks one top-level file name against the allowlist.
func allowed(name string) string {
	switch {
	case name == adapterConfig:
		return ReasonAdapterRedirect
	case rejectedExtensions[path.Ext(name)]:
		return ReasonCodeOrPickleFile
	case strings.HasSuffix(name, ".safetensors"), strings.HasSuffix(name, ".safetensors.index.json"), allowedNames[name], unloadedNames[name]:
		return ""
	}
	return ReasonUnlistedFile
}

// allowed checks one top-level file name of the layout. A GGUF file is a
// checked file only in a GGUF model folder; a safetensors model leaves it out.
func (l layout) allowed(name string) string {
	if l.gguf && strings.HasSuffix(name, ggufSuffix) {
		return ""
	}
	return allowed(name)
}

// leftOut is LeftOut for the files of the layout.
func (l layout) leftOut(name string) bool {
	return (l.allowed(name) == ReasonUnlistedFile || unloadedNames[name]) && displayableName(name)
}

// LeftOut reports whether name is a top-level file that no loader reads and
// that the model view of a launch leaves out, such as a quantizer report.
// It does not fail the allowlist. Files that can run code or redirect a
// loader (see allowed) and names that the result cannot show still fail.
func LeftOut(name string) bool {
	return (allowed(name) == ReasonUnlistedFile || unloadedNames[name]) && displayableName(name)
}

// displayableName limits a left-out name to one short printable line.
func displayableName(name string) bool {
	return name != "" && len(name) <= maxNameBytes && utf8.ValidString(name) && filepath.IsLocal(name) &&
		!strings.ContainsRune(name, '/') && strings.IndexFunc(name, unicode.IsControl) < 0
}

const maxNameBytes = 255

// bindablePattern is the name rule of a file in the model view: the unit
// names each file in a BindReadOnlyPaths path, which takes no space, colon,
// quote or systemd specifier.
var bindablePattern = regexp.MustCompile(`^[A-Za-z0-9_+][A-Za-z0-9._+-]{0,254}$`)

func bindableName(name string) bool {
	return bindablePattern.MatchString(name)
}

// checkAllowlist checks the inventoried files in name order. It reads each
// JSON file and rejects duplicate keys and remote code keys at any depth.
// digests are the inventory SHA-256 values, so the bytes that it reads must
// still match them. It also returns the names of the files that have the
// problem: every file with a rejected name, or the one JSON file.
func checkAllowlist(ctx context.Context, l layout, digests map[string]string, stats map[string]FileStat) ([]string, string, error) {
	if l.gguf {
		return checkGGUFAllowlist(ctx, l, digests, stats)
	}
	names := sortedNames(digests)
	weights := false
	for _, name := range names {
		if reason := allowed(name); reason != "" {
			same := slices.DeleteFunc(names, func(other string) bool { return allowed(other) != reason })
			return displayableNames(same...), reason, nil
		}
		weights = weights || strings.HasSuffix(name, ".safetensors")
	}
	if !weights {
		return nil, ReasonNoWeights, nil
	}
	if digests["config.json"] == "" {
		return nil, ReasonNoConfiguration, nil
	}
	return checkJSONFiles(ctx, l, names, digests)
}

// checkJSONFiles reads each JSON file of names and returns the first one
// with a problem.
func checkJSONFiles(ctx context.Context, l layout, names []string, digests map[string]string) ([]string, string, error) {
	for _, name := range names {
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		reason, err := checkJSON(ctx, l.path(name), digests)
		if err != nil || reason != "" {
			return displayableNames(name), reason, err
		}
	}
	return nil, "", nil
}

func checkJSON(ctx context.Context, file string, digests map[string]string) (string, error) {
	raw, reason, err := readBound(ctx, file, digests[filepath.Base(file)], MaxJSONFileBytes, ReasonJSONTooLarge)
	if err != nil || reason != "" {
		return reason, err
	}
	if !utf8.Valid(raw) {
		return ReasonInvalidJSON, nil
	}
	return scanJSON(filepath.Base(file), raw, digests), nil
}

// readBound reads one file within limit and checks its digest; a larger
// file returns the reason tooLarge. checkJSON and the chat template check
// read files through it. scanTemplate checks the size of a template taken
// from a JSON file.
func readBound(ctx context.Context, file, digest string, limit int64, tooLarge string) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	f, err := openRegular(file)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(ContextReader(ctx, io.LimitReader(f, limit+1)))
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, "", ctxErr
	}
	switch {
	case err != nil:
		return nil, "", errUnreadable
	case int64(len(raw)) > limit:
		return nil, tooLarge, nil
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != digest {
		return nil, "", errChanged
	}
	return raw, "", nil
}

func sortedNames(files map[string]string) []string {
	return slices.Sorted(maps.Keys(files))
}

func sortedKeys(names map[string]bool) []string {
	return slices.Sorted(maps.Keys(names))
}

// openRegular opens one regular file without following a final link and
// without blocking on a FIFO.
func openRegular(file string) (*os.File, error) {
	fd, err := unix.Open(file, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errUnreadable
	}
	f := os.NewFile(uintptr(fd), file)
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, errChanged
	}
	return f, nil
}

// ViewNames returns the files of root that the model view of a launch
// binds, in name order and separated by one space: the top-level regular
// files that the allowlist accepts and a loader reads. It reads only the
// names and types of the entries, not their contents. The model checks
// decide whether the files can launch; ViewNames only lists them. It returns
// "" when root has no such file or more than maxViewFiles of them.
//
// With compat, the view is that of a launch with the compatible tokenizer.
// It leaves out the top-level Python files and the files that the
// compatible tokenizer replaces, and it adds the regular files of
// CompatDirectory that the compatible tokenizer can hold, under their
// top-level names.
func ViewNames(root string, compat bool) (string, error) {
	if !cleanAbsolute(root) {
		return "", errors.New("model root must be a clean absolute path")
	}
	if err := noParentLinks(root); err != nil {
		return "", err
	}
	entries, err := readDirectory(root, MaxModelFiles+1)
	if errors.Is(err, errTooManyEntries) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	l := layout{root: root, compat: compat}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type().IsRegular() && allowed(name) == "" && !LeftOut(name) && bindableName(name) && !l.leavesOut(name) {
			names = append(names, name)
		}
	}
	if compat {
		names = append(names, compatViewNames(root)...)
		slices.Sort(names)
	}
	if len(names) > maxViewFiles {
		return "", nil
	}
	return strings.Join(names, " "), nil
}

// compatViewNames lists the regular files of CompatDirectory that the
// compatible tokenizer can hold. A folder that cannot be read lists
// nothing: the view then has no chat template, and setup refuses it.
func compatViewNames(root string) []string {
	directory := filepath.Join(root, CompatDirectory)
	if info, err := os.Lstat(directory); err != nil || !info.IsDir() {
		return nil
	}
	entries, err := readDirectory(directory, maxCompatEntries)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && compatFiles[entry.Name()] {
			names = append(names, entry.Name())
		}
	}
	return names
}

// maxViewFiles is control.MaxModelViewFiles; modelcheck does not import
// control.
const maxViewFiles = 1024
