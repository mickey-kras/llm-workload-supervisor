package runtime

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/sandboxlaunch"
)

const execStartDirective = "ExecStart="

// launcherDirectories are the directives of a launch that builds its sandbox
// with the launcher. systemd makes the writable directories; the launcher
// does the rest, so the user manager needs no user namespace.
func launcherDirectories(o control.OwnedLaunch, dir string) string {
	var b strings.Builder
	b.WriteString("RuntimeDirectory=" + dir + "\nRuntimeDirectoryMode=" + sandboxDirectoryMode + "\n")
	if o.KeepCache {
		b.WriteString("CacheDirectory=" + dir + "\nCacheDirectoryMode=" + sandboxDirectoryMode + "\n")
	}
	writeSandboxEnvironment(&b, dir, o.KeepCache, o.KernelCacheDirs)
	return b.String()
}

// sandboxLauncherPrefix is the part of ExecStart before the vLLM command. It
// is empty for a launch whose sandbox systemd builds.
func sandboxLauncherPrefix(n control.NativeModel) (string, error) {
	if !n.Owned.SandboxLauncher {
		return "", nil
	}
	_, writable, cache, err := sandboxWritablePaths(n)
	if err != nil {
		return "", err
	}
	spec := sandboxlaunch.Spec{Model: n.Owned.ModelPath, Writable: []string{writable}}
	if cache != "" {
		spec.Writable = append(spec.Writable, cache)
	}
	for _, name := range n.Owned.ViewFiles() {
		spec.View = append(spec.View, sandboxlaunch.ViewFile{Name: name, Source: n.Owned.ViewSource(name)})
	}
	return sandboxlaunch.Path + " " + strings.Join(spec.Args(), " ") + " ", nil
}

// removeSandboxLauncher leaves the vLLM command for the strict parser. The
// complete unit must also equal its render.
func removeSandboxLauncher(raw []byte, prefix string) ([]byte, error) {
	if prefix == "" {
		return raw, nil
	}
	before, after, found := strings.Cut(string(raw), "\n"+execStartDirective+prefix)
	if !found {
		return nil, ErrLaunchUnsupported
	}
	return []byte(before + "\n" + execStartDirective + after), nil
}

// launcherProperties are the systemctl show values of a launch that uses the
// launcher. The empty values refuse a loaded unit that maps other paths.
func launcherProperties(o control.OwnedLaunch, dir, writable string) (map[string]string, string) {
	properties := map[string]string{
		"Type": "notify", "RuntimeDirectory": dir, "RuntimeDirectoryMode": sandboxDirectoryMode,
		"CacheDirectory": "", "BindReadOnlyPaths": "", "TemporaryFileSystem": "",
	}
	if o.KeepCache {
		properties["CacheDirectory"], properties["CacheDirectoryMode"] = dir, sandboxDirectoryMode
	}
	view := ""
	if o.ViewFiles() != nil {
		view = filepath.Join(writable, modelViewName)
	}
	return properties, view
}

// validateSandboxLauncher applies the trust rule of the vLLM executable to
// the launcher.
func (u parsedLaunchUnit) validateSandboxLauncher(validate func(string) error) error {
	if u.launcherPrefix == "" {
		return nil
	}
	if err := validate(sandboxlaunch.Path); err != nil {
		return fmt.Errorf("%w: the sandbox launcher: %w", ErrLaunchUnsupported, err)
	}
	return nil
}
