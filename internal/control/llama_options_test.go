package control

import (
	"encoding/json"
	"strings"
	"testing"
)

func llamaBinding() NativeModel {
	return NativeModel{
		Runtime: RuntimeLlamaCpp, Instance: "qwen-gguf", Model: "qwen-gguf", Endpoint: "http://127.0.0.1:8003",
		LaunchFile: "/home/u/.config/systemd/user/llama-qwen-gguf.service", LaunchSHA256: strings.Repeat("a", 64),
		ChatTemplateSHA256: strings.Repeat("b", 64), EnvironmentFile: "/home/u/.config/llm-workload-supervisor/llama/qwen-gguf.env",
		Owned: &OwnedLaunch{
			Executable: "/opt/llama.cpp/llama-server", ModelPath: "/models/qwen-gguf", Port: 8003, MaxModelLen: 65536, Alias: "qwen-gguf",
			Llama: &LlamaOptions{File: "qwen-Q6_K.gguf"},
		},
	}
}

func TestLlamaBindingRules(t *testing.T) {
	if err := llamaBinding().validate(); err != nil {
		t.Fatal(err)
	}
	accepted := map[string]func(*NativeModel){
		"all layers":      func(n *NativeModel) { n.Owned.Llama.GPULayers = "all" },
		"no GPU layers":   func(n *NativeModel) { n.Owned.Llama.GPULayers = "0" },
		"some GPU layers": func(n *NativeModel) { n.Owned.Llama.GPULayers = "40" },
		"library path":    func(n *NativeModel) { n.Owned.Llama.LibraryPath = "/opt/llama.cpp/cuda" },
		"eight slots":     func(n *NativeModel) { n.Owned.Llama.Parallel = 8 },
		"template file":   func(n *NativeModel) { n.ChatTemplate = "/models/qwen-gguf/chat_template.jinja" },
		"limits":          func(n *NativeModel) { n.Owned.Limits = fullLimits() },
	}
	for name, change := range accepted {
		t.Run(name, func(t *testing.T) {
			n := llamaBinding()
			change(&n)
			if err := n.validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
	refused := map[string]func(*NativeModel){
		"no owned launch": func(n *NativeModel) { n.Owned = nil },
		"no options":      func(n *NativeModel) { n.Owned.Llama = nil },
		"drop-in": func(n *NativeModel) {
			n.DropIns = []LaunchSource{{Path: "/etc/x.conf", SHA256: strings.Repeat("c", 64)}}
		},
		"not a GGUF file":        func(n *NativeModel) { n.Owned.Llama.File = "model.safetensors" },
		"file in a folder":       func(n *NativeModel) { n.Owned.Llama.File = "sub/model.gguf" },
		"file name with a space": func(n *NativeModel) { n.Owned.Llama.File = "my model.gguf" },
		"negative layers":        func(n *NativeModel) { n.Owned.Llama.GPULayers = "-1" },
		"auto layers":            func(n *NativeModel) { n.Owned.Llama.GPULayers = "auto" },
		"leading zero":           func(n *NativeModel) { n.Owned.Llama.GPULayers = "040" },
		"relative library path":  func(n *NativeModel) { n.Owned.Llama.LibraryPath = "cuda" },
		"two library paths":      func(n *NativeModel) { n.Owned.Llama.LibraryPath = "/opt/a:/opt/b" },
		"library path specifier": func(n *NativeModel) { n.Owned.Llama.LibraryPath = "/opt/%h/cuda" },
		"too many slots":         func(n *NativeModel) { n.Owned.Llama.Parallel = MaxLlamaParallel + 1 },
		"no executable":          func(n *NativeModel) { n.Owned.Executable = "" },
		"vLLM executable":        func(n *NativeModel) { n.Owned.Executable = "/opt/vllm/bin/vllm" },
		"executable argument":    func(n *NativeModel) { n.Owned.Executable = "/opt/llama.cpp/llama-server --tools" },
		"serving options":        func(n *NativeModel) { n.Owned.Serving = ServingOptions{MaxNumSeqs: 8} },
		"compatible tokenizer":   func(n *NativeModel) { n.Owned.TokenizerCompat = true },
		"kernel cache":           func(n *NativeModel) { n.Owned.KernelCacheDirs = true },
		"no alias":               func(n *NativeModel) { n.Owned.Alias = "" },
		"alias is not the model": func(n *NativeModel) { n.Owned.Alias = "other" },
		"no context size":        func(n *NativeModel) { n.Owned.MaxModelLen = 0 },
		"no template pin":        func(n *NativeModel) { n.ChatTemplateSHA256 = "" },
		"template elsewhere":     func(n *NativeModel) { n.ChatTemplate = "/tmp/chat_template.jinja" },
		"no key file":            func(n *NativeModel) { n.EnvironmentFile = "" },
		"key file with a glob":   func(n *NativeModel) { n.EnvironmentFile = "/home/u/keys/*.env" },
		"privileged port":        func(n *NativeModel) { n.Owned.Port = 80; n.Endpoint = "http://127.0.0.1:80" },
		"other endpoint":         func(n *NativeModel) { n.Endpoint = "http://127.0.0.1:9000" },
		"sandbox launcher":       func(n *NativeModel) { n.Owned.ArtifactSandbox, n.Owned.SandboxLauncher = true, true },
		"model view":             func(n *NativeModel) { n.Owned.ModelFiles = "qwen-Q6_K.gguf" },
		"kept cache":             func(n *NativeModel) { n.Owned.KeepCache = true },
		"systemd sandbox":        func(n *NativeModel) { n.Owned.ArtifactSandbox = true },
	}
	for name, change := range refused {
		t.Run(name, func(t *testing.T) {
			n := llamaBinding()
			change(&n)
			if n.validate() == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestLlamaOptionsStayOutOfVLLM(t *testing.T) {
	if !ValidOwnedExecutable(RuntimeLlamaCpp, "/opt/llama.cpp/llama-server") || ValidOwnedExecutable(RuntimeLlamaCpp, "/opt/vllm/bin/vllm") ||
		ValidOwnedExecutable(nativeRuntimeVLLM, "/opt/llama.cpp/llama-server") || ValidOwnedExecutable("ollama", "/usr/bin/ollama") {
		t.Fatal("the executable name does not follow the runtime")
	}
	if got := (LlamaOptions{}).EffectiveParallel(); got != 1 {
		t.Fatalf("default slots = %d", got)
	}
	// A vLLM launch has no llama-server options.
	vllm := NativeModel{
		Runtime: nativeRuntimeVLLM, Instance: "m", Model: "/models/m", Endpoint: "http://127.0.0.1:8000",
		LaunchFile: "/home/u/.config/systemd/user/vllm-m.service", LaunchSHA256: strings.Repeat("a", 64),
		Owned: &OwnedLaunch{ModelPath: "/models/m", Port: 8000},
	}
	if err := vllm.validate(); err != nil {
		t.Fatal(err)
	}
	vllm.Owned.Llama = &LlamaOptions{File: "m.gguf"}
	if vllm.validate() == nil {
		t.Fatal("a vLLM launch accepted llama-server options")
	}
	// The options have one JSON form.
	raw, err := json.Marshal(llamaBinding().Owned)
	if err != nil || !strings.Contains(string(raw), `"llama":{"file":"qwen-Q6_K.gguf"}`) {
		t.Fatalf("JSON = %s, %v", raw, err)
	}
}

func llamaProfile() WorkloadProfile {
	unit := OwnedUnitName("qwen-gguf")
	return WorkloadProfile{
		ID: "qwen-gguf", Label: "Qwen GGUF", Adapter: "systemd", Unit: unit,
		Cgroup:    "/user.slice/user-1000.slice/user@1000.service/app.slice/" + unit,
		HealthURL: "http://127.0.0.1:8003/health", NativeModel: new(llamaBinding()),
	}
}

func TestCatalogAcceptsALlamaLaunchFromVersion9(t *testing.T) {
	p := llamaProfile()
	p.NativeModel.LaunchFile = "/home/u/.config/systemd/user/" + p.Unit
	current := Catalog{Version: CatalogVersionLlama, Profiles: []WorkloadProfile{p}}
	if err := current.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := LowestCatalogVersion(current); got != CatalogVersionLlama {
		t.Fatalf("lowest version = %d", got)
	}
	raw, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	for name, decode := range map[string]func([]byte) (Catalog, error){"current": DecodeCatalogBytes, "stored": DecodeStoredCatalog} {
		decoded, err := decode(raw)
		if err != nil || !decoded.Profiles[0].HasLlama() || decoded.Profiles[0].RemovedRuntime() || decoded.Profiles[0].RetiredBinding() {
			t.Fatalf("%s decode = %+v, %v", name, decoded, err)
		}
	}
	earlier := current
	earlier.Version = CatalogVersionModelView
	if err := earlier.Validate(); err == nil || !strings.Contains(err.Error(), "catalog version 9") {
		t.Fatalf("version 8 = %v", err)
	}
	// The llama.cpp form of an earlier release has no llama-server options.
	// It stays removed: no reader runs it, and setup can still remove it.
	old := strings.Replace(string(raw), `,"llama":{"file":"qwen-Q6_K.gguf"}`, `,"ctxSize":4096,"gpuLayers":99`, 1)
	if old == string(raw) {
		t.Fatal("the test did not change the catalog")
	}
	if _, err := DecodeCatalogBytes([]byte(old)); err == nil || !strings.Contains(err.Error(), "no longer supported") {
		t.Fatalf("earlier llama.cpp form = %v", err)
	}
	stored, err := DecodeStoredCatalog([]byte(old))
	if err != nil || !stored.Profiles[0].RemovedRuntime() || stored.Profiles[0].HasLlama() {
		t.Fatalf("stored earlier form = %+v, %v", stored, err)
	}
	// An unknown field in the options is an error in each reader.
	unknown := strings.Replace(string(raw), `"llama":{`, `"llama":{"tools":"all",`, 1)
	for name, decode := range map[string]func([]byte) (Catalog, error){"current": DecodeCatalogBytes, "stored": DecodeStoredCatalog} {
		if _, err := decode([]byte(unknown)); err == nil {
			t.Fatalf("%s decode accepted an unknown llama-server option", name)
		}
	}
}
