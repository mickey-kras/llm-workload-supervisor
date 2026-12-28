package control

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func servingProfile(s ServingOptions) WorkloadProfile {
	p := ownedVLLMProfile()
	p.NativeModel.Owned.Serving = s
	return p
}

func TestServingOptionsRenderDefaultsExplicitly(t *testing.T) {
	got := ServingOptions{Version: ServingOptionsVersion}.Args()
	want := []string{
		"--gpu-memory-utilization", "0.90",
		"--kv-cache-dtype", "auto",
		"--enable-chunked-prefill",
		"--enable-prefix-caching", "--prefix-caching-hash-algo", "sha256",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("defaults = %q, want %q", got, want)
	}
	if args := (ServingOptions{}).Args(); args != nil {
		t.Fatalf("absent options rendered %q", args)
	}
	full := ServingOptions{Version: 1, GPUMemoryPercent: 75, KVCacheDType: "auto", MaxNumSeqs: 8, MaxNumBatchedTokens: 4096, DisablePrefixCaching: true}
	want = []string{
		"--gpu-memory-utilization", "0.75",
		"--kv-cache-dtype", "auto",
		"--enable-chunked-prefill",
		"--no-enable-prefix-caching",
		"--max-num-seqs", "8",
		"--max-num-batched-tokens", "4096",
	}
	if got := full.Args(); !slices.Equal(got, want) {
		t.Fatalf("full = %q, want %q", got, want)
	}
}

func TestServingOptionsRenderReasoningParserLast(t *testing.T) {
	s := ServingOptions{Version: 1, TokenizerMode: TokenizerModeHF}
	before := s.Args()
	s.ReasoningParser = ReasoningParserFor("Qwen4MoeForConditionalGeneration")
	if got, want := s.Args(), append(slices.Clone(before), "--reasoning-parser", "qwen4"); !slices.Equal(got, want) {
		t.Fatalf("with reasoning parser = %q, want %q", got, want)
	}
	if parser := ReasoningParserFor("LlamaForCausalLM"); parser != "" {
		t.Fatalf("untested architecture got parser %q", parser)
	}
}

// The tokenizer mode renders after every earlier option, so options without
// it keep their exact earlier arguments.
func TestServingOptionsRenderTokenizerModeLast(t *testing.T) {
	s := ServingOptions{Version: 1, MaxNumSeqs: 64}
	before := s.Args()
	s.TokenizerMode = TokenizerModeHF
	got := s.Args()
	want := append(slices.Clone(before), "--tokenizer-mode", "hf")
	if !slices.Equal(got, want) {
		t.Fatalf("with tokenizer mode = %q, want %q", got, want)
	}
	if slices.Contains(before, "--tokenizer-mode") {
		t.Fatalf("options without a tokenizer mode render it: %q", before)
	}
	var decoded ServingOptions
	if err := json.Unmarshal([]byte(`{"version":1,"tokenizerMode":"hf"}`), &decoded); err != nil || decoded.TokenizerMode != TokenizerModeHF {
		t.Fatalf("decode = %+v, %v", decoded, err)
	}
}

func TestToolChoiceCatalogRoundTrip(t *testing.T) {
	s := ServingOptions{Version: 1, TokenizerMode: TokenizerModeHF, ReasoningParser: "qwen3"}
	before := s.Args()
	s.ToolCallParser = ToolCallParserQwen3Coder
	// The reasoning parser stays the last rendered argument.
	last := len(before) - 2
	want := append(slices.Clone(before[:last]), "--enable-auto-tool-choice", "--tool-call-parser", "qwen3_coder")
	want = append(want, before[last:]...)
	c := Catalog{Version: CatalogVersionServing, Profiles: []WorkloadProfile{servingProfile(s)}}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeCatalogBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	decoded := got.Profiles[0].NativeModel.Owned.Serving
	if decoded != s || !slices.Equal(decoded.Args(), want) {
		t.Fatalf("tool choice changed on round trip: %+v, %q", decoded, decoded.Args())
	}
	decoded.ToolCallParser = ""
	if !slices.Equal(decoded.Args(), before) {
		t.Fatal("removing tool choice changed earlier options")
	}
}

func TestServingOptionsBounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		s    ServingOptions
		ok   bool
	}{
		{"defaults", ServingOptions{Version: 1}, true},
		{"version", ServingOptions{Version: 2}, false},
		{"utilization below", ServingOptions{Version: 1, GPUMemoryPercent: MinGPUMemoryPercent - 1}, false},
		{"utilization at minimum", ServingOptions{Version: 1, GPUMemoryPercent: MinGPUMemoryPercent}, true},
		{"utilization at maximum", ServingOptions{Version: 1, GPUMemoryPercent: MaxGPUMemoryPercent}, true},
		{"utilization above", ServingOptions{Version: 1, GPUMemoryPercent: MaxGPUMemoryPercent + 1}, false},
		{"sequences at minimum", ServingOptions{Version: 1, MaxNumSeqs: 1}, true},
		{"sequences at maximum", ServingOptions{Version: 1, MaxNumSeqs: MaxServingNumSeqs}, true},
		{"sequences above", ServingOptions{Version: 1, MaxNumSeqs: MaxServingNumSeqs + 1}, false},
		{"batched below", ServingOptions{Version: 1, MaxNumBatchedTokens: MinBatchedTokens - 1}, false},
		{"batched at minimum", ServingOptions{Version: 1, MaxNumBatchedTokens: MinBatchedTokens}, true},
		{"batched at maximum", ServingOptions{Version: 1, MaxNumBatchedTokens: MaxBatchedTokens}, true},
		{"batched above", ServingOptions{Version: 1, MaxNumBatchedTokens: MaxBatchedTokens + 1}, false},
		{"dtype auto", ServingOptions{Version: 1, KVCacheDType: "auto"}, true},
		{"dtype fp8", ServingOptions{Version: 1, KVCacheDType: "fp8"}, true},
		{"dtype fp8 variant", ServingOptions{Version: 1, KVCacheDType: "fp8_e4m3"}, false},
		{"dtype other", ServingOptions{Version: 1, KVCacheDType: "bfloat16"}, false},
		{"tokenizer mode hf", ServingOptions{Version: 1, TokenizerMode: TokenizerModeHF}, true},
		{"tokenizer mode auto", ServingOptions{Version: 1, TokenizerMode: "auto"}, false},
		{"tokenizer mode model code", ServingOptions{Version: 1, TokenizerMode: "qwen4"}, false},
		{"reasoning parser", ServingOptions{Version: 1, ReasoningParser: "muse_glimmer"}, true},
		{"reasoning parser unknown", ServingOptions{Version: 1, ReasoningParser: "custom"}, false},
		{"tokenizer mode custom", ServingOptions{Version: 1, TokenizerMode: "custom"}, false},
		{"incompatible parsers", ServingOptions{Version: 1, ReasoningParser: "qwen4", ToolCallParser: ToolCallParserQwen3Coder}, false},
		{"tool parser of a reasoning model", ServingOptions{Version: 1, ReasoningParser: "qwen4", ToolCallParser: "qwen4"}, true},
		{"tool parser of a second reasoning model", ServingOptions{Version: 1, ReasoningParser: "muse_glimmer", ToolCallParser: "muse_glimmer"}, true},
		{"tool parser before setup derives the reasoning parser", ServingOptions{Version: 1, ToolCallParser: "qwen4"}, true},
		{"parsers of two reasoning models", ServingOptions{Version: 1, ReasoningParser: "qwen4", ToolCallParser: "muse_glimmer"}, false},
		{"unknown parser", ServingOptions{Version: 1, ToolCallParser: "auto"}, false},
		{"parser plugin", ServingOptions{Version: 1, ToolCallParser: "/tmp/plugin.py"}, false},
		{"parser arguments", ServingOptions{Version: 1, ToolCallParser: "qwen3_coder --plugin"}, false},
	} {
		err := tc.s.Validate()
		if (err == nil) != tc.ok {
			t.Fatalf("%s: Validate = %v, want ok %v", tc.name, err, tc.ok)
		}
	}
	if got := strings.Join((ServingOptions{Version: 1, KVCacheDType: "fp8"}).Args(), " "); !strings.Contains(got, "--kv-cache-dtype fp8 ") {
		t.Fatalf("fp8 args = %s", got)
	}
	if !KVCacheFP8Tested("Qwen4MoeForConditionalGeneration") || KVCacheFP8Tested("Qwen3_5ForConditionalGeneration") || KVCacheFP8Tested("") {
		t.Fatal("the fp8 KV cache is for the Qwen4 MoE architecture only")
	}
}

func TestServingOptionsRequireCatalogVersion6(t *testing.T) {
	p := servingProfile(ServingOptions{Version: 1})
	for _, version := range []int{2, 4, 5} {
		if err := (Catalog{Version: version, Profiles: []WorkloadProfile{p}}).Validate(); !errors.Is(err, ErrServingRequiresV6) {
			t.Fatalf("version %d = %v, want ErrServingRequiresV6", version, err)
		}
	}
	c := Catalog{Version: 6, Profiles: []WorkloadProfile{p}}
	if err := c.Validate(); err != nil {
		t.Fatalf("v6 serving rejected: %v", err)
	}
	if got := LowestCatalogVersion(c); got != CatalogVersionServing {
		t.Fatalf("lowest version = %d, want 6", got)
	}
	limited := limitedProfile(ResourceLimits{Version: 1, MemoryMaxMiB: 4096})
	limited.ID, limited.Unit, limited.Cgroup = "other", "lws-owned-other.service", "/user.slice/user-1000.slice/user@1000.service/app.slice/lws-owned-other.service"
	if got := LowestCatalogVersion(Catalog{Profiles: []WorkloadProfile{limited, p}}); got != CatalogVersionServing {
		t.Fatalf("limits with serving lowest version = %d, want 6", got)
	}
	if got := LowestCatalogVersion(Catalog{Profiles: []WorkloadProfile{ownedVLLMProfile()}}); got != CatalogVersionOwned {
		t.Fatalf("owned without serving lowest version = %d, want 2", got)
	}
	invalid := servingProfile(ServingOptions{Version: 1, MaxNumSeqs: 65})
	if err := (Catalog{Version: 6, Profiles: []WorkloadProfile{invalid}}).Validate(); err == nil {
		t.Fatal("v6 accepted an out-of-range serving option")
	}
}

func TestServingOptionsStrictDecode(t *testing.T) {
	c := Catalog{Version: 6, Profiles: []WorkloadProfile{servingProfile(ServingOptions{Version: 1, GPUMemoryPercent: 80, MaxNumSeqs: 4})}}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeCatalogBytes(raw)
	if err != nil || decoded.Profiles[0].NativeModel.Owned.Serving != c.Profiles[0].NativeModel.Owned.Serving {
		t.Fatalf("round trip = %+v, %v", decoded, err)
	}
	for _, bad := range []string{`{}`, `null`, `{"version":1,"unknown":1}`, `{"version":1,"version":1}`,
		`{"version":1,"toolCallParser":"","toolCallParser":"qwen3_coder"}`, `{"version":1,"enableAutoToolChoice":true}`} {
		text := strings.Replace(string(raw), `"serving":{"version":1,"gpuMemoryPercent":80,"maxNumSeqs":4}`, `"serving":`+bad, 1)
		if text == string(raw) {
			t.Fatal("fixture did not change")
		}
		if _, err := DecodeCatalogBytes([]byte(text)); err == nil {
			t.Fatalf("serving %s accepted", bad)
		}
	}
	// Absent options keep the exact bytes without a serving key.
	plain, err := json.Marshal(ownedVLLMProfile())
	if err != nil || strings.Contains(string(plain), "serving") {
		t.Fatalf("absent serving options encoded: %s, %v", plain, err)
	}
}

func TestGPUReservation(t *testing.T) {
	for _, tc := range []struct {
		percent uint32
		total   uint64
		want    uint64
	}{{90, 24576, 22119}, {50, 24576, 12288}, {95, 81920, 77824}, {90, 1, 1}, {90, ^uint64(0), ^uint64(0)}} {
		if got := GPUReservationMiB(tc.percent, tc.total); got != tc.want {
			t.Fatalf("GPUReservationMiB(%d, %d) = %d, want %d", tc.percent, tc.total, got, tc.want)
		}
	}
	if FormatGPUMemoryUtilization(50) != "0.50" || FormatGPUMemoryUtilization(95) != "0.95" {
		t.Fatal("utilization format")
	}
}

func TestOwnedUnitsConflictWithTheirPeers(t *testing.T) {
	p := servingProfile(ServingOptions{Version: 1})
	q := ownedVLLMProfile()
	q.ID, q.Unit = "other", "lws-owned-other.service"
	c := Catalog{Profiles: []WorkloadProfile{p, q}}
	if c.OwnedConflictUnits(p) != q.Unit || c.OwnedConflictUnits(q) != p.Unit {
		t.Fatal("owned units lost their conflict backstop")
	}
}

// Each tested architecture has one tool call parser. It pairs only with the
// reasoning parser of the same architecture, and the reasoning parser stays
// the last rendered argument.
func TestToolCallParserPairsByArchitecture(t *testing.T) {
	for architecture, tool := range map[string]string{
		"Qwen3_5ForConditionalGeneration":     "qwen3_coder",
		"Qwen4MoeForConditionalGeneration":    "qwen4",
		"MuseGlimmerForConditionalGeneration": "muse_glimmer",
	} {
		reasoning := ReasoningParserFor(architecture)
		if ToolCallParserFor(architecture) != tool || !ValidToolCallParser(tool) || !ToolCallParserPairs(tool, reasoning) {
			t.Fatalf("%s: parser %q with reasoning parser %q is not accepted", architecture, ToolCallParserFor(architecture), reasoning)
		}
		args := ServingOptions{Version: 1, ToolCallParser: tool, ReasoningParser: reasoning}.Args()
		want := []string{FlagEnableAutoToolChoice, FlagToolCallParser, tool}
		if reasoning != "" {
			want = append(want, FlagReasoningParser, reasoning)
		}
		if len(args) < len(want) || !slices.Equal(args[len(args)-len(want):], want) {
			t.Fatalf("%s: rendered %q, want suffix %q", architecture, args, want)
		}
	}
	if ToolCallParserFor("Other") != "" || ValidToolCallParser("") || ValidToolCallParser("hermes") ||
		ToolCallParserPairs("qwen3_coder", "qwen4") || ToolCallParserPairs("qwen3_coder", "") || ToolCallParserPairs("qwen4", "") || ToolCallParserPairs("", "") {
		t.Fatal("an untested parser or pair is accepted")
	}
}

func TestUntestedParserSelection(t *testing.T) {
	for name, c := range map[string]struct {
		options ServingOptions
		valid   bool
	}{
		"tool parser alone":      {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "hermes"}, true},
		"both parsers":           {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "hermes", ReasoningParser: "deepseek_r1"}, true},
		"tested with other":      {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "qwen4", ReasoningParser: "qwen3"}, true},
		"hyphen in the name":     {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "granite-20b-fc"}, true},
		"no tool parser":         {ServingOptions{Version: 1, UntestedParsers: true, ReasoningParser: "deepseek_r1"}, false},
		"no parser":              {ServingOptions{Version: 1, UntestedParsers: true}, false},
		"tested pair":            {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "qwen4", ReasoningParser: "qwen4"}, false},
		"path":                   {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "/private/parser.py"}, false},
		"module":                 {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "plugin.parser"}, false},
		"upper case":             {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "Hermes"}, false},
		"option as the name":     {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "-hermes"}, false},
		"long name":              {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: strings.Repeat("a", 41)}, false},
		"reasoning path":         {ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "hermes", ReasoningParser: "../r"}, false},
		"no opt-in, no test":     {ServingOptions{Version: 1, ToolCallParser: "hermes"}, false},
		"no opt-in, tested pair": {ServingOptions{Version: 1, ToolCallParser: "qwen4", ReasoningParser: "qwen4"}, true},
	} {
		if err := c.options.Validate(); (err == nil) != c.valid {
			t.Errorf("%s: validate = %v, want valid %t", name, err, c.valid)
		}
	}
	options := ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "hermes", ReasoningParser: "deepseek_r1"}
	raw, err := json.Marshal(options)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ServingOptions
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded != options {
		t.Fatalf("round trip = %+v, %v", decoded, err)
	}
	if got := strings.Join(options.Args(), " "); !strings.HasSuffix(got, "--enable-auto-tool-choice --tool-call-parser hermes --reasoning-parser deepseek_r1") {
		t.Fatalf("args = %s", got)
	}
}
