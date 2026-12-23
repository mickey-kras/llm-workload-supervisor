package setup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A guided download runs the hf command of Hugging Face as the desktop
// account, into the models folder that the user chose. It is the only setup
// action that makes network requests other than to local applications. The
// model check still runs before a launch: a download proves nothing about a
// model.

// MaxModelDownloadRequestBytes bounds a model-download request.
const MaxModelDownloadRequestBytes = 16384

// maxDownloadEntries bounds the folder entries that one progress report
// counts.
const maxDownloadEntries = 16384

// downloadStderrTail is how much of the last output of hf an error keeps.
const downloadStderrTail = 2048

// downloadProgressInterval is the time between two progress reports.
var downloadProgressInterval = time.Second

// downloadEnvironment are the variables of the desktop session that the hf
// command gets, next to HOME and PATH: its token, its cache, its endpoint
// and the proxy of the network.
var downloadEnvironment = []string{"HF_TOKEN", "HF_HOME", "HF_ENDPOINT", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "LANG"}

// ModelDownloadRequest names a model on Hugging Face and the models folder
// that gets it. Executable is optional: the vLLM of the launch. Setup looks
// for the hf command beside it first, and uses it for architecture advice.
type ModelDownloadRequest struct {
	Version    int    `json:"version"`
	Model      string `json:"model"`
	Folder     string `json:"folder"`
	Executable string `json:"executable,omitempty"`
	Progress   bool   `json:"progress,omitempty"`
}

// DownloadProgress is how much of a model is on disk now.
type DownloadProgress struct {
	Bytes uint64 `json:"bytes"`
	Files int    `json:"files"`
}

// ModelDownload is the folder of the downloaded model and the models
// folder with its model folders, as ModelLibrary lists them.
type ModelDownload struct {
	Version int              `json:"version"`
	Folder  string           `json:"folder"`
	Model   string           `json:"model"`
	Models  []ModelCandidate `json:"models"`
}

// repositoryPart reports one part of a Hugging Face model name: 1 to 96
// letters, digits, '.', '_' and '-', with a letter or a digit first.
func repositoryPart(part string) bool {
	if part == "" || len(part) > 96 || strings.Contains(part, "..") {
		return false
	}
	for i, c := range part {
		alphanumeric := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !alphanumeric && (i == 0 || !strings.ContainsRune("._-", c)) {
			return false
		}
	}
	return true
}

// repositoryName returns the folder name of a model name of the form
// ORG/MODEL, or "" when the name has another form.
func repositoryName(model string) string {
	organization, name, found := strings.Cut(model, "/")
	if !found || !repositoryPart(organization) || !repositoryPart(name) {
		return ""
	}
	return name
}

// downloadTool finds the hf command: beside the vLLM executable, then in
// the usual places of the account and of the host.
func downloadTool(home, executable string) string {
	places := []string{filepath.Join(home, ".local/bin/hf"), "/usr/local/bin/hf", "/usr/bin/hf"}
	if filepath.IsAbs(executable) && filepath.Clean(executable) == executable {
		places = append([]string{filepath.Join(filepath.Dir(executable), "hf")}, places...)
	}
	for _, place := range places {
		if info, err := os.Stat(place); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return place
		}
	}
	return ""
}

// downloadTarget is the folder of the model in the models folder. A folder
// from an earlier download is accepted, so that hf can continue it.
func downloadTarget(home, folder, name, model string) (string, error) {
	if !usableLibrary(folder) {
		return "", errors.New("choose an existing models folder; a link is not accepted")
	}
	target := filepath.Join(folder, name)
	// Mkdir makes the folder or fails, in one step. Thus only one of two
	// downloads that start together gets a new folder.
	err := os.Mkdir(target, 0o755)
	if err == nil {
		if err := recordModelDownload(home, target, model); err != nil {
			_ = os.Remove(target)
			return "", err
		}
		return target, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("setup cannot make %s", target)
	}
	// Two repositories can have the same model name. Only the repository
	// that setup started in this folder can continue in it.
	if downloadedModel(home, target) != model {
		return "", fmt.Errorf("%s exists, and setup did not start a download of %s into it. Move or rename it, then select Download again", target, model)
	}
	if info, err := os.Lstat(target); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s exists and is not a folder", target)
	}
	return target, nil
}

// modelDownloadsFolder holds one record for each folder that setup
// downloads into, so a later download continues only its own repository.
// Each folder has its own file: two downloads that start together do not
// write the same file.
const modelDownloadsFolder = ".config/llm-workload-supervisor/model-downloads"

type storedModelDownload struct {
	Version int    `json:"version"`
	Folder  string `json:"folder"`
	Model   string `json:"model"`
}

func modelDownloadRecord(home, target string) string {
	sum := sha256.Sum256([]byte(target))
	return filepath.Join(home, modelDownloadsFolder, hex.EncodeToString(sum[:])+".json")
}

// downloadedModel returns the repository that setup recorded for target,
// or "". A record that cannot be read records nothing.
func downloadedModel(home, target string) string {
	data, err := privateRead(modelDownloadRecord(home, target))
	if err != nil {
		return ""
	}
	var stored storedModelDownload
	if json.Unmarshal(data, &stored) != nil || stored.Version != 1 || stored.Folder != target {
		return ""
	}
	return stored.Model
}

// recordModelDownload records model as the repository of target before the
// download starts.
func recordModelDownload(home, target, model string) error {
	if err := mkdirTrusted(filepath.Join(home, modelDownloadsFolder)); err != nil {
		return err
	}
	return writeJSON(modelDownloadRecord(home, target), storedModelDownload{Version: 1, Folder: target, Model: model})
}

// downloadedSize counts the regular files below a folder and their bytes.
// It follows no link and stops at maxDownloadEntries.
func downloadedSize(folder string) DownloadProgress {
	progress := DownloadProgress{}
	entries := 0
	_ = filepath.WalkDir(folder, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entries++; entries > maxDownloadEntries {
			return filepath.SkipAll
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			progress.Bytes += uint64(info.Size())
			progress.Files++
		}
		return nil
	})
	return progress
}

// reportDownload reports the size of the target until done closes.
func reportDownload(target string, progress func(DownloadProgress), done <-chan struct{}) {
	ticker := time.NewTicker(downloadProgressInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			progress(downloadedSize(target))
		}
	}
}

// tailBuffer keeps the last bytes that a command wrote.
type tailBuffer struct{ data []byte }

func (t *tailBuffer) Write(data []byte) (int, error) {
	t.data = append(t.data, data...)
	if len(t.data) > downloadStderrTail {
		t.data = t.data[len(t.data)-downloadStderrTail:]
	}
	return len(data), nil
}

// lastLine is the last line with text. A progress bar ends its updates
// with a carriage return, so that is a line end too.
func (t *tailBuffer) lastLine() string {
	lines := bytes.FieldsFunc(t.data, func(c rune) bool { return c == '\n' || c == '\r' })
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(string(lines[i])); line != "" {
			return strings.ToValidUTF8(line, "?")
		}
	}
	return ""
}

// downloadExcluded are the files of a repository that a download leaves
// on the server. The model checks refuse code and pickle files, and vLLM
// reads none of the other weight formats. A pattern also matches a file in
// a folder of the repository.
var downloadExcluded = []string{
	"*.py", "*.bin", "*.pt", "*.pth", "*.pkl", "*.ckpt",
	"*.gguf", "*.onnx", "*.onnx_data", "*.h5", "*.msgpack", "*.ot", "*.tflite",
}

func downloadEnv(home string) []string {
	env := []string{"HOME=" + home, "PATH=/usr/local/bin:/usr/bin:/bin", "HF_HUB_DISABLE_TELEMETRY=1"}
	for _, name := range downloadEnvironment {
		if value, set := os.LookupEnv(name); set {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// downloadVersionTimeout bounds the hf version command.
const downloadVersionTimeout = 30 * time.Second

var downloadVersionPattern = regexp.MustCompile(`(?:^|[^0-9.])([0-9]{1,4})\.[0-9]{1,4}`)

// excludeArguments returns the --exclude arguments for the hf command tool.
// Releases of huggingface_hub before 1.0 take all patterns after one
// --exclude, and keep only the last of repeated options. Later releases
// take one pattern for each --exclude. Thus setup reads the version first,
// and refuses a tool whose version it cannot read.
func excludeArguments(ctx context.Context, home, tool string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, downloadVersionTimeout)
	defer cancel()
	output := &tailBuffer{}
	command := exec.CommandContext(ctx, tool, "version")
	command.Env, command.Stdout, command.Stderr = downloadEnv(home), output, output
	command.WaitDelay = 5 * time.Second
	_ = command.Run()
	found := downloadVersionPattern.FindSubmatch(output.data)
	if found == nil {
		return nil, errors.New("setup cannot read the version of the hf command. Update it with: pip install -U huggingface_hub")
	}
	if major, _ := strconv.Atoi(string(found[1])); major < 1 {
		return append([]string{"--exclude"}, downloadExcluded...), nil
	}
	arguments := make([]string, 0, 2*len(downloadExcluded))
	for _, pattern := range downloadExcluded {
		arguments = append(arguments, "--exclude", pattern)
	}
	return arguments, nil
}

// downloadCommand prepares hf in its own process group. The group stops
// when setup stops it, and hf stops when setup dies.
func downloadCommand(ctx context.Context, home, tool, model, target string, excluded []string, stderr *tailBuffer) *exec.Cmd {
	arguments := append([]string{"download", model, "--repo-type", "model", "--local-dir", target}, excluded...)
	command := exec.CommandContext(ctx, tool, arguments...)
	command.Env = downloadEnv(home)
	command.Dir = filepath.Dir(target)
	command.Stderr = stderr
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGTERM) }
	command.WaitDelay = 5 * time.Second
	return command
}

// runDownload runs hf and reports the size of the target while it runs.
func runDownload(ctx context.Context, command *exec.Cmd, target string, stderr *tailBuffer, progress func(DownloadProgress)) error {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		if progress != nil {
			reportDownload(target, progress, done)
		}
	}()
	// Pdeathsig follows the thread that starts hf, so this thread stays
	// with the command until hf stops.
	runtime.LockOSThread()
	err := command.Run()
	runtime.UnlockOSThread()
	close(done)
	<-finished
	if ctx.Err() != nil {
		return fmt.Errorf("the download stopped. The files so far stay in %s", target)
	}
	if err != nil {
		if line := stderr.lastLine(); line != "" {
			return fmt.Errorf("the hf command did not finish: %s", line)
		}
		return fmt.Errorf("the hf command did not finish: %w", err)
	}
	return nil
}

// DownloadModel downloads one model from Hugging Face into its own folder
// in the models folder, then lists and stores the models folder as
// SetModelLibrary does. It runs no code of the model.
func DownloadModel(ctx context.Context, home string, request ModelDownloadRequest, progress func(DownloadProgress)) (ModelDownload, error) {
	if request.Version != 1 {
		return ModelDownload{}, errors.New("unsupported model download request version")
	}
	name := repositoryName(request.Model)
	if name == "" {
		return ModelDownload{}, errors.New("enter the model name from its Hugging Face page, in the form ORG/MODEL")
	}
	tool := downloadTool(home, request.Executable)
	if tool == "" {
		return ModelDownload{}, errors.New("the hf command of Hugging Face is not installed. Install it with: pip install -U huggingface_hub")
	}
	excluded, err := excludeArguments(ctx, home, tool)
	if err != nil {
		return ModelDownload{}, err
	}
	target, err := downloadTarget(home, request.Folder, name, request.Model)
	if err != nil {
		return ModelDownload{}, err
	}
	stderr := &tailBuffer{}
	if err := runDownload(ctx, downloadCommand(ctx, home, tool, request.Model, target, excluded, stderr), target, stderr, progress); err != nil {
		return ModelDownload{}, err
	}
	library, err := SetModelLibrary(ctx, home, ModelLibraryRequest{Version: 1, Folder: request.Folder, Executable: request.Executable})
	if err != nil {
		return ModelDownload{}, err
	}
	return ModelDownload{Version: 1, Folder: library.Folder, Model: target, Models: library.Models}, nil
}
