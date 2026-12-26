package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/sandboxlaunch"
)

// launcherProfile is a managed launch with its model files on disk.
func launcherProfile(t *testing.T, files string, keep bool) (p control.WorkloadProfile, runtimeRoot, cacheRoot string) {
	t.Helper()
	root := t.TempDir()
	model := filepath.Join(root, "model")
	if err := os.Mkdir(model, 0o700); err != nil {
		t.Fatal(err)
	}
	runtimeRoot, cacheRoot = filepath.Join(root, "run"), filepath.Join(root, "cache")
	t.Setenv("XDG_RUNTIME_DIR", runtimeRoot)
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	p = ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: model, Port: 9100, ArtifactSandbox: true, SandboxLauncher: true, ModelFiles: files, KeepCache: keep, KernelCacheDirs: files != ""})
	if err := os.WriteFile(p.NativeModel.ChatTemplate, []byte("template"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p, runtimeRoot, cacheRoot
}

func TestSandboxLauncherRenderAndParse(t *testing.T) {
	const dir = "lws-a5300679297dd25314e5f11f"
	for _, tc := range []struct {
		name, files string
		keep        bool
	}{{"model view", viewFiles, false}, {"model view with cache", viewFiles, true}, {"whole directory", "", false}} {
		t.Run(tc.name, func(t *testing.T) {
			p, runtimeRoot, cacheRoot := launcherProfile(t, tc.files, tc.keep)
			n := p.NativeModel
			raw, err := RenderOwnedUnit(p)
			if err != nil {
				t.Fatal(err)
			}
			unit, writable := string(raw), filepath.Join(runtimeRoot, dir)
			want := "\nExecStart=/usr/bin/llm-sandbox-launch --model=" + n.Owned.ModelPath + " --writable=" + writable
			if tc.keep {
				want += " --writable=" + filepath.Join(cacheRoot, dir)
			}
			for _, name := range n.Owned.ViewFiles() {
				want += " --view=" + name
			}
			want += " -- " + OwnedExecutable(*n) + " serve "
			if !strings.Contains(unit, want) || !strings.Contains(unit, "\nType=notify\n") || strings.Contains(unit, "\nCacheDirectory=") != tc.keep {
				t.Fatalf("unit does not contain %q:\n%s", want, unit)
			}
			// The user manager must need no namespace for this unit.
			for _, directive := range []string{"Private", "Protect", "MountFlags", "ReadOnlyPaths", "ReadWritePaths", "InaccessiblePaths", "BindReadOnlyPaths", "TemporaryFileSystem"} {
				if strings.Contains(unit, "\n"+directive) {
					t.Errorf("unit has %s", directive)
				}
			}
			parsed, err := parseOwnedLaunchUnit(raw, *n)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(unit, "\nExecStart="+parsed.launcherPrefix+parsed.execStart+"\n") || !strings.HasPrefix(parsed.execStart, OwnedExecutable(*n)+" serve ") {
				t.Fatalf("command = %q after %q", parsed.execStart, parsed.launcherPrefix)
			}
			if parsed.loadedProperties["Type"] != "notify" || parsed.loadedProperties["RuntimeDirectory"] != dir || parsed.loadedProperties["CacheDirectory"] != map[bool]string{true: dir}[tc.keep] {
				t.Fatalf("properties = %v", parsed.loadedProperties)
			}
			if bind, checked := parsed.loadedProperties["BindReadOnlyPaths"]; !checked || bind != "" {
				t.Fatal("a loaded path mapping passes")
			}
			if (parsed.modelView != "") != (tc.files != "") {
				t.Fatalf("model view = %q", parsed.modelView)
			}
			for name, edited := range map[string]string{
				"no launcher":    strings.Replace(unit, parsed.launcherPrefix, "", 1),
				"other model":    strings.Replace(unit, "--model=", "--model=/other", 1),
				"more writable":  strings.Replace(unit, " -- ", " --writable=/home -- ", 1),
				"other type":     strings.Replace(unit, "Type=notify", "Type=exec", 1),
				"extra property": unit + "BindPaths=/home\n",
			} {
				if _, err := parseOwnedLaunchUnit([]byte(edited), *n); !errors.Is(err, ErrLaunchUnsupported) {
					t.Errorf("%s accepted: %v", name, err)
				}
			}
		})
	}
}

// A unit of an earlier release keeps its exact bytes, so setup can prove it
// before it replaces it.
func TestSandboxLauncherKeepsEarlierUnits(t *testing.T) {
	p, _, _ := launcherProfile(t, viewFiles, false)
	p.NativeModel.Owned.SandboxLauncher = false
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	if unit := string(raw); strings.Contains(unit, "llm-sandbox-launch") || !strings.Contains(unit, "\nPrivateUsers=yes\n") || !strings.Contains(unit, "\nType=exec\n") {
		t.Fatalf("earlier unit changed:\n%s", unit)
	}
	parsed, err := parseOwnedLaunchUnit(raw, *p.NativeModel)
	if err != nil || parsed.launcherPrefix != "" {
		t.Fatalf("earlier unit: prefix %q, %v", parsed.launcherPrefix, err)
	}
}

func TestSandboxLauncherMustBeTrusted(t *testing.T) {
	p, _, _ := launcherProfile(t, viewFiles, false)
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseOwnedLaunchUnit(raw, *p.NativeModel)
	if err != nil {
		t.Fatal(err)
	}
	refused := errors.New("refused")
	validate := func(path string) error {
		if path == sandboxlaunch.Path {
			return refused
		}
		return nil
	}
	if err := qualifyParsedLaunch(parsed, *p.NativeModel, validate); !errors.Is(err, refused) || !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("untrusted launcher = %v", err)
	}
}

func TestLoadedSandboxLauncherCommandMustMatch(t *testing.T) {
	launch := parsedLaunchUnit{launcherPrefix: "/usr/bin/llm-sandbox-launch --model=/m -- ", execStart: "/opt/vllm serve /m"}
	loaded := func(command string) map[string]string {
		path, _, _ := strings.Cut(command, " ")
		return map[string]string{"NeedDaemonReload": "no", "ExecStart": "{ path=" + path + " ; argv[]=" + command + " ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }"}
	}
	if err := checkLoadedLaunch(loaded(launch.launcherPrefix+launch.execStart), launch); err != nil {
		t.Fatal(err)
	}
	if err := checkLoadedLaunch(loaded(launch.execStart), launch); !errors.Is(err, ErrLaunchChanged) {
		t.Fatalf("a loaded command without the launcher = %v", err)
	}
}

func TestSandboxLauncherRefusesUnusableDirectories(t *testing.T) {
	p, _, _ := launcherProfile(t, viewFiles, true)
	for _, name := range []string{"XDG_RUNTIME_DIR", "XDG_CACHE_HOME"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "relative")
			if _, err := RenderOwnedUnit(p); !errors.Is(err, ErrOwnedRender) {
				t.Fatalf("render = %v", err)
			}
		})
	}
}
