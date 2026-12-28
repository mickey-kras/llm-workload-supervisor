package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/vllmkey"
)

// llamaArguments renders the llama-server command line of an owned launch
// after the executable. The order is fixed, so the unit has one form.
//
// --offline keeps llama-server from the network, and --no-webui leaves out
// the web interface. The command names no built-in tool, so the server
// cannot run a command or write a file for a client.
func llamaArguments(n control.NativeModel) []string {
	o := n.Owned
	args := []string{
		"--model", filepath.Join(o.ModelPath, o.Llama.File), "--alias", o.Alias,
		"--host", hardenedBindHost, "--port", strconv.Itoa(int(o.Port)),
		"--ctx-size", strconv.FormatUint(uint64(o.MaxModelLen), 10),
		"--parallel", strconv.FormatUint(uint64(o.Llama.EffectiveParallel()), 10),
	}
	if o.Llama.GPULayers != "" {
		args = append(args, "--n-gpu-layers", o.Llama.GPULayers)
	}
	if n.ChatTemplate != "" {
		args = append(args, "--chat-template-file", n.ChatTemplate)
	}
	return append(args, "--jinja", "--offline", "--no-webui")
}

// renderLlamaService renders the key file line and ExecStart of a
// llama-server launch. The key reaches the server only through the
// EnvironmentFile.
func renderLlamaService(n control.NativeModel) (string, error) {
	o := n.Owned
	if o.Llama == nil || o.Llama.Validate() != nil || o.Alias == "" || o.MaxModelLen == 0 || n.EnvironmentFile == "" {
		return "", fmt.Errorf("%w: incomplete llama-server launch", ErrOwnedRender)
	}
	if o.ArtifactSandbox || o.SandboxLauncher || o.ModelFiles != "" || !o.Serving.IsZero() {
		return "", fmt.Errorf("%w: a llama-server launch has no sandbox or vLLM serving options", ErrOwnedRender)
	}
	if !control.ValidOwnedExecutable(n.Runtime, o.Executable) {
		return "", fmt.Errorf("%w: unsupported executable", ErrOwnedRender)
	}
	command := append([]string{o.Executable}, llamaArguments(n)...)
	for _, word := range command {
		if !control.LaunchGrammarExpressible(word) {
			return "", fmt.Errorf("%w: a value of the llama-server launch is not expressible in the unit", ErrOwnedRender)
		}
	}
	return "EnvironmentFile=" + n.EnvironmentFile + "\n" + execStartDirective + strings.Join(command, " ") + "\n", nil
}

// equalsLlamaRender requires the exact rendered unit of a llama-server
// launch. The supervisor owns each such unit, so any other byte is a change:
// an extra option, an environment override such as LLAMA_ARG_TOOLS, or
// another directive. A launch of a different runtime passes.
func equalsLlamaRender(raw []byte, n control.NativeModel) error {
	if n.Runtime != control.RuntimeLlamaCpp {
		return nil
	}
	unit, id := sandboxUnitIdentity(n)
	expected, err := RenderOwnedUnit(control.WorkloadProfile{ID: id, Unit: unit, NativeModel: &n})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLaunchUnsupported, err)
	}
	if !bytes.Equal(raw, expected) {
		return fmt.Errorf("%w: the llama-server unit is not the unit that setup wrote; run setup again for this model", ErrLaunchChanged)
	}
	return nil
}

// qualifyLlamaLaunch checks the files that a llama-server launch needs.
// equalsLlamaRender already proved the command line and the unit.
func qualifyLlamaLaunch(unit parsedLaunchUnit, n control.NativeModel) error {
	if unit.environmentFile != n.EnvironmentFile {
		return fmt.Errorf("%w: the API key file is not the one that setup recorded; run setup again for this model", ErrLaunchUnsupported)
	}
	if !unit.keyFilePending {
		if err := checkNamedKeyFile(n.EnvironmentFile, vllmkey.LlamaName); err != nil {
			return err
		}
	}
	if err := checkLlamaModelFile(filepath.Join(n.Owned.ModelPath, n.Owned.Llama.File)); err != nil {
		return err
	}
	if n.ChatTemplate == "" {
		// The template is in the GGUF file. The model check binds its pin
		// to the digest of that file.
		return nil
	}
	return checkChatTemplate(n.ChatTemplate, n.ChatTemplateSHA256)
}

func checkLlamaModelFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: select an existing local GGUF file and refresh its launch configuration", ErrModelUnavailable)
	}
	if err != nil {
		return markBindingRead(fmt.Errorf("%w: model metadata could not be inspected; check access to the configured local model", ErrLaunchUnsupported), err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: the GGUF file is not a regular file; select a compatible local model", ErrModelUnavailable)
	}
	if _, err := trustPath(path, kindFile); err != nil {
		return markBindingRead(fmt.Errorf("%w: GGUF file: %s", ErrLaunchUnsupported, reasonText(err)), err)
	}
	return nil
}
