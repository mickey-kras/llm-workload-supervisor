package operator

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"github.com/mickey-kras/llm-workload-supervisor/internal/deployment"
	"github.com/mickey-kras/llm-workload-supervisor/internal/platform"
	"github.com/mickey-kras/llm-workload-supervisor/internal/strictjson"
)

// Profile contains deployment paths and resource limits, never the live catalog.
type Profile = deployment.Profile

// LoadProfile resolves the effective account from the OS database, ignoring HOME/XDG.
func LoadProfile() (Profile, error) {
	u, e := user.LookupId(strconv.Itoa(os.Geteuid()))
	if e != nil {
		return Profile{}, e
	}
	if !filepath.IsAbs(u.HomeDir) || filepath.Clean(u.HomeDir) != u.HomeDir {
		return Profile{}, errors.New("invalid account home")
	}
	home, e := openDirectoryChain(u.HomeDir, os.Geteuid())
	if e != nil {
		return Profile{}, e
	}
	return loadProfileFrom(home, os.Geteuid())
}

// trusted checks the owner, the mode and the type of an open profile file
// or of a directory above it.
func trusted(file *os.File, uid int, dir bool) error {
	info, e := file.Stat()
	if e != nil {
		return e
	}
	return trustedInfo(info, uid, dir)
}

func trustedInfo(info os.FileInfo, uid int, dir bool) error {
	owner, ok := platform.FileOwner(info)
	kind := info.Mode().IsRegular()
	if dir {
		kind = info.IsDir()
	}
	if !ok || !kind || info.Mode().Perm()&0o022 != 0 || int(owner) != uid && (!dir || owner != 0) {
		return errors.New("untrusted profile owner, mode or type")
	}
	return nil
}

func openDirectoryChain(path string, uid int) (*os.File, error) {
	return platform.OpenPath(path, true, func(info os.FileInfo, _ bool) error { return trustedInfo(info, uid, true) })
}

// loadProfileFrom reads the profile below the open home directory. It
// closes home.
func loadProfileFrom(home *os.File, uid int) (Profile, error) {
	var p Profile
	current := home
	if e := trusted(current, uid, true); e != nil {
		current.Close()
		return p, e
	}
	for _, part := range []string{".config", "llm-workload-supervisor"} {
		next, e := platform.OpenAt(current, part, true)
		current.Close()
		if e != nil {
			return p, e
		}
		current = next
		if e = trusted(current, uid, true); e != nil {
			current.Close()
			return p, e
		}
	}
	f, e := platform.OpenAt(current, "operator.json", false)
	current.Close()
	if e != nil {
		return p, e
	}
	defer f.Close()
	if e = trusted(f, uid, false); e != nil {
		return p, e
	}
	b, e := io.ReadAll(io.LimitReader(f, MaxRequestBytes+1))
	if e != nil || len(b) > MaxRequestBytes {
		return p, errors.New("profile read limit")
	}
	if _, ok := fields(b, "version", "statePath", "activatedRelease", "systemctlPath", "nvidiaSMIPath", "gpuIndex", "gpuUUID", "capacityHeadroomMiB", "statusTimeoutSeconds", "operationTimeoutSeconds", "limitReserve"); !ok {
		return p, errors.New("invalid profile fields")
	}
	if strictjson.DecodeLimited(bytes.NewReader(b), MaxRequestBytes, &p) != nil {
		return p, errors.New("invalid profile JSON")
	}
	return p, p.Validate()
}
