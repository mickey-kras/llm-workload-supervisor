package modelcheck

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// launchRecord runs the checks on a clean model and gives its result: the
// file and template checks passed, the behavioral scan did not run.
func launchRecord(t *testing.T) Record {
	t.Helper()
	files := modelFiles()
	record := run(t, testChecker(), writeModel(t, files))
	if record.Status != StatusNotScanned || record.ChatTemplateSHA256 != PinTemplate("{{ messages }}") {
		t.Fatalf("clean model = %+v", record)
	}
	return record
}

func TestAllowLaunch(t *testing.T) {
	clean := launchRecord(t)
	pin := clean.ChatTemplateSHA256
	if err := clean.AllowLaunch(clean.Root, pin, nil, false); err != nil {
		t.Fatalf("a clean result with the checked template = %v", err)
	}
	if err := clean.AllowLaunch("", pin, nil, false); err != nil {
		t.Fatalf("a launch that does not state its directory = %v", err)
	}
	scanned := clean
	scanned.Checks = append([]Check(nil), clean.Checks...)
	scanned.Checks[2].Outcome = OutcomePassed
	scanned.Status, scanned.Coverage = StatusPassed, CoverageComplete
	if err := scanned.AllowLaunch(clean.Root, pin, nil, false); err != nil {
		t.Fatalf("a passed result = %v", err)
	}
	failed := clean
	failed.Checks = []Check{{CheckAllowlist, OutcomeFailed, ReasonCodeOrPickleFile}, {CheckTemplate, OutcomeNotRun, ""}, {CheckBehavior, OutcomeNotRun, ""}}
	failed.Status, failed.Coverage = StatusFindings, CoveragePartial
	failed.ChatTemplateSHA256, failed.TemplateFile = "", ""
	for name, tc := range map[string]struct {
		record         Record
		root, template string
		want           string
	}{
		"failed check":     {failed, clean.Root, pin, "status findings, check file-allowlist gave failed " + ReasonCodeOrPickleFile},
		"changed template": {clean, clean.Root, strings.Repeat("0", 64), "chat template changed after the model check"},
		"no template pin":  {clean, clean.Root, "", "pins no chat template"},
		"other directory":  {clean, "/models/other", pin, "another model directory"},
		"invalid result":   {Record{}, clean.Root, pin, "not valid"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.record.AllowLaunch(tc.root, tc.template, nil, false)
			if !errors.Is(err, ErrLaunchRefused) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("AllowLaunch = %v; want a refusal with %q", err, tc.want)
			}
			if strings.Contains(err.Error(), clean.Root) {
				t.Fatalf("refusal names a path: %v", err)
			}
		})
	}
}

// TestAllowLaunchWithModelView covers a launch whose model view shows only
// the checked files: left-out and later extra files do not refuse it, a
// changed checked file and a different view do.
func TestAllowLaunchWithModelView(t *testing.T) {
	files := modelFiles()
	files[".quant_summary.txt"] = "quantizer table"
	record := run(t, testChecker(), writeModel(t, files))
	pin := record.ChatTemplateSHA256
	view := sortedNames(record.Files)
	if !slices.Equal(record.LeftOut, []string{".quant_summary.txt"}) {
		t.Fatalf("left out = %q", record.LeftOut)
	}
	if err := record.AllowLaunch(record.Root, pin, view, false); err != nil {
		t.Fatalf("a view launch with a left-out file = %v", err)
	}
	err := record.AllowLaunch(record.Root, pin, nil, false)
	if !errors.Is(err, ErrLaunchRefused) || !strings.Contains(err.Error(), "finish setup again") {
		t.Fatalf("a whole-folder launch with a left-out file = %v; want a refusal", err)
	}
	writeFile(t, filepath.Join(record.Root, "extra.py"), []byte("import os"))
	if err := os.Remove(filepath.Join(record.Root, ".quant_summary.txt")); err != nil {
		t.Fatal(err)
	}
	if err := record.AllowLaunch(record.Root, pin, view, false); err != nil {
		t.Fatalf("files outside the view came and went = %v", err)
	}
	if err := record.AllowLaunch(record.Root, pin, view[1:], false); !errors.Is(err, ErrLaunchRefused) || !strings.Contains(err.Error(), "differ from the files of the model view") {
		t.Fatalf("a view without a checked file = %v; want a refusal", err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(record.Root, "config.json"), later, later); err != nil {
		t.Fatal(err)
	}
	if err := record.AllowLaunch(record.Root, pin, view, false); !errors.Is(err, ErrLaunchRefused) || !strings.Contains(err.Error(), "files changed") {
		t.Fatalf("a changed checked file = %v; want a refusal", err)
	}
}

func TestRecordValidatesLeftOutNames(t *testing.T) {
	files := modelFiles()
	files["README.md"], files["notes.txt"] = "text", "text"
	record := run(t, testChecker(), writeModel(t, files))
	for name, leftOut := range map[string][]string{
		"empty list":   {},
		"out of order": {"notes.txt", "README.md"},
		"duplicate":    {"README.md", "README.md"},
		"checked file": {"README.md", "config.json"},
		"loaded file":  {"README.md", "model.py"},
		"path":         {"README.md", "dir/notes.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			bad := record
			bad.LeftOut = leftOut
			if bad.Validate() == nil {
				t.Fatalf("left out %q must not validate", leftOut)
			}
		})
	}
	raw, err := MarshalRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ReadRecord(raw); err != nil || !slices.Equal(got.LeftOut, record.LeftOut) {
		t.Fatalf("round trip = %q, %v", got.LeftOut, err)
	}
}
