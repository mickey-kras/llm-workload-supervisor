package store

import (
	"context"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

// This file is a seeded property test over the store's transition state
// machine: random *legal* operation sequences against a real SQLite store,
// asserting after every single step that the persisted control state still
// validates, that version and fence epoch never move backwards, that at most
// one transition is in progress, and that the database always accepts the
// explicit recovery a real crash would require. The seeds are fixed, so CI
// runs the exact same sequences every time; the chaos harness in
// chaos_test.go covers the same invariants under real process death.

type propertyOp int

const (
	opStartTransition propertyOp = iota
	opAdvancePhase
	opFinishCommitted
	opFinishFailed
	opRecover
	opRotateFence
	opRotateIncarnation
	opAdmitWork
	opFinishWork
)

func TestRandomTransitionSequencesPreserveInvariants(t *testing.T) {
	ctx := context.Background()

	for trial := 0; trial < 5; trial++ {
		t.Run(fmt.Sprintf("trial_%d", trial), func(t *testing.T) {
			runPropertyTrial(ctx, t, trial)
		})
	}
}

// propertyRun is one trial's store, seeded generator and the tracking the
// sequence carries from step to step.
type propertyRun struct {
	s        *Store
	revision string
	rng      *rand.Rand
	trial    int

	inProgress   bool
	transitionID string
	pendingReq   string
	pendingToken string
	pendingFence control.Fence
}

func runPropertyTrial(ctx context.Context, t *testing.T, trial int) {
	s := propertyStore(t)
	snapshot, err := s.ReplaceCatalog(ctx, "", driftCatalog(control.WorkloadText, control.WorkloadMedia))
	if err != nil {
		t.Fatal(err)
	}
	r := &propertyRun{
		s:        s,
		revision: snapshot.Revision,
		rng:      rand.New(rand.NewPCG(uint64(trial)+1, 0x9e3779b97f4a7c15)),
		trial:    trial,
	}
	const steps = 250

	for step := 0; step < steps; step++ {
		r.step(ctx, t, step)
	}
	r.assertSettles(ctx, t)
}

func (r *propertyRun) step(ctx context.Context, t *testing.T, step int) {
	state, err := r.s.State(ctx)
	if err != nil {
		t.Fatalf("step %d: read state: %v", step, err)
	}
	if err := state.Validate(); err != nil {
		t.Fatalf("step %d: persisted state violates invariants: %v", step, err)
	}

	op := choosePropertyOp(r.rng, state, r.inProgress, r.pendingToken != "")
	if err := r.apply(ctx, t, step, op, state); err != nil {
		t.Fatalf("step %d: legal op %d rejected: %v", step, op, err)
	}
	r.assertStepInvariants(ctx, t, step, op, state)
}

func (r *propertyRun) apply(ctx context.Context, t *testing.T, step int, op propertyOp, state control.State) error {
	switch op {
	case opStartTransition:
		return r.startTransition(ctx, step, state)
	case opAdvancePhase:
		return r.advancePhase(ctx, t, step, state)
	case opFinishCommitted:
		return r.finishTransition(ctx, "committed", state, propertyFinish(state))
	case opFinishFailed:
		return r.finishTransition(ctx, "failed", state, propertyFailed(state))
	case opRecover:
		return r.recoverTransition(ctx, state)
	case opRotateFence:
		// The supervisor only rotates the fence while
		// transitioning, settled on idle, or latched in error:
		// a stable non-idle state must keep admission open.
		_, err := r.s.RotateFenceAndCloseAdmission(ctx, state.Version)
		return err
	case opRotateIncarnation:
		return r.rotateIncarnation(ctx)
	case opAdmitWork:
		return r.admitWork(ctx, step, state)
	case opFinishWork:
		return r.finishWork(ctx)
	}
	return nil
}

func (r *propertyRun) startTransition(ctx context.Context, step int, state control.State) error {
	workload := control.WorkloadMedia
	if state.DesiredWorkload == control.WorkloadMedia {
		workload = control.WorkloadText
	}
	r.transitionID = fmt.Sprintf("prop-%d-%d", r.trial, step)
	_, err := r.s.StartTransition(ctx, state.Version, Transition{
		ID:                    r.transitionID,
		ConfigurationRevision: r.revision,
		Target:                propertyTarget(state, workload),
		Previous:              state,
		Initiator:             "property-test",
		Phase:                 control.PhaseDraining,
		Deadline:              time.Now().Add(time.Minute),
	})
	if err == nil {
		r.inProgress = true
	}
	return err
}

func (r *propertyRun) advancePhase(ctx context.Context, t *testing.T, step int, state control.State) error {
	// While a transition runs, the persisted state phase is the
	// transition phase, so the step ordering comes straight from
	// the state row.
	nextPhase := map[control.Phase]control.Phase{
		control.PhaseDraining:  control.PhaseUnloading,
		control.PhaseUnloading: control.PhaseLoading,
		control.PhaseLoading:   control.PhaseVerifying,
	}[state.Phase]
	if nextPhase == "" {
		t.Fatalf("step %d: no ordered phase after %q", step, state.Phase)
	}
	_, err := r.s.SetTransitionPhase(ctx, r.transitionID, state.Version, nextPhase)
	return err
}

func (r *propertyRun) finishTransition(ctx context.Context, status string, state, final control.State) error {
	_, err := r.s.FinishTransition(ctx, r.transitionID, status, state.Version, final)
	if err == nil {
		r.inProgress = false
	}
	return err
}

func (r *propertyRun) recoverTransition(ctx context.Context, state control.State) error {
	_, err := r.s.Recover(ctx, state.Version, propertyFailed(state), "property-recovery")
	if err == nil {
		r.inProgress = false
	}
	return err
}

func (r *propertyRun) rotateIncarnation(ctx context.Context) error {
	_, err := r.s.RotateIncarnation(ctx)
	if err == nil && r.inProgress {
		// RotateIncarnation fails in-progress transitions:
		// it models a state restore, exactly like the real
		// restored-state path.
		r.inProgress = false
	}
	if err == nil {
		// The restore path abandons every admitted request.
		r.pendingReq = ""
		r.pendingToken = ""
		r.pendingFence = control.Fence{}
	}
	return err
}

func (r *propertyRun) admitWork(ctx context.Context, step int, state control.State) error {
	var err error
	r.pendingReq = fmt.Sprintf("prop-req-%d-%d", r.trial, step)
	r.pendingFence = state.LeaseFence
	r.pendingToken, err = r.s.AdmitWorkToken(ctx, r.pendingReq, "", control.WorkloadText, state.LeaseFence)
	if err != nil {
		r.pendingReq = ""
		r.pendingFence = control.Fence{}
	}
	return err
}

func (r *propertyRun) finishWork(ctx context.Context) error {
	outcome := WorkCompleted
	if r.rng.IntN(2) == 0 {
		outcome = WorkAbandoned
	}
	// Completion authority binds to the fence presented at
	// admission: a fence rotation (transition start, operator
	// rotation, recovery) must not strand admitted work.
	err := r.s.FinishWorkToken(ctx, r.pendingReq, control.WorkloadText, r.pendingFence, r.pendingToken, outcome)
	if err == nil {
		r.pendingReq = ""
		r.pendingToken = ""
		r.pendingFence = control.Fence{}
	}
	return err
}

// assertStepInvariants checks the invariants after every accepted operation.
func (r *propertyRun) assertStepInvariants(ctx context.Context, t *testing.T, step int, op propertyOp, state control.State) {
	after, err := r.s.State(ctx)
	if err != nil {
		t.Fatalf("step %d: read state after op %d: %v", step, op, err)
	}
	if err := after.Validate(); err != nil {
		t.Fatalf("step %d: op %d left invalid state: %v", step, op, err)
	}
	if after.Version < state.Version {
		t.Fatalf("step %d: op %d moved version backwards %d -> %d", step, op, state.Version, after.Version)
	}
	if after.LeaseFence.Incarnation == state.LeaseFence.Incarnation &&
		after.LeaseFence.Epoch < state.LeaseFence.Epoch {
		// The epoch counts fence rotations within one incarnation; a
		// new incarnation supersedes the old one wholesale.
		t.Fatalf("step %d: op %d moved fence epoch backwards", step, op)
	}
	var running int
	if err := r.s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM transitions WHERE status = 'in_progress'`).Scan(&running); err != nil {
		t.Fatal(err)
	}
	if running > 1 {
		t.Fatalf("step %d: op %d left %d transitions in progress", step, op, running)
	}
	if (running == 1) != r.inProgress {
		t.Fatalf("step %d: op %d tracking drift: db=%d tracked=%v", step, op, running, r.inProgress)
	}
}

// assertSettles proves a crash at the end of the sequence is recoverable
// through the same explicit recovery the supervisor runs.
func (r *propertyRun) assertSettles(ctx context.Context, t *testing.T) {
	final, err := r.s.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if r.inProgress {
		if _, err := r.s.Recover(ctx, final.Version, propertyFailed(final), "property-final"); err != nil {
			t.Fatalf("final recovery: %v", err)
		}
	}
	settled, err := r.s.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := settled.Validate(); err != nil {
		t.Fatalf("settled state invalid: %v", err)
	}
	if running, err := r.s.InProgressTransition(ctx); err != nil || running != "" {
		t.Fatalf("settled store still transitioning: %q %v", running, err)
	}
	var integrity string
	if err := r.s.db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check = %q, %v", integrity, err)
	}
}

func propertyTarget(state control.State, workload control.Workload) control.State {
	target := state
	target.Owner = control.OwnerSupervisor
	target.DesiredWorkload = workload
	target.ActiveWorkload = workload
	target.Phase = control.PhaseStable
	target.Health = control.HealthHealthy
	target.PendingIdleDeadline = nil
	target.Admission = control.AdmissionOpen
	return target
}

// propertyFinish is the committed final state: the current fence, because
// SetTransitionPhase already rotated it, and a stable open target.
func propertyFinish(state control.State) control.State {
	final := propertyTarget(state, state.DesiredWorkload)
	final.LeaseFence = state.LeaseFence
	return final
}

// propertyFailed is the latched recovery state the supervisor writes when a
// transition fails or a crash forces explicit recovery.
func propertyFailed(state control.State) control.State {
	final := state
	final.Phase = control.PhaseReconciling
	final.Health = control.HealthError
	final.Admission = control.AdmissionClosed
	final.ActiveWorkload = control.WorkloadUnknown
	final.PendingIdleDeadline = nil
	final.LeaseFence = state.LeaseFence
	return final
}

func choosePropertyOp(rng *rand.Rand, state control.State, inProgress bool, pendingWork bool) propertyOp {
	var ops []propertyOp
	if inProgress {
		ops = runningPropertyOps(ops, state)
	} else {
		ops = settledPropertyOps(ops, state, pendingWork)
	}
	if pendingWork {
		ops = weightPropertyOp(ops, opFinishWork, 4)
	}
	if len(ops) == 0 {
		ops = weightPropertyOp(ops, opRotateIncarnation, 1)
	}
	return ops[rng.IntN(len(ops))]
}

func weightPropertyOp(ops []propertyOp, op propertyOp, weight int) []propertyOp {
	for i := 0; i < weight; i++ {
		ops = append(ops, op)
	}
	return ops
}

func runningPropertyOps(ops []propertyOp, state control.State) []propertyOp {
	if state.Phase != control.PhaseVerifying {
		ops = weightPropertyOp(ops, opAdvancePhase, 3)
	}
	ops = weightPropertyOp(ops, opFinishFailed, 1)
	ops = weightPropertyOp(ops, opRecover, 1)
	ops = weightPropertyOp(ops, opRotateIncarnation, 1)
	if state.Phase == control.PhaseVerifying {
		ops = weightPropertyOp(ops, opFinishCommitted, 3)
	}
	return ops
}

func settledPropertyOps(ops []propertyOp, state control.State, pendingWork bool) []propertyOp {
	ops = weightPropertyOp(ops, opStartTransition, 4)
	ops = weightPropertyOp(ops, opRotateIncarnation, 1)
	if state.Phase != control.PhaseStable || state.DesiredWorkload == control.WorkloadIdle || state.Health == control.HealthError {
		ops = weightPropertyOp(ops, opRotateFence, 1)
	}
	if state.Phase == control.PhaseStable && state.Owner == control.OwnerSupervisor &&
		state.Admission == control.AdmissionOpen && state.ActiveWorkload == control.WorkloadText && !pendingWork {
		ops = weightPropertyOp(ops, opAdmitWork, 3)
	}
	return ops
}

// propertyStore returns a store whose lease incarnation rotates on every
// call, unlike testStore's two-value fixture: RotateIncarnation requires a
// fresh incarnation each time.
func propertyStore(t *testing.T) *Store {
	t.Helper()
	var counter uint64
	uuid := func() (string, error) {
		counter++
		return fmt.Sprintf("00000000-0000-4000-8000-%012d", counter), nil
	}
	s, err := open(context.Background(), filepath.Join(t.TempDir(), "state.db"), fixedClock(), uuid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
