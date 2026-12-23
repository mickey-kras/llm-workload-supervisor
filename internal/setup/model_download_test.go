package setup

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeHF makes a vLLM executable with an hf command beside it. The hf
// command is a shell script with the given body; $6 is the target folder.
func fakeHF(t *testing.T, body string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "hf"), []byte("#!/bin/sh\n"+fakeHFVersion+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(bin, "vllm")
}

// fakeHFVersion answers hf version as a release with one pattern for
// each --exclude does.
const fakeHFVersion = `if [ "$1" = version ] && [ -z "$HF_FAKE_VERSION" ]; then echo 1.4.0; exit 0; fi
if [ "$1" = version ]; then echo "$HF_FAKE_VERSION"; exit 0; fi
`

const writeModel = `mkdir -p "$6" && printf '{}' > "$6/config.json" && printf 'weights' > "$6/model.safetensors" && printf '%s %s %s %s %s\n' "$1" "$2" "$3" "$4" "$5" > "$6/arguments"`

func TestDownloadModelRunsHFAndListsTheFolder(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HF_TOKEN", "secret")
	executable := fakeHF(t, writeModel+` && printf '%s' "$HF_TOKEN$HOME" > "$6/environment"`)
	got, err := DownloadModel(context.Background(), home, ModelDownloadRequest{Version: 1, Model: "Org/Model-1.5", Folder: root, Executable: executable}, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "Model-1.5")
	if got.Version != 1 || got.Folder != root || got.Model != target || !reflect.DeepEqual(modelIDs(got.Models), []string{target}) {
		t.Fatalf("download = %+v", got)
	}
	arguments, _ := os.ReadFile(filepath.Join(target, "arguments"))
	if string(arguments) != "download Org/Model-1.5 --repo-type model --local-dir\n" {
		t.Fatalf("arguments = %q", arguments)
	}
	environment, _ := os.ReadFile(filepath.Join(target, "environment"))
	if string(environment) != "secret"+home {
		t.Fatalf("environment = %q", environment)
	}
	if stored := readModelLibrary(home); stored != root {
		t.Fatalf("stored folder = %q", stored)
	}
	// A second download continues in the folder of the first.
	if _, err := DownloadModel(context.Background(), home, ModelDownloadRequest{Version: 1, Model: "Org/Model-1.5", Folder: root, Executable: executable}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadModelReportsTheSizeOnDisk(t *testing.T) {
	downloadProgressInterval = 10 * time.Millisecond
	t.Cleanup(func() { downloadProgressInterval = time.Second })
	root := t.TempDir()
	executable := fakeHF(t, writeModel+` && sleep 0.3`)
	reports := []DownloadProgress{}
	if _, err := DownloadModel(context.Background(), t.TempDir(), ModelDownloadRequest{Version: 1, Model: "org/model", Folder: root, Executable: executable, Progress: true}, func(p DownloadProgress) { reports = append(reports, p) }); err != nil {
		t.Fatal(err)
	}
	if len(reports) == 0 {
		t.Fatal("no progress report")
	}
	if last := reports[len(reports)-1]; last.Files != 3 || last.Bytes < 9 {
		t.Fatalf("last report = %+v", last)
	}
}

func TestDownloadedSizeFollowsNoLinkAndIsBounded(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "file"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if got := downloadedSize(root); got != (DownloadProgress{Bytes: 5, Files: 1}) {
		t.Fatalf("size = %+v", got)
	}
	if got := downloadedSize(filepath.Join(root, "missing")); got != (DownloadProgress{}) {
		t.Fatalf("size of a missing folder = %+v", got)
	}
	many := t.TempDir()
	for i := 0; i < maxDownloadEntries+8; i++ {
		if err := os.WriteFile(filepath.Join(many, strconv.Itoa(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := downloadedSize(many); got.Files >= maxDownloadEntries {
		t.Fatalf("counted %d files, the bound is %d entries", got.Files, maxDownloadEntries)
	}
}

func TestDownloadModelNamesTheErrorOfHF(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	for name, test := range map[string]struct{ body, want string }{
		"message": {`printf 'Fetching 3 files\r\nRepository Not Found for url.\n\n' >&2; exit 1`, "the hf command did not finish: Repository Not Found for url."},
		"silent":  {`exit 3`, "the hf command did not finish: exit status 3"},
		"long":    {`head -c 5000 /dev/zero | tr '\0' 'a' >&2; printf '\nlast line\n' >&2; exit 1`, "the hf command did not finish: last line"},
	} {
		_, err := DownloadModel(context.Background(), home, ModelDownloadRequest{Version: 1, Model: "org/model", Folder: root, Executable: fakeHF(t, test.body)}, nil)
		if err == nil || err.Error() != test.want {
			t.Errorf("%s: err = %v, want %s", name, err, test.want)
		}
	}
}

func TestDownloadModelStopsHFOnCancel(t *testing.T) {
	root := t.TempDir()
	executable := fakeHF(t, `mkdir -p "$6"; sleep 30 & wait`)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	started := time.Now()
	_, err := DownloadModel(ctx, t.TempDir(), ModelDownloadRequest{Version: 1, Model: "org/model", Folder: root, Executable: executable}, nil)
	if err == nil || !strings.Contains(err.Error(), "the download stopped. The files so far stay in "+filepath.Join(root, "model")) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(started) > 10*time.Second {
		t.Fatal("the hf process group did not stop")
	}
}

func TestDownloadModelRefusesUnusableRequests(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	executable := fakeHF(t, writeModel)
	for name, request := range map[string]ModelDownloadRequest{
		"version":       {Version: 2, Model: "org/model", Folder: root, Executable: executable},
		"no org":        {Version: 1, Model: "model", Folder: root, Executable: executable},
		"option":        {Version: 1, Model: "-org/model", Folder: root, Executable: executable},
		"uri":           {Version: 1, Model: "hf://org/model", Folder: root, Executable: executable},
		"parent":        {Version: 1, Model: "org/..", Folder: root, Executable: executable},
		"three parts":   {Version: 1, Model: "org/model/file", Folder: root, Executable: executable},
		"space":         {Version: 1, Model: "org/mo del", Folder: root, Executable: executable},
		"long":          {Version: 1, Model: "org/" + strings.Repeat("a", 97), Folder: root, Executable: executable},
		"folder":        {Version: 1, Model: "org/model", Folder: "models", Executable: executable},
		"target a file": {Version: 1, Model: "org/file", Folder: root, Executable: executable},
		"no hf":         {Version: 1, Model: "org/model", Folder: root, Executable: "relative/vllm"},
	} {
		if _, err := DownloadModel(context.Background(), t.TempDir(), request, nil); err == nil {
			t.Errorf("%s: request was accepted", name)
		}
	}
	if entries, _ := os.ReadDir(root); len(entries) != 1 {
		t.Fatalf("a refused request wrote into the models folder: %v", entries)
	}
}

func TestDownloadToolPrefersTheVLLMEnvironment(t *testing.T) {
	home := t.TempDir()
	local := filepath.Join(home, ".local/bin")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "hf"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := downloadTool(home, ""); got == filepath.Join(local, "hf") {
		t.Fatal("a file that cannot run was chosen")
	}
	if err := os.Chmod(filepath.Join(local, "hf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := downloadTool(home, ""); got != filepath.Join(local, "hf") {
		t.Fatalf("tool = %q", got)
	}
	executable := fakeHF(t, "")
	if got := downloadTool(home, executable); got != filepath.Join(filepath.Dir(executable), "hf") {
		t.Fatalf("tool = %q", got)
	}
}

func TestDownloadModelFailsWhenTheFolderCannotBeStored(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".config"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := DownloadModel(context.Background(), home, ModelDownloadRequest{Version: 1, Model: "org/model", Folder: t.TempDir(), Executable: fakeHF(t, writeModel)}, nil); err == nil {
		t.Fatal("the folder was stored below a file")
	}
}

func TestDownloadModelKeepsTheFolderOfAnotherRepository(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	executable := fakeHF(t, writeModel)
	first := ModelDownloadRequest{Version: 1, Model: "org-a/Model", Folder: root, Executable: executable}
	if _, err := DownloadModel(context.Background(), home, first, nil); err != nil {
		t.Fatal(err)
	}
	other := first
	other.Model = "org-b/Model"
	if _, err := DownloadModel(context.Background(), home, other, nil); err == nil || !strings.Contains(err.Error(), "setup did not start a download of org-b/Model into it") {
		t.Fatalf("err = %v", err)
	}
	arguments, _ := os.ReadFile(filepath.Join(root, "Model", "arguments"))
	if !strings.Contains(string(arguments), "org-a/Model") {
		t.Fatalf("the folder of the first repository changed: %q", arguments)
	}
	// A folder that setup did not download is not a download target.
	if err := os.Mkdir(filepath.Join(root, "Mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	mine := first
	mine.Model = "org-a/Mine"
	if _, err := DownloadModel(context.Background(), home, mine, nil); err == nil {
		t.Fatal("a download went into a folder of the user")
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "Mine")); len(entries) != 0 {
		t.Fatalf("the folder of the user changed: %v", entries)
	}
}

func TestModelDownloadRecordsAreOneFileForEachFolder(t *testing.T) {
	home := t.TempDir()
	for target, model := range map[string]string{"/models/a": "org/a", "/models/b": "org/b"} {
		if err := recordModelDownload(home, target, model); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := downloadedModel(home, "/models/a"), downloadedModel(home, "/models/b"); a != "org/a" || b != "org/b" {
		t.Fatalf("records = %q, %q", a, b)
	}
	if entries, _ := os.ReadDir(filepath.Join(home, modelDownloadsFolder)); len(entries) != 2 {
		t.Fatalf("record files = %v", entries)
	}
	if got := downloadedModel(home, "/models/none"); got != "" {
		t.Fatalf("record of an unknown folder = %q", got)
	}
	// A record names its folder: a copied or broken record counts for nothing.
	data, _ := os.ReadFile(modelDownloadRecord(home, "/models/a"))
	if err := os.WriteFile(modelDownloadRecord(home, "/models/c"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelDownloadRecord(home, "/models/b"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, b := downloadedModel(home, "/models/c"), downloadedModel(home, "/models/b"); c != "" || b != "" {
		t.Fatalf("records = %q, %q", c, b)
	}
}

func TestDownloadLeavesCodePickleAndOtherWeightFormatsOnTheServer(t *testing.T) {
	executable := fakeHF(t, `mkdir -p "$6" && printf '%s' "$*" > "$6/all"`)
	download := func(t *testing.T) (string, error) {
		root := t.TempDir()
		_, err := DownloadModel(context.Background(), t.TempDir(), ModelDownloadRequest{Version: 1, Model: "org/model", Folder: root, Executable: executable}, nil)
		all, _ := os.ReadFile(filepath.Join(root, "model", "all"))
		return string(all), err
	}
	// A release from 1.0 takes one pattern for each --exclude.
	all, err := download(t)
	if err != nil || strings.Count(all, " --exclude ") != len(downloadExcluded) || !strings.Contains(all, " --exclude *.py --exclude *.bin ") {
		t.Fatalf("arguments = %q, %v", all, err)
	}
	// An earlier release keeps only the last of repeated options.
	downloadEnvironment = append(downloadEnvironment, "HF_FAKE_VERSION")
	t.Cleanup(func() { downloadEnvironment = downloadEnvironment[:len(downloadEnvironment)-1] })
	t.Setenv("HF_FAKE_VERSION", "huggingface_hub version: 0.36.0")
	all, err = download(t)
	if err != nil || strings.Count(all, "--exclude") != 1 || !strings.HasSuffix(all, " --exclude "+strings.Join(downloadExcluded, " ")) {
		t.Fatalf("arguments = %q, %v", all, err)
	}
	for _, text := range []string{all, strings.Join(downloadExcluded, " ")} {
		if strings.Contains(text, "safetensors") || strings.Contains(text, "--include") {
			t.Fatalf("arguments = %q", text)
		}
	}
	// A tool without a version downloads nothing and reserves no folder.
	t.Setenv("HF_FAKE_VERSION", "no version here")
	root := t.TempDir()
	if _, err := DownloadModel(context.Background(), t.TempDir(), ModelDownloadRequest{Version: 1, Model: "org/model", Folder: root, Executable: executable}, nil); err == nil || !strings.Contains(err.Error(), "cannot read the version of the hf command") {
		t.Fatalf("err = %v", err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("a refused tool left %v", entries)
	}
}

func TestDownloadTargetGoesToOneOfTwoDownloadsThatStartTogether(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	first, err := downloadTarget(home, root, "Model", "org-a/Model")
	if err != nil || first != filepath.Join(root, "Model") {
		t.Fatalf("target = %q, %v", first, err)
	}
	// The folder is reserved before the hf command writes a file.
	if _, err := downloadTarget(home, root, "Model", "org-b/Model"); err == nil {
		t.Fatal("a second repository got the reserved folder")
	}
	if again, err := downloadTarget(home, root, "Model", "org-a/Model"); err != nil || again != first {
		t.Fatalf("the same repository lost its folder: %q, %v", again, err)
	}
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if _, err := downloadTarget(home, locked, "Model", "org-a/Model"); err == nil {
			t.Fatal("a folder that cannot be written gave a target")
		}
	}
}
