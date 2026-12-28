package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/vllmkey"
)

func llamaRenderProfile(owned *control.OwnedLaunch) control.WorkloadProfile {
	p := ownedRenderProfile(control.RuntimeLlamaCpp, "qwen-gguf", owned)
	p.NativeModel.Model = owned.Alias
	p.NativeModel.ChatTemplate = ""
	p.NativeModel.EnvironmentFile = "/home/u/.config/llm-workload-supervisor/llama/qwen-gguf.env"
	return p
}

func llamaOwned() *control.OwnedLaunch {
	return &control.OwnedLaunch{
		Executable: "/opt/llama.cpp/llama-server", ModelPath: "/models/qwen-gguf", Port: 9200, MaxModelLen: 65536, Alias: "qwen-gguf",
		Llama: &control.LlamaOptions{File: "qwen-Q6_K.gguf"},
	}
}

func TestRenderLlamaUnitGolden(t *testing.T) {
	const head = "[Unit]\nDescription=Supervisor-owned llama.cpp launch for qwen-gguf\n"
	const service = "\n[Service]\nType=simple\nRestart=no\n"
	const key = "EnvironmentFile=/home/u/.config/llm-workload-supervisor/llama/qwen-gguf.env\n"
	const command = "ExecStart=/opt/llama.cpp/llama-server --model /models/qwen-gguf/qwen-Q6_K.gguf --alias qwen-gguf --host 127.0.0.1 --port 9200"
	const tail = " --jinja --offline --no-webui\n"
	uuid := "GPU-01234567-89ab-cdef-0123-456789abcdef"
	cases := map[string]struct {
		change func(*control.WorkloadProfile)
		want   string
	}{
		"default": {func(*control.WorkloadProfile) {}, head + service + key + command + " --ctx-size 65536 --parallel 1" + tail},
		"all layers and slots": {func(p *control.WorkloadProfile) {
			p.NativeModel.Owned.Llama.GPULayers, p.NativeModel.Owned.Llama.Parallel = "all", 4
		}, head + service + key + command + " --ctx-size 262144 --parallel 4 --n-gpu-layers all" + tail},
		"split and template": {func(p *control.WorkloadProfile) {
			p.NativeModel.Owned.Llama.GPULayers = "40"
			p.NativeModel.ChatTemplate = "/models/qwen-gguf/chat_template.jinja"
		}, head + service + key + command + " --ctx-size 65536 --parallel 1 --n-gpu-layers 40 --chat-template-file /models/qwen-gguf/chat_template.jinja" + tail},
		"library path": {func(p *control.WorkloadProfile) {
			p.NativeModel.Owned.Llama.LibraryPath = "/opt/llama.cpp/cuda"
		}, head + service + "Environment=LD_LIBRARY_PATH=/opt/llama.cpp/cuda\n" + key + command + " --ctx-size 65536 --parallel 1" + tail},
		"GPU and peers": {func(p *control.WorkloadProfile) {
			p.NativeModel.GPUUUID = uuid
			p.NativeModel.Owned.Conflicts = "lws-owned-a.service lws-owned-z.service"
		}, head + "Conflicts=lws-owned-a.service lws-owned-z.service\nAfter=lws-owned-a.service\n" + service +
			"Environment=CUDA_VISIBLE_DEVICES=" + uuid + "\n" + key + command + " --ctx-size 65536 --parallel 1" + tail},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := llamaRenderProfile(llamaOwned())
			c.change(&p)
			raw, err := RenderOwnedUnit(p)
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != c.want {
				t.Fatalf("rendered:\n%s\nwant:\n%s", raw, c.want)
			}
			if err := p.NativeModel.Owned.Llama.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRenderLlamaUnitRefusesAnIncompleteLaunch(t *testing.T) {
	cases := map[string]func(*control.NativeModel){
		"no options":      func(n *control.NativeModel) { n.Owned.Llama = nil },
		"no key file":     func(n *control.NativeModel) { n.EnvironmentFile = "" },
		"no alias":        func(n *control.NativeModel) { n.Owned.Alias = "" },
		"no context size": func(n *control.NativeModel) { n.Owned.MaxModelLen = 0 },
		"vLLM executable": func(n *control.NativeModel) { n.Owned.Executable = "/opt/vllm/bin/vllm" },
		"no executable":   func(n *control.NativeModel) { n.Owned.Executable = "" },
		"sandbox":         func(n *control.NativeModel) { n.Owned.ArtifactSandbox = true },
		"serving options": func(n *control.NativeModel) { n.Owned.Serving = control.ServingOptions{MaxNumSeqs: 8} },
		"alias with a space": func(n *control.NativeModel) {
			n.Owned.Alias = "qwen gguf --tools all"
		},
		"file outside the folder": func(n *control.NativeModel) { n.Owned.Llama.File = "../other.gguf" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			p := llamaRenderProfile(llamaOwned())
			change(p.NativeModel)
			if raw, err := RenderOwnedUnit(p); !errors.Is(err, ErrOwnedRender) {
				t.Fatalf("rendered %q, %v", raw, err)
			}
		})
	}
}

// failsWith reports a render qualification error that names cause. That
// error keeps the text of its cause and not its type.
func failsWith(err, cause error) bool {
	return errors.Is(err, ErrOwnedRender) && strings.Contains(err.Error(), cause.Error())
}

// llamaDiskProfile is a llama-server launch whose files exist.
func llamaDiskProfile(t *testing.T) control.WorkloadProfile {
	t.Helper()
	dir := t.TempDir()
	executable := filepath.Join(dir, control.LlamaServerName)
	model := filepath.Join(dir, "qwen-gguf")
	keyFile := filepath.Join(dir, "llama.env")
	if err := os.Mkdir(model, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		executable: "#!/bin/false\n", filepath.Join(model, "qwen-Q6_K.gguf"): "GGUF",
		filepath.Join(model, control.LlamaTemplateName): "{{ messages }}",
		keyFile: vllmkey.LlamaName + "=" + strings.Repeat("k", 43) + "\n",
	}
	for path, content := range files {
		mode := os.FileMode(0o600)
		if path == executable {
			mode = 0o700
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	owned := llamaOwned()
	owned.Executable, owned.ModelPath = executable, model
	p := llamaRenderProfile(owned)
	p.NativeModel.EnvironmentFile = keyFile
	return p
}

func TestLlamaUnitQualifiesOnlyAsRendered(t *testing.T) {
	p := llamaDiskProfile(t)
	if err := QualifyOwnedUnit(p); err != nil {
		t.Fatal(err)
	}
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	changes := map[string]string{
		"tools option":         strings.Replace(string(raw), " --no-webui", " --no-webui --tools all", 1),
		"network model":        strings.Replace(string(raw), " --offline", "", 1),
		"all interfaces":       strings.Replace(string(raw), "--host 127.0.0.1", "--host 0.0.0.0", 1),
		"environment option":   strings.Replace(string(raw), "EnvironmentFile=", "Environment=LLAMA_ARG_TOOLS=all\nEnvironmentFile=", 1),
		"library path":         strings.Replace(string(raw), "EnvironmentFile=", "Environment=LD_LIBRARY_PATH=/tmp\nEnvironmentFile=", 1),
		"start command":        strings.Replace(string(raw), "ExecStart=", "ExecStartPre=/bin/true\nExecStart=", 1),
		"other model":          strings.Replace(string(raw), "qwen-Q6_K.gguf", "other.gguf", 1),
		"install section":      string(raw) + "\n[Install]\nWantedBy=default.target\n",
		"second key file line": string(raw) + "EnvironmentFile=/tmp/other.env\n",
	}
	for name, changed := range changes {
		t.Run(name, func(t *testing.T) {
			if changed == string(raw) {
				t.Fatal("the test did not change the unit")
			}
			if err := qualifyOwnedRender([]byte(changed), *p.NativeModel, validateNativeExecutable, false); !failsWith(err, ErrLaunchChanged) {
				t.Fatalf("changed unit: %v", err)
			}
		})
	}
}

func TestLlamaUnitNeedsItsFiles(t *testing.T) {
	t.Run("template file pin", func(t *testing.T) {
		p := llamaDiskProfile(t)
		template := filepath.Join(p.NativeModel.Owned.ModelPath, control.LlamaTemplateName)
		digest, err := ChatTemplateSHA256(template)
		if err != nil {
			t.Fatal(err)
		}
		p.NativeModel.ChatTemplate, p.NativeModel.ChatTemplateSHA256 = template, digest
		if err := QualifyOwnedUnit(p); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(template, []byte("{{ other }}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := QualifyOwnedUnit(p); !failsWith(err, ErrLaunchChanged) {
			t.Fatalf("changed template: %v", err)
		}
	})
	t.Run("library path", func(t *testing.T) {
		p := llamaDiskProfile(t)
		libraries := filepath.Join(filepath.Dir(p.NativeModel.Owned.ModelPath), "cuda")
		p.NativeModel.Owned.Llama.LibraryPath = libraries
		if err := QualifyOwnedUnit(p); err == nil {
			t.Fatal("a missing library directory qualified")
		}
		if err := os.Mkdir(libraries, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := QualifyOwnedUnit(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(libraries, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := QualifyOwnedUnit(p); err == nil {
			t.Fatal("a library directory that each user can write qualified")
		}
	})
	t.Run("missing GGUF file", func(t *testing.T) {
		p := llamaDiskProfile(t)
		if err := os.Remove(filepath.Join(p.NativeModel.Owned.ModelPath, "qwen-Q6_K.gguf")); err != nil {
			t.Fatal(err)
		}
		if err := QualifyOwnedUnit(p); !failsWith(err, ErrModelUnavailable) {
			t.Fatalf("missing file: %v", err)
		}
	})
	t.Run("GGUF name is a folder", func(t *testing.T) {
		p := llamaDiskProfile(t)
		file := filepath.Join(p.NativeModel.Owned.ModelPath, "qwen-Q6_K.gguf")
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(file, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := QualifyOwnedUnit(p); !failsWith(err, ErrModelUnavailable) {
			t.Fatalf("folder: %v", err)
		}
	})
	t.Run("vLLM key variable", func(t *testing.T) {
		p := llamaDiskProfile(t)
		if err := os.WriteFile(p.NativeModel.EnvironmentFile, []byte(vllmkey.Name+"="+strings.Repeat("k", 43)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := QualifyOwnedUnit(p); err == nil {
			t.Fatal("a key file for vLLM qualified a llama-server launch")
		}
	})
	t.Run("key file that apply creates", func(t *testing.T) {
		p := llamaDiskProfile(t)
		if err := os.Remove(p.NativeModel.EnvironmentFile); err != nil {
			t.Fatal(err)
		}
		if err := QualifyOwnedUnitBeforeKey(p); err != nil {
			t.Fatal(err)
		}
		if err := QualifyOwnedUnit(p); err == nil {
			t.Fatal("full qualification accepted a missing key file")
		}
	})
	t.Run("missing executable", func(t *testing.T) {
		p := llamaDiskProfile(t)
		if err := os.Remove(p.NativeModel.Owned.Executable); err != nil {
			t.Fatal(err)
		}
		if err := QualifyOwnedUnit(p); err == nil {
			t.Fatal("a missing executable qualified")
		}
	})
}
