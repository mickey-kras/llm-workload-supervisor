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
	for key, value := range want {
		if got, ok := parsed.loadedProperties[key]; !ok || got != value {
			t.Errorf("loaded %s = %q; want %q", key, got, value)
		}
	}
	if parsed.modelView != view {
		t.Fatalf("model view = %q", parsed.modelView)
	}
	for _, modified := range []string{
		strings.Replace(string(raw), "BindReadOnlyPaths="+model+"/config.json:%t/"+dir+"/model/config.json\n", "", 1),
		strings.Replace(string(raw), "InaccessiblePaths="+model, "ReadOnlyPaths="+model, 1),
		strings.Replace(string(raw), "/model:ro", "/model", 1),
		strings.Replace(string(raw), "/config.json:%t/", "/.quant_summary.txt:%t/", 1),
	} {
		if _, err := parseOwnedLaunchUnit([]byte(modified), *n); !errors.Is(err, ErrLaunchUnsupported) {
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
