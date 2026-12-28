package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

const sandboxDirectoryMode = "0700"

var sandboxEnvironment = [...]string{
	"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "TMPDIR", "FLASHINFER_WORKSPACE_BASE",
	"HF_HOME", "VLLM_CACHE_ROOT", "CUDA_CACHE_PATH", "TRITON_CACHE_DIR",
}

// kernelCacheEnvironment names the cache and temporary directories of the
// kernel libraries that a launch with kernelCacheDirs points at the unit.
// Humming has no XDG fallback: it writes under the home directory.
var kernelCacheEnvironment = [...]string{"HUMMING_CACHE_DIR", "HUMMING_TMP_DIR"}

// sandboxEnvironmentNames returns the generated sandbox variables of a
// launch in their rendered order. The kernel library variables follow the
// earlier ones, so a launch without them keeps its exact earlier bytes.
func sandboxEnvironmentNames(kernelCacheDirs bool) []string {
	names := sandboxEnvironment[:]
	if kernelCacheDirs {
		names = append(names[:len(names):len(names)], kernelCacheEnvironment[:]...)
	}
	return names
}

// ownedArtifactSandbox renders the sandbox block of an owned launch. For a
// launch with sleep mode, the block ends with the vLLM setting that opens
// the sleep and wake routes.
func ownedArtifactSandbox(n control.NativeModel) (string, error) {
	block, err := artifactSandboxDirectives(n)
	if err != nil || !n.Owned.Serving.SleepMode {
		return block, err
	}
	return block + "Environment=" + control.SleepModeEnvironment + "=1\n", nil
}

func artifactSandboxDirectives(n control.NativeModel) (string, error) {
	model := n.Owned.ModelPath
	if !n.Hardened() || !validSandboxPath(model) || filepath.Dir(n.ChatTemplate) != n.Owned.TemplateDirectory() {
		return "", fmt.Errorf("%w: the artifact sandbox requires a local model directory with its pinned chat template", ErrLaunchUnsupported)
	}
	unit, id := sandboxUnitIdentity(n)
	if !control.ValidInstanceID(string(id)) || control.OwnedUnitName(id) != unit {
		return "", fmt.Errorf("%w: the artifact sandbox requires an owned unit name", ErrLaunchUnsupported)
	}
	dir := sandboxDirectory(unit)
	if n.Owned.SandboxLauncher {
		return launcherDirectories(*n.Owned, dir), nil
	}
	if view := n.Owned.ViewFiles(); view != nil {
		return modelViewSandbox(*n.Owned, dir, view), nil
	}
	var b strings.Builder
	// Keep later host mounts from replacing parts of the read-only model tree.
	b.WriteString("PrivateUsers=yes\nProtectSystem=strict\nMountFlags=private\nReadOnlyPaths=" + model + "\n")
	b.WriteString("ReadWritePaths=%t/" + dir + "\nRuntimeDirectory=" + dir + "\nRuntimeDirectoryMode=" + sandboxDirectoryMode + "\n")
	// A bind to a different destination makes systemd fail unit execution
	// when mount namespacing is unavailable instead of ignoring the sandbox.
	b.WriteString("BindReadOnlyPaths=" + sandboxModelBind(model, "%t/"+dir) + "\n")
	writeSandboxEnvironment(&b, dir, false, false)
	return b.String(), nil
}

// modelViewSandbox renders the sandbox of a launch with a model view. The
// service cannot reach the model directory: it sees only a read-only
// directory that holds the checked files, one bind each, and vLLM serves
// that directory. Other files of the model directory, such as a quantizer
// report, are not in the view.
//
// The home directory is read-only, so the runtime directory is the only
// place that the service can write. With keepCache, the service can also
// write its own cache directory, which keeps the compiled kernels of the
// vLLM, Triton, CUDA and FlashInfer caches after the service stops. With
// kernelCacheDirs, the Humming kernel library uses these directories too.
//
// With the compatible tokenizer, the view shows the files of the
// tokenizer-compat folder at its top level (see OwnedLaunch.ViewSource).
// The Python files of the model are not in the view.
func modelViewSandbox(o control.OwnedLaunch, dir string, view []string) string {
	model, keepCache, kernelCacheDirs := o.ModelPath, o.KeepCache, o.KernelCacheDirs
	var b strings.Builder
	b.WriteString("PrivateUsers=yes\nProtectSystem=strict\nProtectHome=read-only\nMountFlags=private\nInaccessiblePaths=" + model + "\n")
	b.WriteString("ReadWritePaths=%t/" + dir + "\nRuntimeDirectory=" + dir + "\nRuntimeDirectoryMode=" + sandboxDirectoryMode + "\n")
	if keepCache {
		b.WriteString("CacheDirectory=" + dir + "\nCacheDirectoryMode=" + sandboxDirectoryMode + "\n")
	}
	b.WriteString("TemporaryFileSystem=%t/" + dir + "/" + modelViewName + ":ro\n")
	for _, name := range view {
		b.WriteString("BindReadOnlyPaths=" + model + "/" + o.ViewSource(name) + ":%t/" + dir + "/" + modelViewName + "/" + name + "\n")
	}
	writeSandboxEnvironment(&b, dir, keepCache, kernelCacheDirs)
	return b.String()
}

// modelViewName is the directory of the model view in the runtime
// directory of the unit.
const modelViewName = "model"

func writeSandboxEnvironment(b *strings.Builder, dir string, keepCache, kernelCacheDirs bool) {
	for _, name := range sandboxEnvironmentNames(kernelCacheDirs) {
		root := "%t/"
		if keepCache && cacheEnvironment(name) {
			root = "%C/"
		}
		b.WriteString("Environment=" + name + "=" + root + dir + "\n")
	}
}

// cacheEnvironment reports the variables that name a compiled kernel
// cache. With keepCache they name the cache directory of the unit; the
// other variables keep the runtime directory.
func cacheEnvironment(name string) bool {
	switch name {
	case "XDG_CACHE_HOME", "VLLM_CACHE_ROOT", "CUDA_CACHE_PATH", "TRITON_CACHE_DIR", "FLASHINFER_WORKSPACE_BASE", "HUMMING_CACHE_DIR":
		return true
	}
	return false
}

// sandboxCacheRoot is the systemd user cache directory, which %C names in
// the unit.
func sandboxCacheRoot() (string, error) {
	root := os.Getenv("XDG_CACHE_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%w: no home directory for the systemd user cache directory", ErrLaunchUnsupported)
		}
		root = filepath.Join(home, ".cache")
	}
	if !validSandboxPath(root) {
		return "", fmt.Errorf("%w: invalid systemd user cache directory", ErrLaunchUnsupported)
	}
	return root, nil
}

// sandboxRuntimeRoot is the systemd user runtime directory, which %t names
// in the unit.
func sandboxRuntimeRoot() (string, error) {
	root := os.Getenv("XDG_RUNTIME_DIR")
	if root == "" {
		root = "/run/user/" + strconv.Itoa(os.Geteuid())
	}
	if !validSandboxPath(root) {
		return "", fmt.Errorf("%w: invalid systemd user runtime directory", ErrLaunchUnsupported)
	}
	return root, nil
}

// ModelViewDirectory is the directory that vLLM serves in a launch with a
// model view. It exists only in the service's namespace.
func ModelViewDirectory(n control.NativeModel) (string, error) {
	root, err := sandboxRuntimeRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, sandboxDirectory(filepath.Base(n.LaunchFile)), modelViewName), nil
}

func sandboxModelBind(model, runtimeDir string) string {
	return model + ":" + runtimeDir + "/model:rbind"
}

func sandboxUnitIdentity(n control.NativeModel) (string, control.Workload) {
	unit := filepath.Base(n.LaunchFile)
	return unit, control.Workload(strings.TrimSuffix(strings.TrimPrefix(unit, control.OwnedUnitFilePrefix), ".service"))
}

func sandboxDirectory(unit string) string {
	// vLLM creates Unix sockets under TMPDIR. Leave room for its UUID even
	// when a workload uses the longest allowed unit name.
	hash := sha256.Sum256([]byte(unit))
	return fmt.Sprintf("lws-%x", hash[:12])
}

func validSandboxPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" &&
		!strings.ContainsAny(path, launchExpansionCharacters+":;*?[]") &&
		strings.IndexFunc(path, unicode.IsSpace) < 0 && strings.IndexFunc(path, unicode.IsControl) < 0
}

func (u *parsedLaunchUnit) verifyOwnedArtifactSandbox(raw []byte, n control.NativeModel) error {
	unit, id := sandboxUnitIdentity(n)
	expected, err := RenderOwnedUnit(control.WorkloadProfile{ID: id, Unit: unit, NativeModel: &n})
	if err != nil || !bytes.Equal(raw, expected) {
		return ErrLaunchUnsupported
	}
	return u.recordOwnedArtifactSandbox(n)
}

func (u *parsedLaunchUnit) recordOwnedArtifactSandbox(n control.NativeModel) error {
	resolved, err := trustedSandboxModel(n)
	if err != nil {
		return err
	}
	dir, writable, cache, err := sandboxWritablePaths(n)
	if err != nil {
		return err
	}
	for _, excluded := range []string{writable, cache, "/dev", "/proc", "/sys"} {
		if excluded != "" && (sandboxContains(excluded, resolved) || sandboxContains(resolved, excluded)) {
			return fmt.Errorf("%w: model artifacts overlap a writable systemd path", ErrLaunchUnsupported)
		}
	}
	if u.loadedProperties == nil {
		u.loadedProperties = map[string]string{}
	}
	properties, view := loadedSandboxProperties(*n.Owned, dir, writable, cache != "")
	for key, value := range properties {
		u.loadedProperties[key] = value
	}
	u.modelView = view
	if err := u.recordSandboxEnvironment(writable, cache, n.Owned.KernelCacheDirs); err != nil {
		return err
	}
	if !n.Owned.Serving.SleepMode {
		return nil
	}
	if _, found := u.environmentValues[control.SleepModeEnvironment]; found {
		return environmentError(control.SleepModeEnvironment, "overrides the generated sleep mode setting")
	}
	u.environmentValues[control.SleepModeEnvironment] = "1"
	return nil
}

// trustedSandboxModel resolves the model directory of n and requires the
// pinned chat template in it.
func trustedSandboxModel(n control.NativeModel) (string, error) {
	resolved, err := trustPath(n.Owned.ModelPath, kindDir)
	if err != nil {
		return "", err
	}
	template, err := trustPath(n.ChatTemplate, kindFile)
	if err != nil {
		return "", err
	}
	if !sandboxContains(resolved, template) {
		return "", fmt.Errorf("%w: the pinned chat template resolves outside its model directory", ErrLaunchUnsupported)
	}
	return resolved, nil
}

// sandboxWritablePaths returns the sandbox directory name of n, its runtime
// directory and, with keepCache, its cache directory.
func sandboxWritablePaths(n control.NativeModel) (dir, writable, cache string, err error) {
	runtimeRoot, err := sandboxRuntimeRoot()
	if err != nil {
		return "", "", "", err
	}
	dir = sandboxDirectory(filepath.Base(n.LaunchFile))
	writable = filepath.Join(runtimeRoot, dir)
	if n.Owned.KeepCache {
		cacheRoot, err := sandboxCacheRoot()
		if err != nil {
			return "", "", "", err
		}
		cache = filepath.Join(cacheRoot, dir)
	}
	return dir, writable, cache, nil
}

// recordSandboxEnvironment records the generated sandbox variables. The
// cache variables name the cache directory when there is one.
func (u *parsedLaunchUnit) recordSandboxEnvironment(writable, cache string, kernelCacheDirs bool) error {
	if u.environmentValues == nil {
		u.environmentValues = map[string]string{}
	}
	for _, name := range sandboxEnvironmentNames(kernelCacheDirs) {
		if _, found := u.environmentValues[name]; found {
			return environmentError(name, "overrides the generated artifact sandbox")
		}
		u.environmentValues[name] = writable
		if cache != "" && cacheEnvironment(name) {
			u.environmentValues[name] = cache
		}
	}
	return nil
}

// loadedSandboxProperties returns the systemctl show values of the sandbox
// and, for a launch with a model view, the directory that vLLM serves.
func loadedSandboxProperties(o control.OwnedLaunch, dir, writable string, keepCache bool) (map[string]string, string) {
	if o.SandboxLauncher {
		return launcherProperties(o, dir, writable)
	}
	model, view := o.ModelPath, o.ViewFiles()
	properties := map[string]string{
		"Type": "exec", "PrivateUsers": "yes", "ProtectSystem": "strict", "ReadOnlyPaths": model,
		"ReadWritePaths": writable, "RuntimeDirectory": dir, "RuntimeDirectoryMode": sandboxDirectoryMode,
		"BindReadOnlyPaths": sandboxModelBind(model, writable),
		"MountFlags":        "private",
	}
	if view == nil {
		return properties, ""
	}
	viewDir := filepath.Join(writable, modelViewName)
	binds := make([]string, len(view))
	for i, name := range view {
		binds[i] = model + "/" + o.ViewSource(name) + ":" + viewDir + "/" + name + ":rbind"
	}
	properties["ReadOnlyPaths"], properties["InaccessiblePaths"] = "", model
	properties["TemporaryFileSystem"], properties["BindReadOnlyPaths"] = viewDir+":ro", strings.Join(binds, " ")
	properties["ProtectHome"], properties["CacheDirectory"] = "read-only", ""
	if keepCache {
		properties["CacheDirectory"], properties["CacheDirectoryMode"] = dir, sandboxDirectoryMode
	}
	return properties, viewDir
}

func sandboxContains(parent, path string) bool {
	return parent == path || strings.HasPrefix(path, strings.TrimSuffix(parent, "/")+"/")
}

// ErrSandboxNamespace reports that the host refused the namespaces of the
// artifact sandbox, usually because it restricts unprivileged user
// namespaces.
var ErrSandboxNamespace = errors.New("the host does not let the service create the artifact sandbox namespaces; open LLM Workload Setup, click Allow the vLLM sandbox if it shows, then finish setup; or run `sudo /usr/libexec/llm-workload-supervisor/allow-sandbox`")

// exitNamespace is the exit status of a failed namespace setup, from systemd
// and from the sandbox launcher.
const exitNamespace = "226"

// sandboxStartError names the host fix when the unit failed to set up its
// namespaces. Other start failures keep their original error.
func (m *SystemdManager) sandboxStartError(ctx context.Context, unit string, err error) error {
	out, showErr := m.runner.Run(ctx, m.config.SystemctlPath, systemctlUserFlag, "show", "--property=ExecMainStatus", "--", unit)
	if showErr != nil {
		return err
	}
	values, parseErr := ParseUnitProperties(out)
	if parseErr != nil || values["ExecMainStatus"] != exitNamespace {
		return err
	}
	return errors.Join(ErrSandboxNamespace, err)
}
