package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	gpuruntime "github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
	"github.com/mickey-kras/llm-workload-supervisor/internal/supervisor"
)

// servingHelpFixture is an excerpt of `vllm serve --help=all` of vLLM
// 0.14.1 in argparse format.
const servingHelpFixture = `usage: vllm serve [model_tag] [options]
                  [--kv-cache-dtype {auto,bfloat16,fp8}] [--max-num-seqs MAX_NUM_SEQS]

CacheConfig:
  --gpu-memory-utilization GPU_MEMORY_UTILIZATION
                        The fraction of GPU memory to be used for the model
                        executor. (default: 0.9)
  --kv-cache-dtype {auto,bfloat16,fp8,fp8_e4m3,fp8_e5m2,fp8_inc,fp8_ds_mla}
                        Data type for kv cache storage. (default: auto)
  --enable-prefix-caching, --no-enable-prefix-caching
                        Whether to enable prefix caching. (default: None)
  --prefix-caching-hash-algo {sha256,sha256_cbor,xxhash,xxhash_cbor}
                        Set the hash algorithm for prefix caching.
                        --not-an-entry appears only in a description.

SchedulerConfig:
  --enable-chunked-prefill, --no-enable-chunked-prefill
                        If True, prefill requests can be chunked. (default: None)
  --max-num-batched-tokens MAX_NUM_BATCHED_TOKENS
                        Maximum number of tokens. (default: None)
  --max-num-seqs MAX_NUM_SEQS  Maximum number of sequences. (default: None)
`

func servingDraft(id string, port uint16, serving control.ServingOptions) Draft {
	d := ownedDraft(id, port)
	d.Binding.Owned.Serving = serving
	return d
}

func servingFixtureProfile(t *testing.T, home string, serving control.ServingOptions) (control.WorkloadProfile, []byte) {
	t.Helper()
	profile, raw, err := OwnedProfile(servingDraft("vision", 9100, serving), "/user.slice/user-1000.slice/user@1000.service", home)
	if err != nil {
		t.Fatal(err)
	}
	return profile, raw
}

// servingCommand answers the vLLM help with help and every other command
// like fakeOwnedCommandFor. It records the help runs.
func servingCommand(home, help string, helpErr error, runs *[]string) func(context.Context, string, ...string) ([]byte, error) {
	owned := fakeOwnedCommandFor(home)
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if slices.Equal(args, servingHelpArgs) {
			*runs = append(*runs, name)
			return []byte(help), helpErr
		}
		return owned(ctx, name, args...)
	}
}

func TestParseServingHelp(t *testing.T) {
	help := parseServingHelp([]byte(servingHelpFixture))
	for _, option := range []string{"--gpu-memory-utilization", "--kv-cache-dtype", "--enable-prefix-caching", "--no-enable-prefix-caching", "--prefix-caching-hash-algo", "--enable-chunked-prefill", "--max-num-batched-tokens", "--max-num-seqs"} {
		if _, ok := help[option]; !ok {
			t.Fatalf("option %s not parsed from %v", option, help)
		}
	}
	if _, ok := help["--not-an-entry"]; ok {
		t.Fatal("description text parsed as an option")
	}
	if !slices.Equal(help["--prefix-caching-hash-algo"], []string{"sha256", "sha256_cbor", "xxhash", "xxhash_cbor"}) || help["--max-num-seqs"] != nil {
		t.Fatalf("choices = %v", help)
	}
	if err := help.check(control.ServingOptions{Version: 1, MaxNumSeqs: 8, MaxNumBatchedTokens: 4096}.Args()); err != nil {
		t.Fatalf("supported options refused: %v", err)
	}
	if err := help.check(control.ServingOptions{Version: 1, DisablePrefixCaching: true}.Args()); err != nil {
		t.Fatalf("diagnostic option refused: %v", err)
	}
}

// servingHelpListFixture is an excerpt of `vllm serve --help=all` of vLLM
// 0.36.0rc1, which prints the choices of a literal-type option as a Python
// list.
const servingHelpListFixture = `ModelConfig:
  --tokenizer-mode ['alpamayo2_super', 'auto', 'cohere', 'hf', 'kimi_k3', 'mistral']
                        Tokenizer mode.
CacheConfig:
  --gpu-memory-utilization GPU_MEMORY_UTILIZATION, --device-memory-utilization GPU_MEMORY_UTILIZATION
                        The fraction of GPU memory to be used.
  --kv-cache-dtype ['auto', 'bfloat16', 'fp8', 'nvfp4']
                        Data type for kv cache storage.
  --enable-prefix-caching, --disable-prefix-caching
                        Whether to enable prefix caching.
  --prefix-caching-hash-algo {sha256,sha256_cbor,xxhash,xxhash_cbor}
                        Set the hash algorithm for prefix caching.
SchedulerConfig:
  --enable-chunked-prefill, --disable-chunked-prefill
                        If True, prefill requests can be chunked.
  --max-num-seqs MAX_NUM_SEQS
                        Maximum number of sequences.
`

// The Python list form lists the choices too, so the help proves the
// tokenizer mode and the KV cache dtype values.
func TestParseServingHelpListChoices(t *testing.T) {
	help := parseServingHelp([]byte(servingHelpListFixture))
	if !slices.Equal(help["--tokenizer-mode"], []string{"alpamayo2_super", "auto", "cohere", "hf", "kimi_k3", "mistral"}) {
		t.Fatalf("tokenizer mode choices = %q", help["--tokenizer-mode"])
	}
	if !slices.Equal(help["--kv-cache-dtype"], []string{"auto", "bfloat16", "fp8", "nvfp4"}) {
		t.Fatalf("KV cache dtype choices = %q", help["--kv-cache-dtype"])
	}
	if err := help.check(control.ServingOptions{Version: 1, MaxNumSeqs: 64, TokenizerMode: control.TokenizerModeHF}.Args()); err != nil {
		t.Fatalf("supported options refused: %v", err)
	}
	noHF := strings.Replace(servingHelpListFixture, "'cohere', 'hf', ", "'cohere', ", 1)
	if err := parseServingHelp([]byte(noHF)).check([]string{"--tokenizer-mode", "hf"}); err == nil || !strings.Contains(err.Error(), "does not accept hf") {
		t.Fatalf("missing tokenizer mode choice = %v", err)
	}
	noMode := strings.Replace(servingHelpListFixture, "  --tokenizer-mode ['alpamayo2_super', 'auto', 'cohere', 'hf', 'kimi_k3', 'mistral']\n", "", 1)
	if err := parseServingHelp([]byte(noMode)).check([]string{"--tokenizer-mode", "hf"}); err == nil || !strings.Contains(err.Error(), "--tokenizer-mode") {
		t.Fatalf("missing tokenizer mode option = %v", err)
	}
	for _, text := range []string{"['auto'", "[auto, hf]", "['auto', 'hf'] extra"} {
		if got := helpChoices(text); got != nil {
			t.Fatalf("helpChoices(%q) = %q, want nil", text, got)
		}
	}
}

func TestServingHelpRefusesMissingOptionsAndValues(t *testing.T) {
	without := strings.Replace(servingHelpFixture, "  --prefix-caching-hash-algo {sha256,sha256_cbor,xxhash,xxhash_cbor}\n", "", 1)
	if err := parseServingHelp([]byte(without)).check(control.ServingOptions{Version: 1}.Args()); err == nil || !strings.Contains(err.Error(), "--prefix-caching-hash-algo") {
		t.Fatalf("missing option = %v", err)
	}
	noSHA := strings.Replace(servingHelpFixture, "{sha256,sha256_cbor,xxhash,xxhash_cbor}", "{xxhash,xxhash_cbor}", 1)
	if err := parseServingHelp([]byte(noSHA)).check(control.ServingOptions{Version: 1}.Args()); err == nil || !strings.Contains(err.Error(), "does not accept sha256") {
		t.Fatalf("missing choice = %v", err)
	}
	if err := (servingHelp{}).check([]string{"--unknown"}); err == nil {
		t.Fatal("unknown option accepted")
	}
}

func TestCheckServingOptionsRunsBoundedHelp(t *testing.T) {
	backend, home, _ := fixture(t)
	profile, _ := servingFixtureProfile(t, home, control.ServingOptions{Version: 1, MaxNumSeqs: 8})
	second := profile
	second.ID = "second"
	catalog := control.Catalog{Version: control.CatalogVersionArtifactSandbox, Profiles: []control.WorkloadProfile{profile, second}}
	var runs []string
	backend.runCommand = servingCommand(home, servingHelpFixture, nil, &runs)
	if err := backend.checkServingOptions(context.Background(), catalog); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0] != gpuruntime.OwnedExecutable(*profile.NativeModel) {
		t.Fatalf("help runs = %q, want one run of the owned executable", runs)
	}
	for name, tc := range map[string]struct {
		help string
		err  error
	}{
		"failed run":     {servingHelpFixture, errors.New("exit status 1")},
		"cut output":     {servingHelpFixture + strings.Repeat("x", commandOutputLimit), nil},
		"no options":     {"usage: vllm serve\n", nil},
		"missing option": {strings.Replace(servingHelpFixture, "--max-num-seqs MAX_NUM_SEQS  Maximum", "Maximum", 1), nil},
	} {
		runs = nil
		backend.runCommand = servingCommand(home, tc.help, tc.err, &runs)
		if err := backend.checkServingOptions(context.Background(), catalog); !errors.Is(err, ErrServingOptionUnsupported) {
			t.Fatalf("%s = %v", name, err)
		}
	}
	// Launches without serving options run no help.
	plain, _ := ownedFixtureProfile(t, home, "plain", 9200)
	runs = nil
	if err := backend.checkServingOptions(context.Background(), control.Catalog{Version: control.CatalogVersionArtifactSandbox, Profiles: []control.WorkloadProfile{plain}}); err != nil || len(runs) != 0 {
		t.Fatalf("plain launch = %v, runs %q", err, runs)
	}
	backend.runCommand = nil
	if err := backend.checkServingOptions(context.Background(), catalog); !errors.Is(err, ErrServingOptionUnsupported) {
		t.Fatalf("missing runner = %v", err)
	}
}

func TestOwnedProfileRendersServingOptions(t *testing.T) {
	home := t.TempDir()
	profile, raw := servingFixtureProfile(t, home, control.ServingOptions{Version: 1})
	if profile.NativeModel.Owned.Serving != (control.ServingOptions{Version: 1}) || profile.NativeModel.LaunchSHA256 != digest(raw) {
		t.Fatalf("serving options or fingerprint lost: %+v", profile.NativeModel.Owned)
	}
	if !strings.Contains(string(raw), " --gpu-memory-utilization 0.90 --kv-cache-dtype auto --enable-chunked-prefill --enable-prefix-caching --prefix-caching-hash-algo sha256\n") {
		t.Fatalf("defaults not rendered:\n%s", raw)
	}
	if _, _, err := OwnedProfile(servingDraft("vision", 9100, control.ServingOptions{Version: 1, KVCacheDType: "fp8"}), "/user.slice/user-1000.slice/user@1000.service", home); err == nil {
		t.Fatal("unqualified fp8 KV cache accepted")
	}
	// The fp8 KV cache passed a run for the Qwen4 MoE architecture only.
	for architecture, tested := range map[string]bool{"Qwen4MoeForConditionalGeneration": true, "Qwen3_5ForConditionalGeneration": false} {
		draft := servingDraft("vision", 9100, control.ServingOptions{Version: 1, KVCacheDType: "fp8"})
		if err := os.WriteFile(filepath.Join(draft.Binding.Owned.ModelPath, "config.json"), []byte(`{"architectures":["`+architecture+`"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		profile, raw, err := OwnedProfile(draft, "/user.slice/user-1000.slice/user@1000.service", home)
		if !tested {
			if !errors.Is(err, ErrKVCacheUntested) {
				t.Fatalf("%s: fp8 = %v, want the untested refusal", architecture, err)
			}
			continue
		}
		if err != nil || profile.NativeModel.Owned.Serving.KVCacheDType != "fp8" || !strings.Contains(string(raw), "--kv-cache-dtype fp8 ") {
			t.Fatalf("%s: fp8 = %v, serving %+v", architecture, err, profile.NativeModel)
		}
	}
	if err := validateDraftBinding(servingDraft("vision", 9100, control.ServingOptions{Version: 1, GPUMemoryPercent: 96}).Binding); err == nil {
		t.Fatal("draft accepted an out-of-range utilization")
	}
}

const toolHelp = servingHelpFixture + `
  --enable-auto-tool-choice
  --tool-call-parser {hermes,qwen3_coder}
  --reasoning-parser REASONING_PARSER
`

func TestAutomaticToolChoiceRequiresBothOptions(t *testing.T) {
	args := control.ServingOptions{Version: 1, ToolCallParser: control.ToolCallParserQwen3Coder}.Args()
	for _, missing := range []string{control.FlagEnableAutoToolChoice, control.FlagToolCallParser, control.ToolCallParserQwen3Coder} {
		help := strings.Replace(toolHelp, missing, "unavailable", 1)
		if err := parseServingHelp([]byte(help)).check(args); err == nil {
			t.Fatalf("accepted help without %s", missing)
		}
	}
}

// An owned update with serving options is rolled back to the committed unit
// when apply fails, and a launch whose vLLM lacks an option is refused before
// any unit changes.
func TestApplyServingOptionsRollbackAndHelpRefusal(t *testing.T) {
	backend, home, r := fixture(t)
	var runs []string
	backend.runCommand = servingCommand(home, toolHelp, nil, &runs)
	ctx := context.Background()
	const model = "tool-choice"
	const metadata = `{"architectures":["Qwen3_5ForConditionalGeneration"],"model_type":"qwen3_5","quantization_config":{"quant_algo":"NVFP4"}}`
	if err := os.WriteFile(filepath.Join(testModelPath(model), "config.json"), []byte(metadata), 0o600); err != nil {
		t.Fatal(err)
	}
	plain, raw := ownedFixtureProfile(t, home, model, 9100)
	r.Catalog = control.Catalog{Version: control.CatalogVersionArtifactSandbox, Profiles: []control.WorkloadProfile{plain}}
	if err := backend.Apply(ctx, home, r); err != nil {
		t.Fatal(err)
	}
	unitPath := filepath.Join(ownedUnitDirectory(home), plain.Unit)
	draft := servingDraft(model, 9100, control.ServingOptions{Version: 1, MaxNumSeqs: 4, ToolCallParser: control.ToolCallParserQwen3Coder})
	served, servedRaw, err := OwnedProfile(draft, "/user.slice/user-1000.slice/user@1000.service", home)
	if err != nil {
		t.Fatal(err)
	}
	// Setup derives the reasoning parser of the model. It stays last.
	if !strings.HasSuffix(strings.TrimSpace(string(servedRaw)), " --max-num-seqs 4 --enable-auto-tool-choice --tool-call-parser qwen3_coder --reasoning-parser qwen3") || served.NativeModel.LaunchSHA256 == plain.NativeModel.LaunchSHA256 {
		t.Fatal("tool flags missing from launch identity")
	}
	r.Catalog = control.Catalog{Version: control.CatalogVersionArtifactSandbox, Profiles: []control.WorkloadProfile{served}}
	r.ExpectedRevision = currentRevision(t, r)
	backend.makeRuntime = func(Request) (supervisor.Runtime, error) { return idleRuntime{err: errors.New("busy")}, nil }
	if err := backend.Apply(ctx, home, r); err == nil {
		t.Fatal("non-quiescent workload applied")
	}
	backend.makeRuntime = func(Request) (supervisor.Runtime, error) { return idleRuntime{}, nil }
	if data, err := os.ReadFile(unitPath); err != nil || string(data) != string(raw) {
		t.Fatalf("committed unit not restored: %v", err)
	}
	// The installed vLLM lacks --tool-call-parser: apply refuses and the
	// committed unit stays.
	without := strings.Replace(toolHelp, "--tool-call-parser", "--other-parser", 1)
	backend.runCommand = servingCommand(home, without, nil, &runs)
	if err := backend.Apply(ctx, home, r); !errors.Is(err, ErrServingOptionUnsupported) {
		t.Fatalf("unsupported option applied: %v", err)
	}
	if data, err := os.ReadFile(unitPath); err != nil || string(data) != string(raw) {
		t.Fatalf("unit changed after refusal: %v", err)
	}
	backend.runCommand = servingCommand(home, toolHelp, nil, &runs)
	if err := backend.Apply(ctx, home, r); err != nil {
		t.Fatalf("supported serving options refused: %v", err)
	}
	if data, err := os.ReadFile(unitPath); err != nil || string(data) != string(servedRaw) {
		t.Fatalf("serving unit not written: %v", err)
	}
}

// A drafts file with serving options is version 3, with or without limits,
// and returns to the earlier version and bytes when they are removed.
func TestDraftsVersionFollowsServingOptions(t *testing.T) {
	home := t.TempDir()
	plain := Draft{ID: "vision", Label: "Vision", App: "vllm", Binding: &DraftBinding{Instance: "owned", Owned: &DraftOwnedLaunch{ModelPath: "/m", Port: 9100}}}
	first, err := SaveDrafts(home, DraftRequest{Version: 1, Drafts: []Draft{plain}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".config/llm-workload-supervisor/drafts.json")
	plainBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	served := plain
	served.ID, served.Label = "served", "Served"
	owned := *plain.Binding.Owned
	owned.Port = 9101
	owned.Serving = control.ServingOptions{Version: 1, MaxNumSeqs: 8, ToolCallParser: control.ToolCallParserQwen3Coder}
	owned.Limits = control.ResourceLimits{Version: 1, MemoryMaxMiB: 10240}
	served.Binding = &DraftBinding{Instance: "owned", Owned: &owned}
	for _, version := range []int{1, 2} {
		if _, err := SaveDrafts(home, DraftRequest{Version: version, ExpectedRevision: first.Revision, Drafts: []Draft{served}}); err == nil {
			t.Fatalf("version %d with serving options accepted", version)
		}
	}
	second, err := SaveDrafts(home, DraftRequest{Version: 3, ExpectedRevision: first.Revision, Drafts: []Draft{plain, served}})
	if err != nil || second.Version != 3 || second.Drafts[1].Binding.Owned.Serving != owned.Serving {
		t.Fatalf("save with serving options = %+v, %v", second, err)
	}
	read, err := ReadDrafts(home)
	if err != nil || read.Version != 3 {
		t.Fatalf("read with serving options = %+v, %v", read, err)
	}
	third, err := SaveDrafts(home, DraftRequest{Version: 1, ExpectedRevision: second.Revision, Drafts: []Draft{plain}})
	if err != nil || third.Version != 1 {
		t.Fatalf("save after removing serving options = %+v, %v", third, err)
	}
	if back, err := os.ReadFile(path); err != nil || string(back) != string(plainBytes) {
		t.Fatalf("bytes after removing serving options differ: %s", back)
	}
	bad := served
	badOwned := owned
	badOwned.Serving.MaxNumSeqs = 65
	bad.Binding = &DraftBinding{Instance: "owned", Owned: &badOwned}
	if err := validateDrafts(3, []Draft{bad}); err == nil || !strings.Contains(err.Error(), "draft serving options") {
		t.Fatalf("invalid serving options = %v", err)
	}
}

// The installed vLLM must list an untested tool call parser.
func TestUntestedParserNeedsListedToolCallParser(t *testing.T) {
	backend, home, _ := fixture(t)
	check := func(parser, help string) error {
		serving := control.ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: parser, ReasoningParser: "deepseek_r1"}
		profile, raw := servingFixtureProfile(t, home, serving)
		if profile.NativeModel.Owned.Serving != serving || !strings.Contains(string(raw), "--enable-auto-tool-choice --tool-call-parser "+parser+" --reasoning-parser deepseek_r1") {
			t.Fatalf("rendered unit lost the selection: %+v\n%s", profile.NativeModel.Owned.Serving, raw)
		}
		var runs []string
		backend.runCommand = servingCommand(home, help, nil, &runs)
		return backend.checkServingOptions(context.Background(), control.Catalog{Version: control.CatalogVersionArtifactSandbox, Profiles: []control.WorkloadProfile{profile}})
	}
	if err := check("hermes", toolHelp); err != nil {
		t.Fatalf("listed parser refused: %v", err)
	}
	if err := check("mistral", toolHelp); !errors.Is(err, ErrServingOptionUnsupported) {
		t.Fatalf("parser that the help does not list = %v", err)
	}
	unlisted := strings.Replace(toolHelp, "{hermes,qwen3_coder}", "TOOL_CALL_PARSER", 1)
	if err := check("hermes", unlisted); !errors.Is(err, ErrServingOptionUnsupported) {
		t.Fatalf("help without a parser list = %v", err)
	}
}

func TestCheckServingOptionsNeedsTheSleepAndSocketOptions(t *testing.T) {
	backend, home, _ := fixture(t)
	profile, _ := servingFixtureProfile(t, home, control.ServingOptions{Version: 1, SleepMode: true})
	catalog := control.Catalog{Version: control.CatalogVersionSleep, Profiles: []control.WorkloadProfile{profile}}
	var runs []string
	// The model of the fixture can get a reasoning parser from its files.
	sleepHelp := servingHelpFixture + "  --reasoning-parser REASONING_PARSER\n                        The parser.\n" + "  --enable-sleep-mode, --disable-sleep-mode\n                        Enable sleep mode.\n  --uds UDS             Unix domain socket path.\n"
	backend.runCommand = servingCommand(home, sleepHelp, nil, &runs)
	if err := backend.checkServingOptions(context.Background(), catalog); err != nil {
		t.Fatal(err)
	}
	for name, help := range map[string]string{
		"no sleep option":  strings.Replace(sleepHelp, "--enable-sleep-mode, --disable-sleep-mode", "", 1),
		"no socket option": strings.Replace(sleepHelp, "--uds UDS", "", 1),
	} {
		backend.runCommand = servingCommand(home, help, nil, &runs)
		if err := backend.checkServingOptions(context.Background(), catalog); !errors.Is(err, ErrServingOptionUnsupported) {
			t.Fatalf("%s = %v", name, err)
		}
	}
}

// TestOwnedProfileChecksToolParserModel verifies that the preview refuses a
// tested tool call parser on a model that the launch check refuses.
func TestOwnedProfileChecksToolParserModel(t *testing.T) {
	const nvfp4 = `,"quantization_config":{"quant_algo":"NVFP4"}`
	for name, tc := range map[string]struct {
		config  string
		serving control.ServingOptions
		refused bool
	}{
		"parser of the model": {`{"architectures":["Qwen4MoeForConditionalGeneration"]` + nvfp4 + `}`, control.ServingOptions{Version: 1, ToolCallParser: "qwen4"}, false},
		"other architecture":  {`{"architectures":["Qwen3_5ForConditionalGeneration"]` + nvfp4 + `}`, control.ServingOptions{Version: 1, ToolCallParser: "qwen4"}, true},
		"no NVFP4 build":      {`{"architectures":["Qwen4MoeForConditionalGeneration"]}`, control.ServingOptions{Version: 1, ToolCallParser: "qwen4"}, true},
		"untested selection":  {`{"architectures":["Qwen4MoeForConditionalGeneration"]}`, control.ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "hermes"}, false},
		"no tool call parser": {`{"architectures":["Qwen3_5ForConditionalGeneration"]}`, control.ServingOptions{Version: 1}, false},
	} {
		t.Run(name, func(t *testing.T) {
			draft := servingDraft("vision", 9100, tc.serving)
			if err := os.WriteFile(filepath.Join(draft.Binding.Owned.ModelPath, "config.json"), []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			_, _, err := OwnedProfile(draft, "/user.slice/user-1000.slice/user@1000.service", t.TempDir())
			if refused := errors.Is(err, gpuruntime.ErrLaunchUnsupported); refused != tc.refused || (err != nil && !refused) {
				t.Fatalf("preview = %v, want refusal %t", err, tc.refused)
			}
		})
	}
}
