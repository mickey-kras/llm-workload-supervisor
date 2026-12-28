package setup

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/modelcheck"
	gpuruntime "github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
)

// defaultLlamaContext is the context size of a llama.cpp draft that names
// none. llama-server would use the full context of the model, which can
// need more memory than the host has.
const defaultLlamaContext = 32768

// llamaOwnedProfile synthesizes the catalog profile and the unit of a
// llama.cpp draft. The model folder holds one GGUF file. The launch names
// the chat_template.jinja file of the folder when the folder has one; if
// not, llama-server uses the template in the GGUF file. The profile pins
// the template in both cases.
//
// The served name is the alias, or the workload ID: a path is not a usable
// model name for a client.
func llamaOwnedProfile(d Draft, managerCgroup, home string) (control.WorkloadProfile, []byte, error) {
	draft := d.Binding.Owned
	files, err := modelcheck.GGUFLaunch(context.Background(), draft.ModelPath)
	if err != nil {
		return control.WorkloadProfile{}, nil, fmt.Errorf("the model folder of %s: %w", d.ID, err)
	}
	options := control.LlamaOptions{}
	if draft.Llama != nil {
		options = *draft.Llama
	}
	options.File = files.File
	owned := control.OwnedLaunch{
		Executable: draft.Executable, ModelPath: draft.ModelPath, Port: draft.Port, MaxModelLen: draft.MaxModelLen,
		Alias: draft.Alias, Limits: draft.Limits, Llama: &options,
	}
	if owned.Alias == "" {
		owned.Alias = d.ID
	}
	if owned.MaxModelLen == 0 {
		owned.MaxModelLen = defaultLlamaContext
	}
	id := control.Workload(d.ID)
	unit := control.OwnedUnitName(id)
	endpoint := "http://127.0.0.1:" + strconv.Itoa(int(owned.Port))
	native := &control.NativeModel{
		Runtime: control.RuntimeLlamaCpp, Instance: d.Binding.Instance, Model: owned.Alias, Endpoint: endpoint,
		LaunchFile: filepath.Join(home, ".config/systemd/user", unit), Owned: &owned,
		ChatTemplateSHA256: files.Pin, EnvironmentFile: OwnedEnvironmentFile(home, id),
	}
	if files.Sidecar {
		native.ChatTemplate = filepath.Join(owned.ModelPath, control.LlamaTemplateName)
	}
	profile := control.WorkloadProfile{ID: id, Label: d.Label, Adapter: "systemd", Unit: unit, HealthURL: endpoint + "/health", NativeModel: native}
	profile.Cgroup = gpuruntime.OwnedCgroup(managerCgroup, profile)
	raw, err := gpuruntime.RenderOwnedUnit(profile)
	if err != nil {
		return control.WorkloadProfile{}, nil, err
	}
	native.LaunchSHA256 = digest(raw)
	single := control.Catalog{Profiles: []control.WorkloadProfile{profile}}
	single.Version = control.LowestCatalogVersion(single)
	if err := single.Validate(); err != nil {
		return control.WorkloadProfile{}, nil, fmt.Errorf("owned profile synthesis: %w", err)
	}
	return profile, raw, nil
}
