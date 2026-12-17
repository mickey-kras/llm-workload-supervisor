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

func ownedArtifactSandbox(n control.NativeModel) (string, error) {
	model := n.Owned.ModelPath
	if !n.Hardened() || !validSandboxPath(model) || filepath.Dir(n.ChatTemplate) != model {
		return "", fmt.Errorf("%w: the artifact sandbox requires a local model directory with its pinned chat template", ErrLaunchUnsupported)
	}
	unit, id := sandboxUnitIdentity(n)
	if !control.ValidInstanceID(string(id)) || control.OwnedUnitName(id) != unit {
		return "", fmt.Errorf("%w: the artifact sandbox requires an owned unit name", ErrLaunchUnsupported)
	}
	dir := sandboxDirectory(unit)
	if view := n.Owned.ViewFiles(); view != nil {
		return modelViewSandbox(model, dir, view), nil
	}
	var b strings.Builder
	// Keep later host mounts from replacing parts of the read-only model tree.
	b.WriteString("PrivateUsers=yes\nProtectSystem=strict\nMountFlags=private\nReadOnlyPaths=" + model + "\n")
	b.WriteString("ReadWritePaths=%t/" + dir + "\nRuntimeDirectory=" + dir + "\nRuntimeDirectoryMode=" + sandboxDirectoryMode + "\n")
	// A bind to a different destination makes systemd fail unit execution
	// when mount namespacing is unavailable instead of ignoring the sandbox.
	b.WriteString("BindReadOnlyPaths=" + sandboxModelBind(model, "%t/"+dir) + "\n")
	writeSandboxEnvironment(&b, dir)
	return b.String(), nil
}

// modelViewSandbox renders the sandbox of a launch with a model view. The
// service cannot reach the model directory: it sees only a read-only
// directory that holds the checked files, one bind each, and vLLM serves
// that directory. Other files of the model directory, such as a quantizer
// report, are not in the view.
func modelViewSandbox(model, dir string, view []string) string {
	var b strings.Builder
	b.WriteString("PrivateUsers=yes\nProtectSystem=strict\nMountFlags=private\nInaccessiblePaths=" + model + "\n")
	b.WriteString("ReadWritePaths=%t/" + dir + "\nRuntimeDirectory=" + dir + "\nRuntimeDirectoryMode=" + sandboxDirectoryMode + "\n")
	b.WriteString("TemporaryFileSystem=%t/" + dir + "/" + modelViewName + ":ro\n")
	for _, name := range view {
		b.WriteString("BindReadOnlyPaths=" + model + "/" + name + ":%t/" + dir + "/" + modelViewName + "/" + name + "\n")
	}
	writeSandboxEnvironment(&b, dir)
	return b.String()
}

// modelViewName is the directory of the model view in the runtime
// directory of the unit.
const modelViewName = "model"

func writeSandboxEnvironment(b *strings.Builder, dir string) {
	for _, name := range sandboxEnvironment {
		b.WriteString("Environment=" + name + "=%t/" + dir + "\n")
	}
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
	model := n.Owned.ModelPath
	resolved, err := trustPath(model, kindDir)
	if err != nil {
		return err
	}
	template, err := trustPath(n.ChatTemplate, kindFile)
	if err != nil {
		return err
	}
	if !sandboxContains(resolved, template) {
		return fmt.Errorf("%w: the pinned chat template resolves outside its model directory", ErrLaunchUnsupported)
	}
	runtimeRoot, err := sandboxRuntimeRoot()
	if err != nil {
		return err
	}
	dir := sandboxDirectory(filepath.Base(n.LaunchFile))
	writable := filepath.Join(runtimeRoot, dir)
	for _, excluded := range []string{writable, "/dev", "/proc", "/sys"} {
		if sandboxContains(excluded, resolved) || sandboxContains(resolved, excluded) {
			return fmt.Errorf("%w: model artifacts overlap a writable systemd path", ErrLaunchUnsupported)
		}
	}

	if u.loadedProperties == nil {
		u.loadedProperties = map[string]string{}
	}
	properties, view := loadedSandboxProperties(model, dir, writable, n.Owned.ViewFiles())
	for key, value := range properties {
		u.loadedProperties[key] = value
	}
	u.modelView = view
	if u.environmentValues == nil {
		u.environmentValues = map[string]string{}
	}
	for _, name := range sandboxEnvironment {
		if _, found := u.environmentValues[name]; found {
			return environmentError(name, "overrides the generated artifact sandbox")
		}
		u.environmentValues[name] = writable
	}
	return nil
}

// loadedSandboxProperties returns the systemctl show values of the sandbox
// and, for a launch with a model view, the directory that vLLM serves.
func loadedSandboxProperties(model, dir, writable string, view []string) (map[string]string, string) {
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
		binds[i] = model + "/" + name + ":" + viewDir + "/" + name + ":rbind"
	}
	properties["ReadOnlyPaths"], properties["InaccessiblePaths"] = "", model
	properties["TemporaryFileSystem"], properties["BindReadOnlyPaths"] = viewDir+":ro", strings.Join(binds, " ")
	return properties, viewDir
}

func sandboxContains(parent, path string) bool {
	return parent == path || strings.HasPrefix(path, strings.TrimSuffix(parent, "/")+"/")
}

// ErrSandboxNamespace reports that systemd could not create the namespaces of
// the artifact sandbox, usually because the host restricts unprivileged user
// namespaces.
var ErrSandboxNamespace = errors.New("the host does not let the systemd user manager create the artifact sandbox namespaces; install /usr/share/llm-workload-supervisor/apparmor/llm-workload-supervisor-systemd-user in /etc/apparmor.d, load it with `sudo apparmor_parser --replace`, then restart the user manager")

// exitNamespace is the systemd exit status of a failed namespace setup.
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
