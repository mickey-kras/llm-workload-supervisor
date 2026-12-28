package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

// sleepProfile returns a sandboxed owned launch with serving options, and
// the socket path of its unit. A socket path is short, so the runtime
// directory is not under the test directory.
func sleepProfile(t *testing.T) (control.WorkloadProfile, string) {
	t.Helper()
	model := filepath.Join(t.TempDir(), "model")
	if err := os.Mkdir(model, 0700); err != nil {
		t.Fatal(err)
	}
	p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: model, Port: 9100, ArtifactSandbox: true,
		Serving: control.ServingOptions{Version: control.ServingOptionsVersion}})
	if err := os.WriteFile(p.NativeModel.ChatTemplate, []byte("template"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	return p, "/run/user/1000/" + sandboxDirectory(p.Unit) + "/vllm.sock"
}

func TestSleepModeRendersTheSocketAndTheSleepRoutes(t *testing.T) {
	p, socket := sleepProfile(t)
	n := p.NativeModel
	awake, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	n.Owned.Serving.SleepMode = true
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	// Sleep mode adds one environment line after the sandbox block and two
	// options at the end of the command. A launch without it keeps its bytes.
	want := strings.Replace(string(awake), "\nEnvironment="+offlineHubName, "\nEnvironment=VLLM_SERVER_DEV_MODE=1\nEnvironment="+offlineHubName, 1)
	want = strings.TrimSuffix(want, "\n") + " --enable-sleep-mode --uds " + socket + "\n"
	if string(raw) != want || string(raw) == string(awake) {
		t.Fatalf("unit with sleep mode:\n%s\nwant:\n%s", raw, want)
	}
	if !strings.Contains(string(raw), " --host 127.0.0.1 --port 9100 ") {
		t.Fatal("the launch lost its address")
	}
	parsed, err := parseOwnedLaunchUnit(raw, *n)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.environmentValues[control.SleepModeEnvironment] != "1" {
		t.Fatalf("recorded environment = %v", parsed.environmentValues)
	}
	parsedAwake, err := parseOwnedLaunchUnit(awake, withSleep(*n, false))
	if err != nil {
		t.Fatal(err)
	}
	if _, found := parsedAwake.environmentValues[control.SleepModeEnvironment]; found {
		t.Fatal("a launch without sleep mode records the sleep setting")
	}
}

func withSleep(n control.NativeModel, sleep bool) control.NativeModel {
	owned := *n.Owned
	owned.Serving.SleepMode = sleep
	n.Owned = &owned
	return n
}

func TestSleepModeLaunchMustEqualItsRecord(t *testing.T) {
	p, socket := sleepProfile(t)
	n := p.NativeModel
	awake, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	n.Owned.Serving.SleepMode = true
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for name, c := range map[string]struct {
		unit   string
		record control.NativeModel
	}{
		"sleep options without the record":     {text, withSleep(*n, false)},
		"record without the sleep options":     {string(awake), *n},
		"socket at a different path":           {strings.Replace(text, socket, "/tmp/vllm.sock", 1), *n},
		"socket without sleep mode":            {strings.Replace(text, " --enable-sleep-mode", "", 1), *n},
		"sleep mode without the socket":        {strings.Replace(text, " --uds "+socket, "", 1), *n},
		"sleep setting without the record":     {strings.Replace(string(awake), "\nEnvironment="+offlineHubName, "\nEnvironment=VLLM_SERVER_DEV_MODE=1\nEnvironment="+offlineHubName, 1), withSleep(*n, false)},
		"a second sleep setting":               {strings.Replace(text, "\nExecStart=", "\nEnvironment=VLLM_SERVER_DEV_MODE=1\nExecStart=", 1), *n},
		"sleep setting with a different value": {strings.Replace(text, "VLLM_SERVER_DEV_MODE=1", "VLLM_SERVER_DEV_MODE=0", 1), *n},
	} {
		if _, err := parseOwnedLaunchUnit([]byte(c.unit), c.record); err == nil {
			t.Errorf("%s: the launch parses", name)
		}
	}
}

func TestSleepModeOptionsAreOnlyForARecordedSocket(t *testing.T) {
	_, socket := sleepProfile(t)
	base := []string{"/usr/bin/vllm", "serve", "/models/m", "--host", "127.0.0.1", "--port", "9100"}
	sleep := append(append([]string{}, base...), "--enable-sleep-mode", "--uds", socket)
	if _, err := parseServerCommandWith(sleep, "vllm", serverFlags{socket: socket}); err != nil {
		t.Fatal(err)
	}
	// An adopted launch has no record of a socket.
	if _, err := parseServerCommand(sleep, "vllm"); !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("adopted launch with sleep options: %v", err)
	}
	for name, args := range map[string][]string{
		"sleep mode alone": append(append([]string{}, base...), "--enable-sleep-mode"),
		"socket alone":     append(append([]string{}, base...), "--uds", socket),
		"no sleep options": base,
	} {
		if _, err := parseServerCommandWith(args, "vllm", serverFlags{socket: socket}); !errors.Is(err, ErrLaunchChanged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := parseServerCommandWith(append(append([]string{}, base...), "--enable-sleep-mode", "--uds", "/tmp/other.sock"), "vllm", serverFlags{socket: socket}); !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("socket at a different path: %v", err)
	}
}

func TestSleepModeNeedsARuntimeDirectoryThatFitsASocketPath(t *testing.T) {
	p, _ := sleepProfile(t)
	p.NativeModel.Owned.Serving.SleepMode = true
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/"+strings.Repeat("d", 100))
	if _, err := RenderOwnedUnit(p); !errors.Is(err, ErrOwnedRender) {
		t.Fatalf("render = %v", err)
	}
	if _, err := parseModelServerCommand([]string{"/usr/bin/vllm", "serve", "/models/m"}, *p.NativeModel); !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("parse = %v", err)
	}
}
