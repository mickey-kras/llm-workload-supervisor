package modelcheck

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mickey-kras/llm-workload-supervisor/internal/platform"
)

// FileStat is the file system identity of one model file at check time. The
// launch gate compares it instead of hashing the weights again: a write,
// a replacement or a restored copy changes the inode or the change time,
// which no user process can set back.
type FileStat struct {
	Size       int64  `json:"size"`
	Device     uint64 `json:"device"`
	Inode      uint64 `json:"inode"`
	ModifiedNs int64  `json:"modifiedNs"`
	ChangedNs  int64  `json:"changedNs"`
}

func statOf(f *os.File) (FileStat, error) {
	info, err := f.Stat()
	if err != nil {
		return FileStat{}, err
	}
	identity, ok := platform.IdentityOf(info)
	if !ok {
		return FileStat{}, errors.New("the file has no host identity")
	}
	return FileStat{
		Size: info.Size(), Device: identity.Device, Inode: identity.Inode,
		ModifiedNs: info.ModTime().UnixNano(), ChangedNs: identity.ChangedNs,
	}, nil
}

// errFilesChanged reports that the model files differ from the checked files.
var errFilesChanged = errors.New("the model files changed after the check; check the model again")

// filesUnchanged confirms, without reading file contents, that root holds
// each checked file with its checked file identity. With inView false, root
// holds exactly the checked files.
//
// A layout with the compatible tokenizer needs a view: its files have
// other places in root than in the view.
func filesUnchanged(l layout, stats map[string]FileStat, inView bool) error {
	root := l.root
	if inView {
		return checkedFilesUnchanged(l, stats)
	}
	if err := noParentLinks(root); err != nil || l.compat {
		return errFilesChanged
	}
	entries, err := readDirectory(root, MaxModelFiles+1)
	if err != nil {
		return errFilesChanged
	}
	seen := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() && name == toolMetadata {
			continue
		}
		want, ok := stats[name]
		if !ok {
			return errFilesChanged
		}
		if got, err := statPath(filepath.Join(root, name)); err != nil || got != want {
			return errFilesChanged
		}
		seen++
	}
	if seen != len(stats) {
		return errFilesChanged
	}
	return nil
}

// checkedFilesUnchanged compares each checked file and ignores other
// entries of root.
func checkedFilesUnchanged(l layout, stats map[string]FileStat) error {
	if len(stats) == 0 || noParentLinks(l.root) != nil {
		return errFilesChanged
	}
	// The folder of the compatible tokenizer must still be a real folder.
	if l.compat && noParentLinks(filepath.Join(l.root, CompatDirectory)) != nil {
		return errFilesChanged
	}
	for name, want := range stats {
		if got, err := statPath(l.path(name)); err != nil || got != want {
			return errFilesChanged
		}
	}
	return nil
}

func statPath(path string) (FileStat, error) {
	f, err := openRegular(path)
	if err != nil {
		return FileStat{}, err
	}
	defer f.Close()
	return statOf(f)
}

// validFileStats needs one fingerprint for each recorded file.
func validFileStats(files map[string]string, stats map[string]FileStat) error {
	if stats == nil {
		return nil
	}
	if len(stats) != len(files) {
		return fmt.Errorf("model check record needs one file fingerprint per file")
	}
	for name, stat := range stats {
		if _, ok := files[name]; !ok || stat.Size < 0 || stat.Inode == 0 {
			return fmt.Errorf("model check record has an invalid file fingerprint")
		}
	}
	return nil
}
