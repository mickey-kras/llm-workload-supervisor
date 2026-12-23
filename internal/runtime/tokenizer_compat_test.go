package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

const compatViewFiles = "chat_template.jinja config.json model.safetensors tokenizer.json tokenizer_config.json"

// compatRenderProfile is a view launch with the compatible tokenizer: its
// pinned chat template is the one in the tokenizer-compat folder.
func compatRenderProfile(model string) control.WorkloadProfile {
	p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: model, Port: 9100, ArtifactSandbox: true, ModelFiles: compatViewFiles, TokenizerCompat: true})
	p.NativeModel.ChatTemplate = filepath.Join(model, control.TokenizerCompatDirectory, "chat_template.jinja")
	return p
}

// The view of a launch with the compatible tokenizer binds the files of
// tokenizer-compat at its top level, and the other files from the model
// folder.
func TestOwnedTokenizerCompatRenderAndParse(t *testing.T) {
	root := t.TempDir()
	model := filepath.Join(root, "model")
	compat := filepath.Join(model, control.TokenizerCompatDirectory)
	if err := os.MkdirAll(compat, 0o700); err != nil {
		t.Fatal(err)
	}
	p := compatRenderProfile(model)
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
		"InaccessiblePaths=" + model,
		"BindReadOnlyPaths=" + compat + "/chat_template.jinja:%t/" + dir + "/model/chat_template.jinja",
		"BindReadOnlyPaths=" + model + "/config.json:%t/" + dir + "/model/config.json",
		"BindReadOnlyPaths=" + model + "/model.safetensors:%t/" + dir + "/model/model.safetensors",
		"BindReadOnlyPaths=" + compat + "/tokenizer.json:%t/" + dir + "/model/tokenizer.json",
		"BindReadOnlyPaths=" + compat + "/tokenizer_config.json:%t/" + dir + "/model/tokenizer_config.json",
	} {
		if !strings.Contains(string(raw), "\n"+line+"\n") {
			t.Errorf("view line %q missing in:\n%s", line, raw)
		}
	}
	for _, line := range []string{"BindReadOnlyPaths=" + model + "/tokenizer.json:", "BindReadOnlyPaths=" + model + "/chat_template.jinja:", "/" + control.TokenizerCompatDirectory + "\n", ".py"} {
		if strings.Contains(string(raw), line) {
			t.Errorf("view unit has %q:\n%s", line, raw)
		}
	}
	if exec := "serve " + view + " --host 127.0.0.1 --port 9100 --load-format safetensors --chat-template " + view + "/chat_template.jinja --served-model-name " + model; !strings.Contains(string(raw), exec) {
		t.Fatalf("ExecStart does not serve the view:\n%s", raw)
	}
	parsed, err := parseOwnedLaunchUnit(raw, *n)
	if err != nil {
		t.Fatal(err)
	}
	checkLoadedProperties(t, parsed.loadedProperties, map[string]string{
		"InaccessiblePaths": model,
		"BindReadOnlyPaths": compat + "/chat_template.jinja:" + view + "/chat_template.jinja:rbind " + model + "/config.json:" + view + "/config.json:rbind " +
			model + "/model.safetensors:" + view + "/model.safetensors:rbind " + compat + "/tokenizer.json:" + view + "/tokenizer.json:rbind " +
			compat + "/tokenizer_config.json:" + view + "/tokenizer_config.json:rbind",
	})
	// A unit that binds the top-level tokenizer is not the unit of this
	// launch, and neither is the unit of the launch without the option.
	top := strings.Replace(string(raw), compat+"/tokenizer.json:", model+"/tokenizer.json:", 1)
	if _, err := parseOwnedLaunchUnit([]byte(top), *n); !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("unit with the top-level tokenizer accepted: %v", err)
	}
	without := *n
	owned := *n.Owned
	owned.TokenizerCompat = false
	without.Owned = &owned
	if _, err := parseOwnedLaunchUnit(raw, without); !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("launch without the option accepted the unit: %v", err)
	}
}

func TestOwnedTokenizerCompatNeedsItsTemplateAndAView(t *testing.T) {
	valid := func(change func(*control.WorkloadProfile)) error {
		p := compatRenderProfile("/models/vision")
		p.Label, p.Adapter, p.Cgroup, p.HealthURL = "Vision", "systemd", "/user.test/app.slice/"+p.Unit, p.NativeModel.Endpoint+"/health"
		p.NativeModel.Owned.Alias, p.NativeModel.LaunchSHA256 = p.NativeModel.Model, strings.Repeat("a", 64)
		change(&p)
		c := control.Catalog{Version: control.CatalogVersionModelView, Profiles: []control.WorkloadProfile{p}}
		return c.Validate()
	}
	if err := valid(func(*control.WorkloadProfile) {}); err != nil {
		t.Fatalf("launch with the compatible tokenizer = %v", err)
	}
	for name, change := range map[string]func(*control.WorkloadProfile){
		"template in the model folder": func(p *control.WorkloadProfile) {
			p.NativeModel.ChatTemplate = "/models/vision/chat_template.jinja"
		},
		"no view": func(p *control.WorkloadProfile) { p.NativeModel.Owned.ModelFiles = "" },
		"template of the folder without the option": func(p *control.WorkloadProfile) {
			p.NativeModel.Owned.TokenizerCompat = false
		},
	} {
		if err := valid(change); err == nil {
			t.Errorf("%s validated", name)
		}
	}
	// The render refuses a template that is not in the folder too.
	p := compatRenderProfile("/models/vision")
	p.NativeModel.ChatTemplate = "/models/vision/chat_template.jinja"
	if _, err := RenderOwnedUnit(p); !errors.Is(err, ErrOwnedRender) && !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("render with the top-level template = %v", err)
	}
	o := control.OwnedLaunch{ModelPath: "/m", TokenizerCompat: true}
	if o.ViewSource("tokenizer.json") != "tokenizer-compat/tokenizer.json" || o.ViewSource("config.json") != "config.json" || o.TemplateDirectory() != "/m/tokenizer-compat" {
		t.Fatalf("sources = %q %q %q", o.ViewSource("tokenizer.json"), o.ViewSource("config.json"), o.TemplateDirectory())
	}
	o.TokenizerCompat = false
	if o.ViewSource("tokenizer.json") != "tokenizer.json" || o.TemplateDirectory() != "/m" {
		t.Fatal("a launch without the option reads the model folder")
	}
}

// The loaded unit must bind the files of the compatible tokenizer, and
// the qualification reads the chat template of that folder.
func TestOwnedTokenizerCompatBindingVerifies(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	var template string
	m, r := newOwnedFixtureWith(t, "http://127.0.0.1:9114", func(o *control.OwnedLaunch) {
		o.ArtifactSandbox, o.ModelFiles, o.TokenizerCompat = true, compatViewFiles, true
		compat := filepath.Join(o.ModelPath, control.TokenizerCompatDirectory)
		template = filepath.Join(compat, "chat_template.jinja")
		if err := os.Mkdir(compat, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(template, []byte("{{ messages }}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}, func(n *control.NativeModel) { n.ChatTemplate = template })
	p := m.config.Catalog.Profiles[0]
	if err := m.verifyNativeBinding(context.Background(), p); err != nil {
		t.Fatalf("binding with the compatible tokenizer = %v", err)
	}
	command := r.calls[len(r.calls)-1]
	checkSandboxReadbackKey(t, m, r, p.ID, command, string(r.outputs[command]), "BindReadOnlyPaths")
	if err := os.WriteFile(template, []byte("{{ other }}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readVerifiedNativeLaunch(*p.NativeModel, m.nativeExecutableValidator); !errors.Is(err, ErrLaunchChanged) {
		t.Fatalf("changed template of the compatible tokenizer = %v; want ErrLaunchChanged", err)
	}
}
