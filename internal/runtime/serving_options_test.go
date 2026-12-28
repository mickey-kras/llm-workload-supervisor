package runtime

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

const gpuFreeTotalCommand = "/usr/bin/true --query-gpu=memory.free,memory.total --format=csv,noheader,nounits -i 0"

func servingRenderProfile(serving control.ServingOptions) control.WorkloadProfile {
	return ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: "/models/v", Port: 9100, Serving: serving})
}

func TestRenderOwnedUnitServingDefaultsGolden(t *testing.T) {
	raw, err := RenderOwnedUnit(servingRenderProfile(control.ServingOptions{Version: 1}))
	if err != nil {
		t.Fatal(err)
	}
	want := "[Unit]\nDescription=Supervisor-owned vllm launch for vision\n\n[Service]\nType=simple\nRestart=no\n" +
		"Environment=HF_HUB_OFFLINE=1\nEnvironmentFile=/home/u/.config/llm-workload-supervisor/vllm/vision.env\n" +
		"ExecStart=/usr/bin/vllm serve /models/v --host 127.0.0.1 --port 9100 --load-format safetensors --chat-template /models/v/chat_template.jinja" +
		" --gpu-memory-utilization 0.90 --kv-cache-dtype auto --enable-chunked-prefill --enable-prefix-caching --prefix-caching-hash-algo sha256\n"
	if string(raw) != want {
		t.Fatalf("serving defaults render drift:\n%s", raw)
	}
	// Absent options keep the exact earlier bytes.
	plain, err := RenderOwnedUnit(servingRenderProfile(control.ServingOptions{}))
	if err != nil || strings.Contains(string(plain), "--gpu-memory-utilization") {
		t.Fatalf("absent options rendered: %s, %v", plain, err)
	}
	if _, err := RenderOwnedUnit(servingRenderProfile(control.ServingOptions{Version: 1, MaxNumSeqs: 65})); !errors.Is(err, ErrOwnedRender) {
		t.Fatalf("out-of-range options rendered: %v", err)
	}
}

func TestRenderOwnedUnitServingRoundTripQualifies(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vllm"), []byte("#!/bin/false\n"), 0700); err != nil {
		t.Fatal(err)
	}
	saved := ownedBinaryDirectory
	ownedBinaryDirectory = dir
	t.Cleanup(func() { ownedBinaryDirectory = saved })
	modelDir := filepath.Join(dir, "v")
	if err := os.Mkdir(modelDir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, serving := range []control.ServingOptions{
		{Version: 1},
		{Version: 1, GPUMemoryPercent: 50, MaxNumSeqs: 1, MaxNumBatchedTokens: 256},
		{Version: 1, GPUMemoryPercent: 95, KVCacheDType: "auto", MaxNumSeqs: 64, MaxNumBatchedTokens: 65536, DisablePrefixCaching: true},
		{Version: 1, MaxNumSeqs: 64, TokenizerMode: control.TokenizerModeHF},
		{Version: 1, TokenizerMode: control.TokenizerModeHF, ReasoningParser: "qwen4"},
	} {
		p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: modelDir, Port: 9100, Alias: "selected", Serving: serving})
		bound := newHardenedFixture(t).bind(*p.NativeModel)
		p.NativeModel = &bound
		raw, err := RenderOwnedUnit(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := qualifyFixtureLaunch(raw, *p.NativeModel); err != nil {
			t.Fatalf("%+v render does not qualify: %v", serving, err)
		}
	}
}

// The fingerprint covers the serving options: a changed option no longer
// matches the recorded digest, so spec verification and rollback proof
// refuse it.
func TestServingOptionsBindFingerprint(t *testing.T) {
	p := servingRenderProfile(control.ServingOptions{Version: 1})
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	p.NativeModel.LaunchSHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	for _, changed := range []control.ServingOptions{
		{},
		{Version: 1, GPUMemoryPercent: 80},
		{Version: 1, MaxNumSeqs: 4},
		{Version: 1, MaxNumBatchedTokens: 4096},
		{Version: 1, DisablePrefixCaching: true},
		{Version: 1, TokenizerMode: control.TokenizerModeHF},
		{Version: 1, ToolCallParser: control.ToolCallParserQwen3Coder},
		{Version: 1, ReasoningParser: "muse_glimmer"},
	} {
		skewed := p
		owned := *p.NativeModel.Owned
		owned.Serving = changed
		n := *p.NativeModel
		n.Owned = &owned
		skewed.NativeModel = &n
		if err := verifyOwnedSpec(skewed); !errors.Is(err, ErrOwnedRender) {
			t.Fatalf("serving %+v skew = %v", changed, err)
		}
	}
}

const (
	toolChoiceFlags  = "--enable-auto-tool-choice --tool-call-parser qwen3_coder"
	toolChoiceArgs   = toolChoiceFlags + " --reasoning-parser qwen3"
	toolChoiceConfig = `{"architectures":["Qwen3_5ForConditionalGeneration"],"model_type":"qwen3_5","quantization_config":{"quant_algo":"MIXED_PRECISION","quantized_layers":{"mlp":{"quant_algo":"NVFP4"},"attention":{"quant_algo":"FP8"}}}}`
)

func TestToolChoiceLaunchGrammar(t *testing.T) {
	parse := func(options string) (serverFlags, error) {
		return parseServerCommand(strings.Fields("/bin/vllm serve /model "+options), "vllm")
	}
	for _, args := range []string{toolChoiceArgs, "--tool-call-parser qwen3_coder --max-num-seqs 1 --reasoning-parser qwen3 --enable-auto-tool-choice"} {
		if flags, err := parse(args); err != nil || flags.toolCallParser != control.ToolCallParserQwen3Coder {
			t.Fatalf("parser for %q = %q, %v", args, flags.toolCallParser, err)
		}
	}
	for parser, args := range map[string]string{
		"qwen4":        "--enable-auto-tool-choice --tool-call-parser qwen4 --reasoning-parser qwen4",
		"muse_glimmer": "--reasoning-parser muse_glimmer --tool-call-parser muse_glimmer --enable-auto-tool-choice",
	} {
		if flags, err := parse(args); err != nil || flags.toolCallParser != parser || flags.reasoningParser != parser {
			t.Fatalf("parsers for %q = %q and %q, %v", args, flags.toolCallParser, flags.reasoningParser, err)
		}
	}
	for _, args := range []string{
		"--enable-auto-tool-choice",
		"--tool-call-parser qwen3_coder",
		"--enable-auto-tool-choice --tool-call-parser qwen4",
		toolChoiceFlags,
		toolChoiceFlags + " --reasoning-parser qwen4",
		"--reasoning-parser muse_glimmer " + toolChoiceFlags,
		"--enable-auto-tool-choice --tool-call-parser muse_glimmer --reasoning-parser qwen4",
		"--enable-auto-tool-choice --tool-call-parser hermes",
		"--enable-auto-tool-choice --tool-call-parser",
		"--enable-auto-tool-choice --tool-call-parser unknown",
		"--enable-auto-tool-choice --tool-call-parser /private/parser.py",
		"--enable-auto-tool-choice --tool-call-parser=qwen3_coder",
		toolChoiceArgs + " --enable-auto-tool-choice",
		toolChoiceArgs + " --reasoning-parser qwen4",
		"--reasoning-parser muse_glimmer " + toolChoiceArgs,
		toolChoiceArgs + " --tool-call-parser qwen3_coder",
		toolChoiceArgs + " --tool-parser-plugin /private/parser.py",
	} {
		if _, err := parse(args); !errors.Is(err, ErrLaunchUnsupported) || strings.Contains(err.Error(), "/private") {
			t.Errorf("bad options %q: %v", args, err)
		}
	}
}

func TestOwnedToolChoiceBinding(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	m, _ := newOwnedFixtureWith(t, "http://127.0.0.1:9114", func(o *control.OwnedLaunch) {
		o.ArtifactSandbox, o.ModelFiles = true, compatViewFiles
		o.Serving.ToolCallParser, o.Serving.ReasoningParser = control.ToolCallParserQwen3Coder, "qwen3"
		if err := os.WriteFile(filepath.Join(o.ModelPath, "config.json"), []byte(toolChoiceConfig), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	p := m.config.Catalog.Profiles[0]
	if err := m.verifyNativeBinding(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	n := p.NativeModel
	launch, err := readVerifiedNativeLaunch(*n, fixtureExecutableValidator)
	if err != nil {
		t.Fatal(err)
	}
	launch.execStart = strings.Replace(launch.execStart, " "+toolChoiceFlags, "", 1)
	if err := qualifyParsedLaunch(launch, *n, fixtureExecutableValidator); !errors.Is(err, ErrLaunchChanged) {
		t.Fatalf("missing recorded tool choice: %v", err)
	}
	n.Owned.Serving.ToolCallParser = ""
	if _, err := readVerifiedNativeLaunch(*n, fixtureExecutableValidator); !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("tool choice changed since rendering: %v", err)
	}
}

func TestAdoptedToolChoiceChecksModelBeforeLaunch(t *testing.T) {
	n := writeAdoptedServingLaunch(t, " "+toolChoiceArgs)
	dir, err := servingModelDirectory(n)
	if err != nil {
		t.Fatal(err)
	}
	for _, config := range []string{
		"{}",
		`{"architectures":["Qwen3_5ForConditionalGeneration"]}`,
		strings.Replace(toolChoiceConfig, "Qwen3_5ForConditionalGeneration", "Other", 1),
		strings.Replace(toolChoiceConfig, "NVFP4", "FP8", 1),
		strings.Replace(toolChoiceConfig, "NVFP4", "not-NVFP4", 1),
		strings.Replace(toolChoiceConfig, "{", `{"architectures":["Other"],`, 1),
		strings.Replace(toolChoiceConfig, "Qwen3_5ForConditionalGeneration", "Qwen4MoeForConditionalGeneration", 1),
		strings.Replace(toolChoiceConfig, `["Qwen3_5ForConditionalGeneration"]`, `["Qwen3_5ForConditionalGeneration","Qwen4MoeForConditionalGeneration"]`, 1),
		toolChoiceConfig,
	} {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := inspectAutomaticLaunchSourcesWithValidator(n.LaunchFile, n.Runtime, nil, fixtureExecutableValidator)
		startErr := verifyNativeLaunchWithValidator(n, fixtureExecutableValidator)
		if config == toolChoiceConfig {
			if err != nil || startErr != nil {
				t.Fatalf("valid tool choice: adoption %v, launch %v", err, startErr)
			}
		} else if !errors.Is(err, ErrLaunchUnsupported) || !errors.Is(startErr, ErrLaunchUnsupported) {
			t.Errorf("incompatible model %s: adoption %v, launch %v", config, err, startErr)
		}
	}
	if err := os.Remove(filepath.Join(dir, "config.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "config.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyNativeLaunchWithValidator(n, fixtureExecutableValidator); !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("non-regular model metadata: %v", err)
	}
}

func TestServingFlagBounds(t *testing.T) {
	n := control.NativeModel{Runtime: "vllm", Endpoint: "http://127.0.0.1:9000", Model: "selected"}
	good := strings.TrimSpace(string(nativeLaunchFixture(t, &n)))
	for _, options := range []string{
		"--gpu-memory-utilization 0.50",
		"--gpu-memory-utilization 0.5",
		"--gpu-memory-utilization 0.9",
		"--gpu-memory-utilization 0.95",
		"--kv-cache-dtype auto",
		"--enable-prefix-caching --prefix-caching-hash-algo sha256",
		"--no-enable-prefix-caching",
		"--enable-chunked-prefill",
		"--max-num-seqs 1",
		"--max-num-seqs 64",
		"--max-num-batched-tokens 256",
		"--max-num-batched-tokens 65536",
		"--tokenizer-mode hf",
		"--reasoning-parser muse_glimmer",
		"--gpu-memory-utilization 0.90 --kv-cache-dtype auto --enable-chunked-prefill --enable-prefix-caching --prefix-caching-hash-algo sha256 --max-num-seqs 8 --max-num-batched-tokens 4096",
	} {
		if err := qualifyFixtureLaunch([]byte(good+" "+options+"\n"), n); err != nil {
			t.Errorf("bounded options refused: %s: %v", options, err)
		}
	}
	for _, options := range []string{
		"--gpu-memory-utilization 0.49",
		"--gpu-memory-utilization 0.96",
		"--gpu-memory-utilization 1",
		"--gpu-memory-utilization 0.900",
		"--gpu-memory-utilization .9",
		"--gpu-memory-utilization 9e-1",
		"--kv-cache-dtype fp8",
		"--kv-cache-dtype fp8_e4m3",
		"--prefix-caching-hash-algo xxhash",
		"--prefix-caching-hash-algo sha256_cbor",
		"--max-num-seqs 0",
		"--max-num-seqs 65",
		"--max-num-seqs 08",
		"--max-num-batched-tokens 255",
		"--max-num-batched-tokens 65537",
		"--max-num-batched-tokens 4k",
		"--reasoning-parser custom",
		"--reasoning-parser",
		"--reasoning-parser qwen4 --reasoning-parser qwen4",
		"--reasoning-parser-plugin /models/parser.py",
		"--tokenizer-mode auto",
		"--tokenizer-mode qwen4",
		"--tokenizer-mode HF",
		"--tokenizer-mode hf --tokenizer-mode hf",
		"--tokenizer-mode",
		"--enable-prefix-caching --no-enable-prefix-caching",
		"--enable-chunked-prefill --enable-chunked-prefill",
		"--max-num-seqs 4 --max-num-seqs 4",
		"--gpu-memory-utilization 0.90 --gpu-memory-utilization 0.90",
		"--no-enable-chunked-prefill",
		"--calculate-kv-scales",
		"--kv-offloading-size 4",
		"--max-num-seqs",
		"--gpu-memory-utilization=0.90",
	} {
		if qualifyFixtureLaunch([]byte(good+" "+options+"\n"), n) == nil {
			t.Errorf("unbounded or unknown options accepted: %s", options)
		}
	}
}

func TestServingFlagDiagnosticsNameQualifiedOptions(t *testing.T) {
	n := control.NativeModel{Runtime: "vllm", Endpoint: "http://127.0.0.1:9000", Model: "selected"}
	good := strings.TrimSpace(string(nativeLaunchFixture(t, &n)))
	err := qualifyFixtureLaunch([]byte(good+" --max-num-seqs 99\n"), n)
	if err == nil || !strings.Contains(err.Error(), "--max-num-seqs") {
		t.Fatalf("bound diagnostic = %v", err)
	}
	err = qualifyFixtureLaunch([]byte(good+" --secret-option value\n"), n)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unknown option diagnostic = %v", err)
	}
}

func servingCapacityManager(t *testing.T, outputs map[string][]byte) *SystemdManager {
	t.Helper()
	m, err := newSystemdManager(testConfig(), &fakeRunner{outputs: outputs}, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCapacityUsesOwnedServingReservation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		percent  uint32
		required uint64
		headroom uint64
		free     string
		ok       bool
	}{
		// 0.90 x 24576 MiB = 22119 MiB, rounded up.
		{"default reservation fits", 0, 0, 0, "22119, 24576", true},
		{"default reservation short", 0, 0, 0, "22118, 24576", false},
		{"lower utilization fits", 50, 0, 0, "12288, 24576", true},
		{"measured requirement dominates", 50, 20000, 0, "19999, 24576", false},
		{"reservation dominates requirement", 90, 1000, 0, "22118, 24576", false},
		{"headroom added", 50, 0, 100, "12387, 24576", false},
		{"headroom fits", 50, 0, 100, "12388, 24576", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := servingCapacityManager(t, map[string][]byte{gpuFreeTotalCommand: []byte(tc.free + "\n")})
			p := &m.config.Catalog.Profiles[0]
			p.RequiredMiB = tc.required
			p.NativeModel = &control.NativeModel{Runtime: "vllm", Owned: &control.OwnedLaunch{Serving: control.ServingOptions{Version: 1, GPUMemoryPercent: tc.percent}}}
			m.config.CapacityHeadroomMiB = tc.headroom
			err := m.capacity(context.Background(), p.ID)
			if (err == nil) != tc.ok {
				t.Fatalf("capacity = %v, want ok %v", err, tc.ok)
			}
			if err != nil && (!errors.Is(err, ErrCapacity) || !strings.Contains(err.Error(), "total VRAM")) {
				t.Fatalf("capacity error = %v", err)
			}
		})
	}
}

func TestCapacityRejectsUnreadableTotal(t *testing.T) {
	for _, output := range []string{"100", "100, x", "200, 100", "0, 0", "x, 100"} {
		m := servingCapacityManager(t, map[string][]byte{gpuFreeTotalCommand: []byte(output)})
		p := &m.config.Catalog.Profiles[0]
		p.NativeModel = &control.NativeModel{Runtime: "vllm", Owned: &control.OwnedLaunch{Serving: control.ServingOptions{Version: 1}}}
		if err := m.capacity(context.Background(), p.ID); !errors.Is(err, ErrCapacity) {
			t.Fatalf("output %q = %v", output, err)
		}
	}
	m := servingCapacityManager(t, map[string][]byte{})
	m.runner.(*fakeRunner).errs = map[string]error{gpuFreeTotalCommand: errors.New("no GPU")}
	p := &m.config.Catalog.Profiles[0]
	p.NativeModel = &control.NativeModel{Runtime: "vllm", Owned: &control.OwnedLaunch{Serving: control.ServingOptions{Version: 1}}}
	if err := m.capacity(context.Background(), p.ID); !errors.Is(err, ErrCapacity) {
		t.Fatalf("query failure = %v", err)
	}
}

// writeAdoptedServingLaunch writes an adopted vLLM launch with options and
// binds its fingerprint.
func writeAdoptedServingLaunch(t *testing.T, options string) control.NativeModel {
	t.Helper()
	n := control.NativeModel{Runtime: "vllm", Endpoint: "http://127.0.0.1:9000", Model: "selected"}
	raw := []byte(strings.TrimSpace(string(nativeLaunchFixture(t, &n))) + options + "\n")
	n.LaunchFile = filepath.Join(t.TempDir(), "adopted.service")
	if err := os.WriteFile(n.LaunchFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	n.LaunchSHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	return n
}

func TestCapacityUsesAdoptedServingReservation(t *testing.T) {
	m := servingCapacityManager(t, map[string][]byte{gpuFreeTotalCommand: []byte("12287, 24576\n")})
	p := &m.config.Catalog.Profiles[0]
	n := writeAdoptedServingLaunch(t, " --gpu-memory-utilization 0.5 --max-num-seqs 4")
	p.NativeModel = &n
	if err := m.capacity(context.Background(), p.ID); !errors.Is(err, ErrCapacity) || !strings.Contains(err.Error(), "0.50") {
		t.Fatalf("adopted reservation short = %v", err)
	}
	m.runner.(*fakeRunner).outputs[gpuFreeTotalCommand] = []byte("12288, 24576\n")
	if err := m.capacity(context.Background(), p.ID); err != nil {
		t.Fatalf("adopted reservation fits = %v", err)
	}
	// A changed launch file no longer matches its fingerprint.
	if err := os.WriteFile(n.LaunchFile, []byte("[Service]\nExecStart=/usr/bin/vllm serve /m --gpu-memory-utilization 0.95\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.capacity(context.Background(), p.ID); !errors.Is(err, ErrCapacity) || !errors.Is(err, ErrLaunchChanged) {
		t.Fatalf("changed adopted launch = %v", err)
	}
}

func TestCapacityRefusesUnreadableAdoptedLaunch(t *testing.T) {
	missing := control.NativeModel{Runtime: "vllm", LaunchFile: filepath.Join(t.TempDir(), "missing.service"), LaunchSHA256: strings.Repeat("a", 64)}
	short := writeAdoptedServingLaunch(t, "")
	raw := []byte("[Service]\nExecStart=/usr/bin/vllm\n")
	if err := os.WriteFile(short.LaunchFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	short.LaunchSHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	unparsable := writeAdoptedServingLaunch(t, "")
	raw = []byte("[Service]\nExecStart=/usr/bin/vllm serve /m --unknown x\n")
	if err := os.WriteFile(unparsable.LaunchFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	unparsable.LaunchSHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	badUnit := writeAdoptedServingLaunch(t, "")
	raw = []byte("ExecStart\n")
	if err := os.WriteFile(badUnit.LaunchFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	badUnit.LaunchSHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	for name, n := range map[string]control.NativeModel{"missing": missing, "short": short, "unparsable": unparsable, "bad unit": badUnit} {
		m := servingCapacityManager(t, map[string][]byte{})
		p := &m.config.Catalog.Profiles[0]
		p.NativeModel = &n
		if err := m.capacity(context.Background(), p.ID); !errors.Is(err, ErrCapacity) {
			t.Fatalf("%s = %v", name, err)
		}
	}
}

func TestCapacityAdoptedWithoutUtilizationKeepsMeasuredRule(t *testing.T) {
	m := servingCapacityManager(t, map[string][]byte{gpuFreeCommand: []byte("100\n")})
	p := &m.config.Catalog.Profiles[0]
	n := writeAdoptedServingLaunch(t, " --max-num-seqs 4")
	p.NativeModel = &n
	if err := m.capacity(context.Background(), p.ID); err != nil {
		t.Fatalf("no requirement = %v", err)
	}
	p.RequiredMiB = 101
	if err := m.capacity(context.Background(), p.ID); !errors.Is(err, ErrCapacity) {
		t.Fatalf("measured requirement = %v", err)
	}
	for _, call := range m.runner.(*fakeRunner).calls {
		if call == gpuFreeTotalCommand {
			t.Fatal("launch without utilization queried total VRAM")
		}
	}
}

func TestReservedCapacityRejectsOverflow(t *testing.T) {
	m := servingCapacityManager(t, map[string][]byte{gpuFreeTotalCommand: []byte("100, 200\n")})
	p := &m.config.Catalog.Profiles[0]
	p.RequiredMiB = ^uint64(0)
	p.NativeModel = &control.NativeModel{Runtime: "vllm", Owned: &control.OwnedLaunch{Serving: control.ServingOptions{Version: 1}}}
	m.config.CapacityHeadroomMiB = 1
	if err := m.capacity(context.Background(), p.ID); !errors.Is(err, ErrCapacity) || !strings.Contains(err.Error(), "overflows") {
		t.Fatalf("overflow = %v", err)
	}
}

func TestHeadroomAcceptsOwnedServingReservation(t *testing.T) {
	config := SystemdConfig{Catalog: &control.Catalog{Version: 6, Profiles: []control.WorkloadProfile{
		{NativeModel: &control.NativeModel{Owned: &control.OwnedLaunch{Serving: control.ServingOptions{Version: 1}}}},
	}}}
	if !config.measuresCapacity() {
		t.Fatal("owned serving reservation does not count as a measured requirement")
	}
}

// The model architecture selects the one tested tool call parser.
func TestToolCallModelMatchesParser(t *testing.T) {
	dir := t.TempDir()
	for architecture, parser := range map[string]string{
		"Qwen3_5ForConditionalGeneration":     "qwen3_coder",
		"Qwen4MoeForConditionalGeneration":    "qwen4",
		"MuseGlimmerForConditionalGeneration": "muse_glimmer",
	} {
		config := strings.Replace(toolChoiceConfig, "Qwen3_5ForConditionalGeneration", architecture, 1)
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkToolCallModel(dir, parser); err != nil {
			t.Fatalf("%s with %s: %v", architecture, parser, err)
		}
		for _, other := range []string{"qwen3_coder", "qwen4", "muse_glimmer", "hermes", ""} {
			if err := checkToolCallModel(dir, other); other != parser && !errors.Is(err, ErrLaunchUnsupported) {
				t.Errorf("%s with %q: %v", architecture, other, err)
			}
		}
		fp8 := strings.Replace(config, "NVFP4", "FP8", 1)
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(fp8), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkToolCallModel(dir, parser); !errors.Is(err, ErrLaunchUnsupported) {
			t.Errorf("%s without NVFP4: %v", architecture, err)
		}
	}
}

// An untested selection accepts each built-in parser name in the launch of an
// owned model, and only there.
func TestUntestedParserLaunchGrammar(t *testing.T) {
	untested := control.NativeModel{Runtime: "vllm", Owned: &control.OwnedLaunch{Serving: control.ServingOptions{Version: 1, UntestedParsers: true}}}
	parse := func(n control.NativeModel, options string) (serverFlags, error) {
		return parseModelServerCommand(strings.Fields("/bin/vllm serve /model "+options), n)
	}
	for _, args := range []string{
		"--enable-auto-tool-choice --tool-call-parser hermes",
		"--enable-auto-tool-choice --tool-call-parser hermes --reasoning-parser deepseek_r1",
		"--enable-auto-tool-choice --tool-call-parser granite-20b-fc",
	} {
		if _, err := parse(untested, args); err != nil {
			t.Errorf("untested selection refused %q: %v", args, err)
		}
		for name, n := range map[string]control.NativeModel{
			"tested":  {Runtime: "vllm", Owned: &control.OwnedLaunch{Serving: control.ServingOptions{Version: 1}}},
			"adopted": {Runtime: "vllm"},
		} {
			if _, err := parse(n, args); !errors.Is(err, ErrLaunchUnsupported) {
				t.Errorf("%s launch accepted %q: %v", name, args, err)
			}
		}
	}
	for _, args := range []string{
		"--tool-call-parser hermes",
		"--enable-auto-tool-choice --tool-call-parser /private/parser.py",
		"--enable-auto-tool-choice --tool-call-parser ../parser",
		"--enable-auto-tool-choice --tool-call-parser Hermes",
		"--enable-auto-tool-choice --tool-call-parser hermes --reasoning-parser a.b",
		"--enable-auto-tool-choice --tool-call-parser hermes --tool-parser-plugin /private/parser.py",
		"--enable-auto-tool-choice --tool-call-parser hermes --reasoning-parser-plugin /private/parser.py",
	} {
		if _, err := parse(untested, args); !errors.Is(err, ErrLaunchUnsupported) {
			t.Errorf("untested selection accepted %q: %v", args, err)
		}
	}
}

// An untested selection has no model rule, so the launch must have the
// recorded parsers.
func TestUntestedParserSelectionMustMatchRecord(t *testing.T) {
	record := control.ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "hermes", ReasoningParser: "deepseek_r1"}
	n := control.NativeModel{Runtime: "vllm", Owned: &control.OwnedLaunch{Serving: record}}
	for options, changed := range map[string]bool{
		"--enable-auto-tool-choice --tool-call-parser hermes --reasoning-parser deepseek_r1":  false,
		"--enable-auto-tool-choice --tool-call-parser hermes":                                 true,
		"--enable-auto-tool-choice --tool-call-parser hermes --reasoning-parser qwen3":        true,
		"--enable-auto-tool-choice --tool-call-parser mistral --reasoning-parser deepseek_r1": true,
		"--reasoning-parser deepseek_r1":                                                      true,
	} {
		flags, err := parseModelServerCommand(strings.Fields("/bin/vllm serve /model "+options), n)
		if err != nil {
			t.Fatalf("%q: %v", options, err)
		}
		if err := checkParserSelection(flags, n); errors.Is(err, ErrLaunchChanged) != changed || (!changed && err != nil) {
			t.Errorf("%q: selection = %v, want changed %t", options, err, changed)
		}
	}
}

// The fp8 KV cache needs a model architecture that passed a run with it, and
// an owned launch must have the recorded dtype.
func TestKVCacheDTypeCheck(t *testing.T) {
	dir := t.TempDir()
	write := func(config string) {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	owned := func(dtype string) control.NativeModel {
		return control.NativeModel{Runtime: "vllm", Owned: &control.OwnedLaunch{Serving: control.ServingOptions{Version: 1, KVCacheDType: dtype}}}
	}
	write(`{"architectures":["Qwen4MoeForConditionalGeneration"]}`)
	for name, c := range map[string]struct {
		flag string
		n    control.NativeModel
		want error
	}{
		"recorded fp8":       {"fp8", owned("fp8"), nil},
		"recorded auto":      {"auto", owned(""), nil},
		"adopted fp8":        {"fp8", control.NativeModel{Runtime: "vllm"}, nil},
		"fp8 not recorded":   {"fp8", owned("auto"), ErrLaunchChanged},
		"fp8 recorded only":  {"auto", owned("fp8"), ErrLaunchChanged},
		"no serving options": {"", control.NativeModel{Runtime: "vllm", Owned: &control.OwnedLaunch{}}, nil},
	} {
		if err := checkKVCacheDType(serverFlags{model: dir, kvCacheDType: c.flag}, c.n); !errors.Is(err, c.want) || (c.want == nil && err != nil) {
			t.Errorf("%s: check = %v, want %v", name, err, c.want)
		}
	}
	for _, config := range []string{
		`{"architectures":["Qwen3_5ForConditionalGeneration"]}`,
		`{"architectures":["Qwen4MoeForConditionalGeneration","Other"]}`,
		`{"architectures":[]}`,
		`{}`,
		`not JSON`,
	} {
		write(config)
		if err := checkKVCacheDType(serverFlags{model: dir, kvCacheDType: "fp8"}, owned("fp8")); !errors.Is(err, ErrLaunchUnsupported) {
			t.Errorf("fp8 for %s = %v, want unsupported", config, err)
		}
		if err := checkKVCacheDType(serverFlags{model: dir, kvCacheDType: "auto"}, owned("")); err != nil {
			t.Errorf("auto for %s = %v", config, err)
		}
	}
}
