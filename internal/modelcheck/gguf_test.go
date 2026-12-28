package modelcheck

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// ggufBuilder writes GGUF metadata for the tests.
type ggufBuilder struct {
	pairs bytes.Buffer
	count uint64
}

func (b *ggufBuilder) raw(values ...any) {
	for _, value := range values {
		if text, ok := value.(string); ok {
			_ = binary.Write(&b.pairs, binary.LittleEndian, uint64(len(text)))
			b.pairs.WriteString(text)
			continue
		}
		_ = binary.Write(&b.pairs, binary.LittleEndian, value)
	}
}

func (b *ggufBuilder) text(key, value string) *ggufBuilder {
	b.raw(key, uint32(ggufString), value)
	b.count++
	return b
}

func (b *ggufBuilder) number(key string, value uint32) *ggufBuilder {
	b.raw(key, uint32(4), value)
	b.count++
	return b
}

func (b *ggufBuilder) texts(key string, values ...string) *ggufBuilder {
	b.raw(key, uint32(ggufArray), uint32(ggufString), uint64(len(values)))
	for _, value := range values {
		b.raw(value)
	}
	b.count++
	return b
}

func (b *ggufBuilder) file(version uint32) string {
	var out bytes.Buffer
	out.WriteString("GGUF")
	_ = binary.Write(&out, binary.LittleEndian, version)
	_ = binary.Write(&out, binary.LittleEndian, uint64(1))
	_ = binary.Write(&out, binary.LittleEndian, b.count)
	out.Write(b.pairs.Bytes())
	out.WriteString("tensor data follows")
	return out.String()
}

func ggufModel(template string) string {
	b := (&ggufBuilder{}).text("general.architecture", "qwen3").number("general.file_type", 18).
		texts("tokenizer.ggml.tokens", "<s>", "</s>", "hello")
	if template != "" {
		b.text(ggufTemplateKey, template)
	}
	return b.number("qwen3.block_count", 64).file(3)
}

func runGGUF(t *testing.T, files map[string]string) Record {
	t.Helper()
	record, err := testChecker().Run(context.Background(), Request{Model: "example", Root: writeModel(t, files), Format: FormatGGUF})
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestGGUFModelPinsItsOwnTemplate(t *testing.T) {
	weights := ggufModel("{{ messages }}")
	record := runGGUF(t, map[string]string{"model-Q6_K.gguf": weights, "README.md": "notes", "report.txt": "left out"})
	if record.Format != FormatGGUF || record.Checks[0].Outcome != OutcomePassed || record.Checks[1].Outcome != OutcomePassed {
		t.Fatalf("record = %+v", record)
	}
	if record.Files["model-Q6_K.gguf"] != sha256Hex(weights) || record.TemplateFile != "model-Q6_K.gguf" || record.ChatTemplateSHA256 != PinTemplate("{{ messages }}") {
		t.Fatalf("files %v, template file %q, pin %q", record.Files, record.TemplateFile, record.ChatTemplateSHA256)
	}
	if strings.Join(record.LeftOut, " ") != "README.md report.txt" {
		t.Fatalf("left out = %v", record.LeftOut)
	}
	raw, err := MarshalRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	if read, err := ReadRecord(raw); err != nil || read.Format != FormatGGUF {
		t.Fatalf("read = %+v, %v", read, err)
	}
}

func TestGGUFTemplateFileTakesThePlaceOfTheMetadata(t *testing.T) {
	record := runGGUF(t, map[string]string{"model.gguf": ggufModel("{{ old }}"), "chat_template.jinja": "{{ new }}"})
	if record.TemplateFile != "chat_template.jinja" || record.ChatTemplateSHA256 != PinTemplate("{{ new }}") {
		t.Fatalf("template file %q, pin %q", record.TemplateFile, record.ChatTemplateSHA256)
	}
	record = runGGUF(t, map[string]string{"model.gguf": ggufModel(""), "chat_template.jinja": "{{ new }}"})
	if record.Checks[1].Outcome != OutcomePassed || record.TemplateFile != "chat_template.jinja" {
		t.Fatalf("checks = %+v", record.Checks)
	}
}

func TestGGUFFolderRules(t *testing.T) {
	valid := ggufModel("{{ messages }}")
	long := strings.Repeat("x", MaxTemplateBytes+1)
	cases := []struct {
		name    string
		files   map[string]string
		check   int
		outcome Outcome
		reason  string
	}{
		{"no GGUF file", map[string]string{"chat_template.jinja": "{{ messages }}"}, 0, OutcomeUnsupported, ReasonNoGGUF},
		{"two GGUF files", map[string]string{"a.gguf": valid, "mmproj.gguf": valid}, 0, OutcomeUnsupported, ReasonSeveralGGUF},
		{"safetensors beside the GGUF file", map[string]string{"a.gguf": valid, "model.safetensors": "w"}, 0, OutcomeUnsupported, ReasonMixedWeights},
		{"pickle file", map[string]string{"a.gguf": valid, "model.bin": "w"}, 0, OutcomeFailed, ReasonCodeOrPickleFile},
		{"redirect key in a JSON file", map[string]string{"a.gguf": valid, "config.json": `{"auto_map":{}}`}, 0, OutcomeFailed, ReasonRemoteCode},
		{"not a GGUF file", map[string]string{"a.gguf": "GGML and more"}, 0, OutcomeFailed, ReasonInvalidGGUF},
		{"unknown version", map[string]string{"a.gguf": (&ggufBuilder{}).file(9)}, 0, OutcomeFailed, ReasonInvalidGGUF},
		{"cut metadata", map[string]string{"a.gguf": valid[:40]}, 0, OutcomeFailed, ReasonInvalidGGUF},
		{"unknown value type", map[string]string{"a.gguf": func() string {
			b := &ggufBuilder{}
			b.raw("key", uint32(99))
			b.count++
			return b.file(3)
		}()}, 0, OutcomeFailed, ReasonInvalidGGUF},
		{"two templates in the metadata", map[string]string{"a.gguf": (&ggufBuilder{}).text(ggufTemplateKey, "a").text(ggufTemplateKey, "b").file(3)}, 0, OutcomeFailed, ReasonInvalidGGUF},
		{"no template", map[string]string{"a.gguf": ggufModel("")}, 1, OutcomeUnsupported, ReasonNoTemplate},
		{"template too large", map[string]string{"a.gguf": ggufModel(long)}, 1, OutcomeUnsupported, ReasonTemplateTooLarge},
		{"template is not text", map[string]string{"a.gguf": ggufModel("\xff\xfe")}, 1, OutcomeFailed, ReasonTemplateInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			record := runGGUF(t, c.files)
			if got := record.Checks[c.check]; got.Outcome != c.outcome || got.Reason != c.reason {
				t.Fatalf("check = %+v, want %s %s", got, c.outcome, c.reason)
			}
			if record.ChatTemplateSHA256 != "" {
				t.Fatal("a check that did not pass gave a template pin")
			}
		})
	}
}

func TestGGUFFormatStaysApartFromSafetensors(t *testing.T) {
	// A safetensors check leaves a GGUF file out, as before.
	files := modelFiles()
	files["extra.gguf"] = ggufModel("{{ messages }}")
	record := run(t, testChecker(), writeModel(t, files))
	if record.Format != "" || record.Checks[0].Outcome != OutcomePassed || strings.Join(record.LeftOut, " ") != "extra.gguf" {
		t.Fatalf("record = %+v", record)
	}
	gguf := runGGUF(t, map[string]string{"model.gguf": ggufModel("{{ messages }}")})
	if err := gguf.AllowLaunchRecord(gguf.Root, gguf.ChatTemplateSHA256, []string{"model.gguf"}, false); !errors.Is(err, ErrLaunchRefused) {
		t.Fatalf("launch gate accepted a GGUF result for a vLLM launch: %v", err)
	}
	gguf.Checker = CheckerVersion
	if status, reason := StoredStatus(gguf, gguf.Model, gguf.Root, gguf.ChatTemplateSHA256, false); status != StatusNotScanned || reason != ReasonOtherFormat {
		t.Fatalf("stored status = %s %s", status, reason)
	}
	if _, err := testChecker().Run(context.Background(), Request{Model: "example", Root: gguf.Root, Format: "onnx"}); err == nil {
		t.Fatal("an unknown format ran")
	}
	if _, err := testChecker().Run(context.Background(), Request{Model: "example", Root: gguf.Root, Format: FormatGGUF, TokenizerCompat: true}); err == nil {
		t.Fatal("a GGUF check ran with the compatible tokenizer")
	}
	gguf.LeftOut = []string{"model.gguf"}
	if gguf.Validate() == nil {
		t.Fatal("a GGUF record left its weights out")
	}
}

func TestLlamaLaunchGate(t *testing.T) {
	plain := runGGUF(t, map[string]string{"model.gguf": ggufModel("{{ messages }}"), "README.md": "notes"})
	if err := plain.AllowLlamaLaunchRecord(plain.Root, plain.ChatTemplateSHA256, "model.gguf", false); err != nil {
		t.Fatal(err)
	}
	// llama-server reads only the checked files, so the gate compares only them.
	if err := plain.FilesUnchanged(true); err != nil {
		t.Fatal(err)
	}
	sidecar := runGGUF(t, map[string]string{"model.gguf": ggufModel(""), "chat_template.jinja": "{{ messages }}"})
	if err := sidecar.AllowLlamaLaunchRecord(sidecar.Root, sidecar.ChatTemplateSHA256, "model.gguf", true); err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("d", 64)
	refused := map[string]error{
		"other directory":      plain.AllowLlamaLaunchRecord("/other", plain.ChatTemplateSHA256, "model.gguf", false),
		"other file":           plain.AllowLlamaLaunchRecord(plain.Root, plain.ChatTemplateSHA256, "other.gguf", false),
		"file that is no GGUF": plain.AllowLlamaLaunchRecord(plain.Root, plain.ChatTemplateSHA256, "README.md", false),
		"other template":       plain.AllowLlamaLaunchRecord(plain.Root, other, "model.gguf", false),
		"no template pin":      plain.AllowLlamaLaunchRecord(plain.Root, "", "model.gguf", false),
		"launch names a template file that the check did not see": plain.AllowLlamaLaunchRecord(plain.Root, plain.ChatTemplateSHA256, "model.gguf", true),
		"check saw a template file that the launch does not name": sidecar.AllowLlamaLaunchRecord(sidecar.Root, sidecar.ChatTemplateSHA256, "model.gguf", false),
	}
	safetensors := run(t, testChecker(), writeModel(t, modelFiles()))
	refused["safetensors result"] = safetensors.AllowLlamaLaunchRecord(safetensors.Root, safetensors.ChatTemplateSHA256, "model.gguf", false)
	failed := runGGUF(t, map[string]string{"model.gguf": ggufModel("")})
	refused["result with no template"] = failed.AllowLlamaLaunchRecord(failed.Root, failed.ChatTemplateSHA256, "model.gguf", false)
	for name, err := range refused {
		if !errors.Is(err, ErrLaunchRefused) || strings.Contains(err.Error(), plain.Root) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGGUFResultFollowsItsFiles(t *testing.T) {
	root := writeModel(t, map[string]string{"model.gguf": ggufModel("{{ messages }}")})
	checker := testChecker()
	record, err := checker.Run(context.Background(), Request{Model: "example", Root: root, Format: FormatGGUF})
	if err != nil {
		t.Fatal(err)
	}
	if got := Current(context.Background(), &record, "example", root, checker); got != record.Status {
		t.Fatalf("current = %s, want %s", got, record.Status)
	}
	if err := record.FilesUnchanged(true); err != nil {
		t.Fatal(err)
	}
	write(t, root+"/model.gguf", ggufModel("{{ other }}"))
	if got := Current(context.Background(), &record, "example", root, checker); got != StatusNotScanned {
		t.Fatalf("current after a change = %s", got)
	}
	if record.FilesUnchanged(true) == nil {
		t.Fatal("a rewritten GGUF file kept its fingerprint")
	}
}

func TestGGUFLaunchReadsTheFileAndTheTemplatePin(t *testing.T) {
	ctx := context.Background()
	root := writeModel(t, map[string]string{"model-Q6_K.gguf": ggufModel("{{ messages }}"), "README.md": "notes"})
	found, err := GGUFLaunch(ctx, root)
	if err != nil || found != (GGUFLaunchFiles{File: "model-Q6_K.gguf", Pin: PinTemplate("{{ messages }}")}) {
		t.Fatalf("launch files = %+v, %v", found, err)
	}
	// The pin is the pin of the model check of the same folder.
	if record := runGGUF(t, map[string]string{"model-Q6_K.gguf": ggufModel("{{ messages }}")}); record.ChatTemplateSHA256 != found.Pin {
		t.Fatalf("check pin %q, launch pin %q", record.ChatTemplateSHA256, found.Pin)
	}
	root = writeModel(t, map[string]string{"model.gguf": ggufModel("{{ old }}"), "chat_template.jinja": "{{ new }}"})
	found, err = GGUFLaunch(ctx, root)
	if err != nil || found != (GGUFLaunchFiles{File: "model.gguf", Sidecar: true, Pin: PinTemplate("{{ new }}")}) {
		t.Fatalf("launch files with a template file = %+v, %v", found, err)
	}
	valid := ggufModel("{{ messages }}")
	long := strings.Repeat("x", MaxTemplateBytes+1)
	refused := map[string]struct {
		files  map[string]string
		reason string
	}{
		"no GGUF file":         {map[string]string{"chat_template.jinja": "{{ messages }}"}, ReasonNoGGUF},
		"two GGUF files":       {map[string]string{"a.gguf": valid, "mmproj.gguf": valid}, ReasonSeveralGGUF},
		"safetensors beside":   {map[string]string{"a.gguf": valid, "model.safetensors": "w"}, ReasonMixedWeights},
		"no template":          {map[string]string{"a.gguf": ggufModel("")}, ReasonNoTemplate},
		"file that is no GGUF": {map[string]string{"a.gguf": "not a GGUF file"}, ReasonInvalidGGUF},
		"file that is no GGUF beside a template file": {map[string]string{"a.gguf": "not a GGUF file", "chat_template.jinja": "{{ messages }}"}, ReasonInvalidGGUF},
		"long template file":                          {map[string]string{"a.gguf": valid, "chat_template.jinja": long}, ReasonTemplateTooLarge},
		"long template in the file":                   {map[string]string{"a.gguf": ggufModel(long)}, ReasonTemplateTooLarge},
		"empty template file":                         {map[string]string{"a.gguf": valid, "chat_template.jinja": ""}, ReasonTemplateInvalid},
		"template that is not UTF-8":                  {map[string]string{"a.gguf": ggufModel("\xff\xfe")}, ReasonTemplateInvalid},
	}
	for name, c := range refused {
		root := writeModel(t, c.files)
		_, err := GGUFLaunch(ctx, root)
		if !errors.Is(err, ErrNoGGUFLaunch) || !strings.Contains(err.Error(), c.reason) || strings.Contains(err.Error(), root) {
			t.Errorf("%s: %v, want reason %s", name, err, c.reason)
		}
	}
	if _, err := GGUFLaunch(ctx, filepath.Join(t.TempDir(), "missing")); !errors.Is(err, ErrNoGGUFLaunch) || !strings.Contains(err.Error(), ReasonFilesUnavailable) {
		t.Fatalf("missing folder: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := GGUFLaunch(canceled, writeModel(t, map[string]string{"a.gguf": valid})); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read: %v", err)
	}
}

func TestGGUFStatusNeedsAGGUFResult(t *testing.T) {
	ctx := context.Background()
	record := runGGUF(t, map[string]string{"model.gguf": ggufModel("{{ messages }}")})
	record.Checker = CheckerVersion
	pin := record.ChatTemplateSHA256
	if status, reason := StoredGGUFStatus(record, "example", record.Root, pin); status != record.Status || reason != "" {
		t.Fatalf("stored status = %s %q", status, reason)
	}
	if status, reason, err := RecheckGGUFStatus(ctx, record, "example", record.Root, pin); err != nil || status != record.Status || reason != "" {
		t.Fatalf("recheck = %s %q %v", status, reason, err)
	}
	// A vLLM launch does not use the result of a GGUF folder, and a
	// llama-server launch does not use the result of a safetensors folder.
	if status, reason := StoredStatus(record, "example", record.Root, pin, false); status != StatusNotScanned || reason != ReasonOtherFormat {
		t.Fatalf("GGUF result for a vLLM launch = %s %q", status, reason)
	}
	safetensors, _ := statusRecord(t)
	if status, reason := StoredGGUFStatus(safetensors, "example", safetensors.Root, safetensors.ChatTemplateSHA256); status != StatusNotScanned || reason != ReasonOtherFormat {
		t.Fatalf("safetensors result for a llama-server launch = %s %q", status, reason)
	}
	if status, reason, err := RecheckGGUFStatus(ctx, record, "example", "/other", pin); err != nil || status != StatusNotScanned || reason != ReasonOtherDirectory {
		t.Fatalf("other directory = %s %q %v", status, reason, err)
	}
	write(t, record.Root+"/model.gguf", ggufModel("{{ other }}"))
	if status, reason, err := RecheckGGUFStatus(ctx, record, "example", record.Root, pin); err != nil || status != StatusNotScanned || reason != ReasonFilesChanged {
		t.Fatalf("changed file = %s %q %v", status, reason, err)
	}
}
