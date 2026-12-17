//go:build systemd_integration

package supervisor

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	gpuruntime "github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
)

// TestSystemdOwnedVLLMModelView starts a real unit with a model view: the
// service sees only the checked files, read-only, and cannot reach the
// model folder or the left-out quantizer report in it.
func TestSystemdOwnedVLLMModelView(t *testing.T) {
	systemdCommand(t, "show", "--property=ControlGroup", "--value", "--", "-.slice")
	dir := t.TempDir()
	model := filepath.Join(dir, "model")
	if err := os.Mkdir(model, 0o700); err != nil {
		t.Fatal(err)
	}
	workload := control.Workload(fmt.Sprintf("view-%d-%d", os.Getpid(), time.Now().UnixNano()))
	unit := control.OwnedUnitName(workload)
	executable := filepath.Join(dir, "vllm")
	template := filepath.Join(model, "chat_template.jinja")
	key := filepath.Join(dir, "vllm.env")
	launch := filepath.Join(dir, unit)
	const templateContents = "{{ messages }}"
	// $2 is the model view; the served model name is the model folder.
	// Each distinct exit status names the check that failed.
	const probe = `#!/bin/sh
set -eu
view=$2
template=""
folder=""
while [ $# -gt 0 ]; do
  case $1 in
    --chat-template) template=$2; shift ;;
    --served-model-name) folder=$2; shift ;;
  esac
  shift
done
[ "$(cat "$view/model.safetensors")" = weights ] || exit 40
[ "$(cat "$view/config.json")" = "{}" ] || exit 41
[ "$template" = "$view/chat_template.jinja" ] && [ -r "$template" ] || exit 42
[ ! -e "$view/.quant_summary.txt" ] || exit 43
[ "$(ls -A "$view" | tr '\n' ' ')" = "chat_template.jinja config.json model.safetensors " ] || exit 44
if ls "$folder" >/dev/null 2>&1; then exit 45; fi
if cat "$folder/.quant_summary.txt" >/dev/null 2>&1; then exit 46; fi
if touch "$view/new.safetensors" 2>/dev/null; then exit 47; fi
if ( : > "$view/model.safetensors" ) 2>/dev/null; then exit 48; fi
[ "${TMPDIR:-}" = "$RUNTIME_DIRECTORY" ] && printf temp > "$TMPDIR/qualification-temp" || exit 49
: > "$RUNTIME_DIRECTORY/qualification-ready"
exec /usr/bin/sleep infinity
`
	artifacts := map[string]string{
		filepath.Join(model, "model.safetensors"):  "weights",
		filepath.Join(model, "config.json"):        "{}",
		filepath.Join(model, ".quant_summary.txt"): "quantizer table",
		template:   templateContents,
		key:        "VLLM_API_KEY=fixture-only-key\n",
		executable: probe,
	}
	writeSandboxArtifacts(t, artifacts, executable)
	profile := control.WorkloadProfile{ID: workload, Unit: unit, NativeModel: &control.NativeModel{
		Runtime: "vllm", Instance: "fixture", LaunchFile: launch, ChatTemplate: template,
		ChatTemplateSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(templateContents))),
		EnvironmentFile:    key,
		Owned: &control.OwnedLaunch{ModelPath: model, Executable: executable, Port: 9100, ArtifactSandbox: true,
			ModelFiles: "chat_template.jinja config.json model.safetensors"},
	}}
	rendered, err := gpuruntime.RenderOwnedUnit(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launch, rendered, 0o600); err != nil {
		t.Fatal(err)
	}
	systemdCommand(t, "link", launch)
	t.Cleanup(func() {
		systemdCommand(t, "stop", unit)
		systemdCommand(t, "disable", unit)
		systemdCommand(t, "daemon-reload")
	})
	systemdCommand(t, "daemon-reload")
	startSandboxUnit(t, unit)

	runtimeRoot := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeRoot == "" {
		runtimeRoot = fmt.Sprintf("/run/user/%d", os.Geteuid())
	}
	runtimeDirectory := systemdCommand(t, "show", "--property=RuntimeDirectory", "--value", unit)
	writable := filepath.Join(runtimeRoot, runtimeDirectory)
	waitSandboxReady(t, unit, filepath.Join(writable, "qualification-ready"))
	view := writable + "/model"
	properties := systemdCommand(t, "show", "--property=InaccessiblePaths", "--property=TemporaryFileSystem",
		"--property=BindReadOnlyPaths", "--property=ReadOnlyPaths", unit)
	for _, property := range []string{
		"InaccessiblePaths=" + model, "TemporaryFileSystem=" + view + ":ro", "ReadOnlyPaths=",
		"BindReadOnlyPaths=" + model + "/chat_template.jinja:" + view + "/chat_template.jinja:rbind " +
			model + "/config.json:" + view + "/config.json:rbind " + model + "/model.safetensors:" + view + "/model.safetensors:rbind",
	} {
		if !slices.Contains(strings.Split(properties, "\n"), property) {
			t.Errorf("loaded unit missing %q in:\n%s", property, properties)
		}
	}
	artifacts[launch] = string(rendered)
	checkSandboxArtifactsUnchanged(t, artifacts)
}
