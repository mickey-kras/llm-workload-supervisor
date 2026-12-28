package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"golang.org/x/sys/unix"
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

func TestASleepingUnitIsObservedAndCountsAsReleased(t *testing.T) {
	ctx := context.Background()
	u := newSleepUnit(t)
	snapshot, err := u.m.Observe(ctx)
	if err != nil || !snapshot.Workloads["text"].Active || snapshot.Workloads["text"].Sleeping {
		t.Fatalf("awake unit: %+v, %v", snapshot.Workloads["text"], err)
	}
	// The awake unit is not released for another workload.
	if err := u.m.ReleasedFor(ctx, "other"); err == nil {
		t.Fatal("an awake unit counts as released")
	}
	u.sleeping = "true"
	snapshot, err = u.m.Observe(ctx)
	observed := snapshot.Workloads["text"]
	if err != nil || observed.Active || !observed.Sleeping || !observed.Running() || snapshot.AnyActive() {
		t.Fatalf("sleeping unit: %+v, %v", observed, err)
	}
	if err := u.m.checkReleasedProfile(ctx, u.m.config.Catalog.Profiles[0], "other", nil, true); err != nil {
		t.Fatalf("a sleeping unit is not released for a model: %v", err)
	}
	// Idle, setup and a replacement need the unit stopped.
	if err := u.m.ReleasedFor(ctx, control.WorkloadIdle); err == nil {
		t.Fatal("a sleeping unit counts as released for Idle")
	}
	if err := u.m.ReleasedForSetup(ctx, "other"); err == nil {
		t.Fatal("a sleeping unit counts as released for setup")
	}
	// A sleeper that keeps GPU memory stays active and is not released.
	u.apps("7, vllm, 20000\n")
	snapshot, err = u.m.Observe(ctx)
	if err != nil || !snapshot.Workloads["text"].Active {
		t.Fatalf("sleeper with GPU memory: %+v, %v", snapshot.Workloads["text"], err)
	}
	if err := u.m.checkReleasedProfile(ctx, u.m.config.Catalog.Profiles[0], "other", nil, true); err == nil {
		t.Fatal("a sleeper with GPU memory counts as released")
	}
}

func TestStartWakesARunningSleeper(t *testing.T) {
	ctx := context.Background()
	u := newSleepUnit(t)
	u.sleeping = "true"
	p := u.m.config.Catalog.Profiles[0]
	if woke, err := u.m.wakeRunning(ctx, p); err != nil || !woke {
		t.Fatalf("wake of a running unit: %v, %v", woke, err)
	}
	if u.sleeping != "false" {
		t.Fatal("the model still sleeps")
	}
	for _, call := range u.r.calls {
		if strings.Contains(call, " start ") || strings.Contains(call, " stop ") {
			t.Fatalf("a wake ran %q", call)
		}
	}
	// A wake that is not confirmed stops the unit, and a start follows.
	u = newSleepUnit(t)
	u.sleeping, u.obeys = "true", false
	if woke, err := u.m.wakeRunning(ctx, u.m.config.Catalog.Profiles[0]); err != nil || woke {
		t.Fatalf("failed wake: %v, %v", woke, err)
	}
	if !strings.Contains(strings.Join(u.r.calls, "\n"), "--user stop -- lws-owned-text.service") {
		t.Fatalf("the unit was not stopped: %q", u.r.calls)
	}
	// A stopped unit and a launch without sleep mode need a start.
	u = newSleepUnit(t)
	show := "/usr/bin/true --user show --property=LoadState --property=ActiveState --property=SubState --property=ControlGroup -- lws-owned-text.service"
	u.r.outputs[show] = []byte("LoadState=loaded\nActiveState=inactive\nSubState=dead\nControlGroup=\n")
	if woke, err := u.m.wakeRunning(ctx, u.m.config.Catalog.Profiles[0]); err != nil || woke {
		t.Fatalf("stopped unit: %v, %v", woke, err)
	}
	u.r.errs[show] = errors.New("exit status 1")
	if woke, err := u.m.wakeRunning(ctx, u.m.config.Catalog.Profiles[0]); err == nil || !woke {
		t.Fatalf("unreadable unit: %v, %v", woke, err)
	}
	awake, _ := newOwnedFixture(t, "http://127.0.0.1:9111", true)
	if woke, err := awake.wakeRunning(ctx, awake.config.Catalog.Profiles[0]); err != nil || woke {
		t.Fatalf("launch without sleep mode: %v, %v", woke, err)
	}
}

// A sleeper holds its weights in the slice, and the admission counts its
// full memory maximum again. The unit then stops for a cold start.
func TestAdmissionStopsASleeperThatDoesNotFit(t *testing.T) {
	ctx := context.Background()
	const slice = "user.test/app.slice"
	limits := control.ResourceLimits{Version: 1, MemoryMaxMiB: 8192}
	c := hostCap{slice: "/" + slice, memoryHigh: 16 * gib, memoryMax: 16 * gib}
	usage := func(u *sleepUnit, current uint64) {
		u.m.host = limitHost{owner: uint32(os.Getuid()), ownerOf: func(stat unix.Stat_t) uint32 { return stat.Uid },
			hasXattr: func(int, string) (bool, error) { return false, nil }}
		dir := filepath.Join(u.m.cgroups.root, slice)
		for name, content := range map[string]string{"memory.current": strconv.FormatUint(current, 10) + "\n", "memory.stat": "active_file 0\ninactive_file 0\n"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	stopped := func(u *sleepUnit) bool {
		return strings.Contains(strings.Join(u.r.calls, "\n"), "--user stop -- lws-owned-text.service")
	}
	u := newSleepUnit(t)
	// The catalog profile keeps no limits, so only the copy has them.
	p := u.m.config.Catalog.Profiles[0]
	model := *p.NativeModel
	owned := *model.Owned
	owned.Limits = limits
	model.Owned, p.NativeModel = &owned, &model
	usage(u, 2*gib)
	if err := u.m.admitStart(ctx, p, &c); err != nil || stopped(u) {
		t.Fatalf("a sleeper that fits: %v, stopped %v", err, stopped(u))
	}
	// The slice stays full after the stop in this fixture, so the second
	// admission refuses too. The unit is stopped first.
	usage(u, 12*gib)
	if err := u.m.admitStart(ctx, p, &c); !errors.Is(err, ErrLimitMemory) || !stopped(u) {
		t.Fatalf("a sleeper that does not fit: %v, stopped %v", err, stopped(u))
	}
	// A unit that is not running and a launch without sleep mode keep the
	// refusal and stop nothing.
	u = newSleepUnit(t)
	usage(u, 12*gib)
	show := "/usr/bin/true --user show --property=LoadState --property=ActiveState --property=SubState --property=ControlGroup -- lws-owned-text.service"
	u.r.outputs[show] = []byte("LoadState=loaded\nActiveState=inactive\nSubState=dead\nControlGroup=\n")
	if err := u.m.admitStart(ctx, p, &c); !errors.Is(err, ErrLimitMemory) || stopped(u) {
		t.Fatalf("a stopped unit: %v, stopped %v", err, stopped(u))
	}
	// The sleeper of another model stops for a target without sleep mode.
	u = newSleepUnit(t)
	usage(u, 12*gib)
	other := control.WorkloadProfile{ID: "other", Unit: "other.service", NativeModel: &control.NativeModel{Owned: &control.OwnedLaunch{Limits: limits}}}
	if err := u.m.admitStart(ctx, other, &c); !errors.Is(err, ErrLimitMemory) || !stopped(u) {
		t.Fatalf("the sleeper of another model: %v, stopped %v", err, stopped(u))
	}
	// A unit state that cannot be read keeps the refusal.
	u = newSleepUnit(t)
	usage(u, 12*gib)
	u.r.errs[show] = errors.New("exit status 1")
	if err := u.m.admitStart(ctx, other, &c); !errors.Is(err, ErrLimitMemory) || stopped(u) {
		t.Fatalf("an unreadable unit: %v, stopped %v", err, stopped(u))
	}
}

// A sleeper keeps some GPU memory. When the GPU capacity check refuses the
// start of another model, the sleeper stops and the check runs again.
func TestAdmissionStopsASleeperThatBlocksGPUCapacity(t *testing.T) {
	ctx := context.Background()
	u := newSleepUnit(t)
	u.sleeping = "true"
	p := u.m.config.Catalog.Profiles[0]
	if err := u.m.admitStart(ctx, p, nil); err != nil {
		t.Fatalf("a start that fits: %v", err)
	}
	for _, call := range u.r.calls {
		if strings.Contains(call, " stop ") {
			t.Fatalf("a start that fits ran %q", call)
		}
	}
	u.r.outputs["/usr/bin/true --query-gpu=memory.free,memory.total --format=csv,noheader,nounits -i "+ownedGPU] = []byte("1024, 32768\n")
	err := u.m.admitStart(ctx, p, nil)
	if err == nil || !strings.Contains(strings.Join(u.r.calls, "\n"), "--user stop -- lws-owned-text.service") {
		t.Fatalf("a start without GPU capacity: %v, calls %q", err, u.r.calls)
	}
}
