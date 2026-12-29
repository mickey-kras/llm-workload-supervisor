package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/vllmkey"
)

// newLlamaFixture is the owned fixture with a llama.cpp launch.
func newLlamaFixture(t *testing.T) *SystemdManager {
	t.Helper()
	var executable string
	m, runner := newOwnedFixtureWith(t, "http://127.0.0.1:9115", func(o *control.OwnedLaunch) {
		dir := o.ModelPath
		model := filepath.Join(dir, "qwen-gguf")
		if err := os.Mkdir(model, 0o700); err != nil {
			t.Fatal(err)
		}
		executable = filepath.Join(dir, control.LlamaServerName)
		for path, content := range map[string]string{executable: "#!/bin/false\n", filepath.Join(model, "qwen-Q6_K.gguf"): "GGUF"} {
			if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		*o = control.OwnedLaunch{Executable: executable, ModelPath: model, Port: o.Port, MaxModelLen: 65536, Alias: "qwen-gguf",
			Llama: &control.LlamaOptions{File: "qwen-Q6_K.gguf"}}
	}, func(n *control.NativeModel) {
		n.Runtime, n.Model, n.ChatTemplate, n.ChatTemplateSHA256 = control.RuntimeLlamaCpp, n.Owned.Alias, "", strings.Repeat("a", 64)
		if err := os.WriteFile(n.EnvironmentFile, []byte(vllmkey.LlamaName+"="+strings.Repeat("k", 43)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	// The fixture reports its vLLM executable as the loaded command.
	for call, output := range runner.outputs {
		loaded := strings.Replace(string(output), "path="+filepath.Join(filepath.Dir(executable), "vllm")+" ;", "path="+executable+" ;", 1)
		runner.outputs[call] = []byte(loaded)
	}
	return m
}

func TestLlamaBindingVerifiesWithoutAModelView(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	m := newLlamaFixture(t)
	p := m.config.Catalog.Profiles[0]
	if p.HasArtifactSandbox() || !p.HasLlama() {
		t.Fatalf("fixture: %+v", p.NativeModel.Owned)
	}
	if err := m.verifyNativeBinding(context.Background(), p); err != nil {
		t.Fatalf("llama.cpp binding: %v", err)
	}
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatalf("preflight: %v", err)
	}
	// A vLLM launch without the model view stays refused.
	vllm, _ := newOwnedFixtureWith(t, "http://127.0.0.1:9116", func(*control.OwnedLaunch) {})
	if err := vllm.verifyNativeBinding(context.Background(), vllm.config.Catalog.Profiles[0]); !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("vLLM launch without the model view: %v", err)
	}
}
