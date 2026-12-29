package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

// ErrSleepUnsupported reports a workload that has no sleep mode. The caller
// stops or starts its unit.
var ErrSleepUnsupported = errors.New("the workload has no sleep mode")

// ErrSleepUnverified reports a sleep or a wake that the supervisor could
// not confirm. The caller stops the unit.
var ErrSleepUnverified = errors.New("the sleep state of the model is not confirmed")

// MaxSleepingGPUMiB bounds the GPU memory that the processes of a sleeping
// vLLM keep: the CUDA context and allocator state. A real host kept 1.1 to
// 1.5 GiB for three tested models.
const MaxSleepingGPUMiB = 2048

// sleepProfile returns the profile of id when its unit runs a launch with
// sleep mode.
func (m *SystemdManager) sleepProfile(id control.Workload) (control.WorkloadProfile, error) {
	p, ok := m.config.Catalog.Profile(id)
	if !ok {
		return p, errors.New("unconfigured workload")
	}
	if !sleepLaunch(p.NativeModel) {
		return p, ErrSleepUnsupported
	}
	return p, nil
}

// runningSleepUnit requires a running unit with the recorded launch.
func (m *SystemdManager) runningSleepUnit(ctx context.Context, p control.WorkloadProfile) error {
	state, err := m.unitState(ctx, p.Unit)
	if err != nil {
		return err
	}
	if state.active != "active" || state.sub != "running" {
		return fmt.Errorf("%w: %s is not running", ErrSleepUnverified, p.Unit)
	}
	return m.verifyNativeBinding(ctx, p)
}

// Sleep moves the weights of a running vLLM with sleep mode to host memory
// and discards its KV cache (level 1). It returns nil only when vLLM reports
// sleep and its processes keep at most MaxSleepingGPUMiB of GPU memory.
func (m *SystemdManager) Sleep(ctx context.Context, id control.Workload) error {
	p, err := m.sleepProfile(id)
	if err != nil {
		return err
	}
	if err := m.runningSleepUnit(ctx, p); err != nil {
		return err
	}
	if err := m.sleepControl(ctx, *p.NativeModel, "/sleep?level=1"); err != nil {
		return err
	}
	return m.checkSleeping(ctx, p)
}

// Sleeping reports whether the unit of id runs a vLLM that sleeps and that
// released the GPU. An error means that the state is not confirmed.
func (m *SystemdManager) Sleeping(ctx context.Context, id control.Workload) (bool, error) {
	p, err := m.sleepProfile(id)
	if errors.Is(err, ErrSleepUnsupported) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	state, err := m.unitState(ctx, p.Unit)
	if err != nil || state.active != "active" || state.sub != "running" {
		return false, err
	}
	sleeping, err := m.sleepStatus(ctx, *p.NativeModel)
	if err != nil || !sleeping {
		return false, err
	}
	return true, m.sleepingGPUUse(ctx, p)
}

// Wake moves the weights of a sleeping vLLM back to the GPU. The caller
// proves free GPU memory first, and checks readiness after.
func (m *SystemdManager) Wake(ctx context.Context, id control.Workload) error {
	if m.config.ObservationOnly {
		return errObservationOnly
	}
	p, err := m.sleepProfile(id)
	if err != nil {
		return err
	}
	if err := m.runningSleepUnit(ctx, p); err != nil {
		return err
	}
	if err := m.sleepControl(ctx, *p.NativeModel, "/wake_up"); err != nil {
		return err
	}
	sleeping, err := m.sleepStatus(ctx, *p.NativeModel)
	if err != nil || sleeping {
		return errors.Join(ErrSleepUnverified, err)
	}
	return nil
}

// wakeRunning wakes the model of a unit that already runs with sleep mode,
// after the admission checks of a start. It reports false for a unit that
// needs a start. A wake that is not confirmed stops the unit, and the
// caller then starts it.
func (m *SystemdManager) wakeRunning(ctx context.Context, p control.WorkloadProfile) (bool, error) {
	if !sleepLaunch(p.NativeModel) {
		return false, nil
	}
	state, err := m.unitState(ctx, p.Unit)
	if err != nil {
		return true, err
	}
	if state.active != "active" || state.sub != "running" {
		return false, nil
	}
	if m.Wake(ctx, p.ID) == nil {
		return true, nil
	}
	if err := m.stopUnit(ctx, p.Unit); err != nil {
		return true, UnitError(p, err)
	}
	return false, nil
}

// admitStart admits the start of p: the memory admission of a unit with
// limits (limitCap is then set), the release of the other workloads and
// the GPU capacity. A unit with sleep mode keeps host memory and some GPU
// memory while it runs. So when the admission refuses the start, the
// running sleep units of the other models stop first, and the admission
// runs again: a sleeping unit of p then wakes, which is faster than a
// start. When the admission still refuses, the unit of p stops too, and
// the admission runs again for a cold start.
func (m *SystemdManager) admitStart(ctx context.Context, p control.WorkloadProfile, limitCap *hostCap) error {
	err := m.admitOnce(ctx, p, limitCap)
	if err == nil {
		return nil
	}
	for _, own := range []bool{false, true} {
		stopped, stopErr := m.stopSleepUnits(ctx, p.Unit, own)
		if stopErr != nil {
			return errors.Join(err, stopErr)
		}
		if !stopped {
			continue
		}
		if err = m.admitOnce(ctx, p, limitCap); err == nil {
			return nil
		}
	}
	return err
}

func (m *SystemdManager) admitOnce(ctx context.Context, p control.WorkloadProfile, limitCap *hostCap) error {
	if limitCap != nil {
		if err := m.admitMemory(*limitCap, p.NativeModel.Owned.Limits); err != nil {
			return err
		}
	}
	return m.prepareStart(ctx, p.ID)
}

// stopSleepUnits stops running units with sleep mode: with own, only the
// unit named target, and without own, each other unit. It reports whether
// it stopped a unit.
func (m *SystemdManager) stopSleepUnits(ctx context.Context, target string, own bool) (bool, error) {
	stopped := false
	for _, q := range m.config.Catalog.Profiles {
		if !sleepLaunch(q.NativeModel) || (q.Unit == target) != own {
			continue
		}
		state, err := m.unitState(ctx, q.Unit)
		if err != nil {
			return stopped, err
		}
		if state.active != "active" {
			continue
		}
		if err := m.stopUnit(ctx, q.Unit); err != nil {
			return stopped, UnitError(q, err)
		}
		stopped = true
	}
	return stopped, nil
}

func (m *SystemdManager) checkSleeping(ctx context.Context, p control.WorkloadProfile) error {
	sleeping, err := m.sleepStatus(ctx, *p.NativeModel)
	if err != nil || !sleeping {
		return errors.Join(ErrSleepUnverified, err)
	}
	return m.sleepingGPUUse(ctx, p)
}

// sleepingGPUUse requires that the GPU processes of the unit have a known
// memory use within the bound. The sleep status of vLLM alone is not
// evidence of release.
func (m *SystemdManager) sleepingGPUUse(ctx context.Context, p control.WorkloadProfile) error {
	apps, err := m.computeApps(ctx, m.gpuDevice(p))
	if err != nil {
		return err
	}
	var used uint64
	for _, app := range apps {
		group, err := m.gpuHost.processCgroup(app.pid)
		if err != nil {
			return gpuCheckFailure(fmt.Sprintf("the cgroup of GPU process %d could not be read", app.pid), err)
		}
		if group != p.Cgroup && !strings.HasPrefix(group, p.Cgroup+"/") {
			continue
		}
		if !app.memoryKnown || app.usedMiB > MaxSleepingGPUMiB-used {
			return fmt.Errorf("%w: %s keeps GPU memory", ErrSleepUnverified, p.Unit)
		}
		used += app.usedMiB
	}
	return nil
}

// sleepControl sends one sleep or wake request. These routes of vLLM need
// no API key, so the request carries none. The context bounds the request:
// a wake reads the weights back to the GPU and can be slow.
func (m *SystemdManager) sleepControl(ctx context.Context, n control.NativeModel, route string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, n.Endpoint+route, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Transport: m.client.Transport, CheckRedirect: m.client.CheckRedirect}
	response, err := client.Do(request)
	if err != nil {
		return errors.Join(ErrSleepUnverified, &safeHTTPRequestError{cause: err})
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, io.LimitReader(response.Body, 4096)); err != nil {
		return errors.Join(ErrSleepUnverified, err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("%w: vLLM answered status %d", ErrSleepUnverified, response.StatusCode)
	}
	return nil
}
