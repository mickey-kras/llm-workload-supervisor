package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// ServingOptionsVersion is the only accepted serving options contract.
const ServingOptionsVersion = 1

// ErrServingRequiresV6 rejects serving options in a catalog version that
// predates them.
var ErrServingRequiresV6 = errors.New("vLLM serving options require catalog version 6")

// ErrEmptyServingOptions rejects a present but null or empty serving options
// object. omitzero would otherwise decode it to the absent form and drop the
// key, so the accepted bytes could not round-trip.
var ErrEmptyServingOptions = errors.New("serving options object must not be empty")

// The vLLM command-line options that the KV cache and batching settings use.
// They are verified against vLLM 0.14.1, the minimum serving version.
const (
	FlagGPUMemoryUtilization = "--gpu-memory-utilization"
	FlagKVCacheDType         = "--kv-cache-dtype"
	FlagEnablePrefixCaching  = "--enable-prefix-caching"
	FlagNoPrefixCaching      = "--no-enable-prefix-caching"
	FlagPrefixCachingHash    = "--prefix-caching-hash-algo"
	FlagEnableChunkedPrefill = "--enable-chunked-prefill"
	FlagMaxNumSeqs           = "--max-num-seqs"
	FlagMaxNumBatchedTokens  = "--max-num-batched-tokens"
	// FlagTokenizerMode selects the vLLM tokenizer and chat renderer. It is
	// verified against vLLM 0.36.0rc1.
	FlagTokenizerMode        = "--tokenizer-mode"
	FlagEnableAutoToolChoice = "--enable-auto-tool-choice"
	FlagToolCallParser       = "--tool-call-parser"
	// FlagReasoningParser selects the built-in vLLM parser that moves the
	// reasoning of a model out of the answer text.
	FlagReasoningParser = "--reasoning-parser"
	// FlagEnableSleepMode lets vLLM move the weights from the GPU to host
	// memory and back. It is verified against vLLM 0.36.0rc1.
	FlagEnableSleepMode = "--enable-sleep-mode"
	// FlagUDS makes vLLM listen on a Unix socket and on no TCP port.
	FlagUDS = "--uds"
)

// SleepModeEnvironment is the vLLM setting that opens the sleep and wake
// routes. vLLM serves these routes, and other routes of its development
// mode, without the API key. A launch with sleep mode therefore listens
// only on a Unix socket in the private runtime directory of its unit.
const SleepModeEnvironment = "VLLM_SERVER_DEV_MODE"

// ErrSleepRequiresV10 rejects sleep mode in a catalog version that predates
// it.
var ErrSleepRequiresV10 = errors.New("vLLM sleep mode requires catalog version 10")

// Bounds and defaults of the serving options. GPU memory utilization is a
// whole percentage, so the rendered value is exact and a vLLM update cannot
// change it.
const (
	DefaultGPUMemoryPercent = 90
	MinGPUMemoryPercent     = 50
	MaxGPUMemoryPercent     = 95
	MaxServingNumSeqs       = 64
	// StateModelMaxNumSeqs is the concurrent sequence limit that setup
	// proposes for a hybrid model with state layers. Qwen3.8-27B NVFP4 has
	// 119 state blocks on a 32 GB GPU, below the vLLM default of 256.
	StateModelMaxNumSeqs = MaxServingNumSeqs
	MinBatchedTokens     = 256
	MaxBatchedTokens     = 65536
	// KVCacheDTypeAuto stores the KV cache in the model data type.
	KVCacheDTypeAuto = "auto"
	// KVCacheDTypeFP8 stores the KV cache in 8-bit floats. Only tested
	// model architectures can use it.
	KVCacheDTypeFP8 = "fp8"
	// PrefixCachingHashSHA256 is the cryptographic prefix hash. It prevents
	// hash collisions between prefixes.
	PrefixCachingHashSHA256 = "sha256"
	// TokenizerModeHF is the Hugging Face tokenizer with the pinned Jinja
	// chat template. vLLM selects a model's own chat encoder under "auto"
	// for some architectures, such as Qwen4MoeForConditionalGeneration, and
	// that encoder is Python code from the checkpoint. "hf" keeps the code-free
	// tokenizer files and the pinned template.
	TokenizerModeHF = "hf"
	// ToolCallParserQwen3Coder is the built-in parser for Qwen3.8.
	ToolCallParserQwen3Coder = "qwen3_coder"
)

// toolCallParsers are the built-in vLLM tool call parsers, by model
// architecture. Each one is tested with an NVFP4 model on a real host,
// together with the reasoning parser of the same architecture. A parser
// plugin is Python code, so no option selects one.
var toolCallParsers = map[string]string{
	"MuseGlimmerForConditionalGeneration": "muse_glimmer",
	"Qwen3_5ForConditionalGeneration":     ToolCallParserQwen3Coder,
	"Qwen4MoeForConditionalGeneration":    "qwen4",
}

// ToolCallParserFor returns the tool call parser of a model architecture, or
// an empty string when no tested parser exists.
func ToolCallParserFor(architecture string) string {
	return toolCallParsers[architecture]
}

// ValidToolCallParser reports whether a tested built-in parser has the name.
func ValidToolCallParser(name string) bool {
	for _, parser := range toolCallParsers {
		if parser == name {
			return true
		}
	}
	return false
}

// ToolCallParserPairs reports whether one tested model architecture uses
// both parsers.
func ToolCallParserPairs(tool, reasoning string) bool {
	for architecture, parser := range toolCallParsers {
		if parser == tool && reasoningParsers[architecture] == reasoning {
			return true
		}
	}
	return false
}

// reasoningParsers are the built-in vLLM reasoning parsers, by model
// architecture. Each one is tested with a model on a real host. A parser
// plugin is Python code, so no option selects one.
var reasoningParsers = map[string]string{
	"MuseGlimmerForConditionalGeneration": "muse_glimmer",
	"Qwen3_5ForConditionalGeneration":     "qwen3",
	"Qwen4MoeForConditionalGeneration":    "qwen4",
}

// ReasoningParserFor returns the parser of a model architecture, or an empty
// string when no tested parser exists.
func ReasoningParserFor(architecture string) string {
	return reasoningParsers[architecture]
}

// ValidReasoningParser reports whether a tested built-in parser has the name.
func ValidReasoningParser(name string) bool {
	for _, parser := range reasoningParsers {
		if parser == name {
			return true
		}
	}
	return false
}

// ServingOptions are the bounded vLLM KV cache and batching settings of one
// owned launch. Absent keeps the exact legacy unit bytes and fingerprints.
// Present renders every default explicitly, so a vLLM update cannot change
// it silently. The type is a comparable value struct, like ResourceLimits.
// A zero field selects the default; MaxNumSeqs and MaxNumBatchedTokens
// render only when set, and vLLM then uses its own value.
type ServingOptions struct {
	Version int `json:"version"`
	// GPUMemoryPercent is --gpu-memory-utilization in percent: 50 to 95.
	GPUMemoryPercent uint32 `json:"gpuMemoryPercent,omitempty"`
	// KVCacheDType is "auto" or "fp8". The launch check allows fp8 only
	// for a model architecture that passed a run with it.
	KVCacheDType string `json:"kvCacheDType,omitempty"`
	// MaxNumSeqs is 1 to 64.
	MaxNumSeqs uint32 `json:"maxNumSeqs,omitempty"`
	// MaxNumBatchedTokens is the chunked prefill budget: 256 to 65536.
	MaxNumBatchedTokens uint32 `json:"maxNumBatchedTokens,omitempty"`
	// DisablePrefixCaching renders --no-enable-prefix-caching. It is for
	// diagnosis only.
	DisablePrefixCaching bool `json:"disablePrefixCaching,omitempty"`
	// TokenizerMode is empty, which renders nothing and leaves the vLLM
	// choice, or "hf", which renders --tokenizer-mode hf. Other modes load
	// tokenizer or chat encoder code of the checkpoint, so they are refused.
	TokenizerMode string `json:"tokenizerMode,omitempty"`
	// ToolCallParser selects both required arguments. Empty disables tool choice.
	ToolCallParser string `json:"toolCallParser,omitempty"`
	// ReasoningParser is empty, which renders nothing, or a tested built-in
	// parser. Setup sets it from the model architecture.
	ReasoningParser string `json:"reasoningParser,omitempty"`
	// UntestedParsers accepts a built-in vLLM parser pair that has no test
	// with a real model. The owner then names both parsers, and setup
	// derives none. The installed vLLM must list each name.
	UntestedParsers bool `json:"untestedParsers,omitempty"`
	// SleepMode starts vLLM with sleep mode on a Unix socket. The
	// supervisor can then move the weights to host memory when a different
	// workload needs the GPU, which is faster than a stop and a new start.
	SleepMode bool `json:"sleepMode,omitempty"`
}

// UnmarshalJSON decodes the serving options strictly in every decoder and
// rejects the empty forms with ErrEmptyServingOptions.
func (s *ServingOptions) UnmarshalJSON(raw []byte) error {
	type plain ServingOptions
	var decoded plain
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&decoded); err != nil {
		return err
	}
	if ServingOptions(decoded).IsZero() {
		return ErrEmptyServingOptions
	}
	*s = ServingOptions(decoded)
	return nil
}

// IsZero reports absent serving options.
func (s ServingOptions) IsZero() bool {
	return s == ServingOptions{}
}

// Validate applies the bounded schema.
func (s ServingOptions) Validate() error {
	if s.Version != ServingOptionsVersion {
		return errors.New("unsupported serving options version")
	}
	if s.GPUMemoryPercent != 0 && !ValidGPUMemoryPercent(s.GPUMemoryPercent) {
		return fmt.Errorf("GPU memory utilization must be %d to %d percent", MinGPUMemoryPercent, MaxGPUMemoryPercent)
	}
	if err := ValidKVCacheDType(s.KVCacheDType); err != nil {
		return err
	}
	if s.MaxNumSeqs > MaxServingNumSeqs {
		return fmt.Errorf("maximum concurrent sequences must be 1 to %d", MaxServingNumSeqs)
	}
	if s.MaxNumBatchedTokens != 0 && (s.MaxNumBatchedTokens < MinBatchedTokens || s.MaxNumBatchedTokens > MaxBatchedTokens) {
		return fmt.Errorf("maximum batched tokens must be %d to %d", MinBatchedTokens, MaxBatchedTokens)
	}
	if s.TokenizerMode != "" && s.TokenizerMode != TokenizerModeHF {
		return errors.New("tokenizer mode must be hf or unset")
	}
	return s.validateParsers()
}

// Setup derives the reasoning parser from the model, so a draft can name
// the tool call parser alone. The launch grammar needs the pair.
func (s ServingOptions) validateParsers() error {
	if s.UntestedParsers {
		return s.validateUntestedParsers()
	}
	if s.ToolCallParser != "" && !ValidToolCallParser(s.ToolCallParser) {
		return errors.New("tool call parser must be a tested built-in parser or unset")
	}
	if s.ReasoningParser != "" && !ValidReasoningParser(s.ReasoningParser) {
		return errors.New("reasoning parser must be a tested built-in parser or unset")
	}
	if s.ToolCallParser != "" && s.ReasoningParser != "" && !ToolCallParserPairs(s.ToolCallParser, s.ReasoningParser) {
		return errors.New("the tool call parser and the reasoning parser belong to different models")
	}
	return nil
}

// An untested selection names a tool call parser. The reasoning parser is
// optional, because some models have none. A tested pair needs no opt-in.
func (s ServingOptions) validateUntestedParsers() error {
	if !ValidParserName(s.ToolCallParser) {
		return errors.New("an untested parser selection needs the name of a built-in tool call parser")
	}
	if s.ReasoningParser != "" && !ValidParserName(s.ReasoningParser) {
		return errors.New("the reasoning parser must be the name of a built-in parser or unset")
	}
	if ToolCallParserPairs(s.ToolCallParser, s.ReasoningParser) {
		return errors.New("this parser pair is tested; remove the untested selection")
	}
	return nil
}

// maxParserNameBytes bounds a built-in parser name.
const maxParserNameBytes = 40

// ValidParserName reports whether name has the form of a built-in vLLM
// parser name: a lowercase letter, then lowercase letters, digits, "_" and
// "-". A path or a plugin module never has this form.
func ValidParserName(name string) bool {
	if name == "" || len(name) > maxParserNameBytes || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for _, c := range []byte(name) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// ValidKVCacheDType accepts an empty value, which selects "auto", "auto"
// and "fp8". The launch check allows fp8 only for a model architecture that
// passed a run with it.
func ValidKVCacheDType(value string) error {
	switch value {
	case "", KVCacheDTypeAuto, KVCacheDTypeFP8:
		return nil
	}
	return errors.New("KV cache dtype must be auto or fp8")
}

// kvCacheFP8Architectures are the model architectures that passed a run with
// the fp8 KV cache on a real host: start, capacity, throughput and tool
// calls. FlashInfer compiles a kernel at start for the fp8 path of the other
// tested models, which the read-only sandbox does not allow.
var kvCacheFP8Architectures = map[string]bool{
	"Qwen4MoeForConditionalGeneration": true,
}

// KVCacheFP8Tested reports whether a model architecture passed a run with
// the fp8 KV cache.
func KVCacheFP8Tested(architecture string) bool {
	return kvCacheFP8Architectures[architecture]
}

// EffectiveKVCacheDType is the rendered KV cache dtype.
func (s ServingOptions) EffectiveKVCacheDType() string {
	if s.KVCacheDType == "" {
		return KVCacheDTypeAuto
	}
	return s.KVCacheDType
}

// ValidGPUMemoryPercent reports whether a GPU memory utilization percentage
// is in bounds. The adopted grammar shares it.
func ValidGPUMemoryPercent(percent uint32) bool {
	return percent >= MinGPUMemoryPercent && percent <= MaxGPUMemoryPercent
}

// EffectiveGPUMemoryPercent is the rendered GPU memory utilization.
func (s ServingOptions) EffectiveGPUMemoryPercent() uint32 {
	if s.GPUMemoryPercent == 0 {
		return DefaultGPUMemoryPercent
	}
	return s.GPUMemoryPercent
}

// FormatGPUMemoryUtilization renders a percentage as the exact two-digit
// fraction that vLLM reads, such as 0.90.
func FormatGPUMemoryUtilization(percent uint32) string {
	return fmt.Sprintf("0.%02d", percent)
}

// Args returns the exact rendered vLLM arguments in their fixed order.
// Absent options render nothing.
func (s ServingOptions) Args() []string {
	if s.IsZero() {
		return nil
	}
	args := []string{
		FlagGPUMemoryUtilization, FormatGPUMemoryUtilization(s.EffectiveGPUMemoryPercent()),
		FlagKVCacheDType, s.EffectiveKVCacheDType(),
		FlagEnableChunkedPrefill,
	}
	if s.DisablePrefixCaching {
		args = append(args, FlagNoPrefixCaching)
	} else {
		args = append(args, FlagEnablePrefixCaching, FlagPrefixCachingHash, PrefixCachingHashSHA256)
	}
	if s.MaxNumSeqs != 0 {
		args = append(args, FlagMaxNumSeqs, strconv.FormatUint(uint64(s.MaxNumSeqs), 10))
	}
	if s.MaxNumBatchedTokens != 0 {
		args = append(args, FlagMaxNumBatchedTokens, strconv.FormatUint(uint64(s.MaxNumBatchedTokens), 10))
	}
	// Append opt-in settings to preserve earlier bytes and fingerprints.
	if s.TokenizerMode != "" {
		args = append(args, FlagTokenizerMode, s.TokenizerMode)
	}
	if s.ToolCallParser != "" {
		args = append(args, FlagEnableAutoToolChoice, FlagToolCallParser, s.ToolCallParser)
	}
	if s.ReasoningParser != "" {
		args = append(args, FlagReasoningParser, s.ReasoningParser)
	}
	if s.SleepMode {
		args = append(args, FlagEnableSleepMode)
	}
	return args
}

// GPUReservationMiB is the memory vLLM reserves at start: utilization times
// total VRAM, rounded up, independent of the model size.
func GPUReservationMiB(percent uint32, totalMiB uint64) uint64 {
	if totalMiB > (^uint64(0)-99)/100 {
		return totalMiB
	}
	return (totalMiB*uint64(percent) + 99) / 100
}

// HasServingOptions reports whether the profile's owned launch carries
// serving options. It is the one test for the version rule. The setup client
// mirrors it in clients/setup/review.mjs.
func (p WorkloadProfile) HasServingOptions() bool {
	return p.NativeModel != nil && p.NativeModel.Owned != nil && !p.NativeModel.Owned.Serving.IsZero()
}

// HasSleepMode reports whether the owned inference unit starts vLLM with
// sleep mode. The setup client mirrors it in clients/setup/review.mjs.
func (p WorkloadProfile) HasSleepMode() bool {
	return p.NativeModel != nil && p.NativeModel.HasSleepMode()
}

// HasSleepMode reports an owned launch with sleep mode. Its vLLM listens
// only on the Unix socket of its unit.
func (n NativeModel) HasSleepMode() bool {
	return n.Owned != nil && n.Owned.Serving.SleepMode
}

// HasServingOptions reports whether any owned launch carries serving options.
func (c Catalog) HasServingOptions() bool {
	return slices.ContainsFunc(c.Profiles, WorkloadProfile.HasServingOptions)
}
