package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/deployment"
	"github.com/mickey-kras/llm-workload-supervisor/internal/modelcheck"
	gpuruntime "github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
)

var ErrManagerCgroupMismatch = errors.New("manager cgroup does not match the running user manager")

// ManagerCgroup asks the running user manager for its root control group so
// owned profiles derive cgroups from the host, not from request input. The
// selected systemctl executable is resolved and trusted before it is invoked.
func (b Backend) ManagerCgroup(ctx context.Context, systemctl string) (string, error) {
	return managerCgroup(ctx, b.runCommand, systemctl)
}

func managerCgroup(ctx context.Context, runCommand func(context.Context, string, ...string) ([]byte, error), systemctl string) (string, error) {
	path, err := exec.LookPath(systemctl)
	if err != nil {
		return "", fmt.Errorf("resolve systemctl executable: %w", err)
	}
	systemctl, err = gpuruntime.ValidateSystemctlExecutable(path)
	if err != nil {
		return "", fmt.Errorf("systemctl executable trust: %w", err)
	}
	out, err := runCommand(ctx, systemctl, "--user", "show", "--property=ControlGroup", "--", "-.slice")
	if err != nil {
		return "", fmt.Errorf("query manager cgroup: %w", err)
	}
	var cgroup string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		value, ok := strings.CutPrefix(line, "ControlGroup=")
		if !ok || value == "" {
			continue
		}
		if cgroup != "" {
			return "", ErrManagerCgroupMismatch
		}
		cgroup = value
	}
	if cgroup == "" {
		return "", ErrManagerCgroupMismatch
	}
	return cgroup, nil
}

// ownedTemplateError explains what to do when the managed launch cannot use
// the chat template file of the model folder. A missing model folder is
// not a missing template, so it gets its own message. A model without the
// file has its template only in a JSON file, so it needs an existing launch
// with --chat-template.
func ownedTemplateError(template string, err error) error {
	folder := filepath.Dir(template)
	if info, statErr := os.Stat(folder); statErr != nil || !info.IsDir() {
		return fmt.Errorf("the model folder %s does not exist or is not a folder: %w", folder, err)
	}
	if _, statErr := os.Lstat(template); errors.Is(statErr, fs.ErrNotExist) {
		return fmt.Errorf("the managed launch needs %s in the model folder: %w. For a model without it, use an existing launch with --chat-template, see docs/MODEL-CHECKS.md#result", ownedChatTemplateName, err)
	}
	return fmt.Errorf("the managed launch cannot use %s in the model folder: %w", ownedChatTemplateName, err)
}

// proposeStateModelServing limits the concurrent sequences of a hybrid
// model that has no limit, so vLLM starts with its state blocks. The limit
// shows in the review, and a limit that the operator set stays. A launch
// without serving options keeps its earlier bytes.
func proposeStateModelServing(owned *control.OwnedLaunch) {
	if owned.Serving.IsZero() || owned.Serving.MaxNumSeqs != 0 || !gpuruntime.ModelHasStateLayers(owned.ModelPath) {
		return
	}
	owned.Serving.MaxNumSeqs = control.StateModelMaxNumSeqs
}

// setReasoningParser selects the reasoning parser of the model architecture.
// Without it, vLLM puts the reasoning of the model in the answer. Setup
// always derives it, so a changed model cannot keep the parser of the
// earlier one. A launch without serving options keeps its earlier bytes.
// An untested selection keeps the parser that the owner named.
func setReasoningParser(owned *control.OwnedLaunch) {
	if owned.Serving.IsZero() || owned.Serving.UntestedParsers {
		return
	}
	owned.Serving.ReasoningParser = ""
	for _, architecture := range modelArchitectures(owned.ModelPath) {
		if parser := control.ReasoningParserFor(architecture); parser != "" {
			owned.Serving.ReasoningParser = parser
			return
		}
	}
}

// ErrKVCacheUntested refuses the fp8 KV cache for a model architecture that
// has no passed run with it.
var ErrKVCacheUntested = errors.New("the fp8 KV cache has no passed run for this model architecture; use auto")

// checkKVCacheModel refuses the fp8 KV cache before setup renders a unit. The
// launch check has the same rule.
func checkKVCacheModel(owned control.OwnedLaunch) error {
	if owned.Serving.KVCacheDType != control.KVCacheDTypeFP8 {
		return nil
	}
	architectures := modelArchitectures(owned.ModelPath)
	if len(architectures) != 1 || !control.KVCacheFP8Tested(architectures[0]) {
		return ErrKVCacheUntested
	}
	return nil
}

// checkToolParserModel refuses a tested tool call parser that is not the
// parser of the model, before setup renders a unit. The launch check has the
// same rule. An untested selection has no model rule.
func checkToolParserModel(owned control.OwnedLaunch) error {
	if owned.Serving.ToolCallParser == "" || owned.Serving.UntestedParsers {
		return nil
	}
	return gpuruntime.CheckToolCallModel(owned.ModelPath, owned.Serving.ToolCallParser)
}

// ErrNoCompatTokenizer refuses a launch with the compatible tokenizer for a
// model folder that has no usable tokenizer-compat folder.
var ErrNoCompatTokenizer = errors.New("the model folder has no usable tokenizer-compat folder with a chat template; turn off the compatible tokenizer, or choose a model that has one")

// proposeCompatTokenizerMode selects the Hugging Face tokenizer mode for a
// launch with the compatible tokenizer. In its automatic mode, vLLM can
// choose the chat encoder of the model, which is Python code that the model
// view does not show. The mode shows in the review.
func proposeCompatTokenizerMode(owned *control.OwnedLaunch) {
	if !owned.TokenizerCompat || owned.Serving.TokenizerMode != "" {
		return
	}
	owned.Serving.Version = control.ServingOptionsVersion
	owned.Serving.TokenizerMode = control.TokenizerModeHF
}

// OwnedProfile synthesizes a catalog profile and its deterministic unit
// rendering from an owned launch draft. The manager cgroup and home directory
// are host facts only setup knows; control validation enforces the derived
// suffixes.
func OwnedProfile(d Draft, managerCgroup, home string) (control.WorkloadProfile, []byte, error) {
	if d.Binding == nil || d.Binding.Owned == nil {
		return control.WorkloadProfile{}, nil, errors.New("draft has no owned launch spec")
	}
	if d.ReferenceKind == "application" && d.Reference != d.Binding.Owned.Executable {
		return control.WorkloadProfile{}, nil, errors.New("selected application does not match the owned executable; select it again")
	}
	if err := validateDraftOwned(d.App, d.Binding.Owned); err != nil {
		return control.WorkloadProfile{}, nil, err
	}
	if d.Binding.Instance == "" {
		return control.WorkloadProfile{}, nil, errors.New("owned drafts require an instance")
	}
	if d.App == control.RuntimeLlamaCpp {
		return llamaOwnedProfile(d, managerCgroup, home)
	}
	owned := control.OwnedLaunch{
		Executable:      d.Binding.Owned.Executable,
		ModelPath:       d.Binding.Owned.ModelPath,
		Port:            d.Binding.Owned.Port,
		MaxModelLen:     d.Binding.Owned.MaxModelLen,
		Alias:           d.Binding.Owned.Alias,
		Limits:          d.Binding.Owned.Limits,
		Serving:         d.Binding.Owned.Serving,
		ArtifactSandbox: true,
		SandboxLauncher: true,
		KeepCache:       d.Binding.Owned.KeepCache,
		TokenizerCompat: d.Binding.Owned.TokenizerCompat,
	}
	if owned.TokenizerCompat && !modelcheck.CompatAvailable(owned.ModelPath) {
		return control.WorkloadProfile{}, nil, ErrNoCompatTokenizer
	}
	proposeStateModelServing(&owned)
	proposeCompatTokenizerMode(&owned)
	setReasoningParser(&owned)
	if err := errors.Join(checkKVCacheModel(owned), checkToolParserModel(owned)); err != nil {
		return control.WorkloadProfile{}, nil, err
	}
	model := ownedProfileModel(owned)
	id := control.Workload(d.ID)
	template := filepath.Join(owned.TemplateDirectory(), ownedChatTemplateName)
	templateSHA256, err := gpuruntime.ChatTemplateSHA256(template)
	if err != nil {
		return control.WorkloadProfile{}, nil, ownedTemplateError(template, err)
	}
	unit := control.OwnedUnitName(id)
	endpoint := "http://127.0.0.1:" + strconv.Itoa(int(owned.Port))
	profile := control.WorkloadProfile{
		ID:        id,
		Label:     d.Label,
		Adapter:   "systemd",
		Unit:      unit,
		HealthURL: endpoint + "/health",
		NativeModel: &control.NativeModel{
			Runtime:    d.App,
			Instance:   d.Binding.Instance,
			Model:      model,
			Endpoint:   endpoint,
			LaunchFile: filepath.Join(home, ".config/systemd/user", unit),
			Owned:      &owned,
			// The hardened launch pins the model's own chat template and reads
			// the API key from a private file that setup creates on apply.
			ChatTemplate:       template,
			ChatTemplateSHA256: templateSHA256,
			EnvironmentFile:    OwnedEnvironmentFile(home, id),
		},
	}
	profile.Cgroup = gpuruntime.OwnedCgroup(managerCgroup, profile)
	deriveModelView(profile.NativeModel)
	raw, err := gpuruntime.RenderOwnedUnit(profile)
	if err != nil {
		return control.WorkloadProfile{}, nil, err
	}
	profile.NativeModel.LaunchSHA256 = digest(raw)
	single := control.Catalog{Profiles: []control.WorkloadProfile{profile}}
	single.Version = control.LowestCatalogVersion(single)
	if err := single.Validate(); err != nil {
		return control.WorkloadProfile{}, nil, fmt.Errorf("owned profile synthesis: %w", err)
	}
	return profile, raw, nil
}

// ownedChatTemplateName is the chat template file in the model folder that an
// owned vLLM launch pins.
const ownedChatTemplateName = "chat_template.jinja"

// OwnedEnvironmentFile is the private file that holds the vLLM API key of an owned
// workload.
func OwnedEnvironmentFile(home string, id control.Workload) string {
	return filepath.Join(home, ".config/llm-workload-supervisor/vllm", string(id)+".env")
}

// deriveModelView lists the model files that the artifact sandbox of n
// binds into its model view, with the files of the compatible tokenizer
// when the launch uses it, so vLLM cannot see the files that the model
// checks leave out, such as a quantizer report. A model directory that
// cannot be read keeps the recorded list; one without its weights or chat
// template gets the whole-directory sandbox, which the model checks then
// refuse.
func deriveModelView(n *control.NativeModel) {
	o := n.Owned
	if !o.ArtifactSandbox || !n.Hardened() {
		o.ModelFiles, o.KeepCache, o.KernelCacheDirs = "", false, false
		return
	}
	names, err := modelcheck.ViewNames(o.ModelPath, o.TokenizerCompat)
	if err != nil {
		o.KeepCache = o.KeepCache && o.ModelFiles != ""
		o.KernelCacheDirs = o.ModelFiles != ""
		return
	}
	files := strings.Fields(names)
	weights := slices.ContainsFunc(files, func(name string) bool { return strings.HasSuffix(name, ".safetensors") })
	if !weights || !slices.Contains(files, filepath.Base(n.ChatTemplate)) {
		names = ""
	}
	// Only the model view sandbox can keep a cache. Its home directory is
	// read-only, so it also names the kernel library directories.
	o.ModelFiles, o.KeepCache = names, o.KeepCache && names != ""
	o.KernelCacheDirs = names != ""
}

func ownedProfileModel(owned control.OwnedLaunch) string {
	if owned.Alias != "" {
		return owned.Alias
	}
	return owned.ModelPath
}

// prepareOwnedBackstops upgrades only the candidate catalog, after proving the
// incoming spec/fingerprint. Accepted catalogs/files remain untouched until the
// existing owned-unit transaction applies the reviewed writes.
func prepareOwnedBackstops(request Request) (Request, error) {
	if err := verifyOwnedBackstopRequest(request); err != nil {
		return request, err
	}
	return deriveOwnedBackstops(request)
}

func verifyOwnedBackstopRequest(request Request) error {
	// Normalization must not turn an unknown version into a known one.
	if !control.SupportedCatalogVersion(request.Catalog.Version) {
		return control.ErrUnsupportedCatalogVersion
	}
	for _, p := range request.Catalog.Profiles {
		if p.NativeModel == nil || p.NativeModel.Owned == nil {
			continue
		}
		if _, err := ownedRenderChecked(p); err != nil {
			return err
		}
	}
	return nil
}

func deriveOwnedBackstops(request Request) (Request, error) {
	request.Catalog = request.Catalog.Clone()
	for i := range request.Catalog.Profiles {
		p := &request.Catalog.Profiles[i]
		if p.NativeModel == nil || p.NativeModel.Owned == nil {
			continue
		}
		p.NativeModel.Owned.Conflicts = request.Catalog.OwnedConflictUnits(*p)
		if !p.HasLlama() {
			// A llama-server launch has no sandbox yet.
			p.NativeModel.Owned.ArtifactSandbox = p.NativeModel.Owned.ArtifactSandbox || p.NativeModel.Hardened()
			p.NativeModel.Owned.SandboxLauncher = p.NativeModel.Owned.ArtifactSandbox
			deriveModelView(p.NativeModel)
		}
		raw, err := gpuruntime.RenderOwnedUnit(*p)
		if err != nil {
			return request, err
		}
		p.NativeModel.LaunchSHA256 = digest(raw)
	}
	// A resumed activation can keep its recorded request, which
	// selectRecordedActivation chooses after the candidate is rendered.
	request.Catalog.Version = control.LowestCatalogVersion(request.Catalog)
	return request, nil
}

// Preserve recorded activation renders during recovery.
func prepareOwnedBackstopsForActivation(home string, request Request) (Request, error) {
	if err := verifyOwnedBackstopRequest(request); err != nil {
		return request, err
	}
	// A historical activation can prove its original rendering even when
	// a fresh sandboxed candidate cannot be rendered.
	candidate, candidateErr := deriveOwnedBackstops(request)
	retries := []Request{request}
	if candidateErr == nil {
		retries = append(retries, candidate)
	}
	root := filepath.Join(home, ".config/llm-workload-supervisor")
	marker, err := deployment.Read(request.Profile.StatePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return request, err
	}
	if marker.Maintenance {
		saved, err := privateRead(filepath.Join(root, "activation.json"))
		if err != nil {
			return request, err
		}
		return selectRecordedActivation(saved, retries)
	}
	journal, present, err := readOwnedUnitJournal(root)
	if err != nil {
		return request, err
	}
	if present && journal.StatePath == request.Profile.StatePath {
		retry, matched, err := prepareOwnedBackstopsForJournal(home, root, journal, retries)
		if err != nil || matched {
			return retry, err
		}
	}
	return candidate, candidateErr
}

func prepareValidatedOwnedBackstopsForActivation(home string, request Request) (Request, error) {
	request, err := prepareOwnedBackstopsForActivation(home, request)
	if err != nil {
		return request, err
	}
	return request, Validate(request)
}

// Without a maintenance fence, unit proofs precede the saved request check.
func prepareOwnedBackstopsForJournal(home, root string, journal unitJournal, retries []Request) (Request, bool, error) {
	for _, retry := range retries {
		matches, err := pendingOwnedRetryUnits(home, journal, retry)
		if err != nil || matches {
			return retry, matches, err
		}
	}
	saved, err := privateRead(filepath.Join(root, "activation.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Request{}, false, nil
	}
	if err != nil {
		return Request{}, false, err
	}
	return matchingRecordedActivation(saved, retries)
}

func selectRecordedActivation(saved []byte, retries []Request) (Request, error) {
	request, matched, err := matchingRecordedActivation(saved, retries)
	if err == nil && !matched {
		return Request{}, errors.New("interrupted activation must resume its original request")
	}
	return request, err
}

// Both forms must pass the existing serialized-request equality contract.
func matchingRecordedActivation(saved []byte, retries []Request) (Request, bool, error) {
	var progress activation
	if err := json.Unmarshal(saved, &progress); err != nil {
		return Request{}, false, err
	}
	recorded, _ := json.Marshal(progress.Request)
	for _, retry := range retries {
		encoded, _ := json.Marshal(retry)
		if digest(recorded) == digest(encoded) {
			return retry, true, nil
		}
	}
	return Request{}, false, nil
}

// Pruned journals omit units whose writes never landed.
func pendingOwnedRetryUnits(home string, journal unitJournal, request Request) (bool, error) {
	if journal.Phase != ownedJournalPending || len(journal.Writes) == 0 {
		return false, nil
	}
	requested := map[string]control.WorkloadProfile{}
	for _, p := range request.Catalog.Profiles {
		if p.NativeModel != nil && p.NativeModel.Owned != nil {
			requested[p.Unit] = p
		}
	}
	for unit, hash := range journal.Writes {
		p, found := requested[unit]
		if !found || p.NativeModel.LaunchSHA256 != hash {
			return false, nil
		}
	}
	if len(requested) == len(journal.Writes) {
		return true, nil
	}
	accepted, err := ReadCatalog(context.Background(), request.Profile.StatePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return pendingOwnedRetryPrunedUnits(home, journal, requested, accepted.Catalog)
}

func pendingOwnedRetryPrunedUnits(home string, journal unitJournal, requested map[string]control.WorkloadProfile, accepted control.Catalog) (bool, error) {
	for unit := range requested {
		if _, journaled := journal.Writes[unit]; journaled {
			continue
		}
		matches, err := pendingOwnedRetryPrunedUnit(home, unit, accepted)
		if err != nil || !matches {
			return false, err
		}
	}
	return true, nil
}

// A pruned write may be absent or still have the accepted catalog's bytes.
func pendingOwnedRetryPrunedUnit(home, unit string, accepted control.Catalog) (bool, error) {
	raw, fileErr := privateRead(filepath.Join(ownedUnitDirectory(home), unit))
	if fileErr != nil && !errors.Is(fileErr, os.ErrNotExist) {
		return false, fileErr
	}
	if errors.Is(fileErr, os.ErrNotExist) {
		return true, nil
	}
	prior, found := ownedProfileForUnit(accepted, unit)
	if !found {
		return false, nil
	}
	proof, err := ownedRenderChecked(prior)
	if err != nil {
		return false, err
	}
	return digest(raw) == digest(proof), nil
}
