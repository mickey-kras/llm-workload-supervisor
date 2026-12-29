// Package deployment fences managed desktop state before any migration or effect.
package deployment

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/platform"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	gpuruntime "github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
	"github.com/mickey-kras/llm-workload-supervisor/internal/strictjson"
)

// Release is set identically for all binaries by the release build.
var Release = "dev"

const (
	Suffix    = ".deployment.json"
	stateFile = "state.db"
)

func DefaultStatePath() string {
	if root := os.Getenv("XDG_STATE_HOME"); root != "" {
		return filepath.Join(root, "llm-workload-supervisor", stateFile)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return stateFile
	}
	return filepath.Join(home, ".local", "state", "llm-workload-supervisor", stateFile)
}

// Profile is the operator.json schema shared by setup (the writer) and the
// operator (the reader). capacityHeadroomMiB stays without omitempty to match
// the bytes setup has always written.
type Profile struct {
	Version                 int    `json:"version"`
	StatePath               string `json:"statePath"`
	ActivatedRelease        string `json:"activatedRelease"`
	SystemctlPath           string `json:"systemctlPath"`
	NvidiaSMIPath           string `json:"nvidiaSMIPath"`
	GPUIndex                int    `json:"gpuIndex"`
	GPUUUID                 string `json:"gpuUUID,omitempty"`
	CapacityHeadroomMiB     uint64 `json:"capacityHeadroomMiB"`
	StatusTimeoutSeconds    int    `json:"statusTimeoutSeconds,omitempty"`
	OperationTimeoutSeconds int    `json:"operationTimeoutSeconds,omitempty"`
	// LimitReserve is the room for the supervisor and proxy under the host
	// cap of units with resource limits. Without it, the runtime uses
	// runtime.DefaultLimitReserve. A profile without it keeps its bytes.
	LimitReserve *gpuruntime.LimitReserve `json:"limitReserve,omitempty"`
}

func (p Profile) Validate() error {
	if err := p.ValidateConfiguration(); err != nil {
		return err
	}
	if !releaseToken(p.ActivatedRelease) {
		return errors.New("invalid activated release")
	}
	return nil
}

func (p Profile) ValidateConfiguration() error {
	if p.Version != 1 {
		return errors.New("unsupported profile version")
	}
	if p.GPUIndex < 0 {
		return errors.New("invalid GPU index")
	}
	if p.StatusTimeoutSeconds < 0 || p.StatusTimeoutSeconds > 60 {
		return errors.New("status timeout must be between 0 and 60 seconds")
	}
	if p.OperationTimeoutSeconds < 0 || p.OperationTimeoutSeconds > 1800 {
		return errors.New("operation timeout must be between 0 and 1800 seconds")
	}
	if p.GPUUUID != "" && !control.ValidGPUUUID(p.GPUUUID) {
		return errors.New("invalid GPU UUID")
	}
	if p.LimitReserve != nil {
		if err := p.LimitReserve.Validate(); err != nil {
			return err
		}
	}
	for _, field := range []struct{ name, path string }{
		{"statePath", p.StatePath}, {"systemctlPath", p.SystemctlPath}, {"nvidiaSMIPath", p.NvidiaSMIPath},
	} {
		if !filepath.IsAbs(field.path) || filepath.Clean(field.path) != field.path || field.path == "/" {
			return fmt.Errorf("%s requires an absolute clean path other than root", field.name)
		}
	}
	return nil
}

func releaseToken(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, c := range []byte(s) {
		allowed := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
		if !allowed {
			return false
		}
	}
	return true
}

func (p Profile) SystemdConfig(catalog *control.Catalog) gpuruntime.SystemdConfig {
	return gpuruntime.SystemdConfig{Catalog: catalog, SystemctlPath: p.SystemctlPath, NvidiaSMIPath: p.NvidiaSMIPath, GPUIndex: p.GPUIndex, GPUUUID: p.GPUUUID, CapacityHeadroomMiB: p.CapacityHeadroomMiB, HealthTimeout: 10 * time.Second,
		LimitReserve: p.LimitReserve}
}

type Marker struct {
	Version     int    `json:"version"`
	Release     string `json:"release"`
	Maintenance bool   `json:"maintenance"`
}

// Check must run under the controller gate, before opening the database.
// An absent marker permits legacy CLI deployments, never a managed profile.
func Check(statePath, activatedRelease string) error {
	marker, err := Read(statePath)
	if errors.Is(err, os.ErrNotExist) && activatedRelease == "" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("deployment activation: %w", err)
	}
	if marker.Maintenance {
		return errors.New("deployment is in maintenance; resume setup")
	}
	if marker.Release != Release || (activatedRelease != "" && marker.Release != activatedRelease) {
		return errors.New("installed release is not activated; run setup (downgrade requires compatible restore)")
	}
	// Managed state is created only by explicit setup. Never let an ordinary
	// opener recreate a missing database or repair an untrusted state path.
	path, err := filepath.Abs(statePath)
	if err != nil {
		return fmt.Errorf("managed state path: %w", err)
	}
	file, err := OpenPrivate(path)
	if err != nil {
		return fmt.Errorf("managed state requires an existing private database: %w", err)
	}
	return file.Close()
}

func Read(statePath string) (Marker, error) {
	var marker Marker
	path, err := filepath.Abs(statePath + Suffix)
	if err != nil {
		return marker, err
	}
	file, err := OpenPrivate(path)
	if err != nil {
		return marker, err
	}
	defer file.Close()
	if err := strictjson.DecodeLimited(file, 4096, &marker); err != nil {
		return marker, err
	}
	if marker.Version != 1 || marker.Release == "" {
		return marker, errors.New("invalid deployment marker")
	}
	return marker, nil
}

// Write atomically and durably replaces a private marker; callers hold both gates.
func Write(statePath string, marker Marker) error {
	if marker.Version != 1 || marker.Release == "" {
		return errors.New("invalid deployment marker")
	}
	data, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	return AtomicWrite(statePath+Suffix, data)
}

// AtomicWrite is restricted to setup-owned files in an already trusted directory.
func AtomicWrite(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".setup-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

// OpenPrivate walks trusted directories with no-follow descriptors and returns a
// verified regular file. It neither follows a swapped symlink nor blocks on FIFOs.
func OpenPrivate(path string) (*os.File, error) {
	return platform.OpenPath(path, false, func(info os.FileInfo, last bool) error {
		if !trustedPrivate(info, last) {
			return errors.New("untrusted private file or directory")
		}
		return nil
	})
}

func trustedPrivate(info os.FileInfo, private bool) bool {
	uid, ok := platform.FileOwner(info)
	if !ok {
		return false
	}
	writable := info.Mode().Perm()&0o022 != 0
	if !private && uid == 0 && info.Mode()&os.ModeSticky != 0 {
		writable = false
	}
	ownerTrusted := uid == uint32(os.Geteuid()) || !private && uid == 0
	privateMode := !private || info.Mode().IsRegular() && info.Mode().Perm()&0o077 == 0
	return ownerTrusted && !writable && privateMode
}
