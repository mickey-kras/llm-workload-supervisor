package modelcheck

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// FormatGGUF names the check of a GGUF model folder: one GGUF file that
// llama.cpp serves. The empty format is a safetensors model.
const FormatGGUF = "gguf"

// Reasons of the checks of a GGUF model folder.
const (
	ReasonNoGGUF       = "no-gguf-weights"
	ReasonSeveralGGUF  = "several-gguf-files"
	ReasonMixedWeights = "safetensors-and-gguf-weights"
	ReasonInvalidGGUF  = "invalid-gguf-file"
	ReasonOtherFormat  = "other-model-format"
)

const (
	ggufSuffix = ".gguf"
	// ggufTemplateKey is the metadata key of the chat template that
	// llama.cpp reads when the launch names no template file.
	ggufTemplateKey = "tokenizer.chat_template"
	// maxGGUFPairs and maxGGUFKeyBytes bound the metadata header. The
	// models of common publishers have fewer than 100 pairs.
	maxGGUFPairs    = 1 << 16
	maxGGUFKeyBytes = 1 << 16
	// maxGGUFMetadataBytes bounds the metadata that the reader skips. The
	// token lists of large vocabularies are below 64 MiB.
	maxGGUFMetadataBytes = 1 << 30
	maxGGUFArrayDepth    = 4
)

// GGUF value types, as the GGUF specification numbers them.
const (
	ggufString = 8
	ggufArray  = 9
)

// ggufFixedSizes maps each fixed-size value type to its size in bytes.
var ggufFixedSizes = map[uint32]int64{0: 1, 1: 1, 2: 2, 3: 2, 4: 4, 5: 4, 6: 4, 7: 1, 10: 8, 11: 8, 12: 8}

var errInvalidGGUF = errors.New("invalid GGUF metadata")

// validFormat reports a format that a request or a record can name.
func validFormat(format string) bool {
	return format == "" || format == FormatGGUF
}

// ggufFile returns the one GGUF file of the inventoried names, or the
// reason that the folder is not a GGUF model that the checks support.
func ggufFile(names []string) (string, string) {
	var found []string
	for _, name := range names {
		switch {
		case strings.HasSuffix(name, ".safetensors"):
			return "", ReasonMixedWeights
		case strings.HasSuffix(name, ggufSuffix):
			found = append(found, name)
		}
	}
	switch len(found) {
	case 0:
		return "", ReasonNoGGUF
	case 1:
		return found[0], ""
	}
	return "", ReasonSeveralGGUF
}

// checkGGUFAllowlist checks the names of a GGUF model folder and the
// metadata header of its GGUF file. The JSON files of the folder get the
// same key checks as those of a safetensors model, although llama.cpp
// does not read them.
func checkGGUFAllowlist(ctx context.Context, l layout, digests map[string]string, stats map[string]FileStat) ([]string, string, error) {
	names := sortedNames(digests)
	for _, name := range names {
		if reason := l.allowed(name); reason != "" {
			same := slices.DeleteFunc(names, func(other string) bool { return l.allowed(other) != reason })
			return displayableNames(same...), reason, nil
		}
	}
	file, reason := ggufFile(names)
	if reason != "" {
		return nil, reason, nil
	}
	if _, _, err := readGGUFTemplate(ctx, l.path(file), stats[file]); err != nil {
		if errors.Is(err, errInvalidGGUF) {
			return displayableNames(file), ReasonInvalidGGUF, nil
		}
		return displayableNames(file), "", err
	}
	return checkJSONFiles(ctx, l, names, digests)
}

// checkGGUFTemplate pins the chat template of a GGUF model: the file
// chat_template.jinja when the folder has one, because the launch then
// names it, or the template in the metadata of the GGUF file.
func checkGGUFTemplate(ctx context.Context, l layout, digests map[string]string, stats map[string]FileStat) (templateResult, string, error) {
	const sidecar = "chat_template.jinja"
	if digests[sidecar] != "" {
		raw, reason, err := readBound(ctx, l.path(sidecar), digests[sidecar], MaxTemplateBytes, ReasonTemplateTooLarge)
		if err != nil || reason != "" {
			return templateResult{}, reason, err
		}
		text, _, reason := templateText(sidecar, raw)
		if reason != "" {
			return templateResult{}, reason, nil
		}
		return templateResult{pin: PinTemplate(text), file: sidecar}, "", nil
	}
	file, reason := ggufFile(sortedNames(digests))
	if reason != "" {
		return templateResult{}, reason, nil
	}
	text, found, err := readGGUFTemplate(ctx, l.path(file), stats[file])
	switch {
	case errors.Is(err, errInvalidGGUF):
		return templateResult{}, ReasonInvalidGGUF, nil
	case err != nil:
		return templateResult{}, "", err
	case !found:
		return templateResult{}, ReasonNoTemplate, nil
	case len(text) > MaxTemplateBytes:
		return templateResult{}, ReasonTemplateTooLarge, nil
	case text == "" || !utf8.ValidString(text):
		return templateResult{}, ReasonTemplateInvalid, nil
	}
	return templateResult{pin: PinTemplate(text), file: file}, "", nil
}

// readGGUFTemplate reads the metadata of one GGUF file and returns its chat
// template. The file must still have the identity of the inventory, so the
// metadata belongs to the digest of the record. It reads only the metadata,
// not the tensors.
func readGGUFTemplate(ctx context.Context, file string, want FileStat) (string, bool, error) {
	f, err := openRegular(file)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	if got, err := statOf(f); err != nil || got != want {
		return "", false, errChanged
	}
	r := &ggufReader{r: bufio.NewReaderSize(ContextReader(ctx, io.LimitReader(f, maxGGUFMetadataBytes)), 1<<20)}
	text, found, err := r.template()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", false, ctxErr
	}
	if err != nil {
		return "", false, errInvalidGGUF
	}
	if got, err := statOf(f); err != nil || got != want {
		return "", false, errChanged
	}
	return text, found, nil
}

// ggufReader reads little-endian GGUF metadata. Each read error, also the
// end of the metadata limit, makes the file invalid.
type ggufReader struct {
	r *bufio.Reader
}

func (g *ggufReader) uint32() (uint32, error) {
	var b [4]byte
	if _, err := io.ReadFull(g.r, b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b[:]), nil
}

func (g *ggufReader) uint64() (uint64, error) {
	var b [8]byte
	if _, err := io.ReadFull(g.r, b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b[:]), nil
}

func (g *ggufReader) skip(n uint64) error {
	if n > maxGGUFMetadataBytes {
		return errInvalidGGUF
	}
	_, err := io.CopyN(io.Discard, g.r, int64(n))
	return err
}

// text reads one string of at most limit bytes. A longer string is skipped,
// and the result has limit+1 bytes so the caller can see that it is too long.
func (g *ggufReader) text(limit int) (string, error) {
	n, err := g.uint64()
	if err != nil {
		return "", err
	}
	if n > uint64(limit) {
		if err := g.skip(n); err != nil {
			return "", err
		}
		return strings.Repeat("x", limit+1), nil
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(g.r, b); err != nil {
		return "", err
	}
	return string(b), nil
}

// header reads the magic, the version and the counts, and returns the
// number of metadata pairs.
func (g *ggufReader) header() (uint64, error) {
	var magic [4]byte
	if _, err := io.ReadFull(g.r, magic[:]); err != nil || string(magic[:]) != "GGUF" {
		return 0, errInvalidGGUF
	}
	version, err := g.uint32()
	if err != nil || (version != 2 && version != 3) {
		return 0, errInvalidGGUF
	}
	if _, err := g.uint64(); err != nil { // tensor count
		return 0, err
	}
	pairs, err := g.uint64()
	if err != nil || pairs > maxGGUFPairs {
		return 0, errInvalidGGUF
	}
	return pairs, nil
}

// template reads the header and each metadata pair, and returns the value
// of the chat template key.
func (g *ggufReader) template() (string, bool, error) {
	pairs, err := g.header()
	if err != nil {
		return "", false, err
	}
	var text string
	found := false
	for range pairs {
		value, isTemplate, err := g.pair()
		if err != nil || (isTemplate && found) {
			return "", false, errInvalidGGUF
		}
		if isTemplate {
			text, found = value, true
		}
	}
	return text, found, nil
}

// pair reads one metadata pair. It returns the value and true for the chat
// template key, and skips the value of each other key.
func (g *ggufReader) pair() (string, bool, error) {
	key, err := g.text(maxGGUFKeyBytes)
	if err != nil || len(key) > maxGGUFKeyBytes {
		return "", false, errInvalidGGUF
	}
	kind, err := g.uint32()
	if err != nil {
		return "", false, err
	}
	if key != ggufTemplateKey {
		return "", false, g.skipValue(kind, 0)
	}
	if kind != ggufString {
		return "", false, errInvalidGGUF
	}
	text, err := g.text(MaxTemplateBytes)
	return text, true, err
}

func (g *ggufReader) skipValue(kind uint32, depth int) error {
	if size, ok := ggufFixedSizes[kind]; ok {
		return g.skip(uint64(size))
	}
	switch kind {
	case ggufString:
		n, err := g.uint64()
		if err != nil {
			return err
		}
		return g.skip(n)
	case ggufArray:
		return g.skipArray(depth)
	}
	return errInvalidGGUF
}

func (g *ggufReader) skipArray(depth int) error {
	if depth >= maxGGUFArrayDepth {
		return errInvalidGGUF
	}
	kind, err := g.uint32()
	if err != nil {
		return err
	}
	count, err := g.uint64()
	if err != nil || count > maxGGUFMetadataBytes {
		return errInvalidGGUF
	}
	if size, ok := ggufFixedSizes[kind]; ok {
		return g.skip(count * uint64(size))
	}
	for range count {
		if err := g.skipValue(kind, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// GGUFLaunchFiles are the files that a llama-server launch of a GGUF model
// folder names, and the pin of its chat template.
type GGUFLaunchFiles struct {
	// File is the one GGUF file of the folder.
	File string
	// Sidecar tells that the folder has chat_template.jinja. The launch
	// then names that file, and Pin is its pin. If not, Pin is the pin of
	// the template in the metadata of the GGUF file.
	Sidecar bool
	Pin     string
}

// ErrNoGGUFLaunch marks a folder that setup cannot use for a llama-server
// launch. The error text has the reason code and no path.
var ErrNoGGUFLaunch = errors.New("the folder is not a usable GGUF model folder")

// GGUFLaunch reads the launch files of the GGUF model folder root, with the
// rules of the model check: one GGUF file, no safetensors file, and one
// chat template. It reads the metadata of the GGUF file, not its tensors.
func GGUFLaunch(ctx context.Context, root string) (GGUFLaunchFiles, error) {
	entries, err := readDirectory(root, MaxModelFiles+1)
	if err != nil {
		return GGUFLaunchFiles{}, fmt.Errorf("%w: %s", ErrNoGGUFLaunch, ReasonFilesUnavailable)
	}
	var names []string
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	file, reason := ggufFile(names)
	if reason != "" {
		return GGUFLaunchFiles{}, fmt.Errorf("%w: %s", ErrNoGGUFLaunch, reason)
	}
	found := GGUFLaunchFiles{File: file, Sidecar: slices.Contains(names, compatTemplate)}
	text, reason, err := ggufLaunchTemplate(ctx, root, found)
	if err != nil {
		return GGUFLaunchFiles{}, err
	}
	if reason != "" {
		return GGUFLaunchFiles{}, fmt.Errorf("%w: %s", ErrNoGGUFLaunch, reason)
	}
	found.Pin = PinTemplate(text)
	return found, nil
}

// ggufLaunchTemplate returns the template text of the launch, or the
// reason that the folder has no usable one.
func ggufLaunchTemplate(ctx context.Context, root string, found GGUFLaunchFiles) (string, string, error) {
	// The metadata of the GGUF file must be readable also when a template
	// file supplies the template, as in the model check.
	path := filepath.Join(root, found.File)
	stat, err := statPath(path)
	if err != nil {
		return "", ReasonFilesUnavailable, nil
	}
	text, ok, err := readGGUFTemplate(ctx, path, stat)
	switch {
	case ctx.Err() != nil:
		return "", "", ctx.Err()
	case err != nil:
		return "", ReasonInvalidGGUF, nil
	}
	if found.Sidecar {
		raw, err := readSmallFile(filepath.Join(root, compatTemplate), MaxTemplateBytes)
		if err != nil {
			return "", ReasonTemplateTooLarge, nil
		}
		text, _, reason := templateText(compatTemplate, raw)
		return text, reason, nil
	}
	switch {
	case !ok:
		return "", ReasonNoTemplate, nil
	case len(text) > MaxTemplateBytes:
		return "", ReasonTemplateTooLarge, nil
	case text == "" || !utf8.ValidString(text):
		return "", ReasonTemplateInvalid, nil
	}
	return text, "", nil
}

// readSmallFile reads a regular file of at most limit bytes.
func readSmallFile(path string, limit int64) ([]byte, error) {
	f, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errors.New("file cannot be read within its limit")
	}
	return raw, nil
}
