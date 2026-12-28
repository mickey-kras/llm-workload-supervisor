package control

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/mickey-kras/llm-workload-supervisor/internal/strictjson"
)

const nativeRuntimeVLLM = "vllm"

// RuntimeLlamaCpp names llama-server. The catalog does not accept it yet:
// the checks of a launch are still those of vLLM.
const RuntimeLlamaCpp = "llama.cpp"

// NativeModel binds an existing per-model service to its runtime API identity.
// Each model requires its own unit.
type NativeModel struct {
	GPUUUID      string         `json:"gpuUUID,omitempty"`
	Runtime      string         `json:"runtime"`
	Instance     string         `json:"instance"`
	Model        string         `json:"model"`
	Endpoint     string         `json:"endpoint"`
	LaunchFile   string         `json:"launchFile"`
	LaunchSHA256 string         `json:"launchSHA256"`
	DropIns      []LaunchSource `json:"dropIns,omitempty"`
	Owned        *OwnedLaunch   `json:"owned,omitempty"`
	// ChatTemplate and ChatTemplateSHA256 pin the --chat-template file of the
	// launch. EnvironmentFile is the path of the private systemd EnvironmentFile
	// that sets VLLM_API_KEY; the binding never holds the key itself.
	// The catalog accepts a profile without them, but a launch without them
	// never qualifies: setup records them for every new vLLM binding.
	ChatTemplate       string `json:"chatTemplate,omitempty"`
	ChatTemplateSHA256 string `json:"chatTemplateSHA256,omitempty"`
	EnvironmentFile    string `json:"environmentFile,omitempty"`
}

// Hardened reports whether the binding records the pinned chat template and
// the API key file that a hardened vLLM launch needs.
func (n NativeModel) Hardened() bool {
	return n.ChatTemplate != "" && n.ChatTemplateSHA256 != "" && n.EnvironmentFile != ""
}

// NeedsKeyFile reports a binding whose launch reads its API key from the
// private key file: a hardened vLLM launch and each llama-server launch.
func (n NativeModel) NeedsKeyFile() bool {
	return n.Hardened() || (n.Runtime == RuntimeLlamaCpp && n.EnvironmentFile != "")
}

func (n NativeModel) validateHardening() error {
	if n.ChatTemplate == "" && n.ChatTemplateSHA256 == "" && n.EnvironmentFile == "" {
		return nil
	}
	if !n.Hardened() {
		return errors.New("vLLM hardening needs the chat template, its SHA256 and the API key file together")
	}
	hash, err := hex.DecodeString(n.ChatTemplateSHA256)
	if err != nil || len(hash) != 32 || strings.ToLower(n.ChatTemplateSHA256) != n.ChatTemplateSHA256 {
		return errors.New("invalid chat template SHA256")
	}
	for _, path := range []string{n.ChatTemplate, n.EnvironmentFile} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || !grammarExpressible(path) {
			return errors.New("chat template and API key file must be absolute clean literal paths")
		}
	}
	// systemd expands glob characters in EnvironmentFile paths.
	if strings.ContainsAny(n.EnvironmentFile, "*?[]") {
		return errors.New("the API key file path must not contain glob characters")
	}
	if n.ChatTemplate == n.EnvironmentFile {
		return errors.New("chat template and API key file must differ")
	}
	return nil
}

// LaunchSource binds one contributing systemd drop-in in loaded order.
type LaunchSource struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

func ValidateLaunchSources(launchFile string, sources []LaunchSource) error {
	if len(sources) > 32 {
		return errors.New("too many launch drop-ins")
	}
	seen := map[string]bool{launchFile: true}
	previous := ""
	for _, source := range sources {
		hash, err := hex.DecodeString(source.SHA256)
		if err != nil || len(hash) != 32 || !filepath.IsAbs(source.Path) || filepath.Clean(source.Path) != source.Path || !strings.HasSuffix(source.Path, ".conf") || !grammarExpressible(source.Path) || seen[source.Path] || (previous != "" && filepath.Base(source.Path) <= previous) {
			return errors.New("invalid launch drop-in evidence")
		}
		seen[source.Path] = true
		previous = filepath.Base(source.Path)
	}
	return nil
}

// OwnedLaunch is a supervisor-owned launch specification: the supervisor
// renders the unit deterministically from it instead of fingerprinting an
// imported file. ModelPath is the vLLM model directory; Alias defaults to
// ModelPath.
type OwnedLaunch struct {
	// Conflicts is setup-derived, sorted distinct owned peer units. Empty keeps
	// legacy unit bytes/fingerprints; setup Apply upgrades the peer relationships.
	Conflicts   string `json:"conflicts,omitempty"`
	Executable  string `json:"executable,omitempty"`
	ModelPath   string `json:"modelPath,omitempty"`
	Port        uint16 `json:"port"`
	MaxModelLen uint32 `json:"maxModelLen,omitempty"`
	Alias       string `json:"alias,omitempty"`
	// Limits are opt-in unit resource controls. Absent keeps the exact legacy
	// unit bytes and fingerprints; present needs catalog version 5.
	Limits ResourceLimits `json:"limits,omitzero"`
	// Serving are opt-in vLLM KV cache and batching options. Absent keeps the
	// exact legacy unit bytes and fingerprints; present needs catalog
	// version 6.
	Serving ServingOptions `json:"serving,omitzero"`
	// ArtifactSandbox is setup-derived. Its absence preserves the previous
	// unit fingerprint so setup can prove and replace the installed file.
	ArtifactSandbox bool `json:"artifactSandbox,omitempty"`
	// SandboxLauncher is setup-derived for a launch with ArtifactSandbox.
	// The packaged launcher then builds the sandbox in the unit, in place of
	// the systemd user manager. Absent keeps the exact earlier unit bytes and
	// fingerprint, so setup can prove and replace the installed file.
	SandboxLauncher bool `json:"sandboxLauncher,omitempty"`
	// ModelFiles is setup-derived: the checked top-level model files, in
	// name order and separated by one space, that the artifact sandbox
	// binds into the model view of the unit. vLLM serves the view and
	// cannot see any other file of the model directory. Absent keeps the
	// whole-directory sandbox and its unit bytes; present needs
	// ArtifactSandbox and catalog version 8. A string keeps OwnedLaunch
	// comparable, as for Conflicts.
	ModelFiles string `json:"modelFiles,omitempty"`
	// KeepCache is an operator choice for a launch with a model view. The
	// sandbox keeps the vLLM, Triton, CUDA and FlashInfer caches in one
	// persistent cache directory of the unit, so a restart reuses compiled
	// kernels. Absent keeps them in the runtime directory, which systemd
	// removes when the service stops. Present needs ModelFiles.
	KeepCache bool `json:"keepCache,omitempty"`
	// KernelCacheDirs is setup-derived for a launch with a model view. The
	// sandbox then also points the cache and temporary directories of the
	// Humming kernel library (HUMMING_CACHE_DIR, HUMMING_TMP_DIR) at the
	// directories of the unit. Without them Humming writes under the home
	// directory, which the model view sandbox makes read-only. Absent keeps
	// the exact earlier unit bytes and fingerprint. Present needs ModelFiles.
	KernelCacheDirs bool `json:"kernelCacheDirs,omitempty"`
	// TokenizerCompat is an operator choice for a launch with a model view.
	// The view then shows the files of TokenizerCompatDirectory at its top
	// level, in place of the top-level tokenizer files of the model, and it
	// shows no Python file of the model. The pinned chat template is the
	// one in that folder. Absent keeps the exact earlier unit bytes and
	// fingerprint. Present needs ModelFiles.
	TokenizerCompat bool `json:"tokenizerCompat,omitempty"`
	// Llama are the options of a llama-server launch. A vLLM launch has
	// none.
	Llama *LlamaOptions `json:"llama,omitempty"`
}

// TokenizerCompatDirectory is the folder of a model directory that holds a
// plain tokenizer for runtimes that run no model code.
const TokenizerCompatDirectory = "tokenizer-compat"

// tokenizerCompatFiles are the only files of TokenizerCompatDirectory that
// a model view can show. The model check has the same list.
var tokenizerCompatFiles = []string{
	"added_tokens.json", "chat_template.jinja", "merges.txt", "special_tokens_map.json",
	"tokenizer.json", "tokenizer_config.json", "vocab.json",
}

// TokenizerCompatFiles returns the names that TokenizerCompatDirectory can
// give to a model view, in name order.
func TokenizerCompatFiles() []string {
	return slices.Clone(tokenizerCompatFiles)
}

// ViewSource returns the place of the view file name below the model
// directory: the file itself, or the file of that name in
// TokenizerCompatDirectory for a launch with the compatible tokenizer.
func (o OwnedLaunch) ViewSource(name string) string {
	if o.TokenizerCompat && slices.Contains(tokenizerCompatFiles, name) {
		return TokenizerCompatDirectory + "/" + name
	}
	return name
}

// TemplateDirectory is the folder that holds the pinned chat template of a
// launch with an artifact sandbox: the model directory, or its
// TokenizerCompatDirectory for a launch with the compatible tokenizer.
func (o OwnedLaunch) TemplateDirectory() string {
	if o.TokenizerCompat {
		return filepath.Join(o.ModelPath, TokenizerCompatDirectory)
	}
	return o.ModelPath
}

// MaxModelViewFiles bounds the files of one model view.
const MaxModelViewFiles = 1024

var modelViewName = regexp.MustCompile(`^[A-Za-z0-9_+][A-Za-z0-9._+-]{0,254}$`)

// ValidModelViewName reports whether a model view can bind a file of this
// name: a plain name with no space, colon, quote or systemd specifier.
func ValidModelViewName(name string) bool {
	return modelViewName.MatchString(name)
}

// ViewFiles returns the files of the model view in name order, or nil when
// the launch shows the whole model directory.
func (o OwnedLaunch) ViewFiles() []string {
	if o.ModelFiles == "" {
		return nil
	}
	return strings.Split(o.ModelFiles, " ")
}

// needsModelView refuses the options of a launch that work only with a
// model view.
func (o OwnedLaunch) needsModelView() error {
	if o.KeepCache {
		return errors.New("owned keepCache needs a model view")
	}
	if o.KernelCacheDirs {
		return errors.New("owned kernelCacheDirs needs a model view")
	}
	if o.TokenizerCompat {
		return errors.New("owned tokenizerCompat needs a model view")
	}
	return nil
}

func (n NativeModel) validateModelView() error {
	if n.Owned.SandboxLauncher && !n.Owned.ArtifactSandbox {
		return errors.New("owned sandboxLauncher needs the artifact sandbox")
	}
	files := n.Owned.ViewFiles()
	if files == nil {
		return n.Owned.needsModelView()
	}
	if !n.Owned.ArtifactSandbox || len(files) == 0 || len(files) > MaxModelViewFiles {
		return fmt.Errorf("owned model view needs the artifact sandbox and 1 to %d files", MaxModelViewFiles)
	}
	weights := false
	for i, name := range files {
		if !ValidModelViewName(name) || (i > 0 && files[i-1] >= name) {
			return errors.New("owned model view needs distinct plain file names in name order")
		}
		weights = weights || strings.HasSuffix(name, ".safetensors")
	}
	if !weights || !slices.Contains(files, filepath.Base(n.ChatTemplate)) {
		return errors.New("owned model view needs safetensors weights and the pinned chat template")
	}
	return nil
}

// ValidNativeModelIdentity applies the catalog's model-identity rule
// (non-blank, bounded, no control characters), so draft surfaces can reject
// failing names at save time.
func ValidNativeModelIdentity(model string) bool {
	return strings.TrimSpace(model) != "" && len(model) <= 1024 && strings.IndexFunc(model, unicode.IsControl) < 0
}

// unsupportedNativeRuntime names the profile and runtime so the operator knows
// which stored profile to remove or replace.
func unsupportedNativeRuntime(id Workload, runtime string) error {
	return fmt.Errorf("workload %s uses native runtime %q, which is no longer supported; remove or replace this profile", id, runtime)
}

func supportedNativeRuntime(runtime string) bool {
	return runtime == nativeRuntimeVLLM || runtime == RuntimeLlamaCpp
}

// rejectUnsupportedNativeRuntimes reads only profile IDs and native runtimes.
// Strict decoding would otherwise report a removed runtime's own fields as
// unknown fields instead of naming the runtime.
func rejectUnsupportedNativeRuntimes(raw []byte) error {
	var probe struct {
		Profiles []struct {
			ID          Workload `json:"id"`
			NativeModel *struct {
				Runtime string `json:"runtime"`
				Owned   *struct {
					Llama json.RawMessage `json:"llama"`
				} `json:"owned"`
			} `json:"nativeModel"`
		} `json:"profiles"`
	}
	if json.Unmarshal(raw, &probe) != nil {
		return nil // The strict decode reports malformed catalogs.
	}
	for _, p := range probe.Profiles {
		n := p.NativeModel
		if n == nil || n.Runtime == nativeRuntimeVLLM {
			continue
		}
		// A llama.cpp profile of an earlier release has no llama-server
		// options. That runtime form stays removed.
		if n.Runtime != RuntimeLlamaCpp || n.Owned == nil || len(n.Owned.Llama) == 0 {
			return unsupportedNativeRuntime(p.ID, n.Runtime)
		}
	}
	return nil
}

func (n NativeModel) validate() error {
	if !supportedNativeRuntime(n.Runtime) {
		return errors.New("unsupported native runtime")
	}
	if !ValidInstanceID(n.Instance) || !ValidNativeModelIdentity(n.Model) {
		return errors.New("invalid native model identity")
	}
	if err := validateLaunchEvidence(n.Endpoint, n.LaunchFile, n.LaunchSHA256); err != nil {
		return err
	}
	if err := ValidateLaunchSources(n.LaunchFile, n.DropIns); err != nil {
		return err
	}
	if n.Owned != nil && len(n.DropIns) > 0 {
		return errors.New("owned launch does not accept external drop-ins")
	}
	if n.GPUUUID != "" && !ValidGPUUUID(n.GPUUUID) {
		return errors.New("invalid physical GPU UUID evidence")
	}
	return n.validateRuntime()
}

// validateRuntime applies the rules of the runtime of the binding.
func (n NativeModel) validateRuntime() error {
	if n.Runtime == RuntimeLlamaCpp {
		if err := n.validateLlama(); err != nil {
			return err
		}
		return n.validateOwnedBinding()
	}
	if n.Owned != nil && n.Owned.Llama != nil {
		return errors.New("a vLLM launch accepts no llama-server options")
	}
	if err := n.validateHardening(); err != nil {
		return err
	}
	return n.validateOwned()
}

// validateLaunchEvidence is the boundary shared by application and model
// bindings. Runtime identity and owned-launch rules are checked by their types.
func validateLaunchEvidence(endpoint, launchFile, launchSHA256 string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.RawQuery != "" || u.Path != "" {
		return errors.New("native endpoint must be a base URL")
	}
	p := WorkloadProfile{HealthURL: endpoint}
	if err := p.validateEndpoints(); err != nil {
		return err
	}
	hash, err := hex.DecodeString(launchSHA256)
	if err != nil || len(hash) != 32 || !filepath.IsAbs(launchFile) || filepath.Clean(launchFile) != launchFile {
		return errors.New("native launch file and SHA256 required")
	}
	return nil
}

// validateOwned enforces the per-runtime owned launch admissibility rules and
// pins the endpoint to the loopback address and port the deterministic render
// binds, so rendering and qualification can never disagree.
func (n NativeModel) validateOwned() error {
	o := n.Owned
	if o == nil {
		return nil
	}
	if o.ArtifactSandbox && (!n.Hardened() || filepath.Dir(n.ChatTemplate) != o.TemplateDirectory()) {
		return errors.New("owned artifact sandbox requires a hardened binding with its chat template in the model directory, or in its tokenizer-compat folder with the compatible tokenizer")
	}
	if err := n.validateModelView(); err != nil {
		return err
	}
	if o.Executable != "" && !ValidOwnedExecutable(n.Runtime, o.Executable) {
		return errors.New("owned executable must be a supported absolute direct path")
	}
	if !o.Serving.IsZero() {
		if err := o.Serving.Validate(); err != nil {
			return err
		}
	}
	if o.Serving.SleepMode && !o.ArtifactSandbox {
		// The socket is in the runtime directory that the sandbox makes.
		return errors.New("owned sleep mode needs the artifact sandbox")
	}
	return n.validateOwnedBinding()
}

// validateOwnedBinding checks the parts of an owned launch that each
// runtime shares: the port, the endpoint, the limits and the model path.
func (n NativeModel) validateOwnedBinding() error {
	o := n.Owned
	if o.Port < 1024 {
		return errors.New("owned launch port must be an unprivileged TCP port")
	}
	if endpoint := "http://127.0.0.1:" + strconv.Itoa(int(o.Port)); n.Endpoint != endpoint {
		return errors.New("owned launch endpoint must match the rendered loopback binding")
	}
	if !o.Limits.IsZero() {
		if err := o.Limits.Validate(); err != nil {
			return err
		}
	}
	return n.validateOwnedModel()
}

func (n NativeModel) validateOwnedModel() error {
	o := n.Owned
	if err := o.validateModelPath(); err != nil {
		return err
	}
	if o.servedModelName() != n.Model {
		return errors.New("owned launch served model name must match the catalog model")
	}
	return nil
}

// servedModelName is the model name the rendered unit actually serves: the
// alias flag when set, otherwise the model path fallback, exactly as the
// qualification grammar interprets the command line.
func (o OwnedLaunch) servedModelName() string {
	if o.Alias != "" {
		return o.Alias
	}
	return o.ModelPath
}

func (o OwnedLaunch) validateModelPath() error {
	if !filepath.IsAbs(o.ModelPath) || filepath.Clean(o.ModelPath) != o.ModelPath {
		return errors.New("owned launch model path must be absolute and clean")
	}
	if !grammarExpressible(o.ModelPath) || (o.Alias != "" && !grammarExpressible(o.Alias)) {
		return errors.New("owned launch values must be expressible in the unit command grammar")
	}
	return nil
}

// ValidInstanceID reports whether a native instance name satisfies the
// workload-ID grammar the catalog requires; draft surfaces must reject
// failing names at save time.
func ValidInstanceID(instance string) bool {
	return workloadID.MatchString(instance)
}

// OwnedUnitFilePrefix names supervisor-owned unit files.
const OwnedUnitFilePrefix = "lws-owned-"

// AdoptedOwnedFile reports whether an adopted profile still binds a
// supervisor-owned unit file: an owned profile converted to adopted while
// keeping its launch file. Every layer that accounts for owned files
// (preflight, discovery, the configure gate, plan deletes, journal recovery)
// must classify these bindings with this single rule.
func (p WorkloadProfile) AdoptedOwnedFile() bool {
	n := p.NativeModel
	if n == nil || n.Owned != nil {
		return false
	}
	base := filepath.Base(n.LaunchFile)
	return strings.HasPrefix(base, OwnedUnitFilePrefix) && strings.HasSuffix(base, ".service")
}

// LaunchGrammarExpressible exposes grammarExpressible to draft surfaces so
// unrenderable values fail at save time instead of at apply time.
func LaunchGrammarExpressible(value string) bool {
	return grammarExpressible(value)
}

// grammarExpressible reports whether a value survives the launch grammar's
// tokenization unchanged: no whitespace (ExecStart splits on strings.Fields),
// none of the quoting/specifier characters directive parsing rejects, no
// semicolon delimiters in loaded command metadata, and no control bytes.
// Values that fail would render units that can never qualify.
func grammarExpressible(value string) bool {
	return !strings.ContainsAny(value, "\\$%\"'`;") &&
		strings.IndexFunc(value, unicode.IsSpace) < 0 &&
		strings.IndexFunc(value, unicode.IsControl) < 0
}

// ValidateModelRequest rejects ambiguous JSON and lifecycle overrides before
// any native model request can be registered or forwarded.
func ValidateModelRequest(body []byte, model string) error {
	if err := strictjson.Check(json.NewDecoder(bytes.NewReader(body))); err != nil {
		return err
	}
	var value map[string]json.RawMessage
	if err := json.Unmarshal(body, &value); err != nil {
		return err
	}
	for key := range value {
		if strings.EqualFold(key, "keep_alive") || strings.EqualFold(key, "model") && key != "model" {
			return errors.New("ambiguous native control field")
		}
	}
	var actual string
	if err := json.Unmarshal(value["model"], &actual); err != nil || actual != model {
		return errors.New("native model mismatch")
	}
	return nil
}

// ValidOwnedExecutable binds an explicit supported executable without allowing
// command arguments or an interpreter in the executable field.
func ValidOwnedExecutable(app, path string) bool {
	name := nativeRuntimeVLLM
	switch app {
	case nativeRuntimeVLLM:
	case RuntimeLlamaCpp:
		name = LlamaServerName
	default:
		return false
	}
	return filepath.IsAbs(path) && filepath.Clean(path) == path && LaunchGrammarExpressible(path) && filepath.Base(path) == name
}

func ValidGPUUUID(value string) bool {
	if len(value) != 40 || !strings.HasPrefix(value, "GPU-") {
		return false
	}
	for i, c := range value[4:] {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !isHexDigit(c) {
			return false
		}
	}
	return true
}

func isHexDigit(c rune) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}
