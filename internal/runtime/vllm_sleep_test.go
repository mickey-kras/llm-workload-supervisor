package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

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

// requireWake runs the wake of a start and checks its two results.
func requireWake(t *testing.T, name string, m *SystemdManager, woke, failed bool) {
	t.Helper()
	got, err := m.wakeRunning(context.Background(), m.config.Catalog.Profiles[0])
	if got != woke || (err != nil) != failed {
		t.Fatalf("%s: woke %v, %v", name, got, err)
	}
}

func TestStartWakesARunningSleeper(t *testing.T) {
	u := newSleepUnit(t)
	u.sleeping = "true"
	requireWake(t, "running unit", u.m, true, false)
	if u.sleeping != "false" {
		t.Fatal("the model still sleeps")
	}
	calls := strings.Join(u.r.calls, "\n")
	if strings.Contains(calls, " start ") || strings.Contains(calls, " stop ") {
		t.Fatalf("a wake ran %q", calls)
	}
	// A wake that is not confirmed stops the unit, and a start follows.
	u = newSleepUnit(t)
	u.sleeping, u.obeys = "true", false
	requireWake(t, "failed wake", u.m, false, false)
	if !strings.Contains(strings.Join(u.r.calls, "\n"), "--user stop -- lws-owned-text.service") {
		t.Fatalf("the unit was not stopped: %q", u.r.calls)
	}
}

// A stopped unit and a launch without sleep mode need a start.
func TestStartDoesNotWakeAUnitThatNeedsAStart(t *testing.T) {
	u := newSleepUnit(t)
	show := "/usr/bin/true --user show --property=LoadState --property=ActiveState --property=SubState --property=ControlGroup -- lws-owned-text.service"
	u.r.outputs[show] = []byte("LoadState=loaded\nActiveState=inactive\nSubState=dead\nControlGroup=\n")
	requireWake(t, "stopped unit", u.m, false, false)
	u.r.errs[show] = errors.New("exit status 1")
	requireWake(t, "unreadable unit", u.m, true, true)
	awake, _ := newOwnedFixture(t, "http://127.0.0.1:9111", true)
	requireWake(t, "launch without sleep mode", awake, false, false)
}

// sliceUse sets the memory in use of the slice, without page cache.
func (u *sleepUnit) sliceUse(t *testing.T, slice string, current uint64) {
	t.Helper()
	u.m.host = limitHost{owner: uint32(os.Getuid()), ownerOf: func(stat unix.Stat_t) uint32 { return stat.Uid },
		hasXattr: func(int, string) (bool, error) { return false, nil }}
	dir := filepath.Join(u.m.cgroups.root, slice)
	for name, content := range map[string]string{"memory.current": strconv.FormatUint(current, 10) + "\n", "memory.stat": "active_file 0\ninactive_file 0\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// stopped reports a stop of the unit.
func (u *sleepUnit) stopped() bool {
	return strings.Contains(strings.Join(u.r.calls, "\n"), "--user stop -- lws-owned-text.service")
}

// A sleeper holds its weights in the slice, and the admission counts its
// full memory maximum again. The unit then stops for a cold start.
func TestAdmissionStopsASleeperThatDoesNotFit(t *testing.T) {
	ctx := context.Background()
	const slice = "user.test/app.slice"
	limits := control.ResourceLimits{Version: 1, MemoryMaxMiB: 8192}
	c := hostCap{slice: "/" + slice, memoryHigh: 16 * gib, memoryMax: 16 * gib}
	usage := func(u *sleepUnit, current uint64) { u.sliceUse(t, slice, current) }
	stopped := func(u *sleepUnit) bool { return u.stopped() }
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

// freeingRunner reports free GPU memory after the stop of one unit.
type freeingRunner struct {
	CommandRunner
	unit string
	free func()
}

func (r *freeingRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if slices.Contains(args, "stop") && slices.Contains(args, r.unit) {
		r.free()
	}
	return r.CommandRunner.Run(ctx, name, args...)
}

// The start of a sleeping model beside the sleeper of another model: the
// other sleeper stops, and the unit of the target stays for the wake.
func TestAdmissionKeepsTheSleeperOfTheTarget(t *testing.T) {
	ctx := context.Background()
	u := newSleepUnit(t)
	u.sleeping = "true"
	p := u.m.config.Catalog.Profiles[0]
	other := p
	model := *p.NativeModel
	other.ID, other.Unit, other.NativeModel = "other", "lws-owned-other.service", &model
	other.Cgroup = "/user.test/app.slice/" + other.Unit
	u.m.config.Catalog.Profiles = append(u.m.config.Catalog.Profiles, other)
	// The other unit answers each systemctl query as the unit of p does.
	for call, output := range u.r.outputs {
		if query, ok := strings.CutSuffix(call, " -- "+p.Unit); ok {
			u.r.outputs[query+" -- "+other.Unit] = bytes.ReplaceAll(output, []byte(p.Cgroup), []byte(other.Cgroup))
		}
	}
	capacity := "/usr/bin/true --query-gpu=memory.free,memory.total --format=csv,noheader,nounits -i " + ownedGPU
	u.r.outputs[capacity] = []byte("1024, 32768\n")
	show := "/usr/bin/true --user show --property=LoadState --property=ActiveState --property=SubState --property=ControlGroup -- " + other.Unit
	u.m.runner = &freeingRunner{CommandRunner: u.m.runner, unit: other.Unit, free: func() {
		u.r.outputs[capacity] = []byte("32768, 32768\n")
		u.r.outputs[show] = []byte("LoadState=loaded\nActiveState=inactive\nSubState=dead\nControlGroup=\n")
	}}
	if err := u.m.admitStart(ctx, p, nil); err != nil {
		t.Fatalf("admission after the stop of the other sleeper: %v", err)
	}
	calls := strings.Join(u.r.calls, "\n")
	if !strings.Contains(calls, "--user stop -- "+other.Unit) || strings.Contains(calls, "--user stop -- "+p.Unit) {
		t.Fatalf("stops = %q", u.r.calls)
	}
}
