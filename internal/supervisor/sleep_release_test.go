package supervisor

import (
	"context"
	"errors"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

// sleepyRuntime is a runtime with sleep mode. It records each sleep.
type sleepyRuntime struct {
	*fakeRuntime
	sleepErr error
}

func (r *sleepyRuntime) Sleep(_ context.Context, id control.Workload) error {
	r.calls = append(r.calls, "sleep "+string(id))
	return r.sleepErr
}

func TestReleaseSleepsOnlyTheActiveModelForAnotherModel(t *testing.T) {
	ctx := context.Background()
	sleeper := control.WorkloadProfile{ID: control.WorkloadText, NativeModel: &control.NativeModel{
		Owned: &control.OwnedLaunch{Serving: control.ServingOptions{SleepMode: true}}}}
	if !sleeper.HasSleepMode() {
		t.Fatal("the profile has no sleep mode")
	}
	cold := control.WorkloadProfile{ID: control.WorkloadText}
	for _, c := range []struct {
		name    string
		profile control.WorkloadProfile
		active  control.Workload
		target  control.Workload
		err     error
		outcome string
		calls   []string
	}{
		{"the active model sleeps for another workload", sleeper, control.WorkloadText, control.WorkloadMedia, nil, "asleep", []string{"sleep text"}},
		{"a sleep that is not confirmed becomes a stop", sleeper, control.WorkloadText, control.WorkloadMedia, errors.New("awake"), "ok", []string{"sleep text", "stop text"}},
		{"a model that is not active stops", sleeper, control.WorkloadIdle, control.WorkloadMedia, nil, "ok", []string{"stop text"}},
		{"a switch to Idle stops the model", sleeper, control.WorkloadText, control.WorkloadIdle, nil, "ok", []string{"stop text"}},
		{"a model without sleep mode stops", cold, control.WorkloadText, control.WorkloadMedia, nil, "ok", []string{"stop text"}},
	} {
		runtime := &sleepyRuntime{fakeRuntime: &fakeRuntime{active: control.WorkloadText}, sleepErr: c.err}
		controller := testController(t, openStore(t), runtime)
		outcome, err := controller.release(ctx, c.profile, c.active, c.target)
		if err != nil || outcome != c.outcome {
			t.Errorf("%s: outcome %q, %v", c.name, outcome, err)
		}
		assertCalls(t, runtime.calls, c.calls...)
	}
	// A runtime without sleep mode stops the model.
	plain := &fakeRuntime{active: control.WorkloadText}
	controller := testController(t, openStore(t), plain)
	if outcome, err := controller.release(ctx, sleeper, control.WorkloadText, control.WorkloadMedia); err != nil || outcome != "ok" {
		t.Fatalf("plain runtime: %q, %v", outcome, err)
	}
	assertCalls(t, plain.calls, "stop text")
}
