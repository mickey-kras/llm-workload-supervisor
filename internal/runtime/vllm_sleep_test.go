package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

const sleepAppsCommand = "/usr/bin/true --query-compute-apps=pid,process_name,used_memory --format=csv,noheader,nounits -i " + ownedGPU

// sleepUnit is a running owned unit whose vLLM has sleep mode. The test
// server stands in for the socket of the unit.
type sleepUnit struct {
	m        *SystemdManager
	r        *fakeRunner
	proc     gpuProcFixture
	calls    []string
	sleeping string
	status   int
	// obeys makes the server change its sleep status on a request.
	obeys bool
}

func newSleepUnit(t *testing.T) *sleepUnit {
	t.Helper()
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	u := &sleepUnit{sleeping: "false", status: http.StatusOK, obeys: true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.calls = append(u.calls, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/is_sleeping":
			fmt.Fprintf(w, `{"is_sleeping":%s}`, u.sleeping)
		case "/sleep", "/wake_up":
			if u.status != http.StatusOK {
				w.WriteHeader(u.status)
				return
			}
			if u.obeys {
				u.sleeping = fmt.Sprint(r.URL.Path == "/sleep")
			}
		}
	}))
	t.Cleanup(server.Close)
	u.m, u.r = newOwnedFixtureWith(t, server.URL, func(o *control.OwnedLaunch) {
		o.ArtifactSandbox, o.Serving.SleepMode = true, true
	})
	u.proc = gpuProcFixture{t: t, root: t.TempDir()}
	u.m.gpuHost.proc = u.proc.root
	u.apps("")
	return u
}

// apps sets the compute processes of the GPU. Process 7 is in the unit, and
// process 9 is a desktop program.
func (u *sleepUnit) apps(rows string) {
	u.r.outputs[sleepAppsCommand] = []byte(rows)
	u.proc.add(7, "/user.test/app.slice/lws-owned-text.service", testUID)
	u.proc.add(8, "/user.test/app.slice/lws-owned-text.service/worker", testUID)
	u.proc.add(9, "/user.test/app.slice/desktop.scope", testUID)
}

func TestSleepMovesTheModelToHostMemory(t *testing.T) {
	u := newSleepUnit(t)
	u.apps("7, vllm, 900\n8, vllm, 600\n9, game, 9000\n")
	ctx := context.Background()
	if sleeping, err := u.m.Sleeping(ctx, "text"); err != nil || sleeping {
		t.Fatalf("before sleep: %v, %v", sleeping, err)
	}
	if err := u.m.Sleep(ctx, "text"); err != nil {
		t.Fatal(err)
	}
	// The sleep route gets no API key, and the level is 1.
	if !strings.Contains(strings.Join(u.calls, "\n"), "POST /sleep?level=1 \n") {
		t.Fatalf("requests = %q", u.calls)
	}
	if sleeping, err := u.m.Sleeping(ctx, "text"); err != nil || !sleeping {
		t.Fatalf("after sleep: %v, %v", sleeping, err)
	}
	if err := u.m.Wake(ctx, "text"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(u.calls, "\n"), "POST /wake_up \n") {
		t.Fatalf("requests = %q", u.calls)
	}
	if sleeping, err := u.m.Sleeping(ctx, "text"); err != nil || sleeping {
		t.Fatalf("after wake: %v, %v", sleeping, err)
	}
}

func TestSleepIsNotConfirmedWithoutEvidence(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(*sleepUnit){
		"vLLM refuses the request":        func(u *sleepUnit) { u.status = http.StatusInternalServerError },
		"vLLM stays awake":                func(u *sleepUnit) { u.obeys = false },
		"vLLM gives no status":            func(u *sleepUnit) { u.obeys, u.sleeping = false, `"yes"` },
		"the unit keeps GPU memory":       func(u *sleepUnit) { u.apps("7, vllm, 1500\n8, vllm, 600\n") },
		"the unit has an unknown GPU use": func(u *sleepUnit) { u.apps("7, vllm, [N/A]\n") },
	} {
		u := newSleepUnit(t)
		change(u)
		if err := u.m.Sleep(ctx, "text"); !errors.Is(err, ErrSleepUnverified) {
			t.Errorf("%s: sleep = %v", name, err)
		}
	}
	// A failed GPU query and an unreadable process fail the check.
	u := newSleepUnit(t)
	u.r.errs[sleepAppsCommand] = errors.New("exit status 9")
	if err := u.m.Sleep(ctx, "text"); err == nil {
		t.Fatal("sleep with a failed GPU query is confirmed")
	}
	u = newSleepUnit(t)
	u.apps("77, vllm, 10\n")
	if err := u.m.Sleep(ctx, "text"); err == nil {
		t.Fatal("sleep with an unreadable GPU process is confirmed")
	}
	// A sleeping status with GPU memory in use is not a sleeping workload.
	u = newSleepUnit(t)
	u.sleeping = "true"
	u.apps("7, vllm, 20000\n")
	if sleeping, err := u.m.Sleeping(ctx, "text"); !errors.Is(err, ErrSleepUnverified) {
		t.Fatalf("sleeping with GPU memory in use: %v, %v", sleeping, err)
	}
}

func TestWakeIsNotConfirmedWhileTheModelSleeps(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(*sleepUnit){
		"vLLM refuses the request": func(u *sleepUnit) { u.status = http.StatusServiceUnavailable },
		"vLLM stays asleep":        func(u *sleepUnit) { u.obeys = false },
	} {
		u := newSleepUnit(t)
		u.sleeping = "true"
		change(u)
		if err := u.m.Wake(ctx, "text"); !errors.Is(err, ErrSleepUnverified) {
			t.Errorf("%s: wake = %v", name, err)
		}
	}
	u := newSleepUnit(t)
	u.m.config.ObservationOnly = true
	if err := u.m.Wake(ctx, "text"); !errors.Is(err, errObservationOnly) {
		t.Fatalf("wake of an observation-only runtime = %v", err)
	}
}

func TestSleepNeedsARunningUnitWithSleepMode(t *testing.T) {
	ctx := context.Background()
	u := newSleepUnit(t)
	show := "/usr/bin/true --user show --property=LoadState --property=ActiveState --property=SubState --property=ControlGroup -- lws-owned-text.service"
	u.r.outputs[show] = []byte("LoadState=loaded\nActiveState=inactive\nSubState=dead\nControlGroup=\n")
	if err := u.m.Sleep(ctx, "text"); !errors.Is(err, ErrSleepUnverified) {
		t.Fatalf("sleep of a stopped unit = %v", err)
	}
	if err := u.m.Wake(ctx, "text"); !errors.Is(err, ErrSleepUnverified) {
		t.Fatalf("wake of a stopped unit = %v", err)
	}
	if sleeping, err := u.m.Sleeping(ctx, "text"); err != nil || sleeping {
		t.Fatalf("a stopped unit sleeps: %v, %v", sleeping, err)
	}
	if len(u.calls) != 0 {
		t.Fatalf("a stopped unit got requests %q", u.calls)
	}
	for _, call := range []func() error{
		func() error { return u.m.Sleep(ctx, "missing") },
		func() error { return u.m.Wake(ctx, "missing") },
		func() error { _, err := u.m.Sleeping(ctx, "missing"); return err },
	} {
		if err := call(); err == nil || errors.Is(err, ErrSleepUnsupported) {
			t.Fatalf("unconfigured workload = %v", err)
		}
	}
	// A launch without sleep mode has no sleep state.
	awake, _ := newOwnedFixture(t, "http://127.0.0.1:9111", true)
	if err := awake.Sleep(ctx, "text"); !errors.Is(err, ErrSleepUnsupported) {
		t.Fatalf("sleep without sleep mode = %v", err)
	}
	if err := awake.Wake(ctx, "text"); !errors.Is(err, ErrSleepUnsupported) {
		t.Fatalf("wake without sleep mode = %v", err)
	}
	if sleeping, err := awake.Sleeping(ctx, "text"); err != nil || sleeping {
		t.Fatalf("a launch without sleep mode sleeps: %v, %v", sleeping, err)
	}
}
