package control

import (
	"encoding/hex"
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// LlamaServerName is the file name of the llama.cpp server executable.
const LlamaServerName = "llama-server"

// LlamaTemplateName is the chat template file of a GGUF model folder. A
// launch names it only when the folder has one; without it llama-server
// uses the template in the GGUF file.
const LlamaTemplateName = "chat_template.jinja"

// MaxLlamaParallel bounds the server slots of one llama-server launch.
const MaxLlamaParallel = 64

// LlamaOptions are the llama-server options of an owned launch.
type LlamaOptions struct {
	// File is the GGUF file in the model directory.
	File string `json:"file"`
	// GPULayers is the value of --n-gpu-layers: "all" or a number. Empty
	// leaves the option out, and llama-server then fits the layers to the
	// free GPU memory.
	GPULayers string `json:"gpuLayers,omitempty"`
	// Parallel is the number of server slots, at most MaxLlamaParallel.
	// Zero renders one slot. Each slot gets the context size of the launch.
	Parallel uint32 `json:"parallel,omitempty"`
	// LibraryPath is one directory that the unit sets as LD_LIBRARY_PATH.
	// A llama-server build that does not carry its GPU runtime libraries
	// needs it: without them the server runs on the CPU. Empty sets none.
	LibraryPath string `json:"libraryPath,omitempty"`
}

var llamaGPULayers = regexp.MustCompile(`^(all|0|[1-9][0-9]{0,3})$`)

// Validate checks the options of one llama-server launch.
func (l LlamaOptions) Validate() error {
	if !ValidModelViewName(l.File) || !strings.HasSuffix(l.File, ".gguf") {
		return errors.New("llama-server needs one GGUF file with a plain name")
	}
	if l.GPULayers != "" && !llamaGPULayers.MatchString(l.GPULayers) {
		return errors.New("llama-server GPU layers must be all or a number from 0 to 9999")
	}
	if path := l.LibraryPath; path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || !grammarExpressible(path) || strings.ContainsAny(path, ":*?[]")) {
		return errors.New("the llama-server library path must be one absolute clean literal directory")
	}
	if l.Parallel > MaxLlamaParallel {
		return errors.New("llama-server accepts at most " + strconv.Itoa(MaxLlamaParallel) + " slots")
	}
	return nil
}

// EffectiveParallel is the rendered number of server slots.
func (l LlamaOptions) EffectiveParallel() uint32 {
	if l.Parallel == 0 {
		return 1
	}
	return l.Parallel
}

// validateLlama checks a llama-server binding. The supervisor always owns
// such a launch. The key file and the template pin are needed in each
// profile: the proxy sends the key, and the model check binds the template.
// This version has no sandbox for llama-server.
func (n NativeModel) validateLlama() error {
	o := n.Owned
	if o == nil || o.Llama == nil || len(n.DropIns) > 0 {
		return errors.New("a llama-server binding needs an owned launch with its options and no drop-ins")
	}
	if err := o.Llama.Validate(); err != nil {
		return err
	}
	if !ValidOwnedExecutable(n.Runtime, o.Executable) {
		return errors.New("owned executable must be a supported absolute direct path")
	}
	if !o.Serving.IsZero() || o.TokenizerCompat || o.KernelCacheDirs {
		return errors.New("a llama-server launch accepts no vLLM serving, tokenizer or kernel cache option")
	}
	if o.Alias == "" || o.MaxModelLen == 0 {
		return errors.New("a llama-server launch needs a served model name and a context size")
	}
	if err := n.validateLlamaTemplate(); err != nil {
		return err
	}
	return n.validateLlamaSandbox()
}

func (n NativeModel) validateLlamaTemplate() error {
	hash, err := hex.DecodeString(n.ChatTemplateSHA256)
	if err != nil || len(hash) != 32 || strings.ToLower(n.ChatTemplateSHA256) != n.ChatTemplateSHA256 {
		return errors.New("invalid chat template SHA256")
	}
	if n.ChatTemplate != "" && n.ChatTemplate != filepath.Join(n.Owned.ModelPath, LlamaTemplateName) {
		return errors.New("the chat template of a llama-server launch is " + LlamaTemplateName + " in the model directory")
	}
	key := n.EnvironmentFile
	if !filepath.IsAbs(key) || filepath.Clean(key) != key || !grammarExpressible(key) || strings.ContainsAny(key, "*?[]") {
		return errors.New("the API key file must be an absolute clean literal path with no glob characters")
	}
	return nil
}

// validateLlamaSandbox refuses each sandbox option: the artifact sandbox
// and the model view are built for vLLM, and llama-server has none yet.
func (n NativeModel) validateLlamaSandbox() error {
	o := n.Owned
	if o.ArtifactSandbox || o.SandboxLauncher || o.ModelFiles != "" || o.KeepCache {
		return errors.New("a llama-server launch has no sandbox, model view or kept cache yet")
	}
	return nil
}
