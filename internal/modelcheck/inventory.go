package modelcheck

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// Inventory bounds.
const (
	MaxModelFiles = 4096
	// maxMetadataEntries bounds the download metadata of the hub tool.
	maxMetadataEntries = 2*MaxModelFiles + 1
)

// Reasons that the inventory gives to the file allowlist.
const (
	ReasonLinkOrNonRegular = "link-or-nonregular-file"
	ReasonTooManyFiles     = "too-many-files"
	ReasonInvalidShard     = "invalid-shard-index"
	ReasonShardTooLarge    = "shard-index-too-large"
)

// toolMetadata is the folder that `hf download --local-dir` writes into
// the model directory. The inventory skips it: no loader reads it, so the
// check never binds it. Anything else in .cache is rejected.
const toolMetadata = ".cache"

// Inventory returns the SHA-256 of each top-level model file in root, as the
// supervisor computes it. A non-empty reason describes a problem with the
// files; the digests then stop at that file, in name order. An error means
// the inventory could not complete. Canceling ctx stops it, even partway
// through a large file.
func Inventory(ctx context.Context, root string) (map[string]string, string, error) {
	listing, err := InventoryWithStats(ctx, root)
	return listing.Files, listing.Reason, err
}

// Listing is the inventory of a model directory. Files holds the SHA-256 of
// each hashed file, and Stats its identity for the launch gate. LeftOut
// names, in name order, the top-level regular files that no loader reads
// and that the model view leaves out; they are not hashed. Reason describes
// a problem with the files, and ProblemFiles names the entries that have it,
// in name order. CompatLeftOut names the top-level files that only an
// inventory with the compatible tokenizer leaves out.
type Listing struct {
	Files         map[string]string
	Stats         map[string]FileStat
	LeftOut       []string
	CompatLeftOut []string
	Reason        string
	ProblemFiles  []string
}

// InventoryWithStats is like Inventory but returns the whole listing.
func InventoryWithStats(ctx context.Context, root string) (Listing, error) {
	return inventory(ctx, layout{root: root})
}

// inventory lists and hashes the files of one layout. With the compatible
// tokenizer, it checks the names and types of CompatDirectory before it
// reads a file, so a folder that it cannot use stops the inventory at once.
func inventory(ctx context.Context, l layout) (Listing, error) {
	root := l.root
	if !cleanAbsolute(root) {
		return Listing{}, errors.New("model root must be a clean absolute path")
	}
	if err := noParentLinks(root); err != nil {
		return Listing{}, err
	}
	entries, err := readDirectory(root, MaxModelFiles+1)
	if errors.Is(err, errTooManyEntries) {
		return Listing{Files: map[string]string{}, Stats: map[string]FileStat{}, Reason: ReasonTooManyFiles}, nil
	}
	if err != nil {
		return Listing{}, err
	}
	listing := Listing{Files: map[string]string{}, Stats: map[string]FileStat{}}
	var compat []os.DirEntry
	if l.compat {
		if compat, listing.Reason, listing.ProblemFiles, err = compatEntries(root); err != nil || listing.Reason != "" {
			return listing, err
		}
	}
	if t := trackerOf(ctx); t != nil {
		t.plan(l, entries, compat)
	}
	if stopped, err := listing.addAll(ctx, l, entries, compat); stopped {
		return listing, err
	}
	return listing.finish(ctx, root)
}

// addAll adds the top-level entries, then the files of the compatible
// tokenizer. It reports true when a problem or an error stops the inventory.
func (listing *Listing) addAll(ctx context.Context, l layout, entries, compat []os.DirEntry) (bool, error) {
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			*listing = Listing{}
			return true, err
		}
		reason, err := listing.add(ctx, l, entry)
		if err != nil || reason != "" {
			listing.Reason, listing.ProblemFiles = reason, l.sameProblem(entries, entry, reason)
			return true, err
		}
	}
	if err := listing.addCompat(ctx, l, compat); err != nil {
		return true, err
	}
	return false, nil
}

// finish applies the checks that need the complete file list.
func (listing Listing) finish(ctx context.Context, root string) (Listing, error) {
	if len(listing.Files) > MaxModelFiles {
		listing.Reason = ReasonTooManyFiles
		return listing, nil
	}
	name, reason, err := checkShardIndexes(ctx, root, listing.Files)
	listing.Reason, listing.ProblemFiles = reason, displayableNames(name)
	return listing, err
}

// entryReason checks the type and the name of one top-level entry, without
// reading it.
func (l layout) entryReason(entry os.DirEntry) string {
	name := entry.Name()
	switch {
	case entry.IsDir() && name == toolMetadata, l.skips(entry):
		return ""
	case entry.IsDir():
		return ReasonNestedFile
	case !entry.Type().IsRegular():
		return ReasonLinkOrNonRegular
	case l.allowed(name) == "" && !l.leftOut(name) && !bindableName(name):
		return ReasonUnbindableName
	}
	return ""
}

// sameProblem names each entry whose type or name has the problem reason,
// so the operator can correct them together. A problem that needs a read
// names only the entry that stopped the inventory.
func (l layout) sameProblem(entries []os.DirEntry, stopped os.DirEntry, reason string) []string {
	if reason == "" || l.entryReason(stopped) != reason {
		return displayableNames(stopped.Name())
	}
	var names []string
	for _, entry := range entries {
		if l.entryReason(entry) == reason {
			names = append(names, entry.Name())
		}
	}
	return displayableNames(names...)
}

// displayableNames keeps the names that a result can show, or nil.
func displayableNames(names ...string) []string {
	var shown []string
	for _, name := range names {
		if displayableName(name) {
			shown = append(shown, name)
		}
	}
	return shown
}

func (l *Listing) add(ctx context.Context, at layout, entry os.DirEntry) (string, error) {
	name := entry.Name()
	if entry.IsDir() && name == toolMetadata {
		return checkToolMetadata(filepath.Join(at.root, name))
	}
	if reason := at.entryReason(entry); reason != "" {
		return reason, nil
	}
	switch {
	case at.skips(entry):
		return "", nil
	case at.leavesOut(name):
		l.CompatLeftOut = append(l.CompatLeftOut, name)
		return "", nil
	case at.leftOut(name):
		l.LeftOut = append(l.LeftOut, name)
		return "", nil
	}
	return "", l.hash(ctx, at, name)
}

// hash reads the model file name of the layout and records its digest and
// its file identity.
func (l *Listing) hash(ctx context.Context, at layout, name string) error {
	if t := trackerOf(ctx); t != nil {
		t.start(name)
	}
	digest, stat, err := digestFile(ctx, at.path(name))
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return errUnreadable
	}
	l.Files[name], l.Stats[name] = digest, stat
	return nil
}

// addCompat reads the files of the compatible tokenizer. A file that it
// cannot read stops the inventory and is the problem file.
func (l *Listing) addCompat(ctx context.Context, at layout, compat []os.DirEntry) error {
	for _, entry := range compat {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := l.hash(ctx, at, entry.Name()); err != nil {
			l.ProblemFiles = displayableNames(entry.Name())
			return err
		}
	}
	return nil
}

// checkToolMetadata accepts only .cache/huggingface/.gitignore and regular
// *.metadata and *.lock files in .cache/huggingface/download.
func checkToolMetadata(cache string) (string, error) {
	levels := []func(os.DirEntry) bool{
		func(e os.DirEntry) bool { return e.IsDir() && e.Name() == "huggingface" },
		func(e os.DirEntry) bool {
			return (e.Type().IsRegular() && e.Name() == ".gitignore") || (e.IsDir() && e.Name() == "download")
		},
		func(e os.DirEntry) bool {
			name := e.Name()
			stem := strings.TrimSuffix(strings.TrimSuffix(name, ".metadata"), ".lock")
			return e.Type().IsRegular() && stem != name && stem != ""
		},
	}
	directory := cache
	for _, accepts := range levels {
		next, reason, err := metadataLevel(directory, accepts)
		if err != nil || reason != "" || next == "" {
			return reason, err
		}
		directory = next
	}
	return "", nil
}

// metadataLevel checks one metadata directory and gives its accepted
// subdirectory, if any.
func metadataLevel(directory string, accepts func(os.DirEntry) bool) (string, string, error) {
	entries, err := readDirectory(directory, maxMetadataEntries)
	if errors.Is(err, errTooManyEntries) {
		return "", ReasonUnlistedFile, nil
	}
	if err != nil {
		return "", "", err
	}
	next := ""
	for _, entry := range entries {
		if !accepts(entry) {
			return "", ReasonUnlistedFile, nil
		}
		if entry.IsDir() {
			next = filepath.Join(directory, entry.Name())
		}
	}
	return next, "", nil
}

// checkShardIndexes also returns the name of the index that has the problem.
func checkShardIndexes(ctx context.Context, root string, files map[string]string) (string, string, error) {
	for _, name := range sortedNames(files) {
		if !strings.HasSuffix(name, ".safetensors.index.json") {
			continue
		}
		err := verifyShardIndex(ctx, root, files, name, MaxJSONFileBytes)
		switch {
		case ctx.Err() != nil:
			return "", "", ctx.Err()
		case errors.Is(err, errShardIndexTooLarge):
			return name, ReasonShardTooLarge, nil
		case errors.Is(err, errShardIndexChanged):
			return name, "", errChanged
		case errors.Is(err, errShardIndexUnreadable):
			return name, "", errUnreadable
		case err != nil:
			return name, ReasonInvalidShard, nil
		}
	}
	return "", "", nil
}

// noParentLinks applies one link rule to the root: no part of its path can
// be a link. The file reads then refuse only links in the model directory.
func noParentLinks(root string) error {
	for current := root; current != "/"; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil {
			return errors.New("model root path is missing")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("model root path contains a link")
		}
	}
	return nil
}

var errTooManyEntries = errors.New("model directory has too many entries")

// readDirectory reads at most limit entries of one directory without
// following a link. Entries come in name order.
func readDirectory(path string, limit int) ([]os.DirEntry, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, errors.New("model directory is unreadable or a link")
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	entries, err := f.ReadDir(limit + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, errors.New("model directory is unreadable")
	}
	if len(entries) > limit {
		return nil, errTooManyEntries
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}
