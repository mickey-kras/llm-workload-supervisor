package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

const viewFiles = "chat_template.jinja config.json model.safetensors"

func TestOwnedModelViewRenderAndParse(t *testing.T) {
	root := t.TempDir()
	model := filepath.Join(root, "model")
	if err := os.Mkdir(model, 0o700); err != nil {
		t.Fatal(err)
	}
	p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: model, Port: 9100, ArtifactSandbox: true, ModelFiles: viewFiles})
	n := p.NativeModel
	if err := os.WriteFile(n.ChatTemplate, []byte("template"), 0o600); err != nil {
		t.Fatal(err)
	}
	runtimeRoot := filepath.Join(root, "run")
	t.Setenv("XDG_RUNTIME_DIR", runtimeRoot)
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	const dir = "lws-a5300679297dd25314e5f11f"
	view := filepath.Join(runtimeRoot, dir, "model")
	for _, line := range []string{
		"InaccessiblePaths=" + model, "TemporaryFileSystem=%t/" + dir + "/model:ro",
		"BindReadOnlyPaths=" + model + "/chat_template.jinja:%t/" + dir + "/model/chat_template.jinja",
		"BindReadOnlyPaths=" + model + "/config.json:%t/" + dir + "/model/config.json",
		"BindReadOnlyPaths=" + model + "/model.safetensors:%t/" + dir + "/model/model.safetensors",
	} {
		if !strings.Contains(string(raw), "\n"+line+"\n") {
			t.Errorf("model view line %q missing", line)
		}
	}
	for _, line := range []string{"ReadOnlyPaths=" + model, "BindReadOnlyPaths=" + model + ":"} {
		if strings.Contains(string(raw), "\n"+line) {
			t.Errorf("model view unit keeps the whole-directory line %q", line)
		}
	}
	exec := "serve " + view + " --host 127.0.0.1 --port 9100 --load-format safetensors --chat-template " + view + "/chat_template.jinja --served-model-name " + model
	if !strings.Contains(string(raw), exec) {
		t.Fatalf("ExecStart does not serve the view:\n%s", raw)
	}
	parsed, err := parseOwnedLaunchUnit(raw, *n)
	if err != nil {
		t.Fatal(err)
	}
	writable := filepath.Join(runtimeRoot, dir)
	want := map[string]string{
		"InaccessiblePaths": model, "ReadOnlyPaths": "", "TemporaryFileSystem": view + ":ro",
		"BindReadOnlyPaths": model + "/chat_template.jinja:" + view + "/chat_template.jinja:rbind " + model + "/config.json:" + view + "/config.json:rbind " + model + "/model.safetensors:" + view + "/model.safetensors:rbind",
		"ReadWritePaths":    writable,
	}
	checkLoadedProperties(t, parsed.loadedProperties, want)
	if parsed.modelView != view {
		t.Fatalf("model view = %q", parsed.modelView)
	}
	checkTamperedModelViewsRejected(t, string(raw), model, dir, *n)
}

// checkLoadedProperties checks that every wanted loaded property is present
// with its value.
func checkLoadedProperties(t *testing.T, loaded, want map[string]string) {
	t.Helper()
	for key, value := range want {
		if got, ok := loaded[key]; !ok || got != value {
			t.Errorf("loaded %s = %q; want %q", key, got, value)
		}
	}
}

// checkTamperedModelViewsRejected checks that the parser rejects a model view
// unit with a missing bind, a readable model folder, a writable view or a
// file that is not on the approved list.
func checkTamperedModelViewsRejected(t *testing.T, unit, model, dir string, n control.NativeModel) {
	t.Helper()
	for _, modified := range []string{
		strings.Replace(unit, "BindReadOnlyPaths="+model+"/config.json:%t/"+dir+"/model/config.json\n", "", 1),
		strings.Replace(unit, "InaccessiblePaths="+model, "ReadOnlyPaths="+model, 1),
		strings.Replace(unit, "/model:ro", "/model", 1),
		strings.Replace(unit, "/config.json:%t/", "/.quant_summary.txt:%t/", 1),
	} {
		if _, err := parseOwnedLaunchUnit([]byte(modified), n); !errors.Is(err, ErrLaunchUnsupported) {
			t.Fatalf("modified model view unit accepted: %v", err)
		}
	}
}

func TestOwnedModelViewQualifiesTheViewFiles(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	m, r := newOwnedFixtureWith(t, "http://127.0.0.1:9112", func(o *control.OwnedLaunch) {
		o.ArtifactSandbox, o.ModelFiles = true, viewFiles
	})
	p := m.config.Catalog.Profiles[0]
	ctx := context.Background()
	if err := m.verifyNativeBinding(ctx, p); err != nil {
		t.Fatalf("model view binding = %v", err)
	}
	command := r.calls[len(r.calls)-1]
	good := string(r.outputs[command])
	for _, key := range []string{"InaccessiblePaths", "TemporaryFileSystem", "BindReadOnlyPaths"} {
		t.Run(key, func(t *testing.T) {
			checkSandboxReadbackKey(t, m, r, p.ID, command, good, key)
		})
	}
	// The qualification reads the chat template that the view shows.
	if err := os.WriteFile(p.NativeModel.ChatTemplate, []byte("{{ other }}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readVerifiedNativeLaunch(*p.NativeModel, m.nativeExecutableValidator); !errors.Is(err, ErrLaunchChanged) {
		t.Fatalf("changed template behind the view = %v; want ErrLaunchChanged", err)
	}
}

func TestOwnedModelViewNeedsTheTemplateAndWeights(t *testing.T) {
	for name, files := range map[string]string{
		"no template":   "config.json model.safetensors",
		"no weights":    "chat_template.jinja config.json",
		"out of order":  "config.json chat_template.jinja model.safetensors",
		"space in name": "chat_template.jinja config.json model.safetensors  x",
		"colon in name": "chat_template.jinja config.json model.safetensors x:y",
	} {
		t.Run(name, func(t *testing.T) {
			p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: "/models/vision", Port: 9100, ArtifactSandbox: true, ModelFiles: files})
			c := control.Catalog{Version: control.CatalogVersionModelView, Profiles: []control.WorkloadProfile{p}}
			if err := c.Validate(); err == nil {
				t.Fatalf("model view %q validated", files)
			}
		})
	}
	p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: "/models/vision", Port: 9100, ModelFiles: viewFiles})
	if p.HasModelView() || slices.Equal(p.NativeModel.Owned.ViewFiles(), nil) {
		t.Fatal("a view without the artifact sandbox must not count as a model view")
	}
}

func TestOwnedModelViewProtectsHomeAndKeepsCacheOnRequest(t *testing.T) {
	root := t.TempDir()
	model := filepath.Join(root, "model")
	if err := os.Mkdir(model, 0o700); err != nil {
		t.Fatal(err)
	}
	runtimeRoot, cacheRoot := filepath.Join(root, "run"), filepath.Join(root, "cache")
	t.Setenv("XDG_RUNTIME_DIR", runtimeRoot)
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	const dir = "lws-a5300679297dd25314e5f11f"
	for _, keep := range []bool{false, true} {
		checkModelViewUnit(t, model, runtimeRoot, cacheRoot, dir, keep)
	}
	// The whole-directory sandbox keeps its earlier bytes.
	p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: model, Port: 9100, ArtifactSandbox: true})
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "ProtectHome") || strings.Contains(string(raw), "CacheDirectory") {
		t.Fatalf("whole-directory sandbox changed:\n%s", raw)
	}
}

// checkModelViewUnit renders one model view unit and checks the read-only home,
// the cache directory and the sandbox environment for one keepCache choice.
func checkModelViewUnit(t *testing.T, model, runtimeRoot, cacheRoot, dir string, keep bool) {
	t.Helper()
	p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: model, Port: 9100, ArtifactSandbox: true, ModelFiles: viewFiles, KeepCache: keep})
	n := p.NativeModel
	if err := os.WriteFile(n.ChatTemplate, []byte("template"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	unit := string(raw)
	if !strings.Contains(unit, "\nProtectSystem=strict\nProtectHome=read-only\n") {
		t.Fatalf("model view unit leaves the home directory writable:\n%s", unit)
	}
	if got := strings.Contains(unit, "\nCacheDirectory="+dir+"\nCacheDirectoryMode=0700\n"); got != keep {
		t.Fatalf("keepCache %v: cache directory in unit = %v", keep, got)
	}
	parsed, err := parseOwnedLaunchUnit(raw, *n)
	if err != nil {
		t.Fatal(err)
	}
	wantCache := ""
	if keep {
		wantCache = dir
	}
	if parsed.loadedProperties["ProtectHome"] != "read-only" || parsed.loadedProperties["CacheDirectory"] != wantCache {
		t.Fatalf("keepCache %v: loaded properties = %v", keep, parsed.loadedProperties)
	}
	for _, name := range sandboxEnvironment {
		want, line := expectedSandboxValue(name, runtimeRoot, cacheRoot, dir, keep)
		if parsed.environmentValues[name] != want || !strings.Contains(unit, "\n"+line) {
			t.Errorf("keepCache %v: %s = %q", keep, name, parsed.environmentValues[name])
		}
	}
	if _, err := parseOwnedLaunchUnit([]byte(strings.Replace(unit, "ProtectHome=read-only\n", "", 1)), *n); !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("keepCache %v: unit without ProtectHome accepted: %v", keep, err)
	}
}

// expectedSandboxValue gives the resolved value and the unit line of one
// sandbox environment variable.
func expectedSandboxValue(name, runtimeRoot, cacheRoot, dir string, keep bool) (string, string) {
	if keep && cacheEnvironment(name) {
		return filepath.Join(cacheRoot, dir), "Environment=" + name + "=%C/" + dir + "\n"
	}
	return filepath.Join(runtimeRoot, dir), "Environment=" + name + "=%t/" + dir + "\n"
}

func TestOwnedKeepCacheNeedsAModelView(t *testing.T) {
	p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: "/models/vision", Port: 9100, ArtifactSandbox: true, KeepCache: true})
	c := control.Catalog{Version: control.CatalogVersionModelView, Profiles: []control.WorkloadProfile{p}}
	if err := c.Validate(); err == nil {
		t.Fatal("keepCache without a model view validated")
	}
}

func TestOwnedModelViewQualifiesTheCacheDirectory(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	t.Setenv("XDG_CACHE_HOME", "/home/operator/.cache")
	m, r := newOwnedFixtureWith(t, "http://127.0.0.1:9113", func(o *control.OwnedLaunch) {
		o.ArtifactSandbox, o.ModelFiles, o.KeepCache = true, viewFiles, true
	})
	p := m.config.Catalog.Profiles[0]
	if err := m.verifyNativeBinding(context.Background(), p); err != nil {
		t.Fatalf("keepCache binding = %v", err)
	}
	command := r.calls[len(r.calls)-1]
	good := string(r.outputs[command])
	for _, key := range []string{"ProtectHome", "CacheDirectory", "CacheDirectoryMode"} {
		t.Run(key, func(t *testing.T) {
			checkSandboxReadbackKey(t, m, r, p.ID, command, good, key)
		})
	}
}
