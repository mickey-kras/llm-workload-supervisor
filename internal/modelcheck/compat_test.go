package modelcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const compatTemplateText = "{{ compat }}"

// compatModelFiles is a model that ships its own tokenizer code and a
// tokenizer-compat folder, as nvidia/Qwen4-35B-A3B-NVFP4 does.
func compatModelFiles() map[string]string {
	return map[string]string{
		"config.json":                            `{"architectures":["Qwen4MoeForConditionalGeneration"]}`,
		"generation_config.json":                 `{}`,
		"hf_quant_config.json":                   `{}`,
		"model.safetensors":                      "weights",
		"tokenizer.json":                         `{"model":{"vocab":{"own":1}}}`,
		"tokenizer_config.json":                  `{"auto_map":{"AutoTokenizer":["tokenization_qwen4.Qwen4Tokenizer",null]}}`,
		"processor_config.json":                  `{"auto_map":{"AutoProcessor":"processing_qwen4.Qwen4Processor"}}`,
		"preprocessor_config.json":               `{"size":448}`,
		"encoding_qwen4.py":                      "import os",
		"processing_qwen4.py":                    "import os",
		"qwen4_detector.py":                      "import os",
		"tokenization_qwen4.py":                  "import os",
		"README.md":                              "notes",
		"tokenizer-compat/merges.txt":            "a b",
		"tokenizer-compat/vocab.json":            `{"auto_map":1}`,
		"tokenizer-compat/tokenizer.json":        `{"model":{"vocab":{"plain":1}}}`,
		"tokenizer-compat/tokenizer_config.json": `{"tokenizer_class":"PreTrainedTokenizerFast","chat_template":"` + compatTemplateText + `"}`,
		"tokenizer-compat/chat_template.jinja":   compatTemplateText,
	}
}

func runCompat(t *testing.T, root string) Record {
	t.Helper()
	record, err := currentChecker().Run(context.Background(), Request{Model: "example", Root: root, TokenizerCompat: true})
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// currentChecker gives a checker whose results StoredStatus accepts.
func currentChecker() Checker {
	return Checker{Version: CheckerVersion, Now: testNow}
}

func compatDir(root string) string { return filepath.Join(root, CompatDirectory) }

// The model as downloaded fails. With the compatible tokenizer, the check
// reads the files of tokenizer-compat as top-level files and leaves out the
// Python files and the files that the compatible tokenizer replaces.
func TestRunWithCompatibleTokenizer(t *testing.T) {
	files := compatModelFiles()
	root := writeModel(t, files)
	plain := run(t, testChecker(), root)
	if plain.Status != StatusFindings || plain.Checks[0].Reason != ReasonNestedFile || plain.TokenizerCompat || plain.CompatLeftOut != nil {
		t.Fatalf("check without the compatible tokenizer = %+v", plain)
	}
	record := runCompat(t, root)
	if !record.StaticChecksPassed() || !record.TokenizerCompat {
		t.Fatalf("check with the compatible tokenizer = %+v", record)
	}
	wantFiles := []string{"chat_template.jinja", "config.json", "generation_config.json", "hf_quant_config.json", "merges.txt",
		"model.safetensors", "preprocessor_config.json", "tokenizer.json", "tokenizer_config.json", "vocab.json"}
	if got := sortedNames(record.Files); !slices.Equal(got, wantFiles) || len(record.FileStats) != len(wantFiles) {
		t.Fatalf("files = %q, stats %d", got, len(record.FileStats))
	}
	wantOut := []string{"encoding_qwen4.py", "processing_qwen4.py", "processor_config.json", "qwen4_detector.py", "tokenization_qwen4.py", "tokenizer.json", "tokenizer_config.json"}
	if !slices.Equal(record.CompatLeftOut, wantOut) || !slices.Equal(record.LeftOut, []string{"README.md"}) {
		t.Fatalf("left out = %q and %q", record.CompatLeftOut, record.LeftOut)
	}
	for _, name := range []string{"tokenizer.json", "tokenizer_config.json", "chat_template.jinja"} {
		if record.Files[name] != sha256Hex(files[CompatDirectory+"/"+name]) {
			t.Fatalf("%s is not the file of the compatible tokenizer", name)
		}
	}
}

func TestCompatibleTokenizerResultKeepsItsChoice(t *testing.T) {
	record := runCompat(t, writeModel(t, compatModelFiles()))
	wantOut := []string{"encoding_qwen4.py", "processing_qwen4.py", "processor_config.json", "qwen4_detector.py", "tokenization_qwen4.py", "tokenizer.json", "tokenizer_config.json"}
	if record.ChatTemplateSHA256 != PinTemplate(compatTemplateText) || record.TemplateFile != "chat_template.jinja" {
		t.Fatalf("template = %s in %s", record.ChatTemplateSHA256, record.TemplateFile)
	}
	raw, err := MarshalRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ReadRecord(raw); err != nil || !got.TokenizerCompat || !slices.Equal(got.CompatLeftOut, wantOut) {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	if raw, err := MarshalRecord(launchRecord(t)); err != nil || bytes.Contains(raw, []byte(`"tokenizerCompat"`)) || bytes.Contains(raw, []byte(`"compatLeftOut"`)) {
		t.Fatalf("a result without the compatible tokenizer has new fields: %s, %v", raw, err)
	}
}

// A check with the compatible tokenizer refuses a folder that it cannot
// use, and all that a check without it refuses, apart from the left-out
// files.
func TestCompatibleTokenizerRefusals(t *testing.T) {
	symlink := func(target, link string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
				t.Fatal(err)
			}
		}
	}
	file := func(name, content string) func(*testing.T, string) {
		return func(t *testing.T, root string) { write(t, filepath.Join(root, name), content) }
	}
	remove := func(name string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	both := func(steps ...func(*testing.T, string)) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			for _, step := range steps {
				step(t, root)
			}
		}
	}
	many := func(t *testing.T, root string) {
		for i := range maxCompatEntries {
			write(t, filepath.Join(compatDir(root), fmt.Sprintf("extra-%02d.txt", i)), "x")
		}
	}
	for name, tc := range map[string]struct {
		change  func(*testing.T, string)
		outcome Outcome
		reason  string
		problem []string
	}{
		"no folder":           {remove(CompatDirectory), OutcomeFailed, ReasonCompatMissing, nil},
		"file as folder":      {both(remove(CompatDirectory), file(CompatDirectory, "x")), OutcomeFailed, ReasonCompatMissing, nil},
		"folder is a link":    {both(remove(CompatDirectory), file("../other/chat_template.jinja", "x"), symlink("../other", CompatDirectory)), OutcomeFailed, ReasonCompatLink, []string{CompatDirectory}},
		"link in folder":      {both(remove("tokenizer-compat/vocab.json"), symlink("../config.json", "tokenizer-compat/vocab.json")), OutcomeFailed, ReasonCompatLink, []string{"vocab.json"}},
		"folder in folder":    {file("tokenizer-compat/sub/x.json", "{}"), OutcomeFailed, ReasonCompatNested, []string{"sub"}},
		"unlisted files":      {both(file("tokenizer-compat/README.md", "x"), file("tokenizer-compat/tokenizer.py", "x")), OutcomeFailed, ReasonCompatUnlisted, []string{"README.md", "tokenizer.py"}},
		"sentencepiece model": {file("tokenizer-compat/tokenizer.model", "x"), OutcomeFailed, ReasonCompatUnlisted, []string{"tokenizer.model"}},
		"too many entries":    {many, OutcomeFailed, ReasonCompatUnlisted, nil},
		"no chat template":    {remove("tokenizer-compat/chat_template.jinja"), OutcomeFailed, ReasonCompatNoTemplate, nil},
		"remote code in the compatible tokenizer": {file("tokenizer-compat/tokenizer_config.json", `{"auto_map":{}}`), OutcomeFailed, ReasonRemoteCode, []string{"tokenizer_config.json"}},
		"remote code in the configuration":        {file("config.json", `{"auto_map":{}}`), OutcomeFailed, ReasonRemoteCode, []string{"config.json"}},
		"remote code in a kept processor file":    {file("preprocessor_config.json", `{"auto_map":{}}`), OutcomeFailed, ReasonRemoteCode, []string{"preprocessor_config.json"}},
		"pickle file":                             {file("pytorch_model.bin", "x"), OutcomeFailed, ReasonCodeOrPickleFile, []string{"pytorch_model.bin"}},
		"adapter":                                 {file("adapter_config.json", "{}"), OutcomeFailed, ReasonAdapterRedirect, []string{"adapter_config.json"}},
		"other folder":                            {file("__pycache__/x.pyc", "x"), OutcomeFailed, ReasonNestedFile, []string{"__pycache__"}},
		"top-level link":                          {symlink("config.json", "linked.json"), OutcomeFailed, ReasonLinkOrNonRegular, []string{"linked.json"}},
		"python file with a hidden name":          {file("bad\x01.py", "x"), OutcomeFailed, ReasonCodeOrPickleFile, nil},
		"unreadable file of the compatible tokenizer": {func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(compatDir(root), "merges.txt"), 0); err != nil {
				t.Fatal(err)
			}
		}, OutcomeError, ReasonUnreadable, []string{"merges.txt"}},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeModel(t, compatModelFiles())
			tc.change(t, root)
			record := runCompat(t, root)
			if got := record.Checks[0]; got.Outcome != tc.outcome || got.Reason != tc.reason || !slices.Equal(record.ProblemFiles, tc.problem) {
				t.Fatalf("check = %+v, problem files %q; want %s %s %q", got, record.ProblemFiles, tc.outcome, tc.reason, tc.problem)
			}
			if record.AllowLaunchRecord(root, PinTemplate(compatTemplateText), sortedNames(record.Files), true) == nil {
				t.Fatal("a refused model must not launch")
			}
		})
	}
}

// Two templates of the compatible tokenizer must hold the same text. A
// top-level template that the compatible tokenizer replaces does not count.
func TestCompatibleTokenizerTemplate(t *testing.T) {
	files := compatModelFiles()
	files["chat_template.jinja"], files["chat_template.json"] = "{{ own }}", `{"chat_template":"{{ own }}"}`
	root := writeModel(t, files)
	record := runCompat(t, root)
	if !record.StaticChecksPassed() || record.ChatTemplateSHA256 != PinTemplate(compatTemplateText) || !slices.Contains(record.CompatLeftOut, "chat_template.json") {
		t.Fatalf("replaced top-level templates = %+v", record)
	}
	write(t, filepath.Join(compatDir(root), "tokenizer_config.json"), `{"chat_template":"{{ other }}"}`)
	if record := runCompat(t, root); record.Checks[1].Reason != ReasonTemplateConflict {
		t.Fatalf("two templates = %+v", record.Checks)
	}
}

// The gate allows a result only for a launch with the same tokenizer
// choice, and it refuses a changed file of the compatible tokenizer.
func TestAllowLaunchWithCompatibleTokenizer(t *testing.T) {
	root := writeModel(t, compatModelFiles())
	record := runCompat(t, root)
	pin, view := record.ChatTemplateSHA256, sortedNames(record.Files)
	if err := record.AllowLaunch(root, pin, view, true); err != nil {
		t.Fatalf("a launch with the compatible tokenizer = %v", err)
	}
	refused := func(name string, err error, want string) {
		t.Helper()
		if !errors.Is(err, ErrLaunchRefused) || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s = %v; want a refusal with %q", name, err, want)
		}
	}
	refused("a launch without the option", record.AllowLaunch(root, pin, view, false), "the result uses the compatible tokenizer")
	refused("a launch without a view", record.AllowLaunch(root, pin, nil, true), "needs a model view")
	if err := record.FilesUnchanged(false); !errors.Is(err, ErrLaunchRefused) {
		t.Fatalf("files without a view = %v", err)
	}
	plain := launchRecord(t)
	refused("a result without the option", plain.AllowLaunch(plain.Root, plain.ChatTemplateSHA256, sortedNames(plain.Files), true), "the launch uses the compatible tokenizer")

	// Files outside the view can come and go, also the left-out code.
	write(t, filepath.Join(root, "notes.txt"), "x")
	if err := os.Remove(filepath.Join(root, "qwen4_detector.py")); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(root, "tokenizer.json"), later, later); err != nil {
		t.Fatal(err)
	}
	if err := record.AllowLaunch(root, pin, view, true); err != nil {
		t.Fatalf("files outside the view changed = %v", err)
	}
	if status, reason, err := RecheckStatus(context.Background(), record, "example", root, pin, true); err != nil || status != record.Status || reason != "" {
		t.Fatalf("recheck = %s %s %v", status, reason, err)
	}
	if got := Current(context.Background(), &record, "example", root, currentChecker()); got != record.Status {
		t.Fatalf("current = %s", got)
	}
	if err := os.Chtimes(filepath.Join(compatDir(root), "tokenizer.json"), later, later); err != nil {
		t.Fatal(err)
	}
	refused("a changed file of the compatible tokenizer", record.AllowLaunch(root, pin, view, true), "files changed")

	// A folder that became a link refuses, also to the same files.
	moved := runCompat(t, root)
	if err := os.Rename(compatDir(root), filepath.Join(filepath.Dir(root), "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(root), "moved"), compatDir(root)); err != nil {
		t.Fatal(err)
	}
	refused("a linked folder", moved.AllowLaunch(root, pin, view, true), "files changed")
}

func TestStoredStatusNeedsTheSameTokenizerChoice(t *testing.T) {
	root := writeModel(t, compatModelFiles())
	record := runCompat(t, root)
	pin := record.ChatTemplateSHA256
	if status, reason := StoredStatus(record, "example", root, pin, true); status != record.Status || reason != "" {
		t.Fatalf("same choice = %s %s", status, reason)
	}
	if status, reason := StoredStatus(record, "example", root, pin, false); status != StatusNotScanned || reason != ReasonTokenizerChanged {
		t.Fatalf("other choice = %s %s", status, reason)
	}
	plain := run(t, currentChecker(), writeModel(t, modelFiles()))
	if status, reason := StoredStatus(plain, "example", plain.Root, plain.ChatTemplateSHA256, true); status != StatusNotScanned || reason != ReasonTokenizerChanged {
		t.Fatalf("result without the option = %s %s", status, reason)
	}
	write(t, filepath.Join(compatDir(root), "merges.txt"), "changed")
	if status, reason, err := RecheckStatus(context.Background(), record, "example", root, pin, true); err != nil || status != StatusNotScanned || reason != ReasonFilesChanged {
		t.Fatalf("recheck after a change = %s %s %v", status, reason, err)
	}
}

func TestRecordValidatesCompatLeftOutNames(t *testing.T) {
	record := runCompat(t, writeModel(t, compatModelFiles()))
	for name, leftOut := range map[string][]string{
		"empty list":     {},
		"out of order":   {"tokenizer.json", "encoding_qwen4.py"},
		"duplicate":      {"tokenizer.json", "tokenizer.json"},
		"other file":     {"notes.txt"},
		"pickle":         {"model.bin"},
		"path":           {"sub/x.py"},
		"too many names": make([]string, MaxModelFiles+1),
	} {
		t.Run(name, func(t *testing.T) {
			bad := record
			bad.CompatLeftOut = leftOut
			if bad.Validate() == nil {
				t.Fatalf("left out %q must not validate", leftOut)
			}
		})
	}
	without := record
	without.TokenizerCompat = false
	if without.Validate() == nil {
		t.Fatal("names without the compatible tokenizer must not validate")
	}
	without.CompatLeftOut = nil
	if err := without.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestViewNamesWithCompatibleTokenizer(t *testing.T) {
	root := writeModel(t, compatModelFiles())
	record := runCompat(t, root)
	names, err := ViewNames(root, true)
	if err != nil || names != strings.Join(sortedNames(record.Files), " ") {
		t.Fatalf("view = %q, %v", names, err)
	}
	// The view lists only the regular files that the folder can hold.
	write(t, filepath.Join(compatDir(root), "extra.py"), "x")
	if err := os.Symlink("../config.json", filepath.Join(compatDir(root), "added_tokens.json")); err != nil {
		t.Fatal(err)
	}
	if got, _ := ViewNames(root, true); got != names {
		t.Fatalf("view with other entries = %q", got)
	}
	plain, err := ViewNames(root, false)
	if err != nil || strings.Contains(plain, "merges.txt") || !strings.Contains(plain, "processor_config.json") {
		t.Fatalf("view without the option = %q, %v", plain, err)
	}
	// A folder that the view cannot read gives a view without a template.
	for _, change := range []func(){
		func() { _ = os.RemoveAll(compatDir(root)) },
		func() { write(t, compatDir(root), "x") },
		func() {
			_ = os.Remove(compatDir(root))
			if err := os.Mkdir(compatDir(root), 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(compatDir(root), 0o700) })
		},
	} {
		change()
		if got, err := ViewNames(root, true); err != nil || strings.Contains(got, "chat_template.jinja") || !strings.Contains(got, "model.safetensors") {
			t.Fatalf("view = %q, %v", got, err)
		}
	}
}

func TestCompatAvailable(t *testing.T) {
	root := writeModel(t, compatModelFiles())
	if !CompatAvailable(root) {
		t.Fatal("a folder with a compatible tokenizer")
	}
	if CompatAvailable("relative") || CompatAvailable(filepath.Join(root, "missing")) || CompatAvailable(writeModel(t, modelFiles())) {
		t.Fatal("a folder without a compatible tokenizer")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if CompatAvailable(link) {
		t.Fatal("a linked model folder")
	}
	if !slices.Equal(CompatFileNames(), []string{"added_tokens.json", "chat_template.jinja", "merges.txt", "special_tokens_map.json", "tokenizer.json", "tokenizer_config.json", "vocab.json"}) {
		t.Fatalf("names = %q", CompatFileNames())
	}
	for name, change := range map[string]func(string){
		"unlisted file":    func(dir string) { write(t, filepath.Join(dir, "x.py"), "x") },
		"no chat template": func(dir string) { _ = os.Remove(filepath.Join(dir, "chat_template.jinja")) },
		"unreadable": func(dir string) {
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		},
	} {
		root := writeModel(t, compatModelFiles())
		change(compatDir(root))
		if CompatAvailable(root) {
			t.Fatalf("%s: the folder is not usable", name)
		}
	}
}

// A folder that cannot be read is an error of the check, not a finding.
func TestCompatibleTokenizerFolderUnreadable(t *testing.T) {
	root := writeModel(t, compatModelFiles())
	if err := os.Chmod(compatDir(root), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(compatDir(root), 0o700) })
	if record := runCompat(t, root); record.Checks[0].Outcome != OutcomeError || record.Checks[0].Reason != ReasonUnreadable {
		t.Fatalf("unreadable folder = %+v", record.Checks)
	}
	if err := os.Chmod(root, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
	if _, _, _, err := compatEntries(root); !errors.Is(err, errUnreadable) {
		t.Fatalf("unreadable model folder = %v", err)
	}
}

func TestRunReportsFilesOfTheCompatibleTokenizer(t *testing.T) {
	root := writeModel(t, compatModelFiles())
	var seen []string
	var last Progress
	c := testChecker()
	c.Progress = func(p Progress) { seen, last = append(seen, p.File), p }
	record, err := c.Run(context.Background(), Request{Model: "example", Root: root, TokenizerCompat: true})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(seen)
	if !slices.Equal(seen, sortedNames(record.Files)) || last.Files != len(record.Files) || last.Index != last.Files {
		t.Fatalf("reports = %q, last %+v", seen, last)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stop := testChecker()
	stop.Progress = func(p Progress) {
		if p.File == "merges.txt" {
			cancel()
		}
	}
	if _, err := stop.Run(ctx, Request{Model: "example", Root: root, TokenizerCompat: true}); !errors.Is(err, ErrCheckCanceled) {
		t.Fatalf("canceled run = %v", err)
	}
}
